package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Eval-set persistence: sets and their frozen versions. Published
// versions are immutable — runs cite set@version, and a mutation of a
// cited version would falsify every result taken against it. All queries
// scope on workspace_id: cross-workspace rows are absent, not forbidden.

// Eval-set store errors. ErrEvalSetImmutable maps to the
// studio-eval-set-immutable problem; ErrEvalSetConflict/ErrEvalSetNotFound
// to the generic 409/404 problems.
var (
	ErrEvalSetNotFound  = errors.New("store: eval set not found")
	ErrEvalSetConflict  = errors.New("store: eval set conflict")
	ErrEvalSetImmutable = errors.New("store: eval-set version is published and immutable")
	ErrEvalSetBadCursor = errors.New("store: invalid eval-set cursor")
)

// EvalSetRow is one eval set with its derived list state. latest_version
// and status derive from the version rows: status is published exactly
// when any version is published.
type EvalSetRow struct {
	ID            string
	WorkspaceID   string
	Name          string
	LatestVersion int
	Status        string
	LatestBody    []byte
	CreatedBy     string
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

// EvalSetVersionRow is one version row; Body is the cases-inline jsonb.
type EvalSetVersionRow struct {
	SetID       string
	Version     int
	Status      string
	Body        []byte
	PublishedAt *time.Time
	PublishedBy string
	CreatedAt   time.Time
}

// published_by is NULL on draft versions; coalesce keeps pgx v5 from
// refusing the scan into EvalSetVersionRow.PublishedBy (plain string).
const evalSetVersionCols = `set_id, version, status, body, published_at, coalesce(published_by, '') as published_by, created_at`

// CreateEvalSet inserts a set and its initial draft version 1 in one
// transaction. A name already taken in the workspace is ErrEvalSetConflict.
func (s *Store) CreateEvalSet(ctx context.Context, workspaceID, name, createdBy string, body []byte) (EvalSetVersionRow, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return EvalSetVersionRow{}, err
	}
	defer tx.Rollback(ctx)

	id := UUIDv7()
	_, err = tx.Exec(ctx,
		`insert into studio.eval_sets (id, workspace_id, name, created_by) values ($1, $2, $3, $4)`,
		id, workspaceID, name, createdBy,
	)
	if uniqueViolation(err) {
		return EvalSetVersionRow{}, ErrEvalSetConflict
	}
	if err != nil {
		return EvalSetVersionRow{}, err
	}

	var v EvalSetVersionRow
	err = tx.QueryRow(ctx,
		`insert into studio.eval_set_versions (set_id, version, status, body)
		 values ($1, 1, 'draft', $2)
		 returning `+evalSetVersionCols,
		id, body,
	).Scan(&v.SetID, &v.Version, &v.Status, &v.Body, &v.PublishedAt, &v.PublishedBy, &v.CreatedAt)
	if err != nil {
		return EvalSetVersionRow{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return EvalSetVersionRow{}, err
	}
	return v, nil
}

// PublishEvalSetVersion freezes a new published version (latest+1) under
// the set row lock, so concurrent publishes serialize and the next
// number is race-free. A set outside the workspace is ErrEvalSetNotFound; a
// collision on the version key maps to ErrEvalSetImmutable when the
// existing row is published (defensive: the lock makes one unreachable).
func (s *Store) PublishEvalSetVersion(ctx context.Context, workspaceID, setID, publishedBy string, body []byte) (EvalSetVersionRow, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return EvalSetVersionRow{}, err
	}
	defer tx.Rollback(ctx)

	var exists bool
	err = tx.QueryRow(ctx,
		`select true from studio.eval_sets where id = $1 and workspace_id = $2 for update`,
		setID, workspaceID,
	).Scan(&exists)
	if errors.Is(err, pgx.ErrNoRows) {
		return EvalSetVersionRow{}, ErrEvalSetNotFound
	}
	if err != nil {
		return EvalSetVersionRow{}, err
	}

	var latest int
	if err := tx.QueryRow(ctx,
		`select coalesce(max(version), 0) from studio.eval_set_versions where set_id = $1`,
		setID,
	).Scan(&latest); err != nil {
		return EvalSetVersionRow{}, err
	}

	tag, err := tx.Exec(ctx,
		`insert into studio.eval_set_versions (set_id, version, status, body, published_at, published_by)
		 values ($1, $2, 'published', $3, now(), $4)
		 on conflict (set_id, version) do nothing`,
		setID, latest+1, body, publishedBy,
	)
	if err != nil {
		return EvalSetVersionRow{}, err
	}
	if tag.RowsAffected() == 0 {
		// The statement failed inside the transaction; determine the
		// refusal from a fresh read after releasing it.
		tx.Rollback(ctx)
		var status string
		qerr := s.Pool.QueryRow(ctx,
			`select status from studio.eval_set_versions where set_id = $1 and version = $2`,
			setID, latest+1,
		).Scan(&status)
		if qerr == nil && status == "published" {
			return EvalSetVersionRow{}, ErrEvalSetImmutable
		}
		return EvalSetVersionRow{}, ErrEvalSetConflict
	}

	var v EvalSetVersionRow
	err = tx.QueryRow(ctx,
		`select `+evalSetVersionCols+` from studio.eval_set_versions
		 where set_id = $1 and version = $2`,
		setID, latest+1,
	).Scan(&v.SetID, &v.Version, &v.Status, &v.Body, &v.PublishedAt, &v.PublishedBy, &v.CreatedAt)
	if err != nil {
		return EvalSetVersionRow{}, err
	}
	if _, err := tx.Exec(ctx,
		`update studio.eval_sets set updated_at = now() where id = $1`, setID,
	); err != nil {
		return EvalSetVersionRow{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return EvalSetVersionRow{}, err
	}
	return v, nil
}

// EvalSetVersion fetches one version of a set; a set outside the
// workspace or an absent version is ErrEvalSetNotFound.
func (s *Store) EvalSetVersion(ctx context.Context, workspaceID, setID string, version int) (EvalSetVersionRow, error) {
	var v EvalSetVersionRow
	err := s.Pool.QueryRow(ctx,
		`select v.set_id, v.version, v.status, v.body, v.published_at, coalesce(v.published_by, '') as published_by, v.created_at
		 from studio.eval_set_versions v
		 join studio.eval_sets s on s.id = v.set_id
		 where v.set_id = $1 and s.workspace_id = $2 and v.version = $3`,
		setID, workspaceID, version,
	).Scan(&v.SetID, &v.Version, &v.Status, &v.Body, &v.PublishedAt, &v.PublishedBy, &v.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return EvalSetVersionRow{}, ErrEvalSetNotFound
	}
	return v, err
}

const evalSetsSelect = `select s.id, s.workspace_id, s.name, s.created_by, s.created_at, s.updated_at,
	       coalesce(max(v.version), 0) as latest,
	       case when bool_or(v.status = 'published') then 'published' else 'draft' end as status,
	       lb.body
	from studio.eval_sets s
	left join studio.eval_set_versions v on v.set_id = s.id
	left join lateral (select body from studio.eval_set_versions where set_id = s.id order by version desc limit 1) lb on true`

const evalSetsGroup = `group by s.id, lb.body order by s.created_at desc, s.id desc limit`

// ListEvalSets pages a workspace's sets newest-first on the shared
// keyset cursor. nextCursor is empty on the last page.
func (s *Store) ListEvalSets(ctx context.Context, workspaceID, cursor string, limit int) ([]EvalSetRow, string, error) {
	if cursor != "" {
		t, id, cerr := DecodeCursor(cursor)
		if cerr != nil {
			return nil, "", ErrEvalSetBadCursor
		}
		return s.listEvalSets(ctx, limit,
			evalSetsSelect+` where s.workspace_id = $1 and (s.created_at, s.id) < ($2::timestamptz, $3::uuid) `+evalSetsGroup+` $4`,
			workspaceID, t, id, limit+1,
		)
	}
	return s.listEvalSets(ctx, limit,
		evalSetsSelect+` where s.workspace_id = $1 `+evalSetsGroup+` $2`,
		workspaceID, limit+1,
	)
}

func (s *Store) listEvalSets(ctx context.Context, limit int, q string, args ...any) ([]EvalSetRow, string, error) {
	r, err := s.Pool.Query(ctx, q, args...)
	if err != nil {
		return nil, "", err
	}
	defer r.Close()
	var rows []EvalSetRow
	for r.Next() {
		var row EvalSetRow
		if err := r.Scan(&row.ID, &row.WorkspaceID, &row.Name, &row.CreatedBy, &row.CreatedAt, &row.UpdatedAt,
			&row.LatestVersion, &row.Status, &row.LatestBody); err != nil {
			return nil, "", err
		}
		rows = append(rows, row)
	}
	if err := r.Err(); err != nil {
		return nil, "", err
	}
	var nextCursor string
	if len(rows) > limit {
		last := rows[limit-1]
		rows = rows[:limit]
		nextCursor = EncodeCursor(last.CreatedAt, last.ID)
	}
	return rows, nextCursor, nil
}

// uniqueViolation reports a Postgres unique-constraint violation (the
// only constraint violation these inserts can hit: the workspace+name
// key and the (set_id, version) key).
func uniqueViolation(err error) bool {
	var e *pgconn.PgError
	return errors.As(err, &e) && e.Code == "23505"
}
