// Composition persistence: drafts, their immutable content-addressed
// revisions, and the publish state transitions. Revision rows are
// append-only — there is no update path for a stored body. All queries
// are workspace-scoped and parameterized.
package store

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Sentinel errors mapped to problems by the route layer.
var (
	// ErrDraftNotFound: the workspace-scoped resource does not exist
	// (deleted drafts read as absent). Composition-scoped so the package
	// can host other lanes' sentinel sets unambiguously.
	ErrDraftNotFound = errors.New("store: draft not found")
	// ErrDraftStaleBase: an If-Match base hash does not match the current revision.
	ErrDraftStaleBase = errors.New("store: stale base revision")
	// ErrRevisionDuplicateHash: the revision content hash already exists (unique index).
	ErrRevisionDuplicateHash = errors.New("store: duplicate revision hash")
	// ErrDraftDuplicateName: the workspace already holds a draft with that name.
	ErrDraftDuplicateName = errors.New("store: duplicate draft name")
	// ErrDraftPublishState: the draft state refuses the requested transition.
	ErrDraftPublishState = errors.New("store: publish state conflict")
)

// DraftRow is a draft joined with its current revision pointer.
type DraftRow struct {
	ID                    string
	WorkspaceID           string
	ProjectID             *string
	Name                  string
	Status                string
	PublishedDigest       *string
	PublishedRevisionHash *string
	PublishingDigest      *string
	EvalSetRefs           json.RawMessage
	CreatedBy             string
	CreatedAt             time.Time
	UpdatedAt             time.Time
	Revision              int
	RevisionHash          string
}

// RevisionRow is one immutable revision.
type RevisionRow struct {
	DraftID      string
	Revision     int
	RevisionHash string
	Body         json.RawMessage
	CreatedBy    string
	CreatedAt    time.Time
}

// CreateDraftParams carries the draft identity and its initial revision.
// The revision body is the canonical JSON the hash was taken over.
type CreateDraftParams struct {
	ID           string
	WorkspaceID  string
	ProjectID    *string
	Name         string
	Status       string
	CreatedBy    string
	CreatedAt    time.Time
	EvalSetRefs  json.RawMessage
	RevisionHash string
	RevisionBody json.RawMessage
}

// CreateDraft inserts the draft and its first revision atomically.
func (s *Store) CreateDraft(ctx context.Context, p CreateDraftParams) (DraftRow, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return DraftRow{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // committed below or intentionally discarded

	if _, err := tx.Exec(ctx, `insert into studio.drafts
		(id, workspace_id, project_id, name, status, eval_set_refs, created_by, created_at, updated_at)
		values ($1,$2,$3,$4,$5,$6,$7,$8,$8)`,
		p.ID, p.WorkspaceID, p.ProjectID, p.Name, p.Status, normalizeJSON(p.EvalSetRefs), p.CreatedBy, p.CreatedAt,
	); err != nil {
		return DraftRow{}, mapConstraint(err)
	}
	if _, err := tx.Exec(ctx, `insert into studio.draft_revisions
		(workspace_id, draft_id, revision, revision_hash, body, created_by, created_at)
		values ($1,$2,1,$3,$4,$5,$6)`,
		p.WorkspaceID, p.ID, p.RevisionHash, p.RevisionBody, p.CreatedBy, p.CreatedAt,
	); err != nil {
		return DraftRow{}, mapConstraint(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return DraftRow{}, err
	}
	return DraftRow{
		ID: p.ID, WorkspaceID: p.WorkspaceID, ProjectID: p.ProjectID,
		Name: p.Name, Status: p.Status, EvalSetRefs: normalizeJSON(p.EvalSetRefs),
		CreatedBy: p.CreatedBy, CreatedAt: p.CreatedAt, UpdatedAt: p.CreatedAt,
		Revision: 1, RevisionHash: p.RevisionHash,
	}, nil
}

const draftColumns = `d.id, d.workspace_id, d.project_id, d.name, d.status,
	d.published_digest, d.published_revision_hash, d.publishing_digest, d.eval_set_refs, d.created_by,
	d.created_at, d.updated_at, r.revision, r.revision_hash`

const draftLateral = `left join lateral (
	select revision, revision_hash from studio.draft_revisions
	where draft_id = d.id order by revision desc limit 1
) r on true`

func scanDraft(row pgx.Row) (DraftRow, error) {
	var d DraftRow
	var evalSet []byte
	err := row.Scan(&d.ID, &d.WorkspaceID, &d.ProjectID, &d.Name, &d.Status,
		&d.PublishedDigest, &d.PublishedRevisionHash, &d.PublishingDigest, &evalSet, &d.CreatedBy,
		&d.CreatedAt, &d.UpdatedAt, &d.Revision, &d.RevisionHash)
	if err != nil {
		return DraftRow{}, err
	}
	d.EvalSetRefs = evalSet
	return d, nil
}

// GetDraft returns the draft with its current revision pointer.
func (s *Store) GetDraft(ctx context.Context, workspaceID, draftID string) (DraftRow, error) {
	d, err := scanDraft(s.Pool.QueryRow(ctx, `select `+draftColumns+`
		from studio.drafts d `+draftLateral+`
		where d.id = $1 and d.workspace_id = $2 and d.deleted_at is null`, draftID, workspaceID))
	if errors.Is(err, pgx.ErrNoRows) {
		return DraftRow{}, ErrDraftNotFound
	}
	return d, err
}

// ListDrafts pages drafts newest-first on the shared (timestamptz, uuid)
// keyset; cursor is an encoded page token, "" for the first page.
func (s *Store) ListDrafts(ctx context.Context, workspaceID, cursor string, limit int) ([]DraftRow, string, error) {
	var after *time.Time
	var afterID *string
	if cursor != "" {
		t, id, err := DecodeCursor(cursor)
		if err != nil {
			return nil, "", ErrInvalidCursor
		}
		after, afterID = &t, &id
	}
	rows, err := s.Pool.Query(ctx, `select `+draftColumns+`
		from studio.drafts d `+draftLateral+`
		where d.workspace_id = $1 and d.deleted_at is null
		  and ($2::timestamptz is null or (d.created_at, d.id) < ($2::timestamptz, $3::uuid))
		order by d.created_at desc, d.id desc limit $4`,
		workspaceID, after, afterID, limit+1)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()

	var out []DraftRow
	for rows.Next() {
		d, err := scanDraft(rows)
		if err != nil {
			return nil, "", err
		}
		out = append(out, d)
	}
	if err := rows.Err(); err != nil {
		return nil, "", err
	}
	next := ""
	if len(out) > limit {
		last := out[limit-1]
		out = out[:limit]
		next = EncodeCursor(last.CreatedAt, last.ID)
	}
	return out, next, nil
}

// DeleteDraft soft-deletes; a present ifMatch must match the current
// revision hash. Deleted drafts read as absent on every path.
func (s *Store) DeleteDraft(ctx context.Context, workspaceID, draftID string, ifMatch *string) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // committed below or intentionally discarded

	var cur *string
	err = tx.QueryRow(ctx, `select r.revision_hash from studio.drafts d
		join lateral (select revision_hash from studio.draft_revisions
			where draft_id = d.id order by revision desc limit 1) r on true
		where d.id = $1 and d.workspace_id = $2 and d.deleted_at is null
		for update of d`, draftID, workspaceID).Scan(&cur)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrDraftNotFound
	}
	if err != nil {
		return err
	}
	if ifMatch != nil && (cur == nil || *cur != *ifMatch) {
		return ErrDraftStaleBase
	}
	if _, err := tx.Exec(ctx,
		`update studio.drafts set deleted_at = now(), updated_at = now() where id = $1`, draftID,
	); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// InsertRevisionParams carries a forked revision plus the draft metadata
// the save replaces (name, eval-set refs) and the optional If-Match base.
type InsertRevisionParams struct {
	WorkspaceID  string
	DraftID      string
	Name         string
	EvalSetRefs  json.RawMessage
	RevisionHash string
	RevisionBody json.RawMessage
	CreatedBy    string
	At           time.Time
	IfMatch      *string
	// NextStatus is applied only when the draft sits in a mutable state
	// (draft, ready, failed); publishing and published states are held.
	NextStatus string
}

// InsertRevision forks a new immutable revision and updates draft
// metadata in one transaction. The draft row is locked for update so
// concurrent forks allocate consecutive revision numbers.
func (s *Store) InsertRevision(ctx context.Context, p InsertRevisionParams) (RevisionRow, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return RevisionRow{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // committed below or intentionally discarded

	var cur int
	var curHash *string
	var status string
	err = tx.QueryRow(ctx, `select d.status, coalesce(r.revision, 0), r.revision_hash
		from studio.drafts d
		join lateral (select revision, revision_hash from studio.draft_revisions
			where draft_id = d.id order by revision desc limit 1) r on true
		where d.id = $1 and d.workspace_id = $2 and d.deleted_at is null
		for update of d`, p.DraftID, p.WorkspaceID).Scan(&status, &cur, &curHash)
	if errors.Is(err, pgx.ErrNoRows) {
		return RevisionRow{}, ErrDraftNotFound
	}
	if err != nil {
		return RevisionRow{}, err
	}
	if p.IfMatch != nil && (curHash == nil || *curHash != *p.IfMatch) {
		return RevisionRow{}, ErrDraftStaleBase
	}
	if status == "draft" || status == "ready" || status == "failed" {
		if _, err := tx.Exec(ctx, `update studio.drafts
			set name = $3, eval_set_refs = $4, status = $5, updated_at = $6
			where id = $1 and workspace_id = $2`,
			p.DraftID, p.WorkspaceID, p.Name, normalizeJSON(p.EvalSetRefs), p.NextStatus, p.At,
		); err != nil {
			return RevisionRow{}, err
		}
	} else if _, err := tx.Exec(ctx, `update studio.drafts
		set name = $3, eval_set_refs = $4, updated_at = $5
		where id = $1 and workspace_id = $2`,
		p.DraftID, p.WorkspaceID, p.Name, normalizeJSON(p.EvalSetRefs), p.At,
	); err != nil {
		return RevisionRow{}, err
	}
	rev := cur + 1
	if _, err := tx.Exec(ctx, `insert into studio.draft_revisions
		(workspace_id, draft_id, revision, revision_hash, body, created_by, created_at)
		values ($1,$2,$3,$4,$5,$6,$7)`,
		p.WorkspaceID, p.DraftID, rev, p.RevisionHash, p.RevisionBody, p.CreatedBy, p.At,
	); err != nil {
		return RevisionRow{}, mapConstraint(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return RevisionRow{}, err
	}
	return RevisionRow{
		DraftID: p.DraftID, Revision: rev, RevisionHash: p.RevisionHash,
		Body: p.RevisionBody, CreatedBy: p.CreatedBy, CreatedAt: p.At,
	}, nil
}

// ListRevisions pages a draft's revisions newest-first by revision
// number; cursor is a composition-scoped token ("" for the first page).
// The shared uuid-keyed cursor does not fit revision numbers.
func (s *Store) ListRevisions(ctx context.Context, workspaceID, draftID, cursor string, limit int) ([]RevisionRow, string, error) {
	after := 0
	if cursor != "" {
		var err error
		if after, err = decodeRevisionCursor(cursor); err != nil {
			return nil, "", err
		}
	}
	rows, err := s.Pool.Query(ctx, `select r.draft_id, r.revision, r.revision_hash, r.body, r.created_by, r.created_at
		from studio.draft_revisions r
		join studio.drafts d on d.id = r.draft_id
		where r.draft_id = $1 and d.workspace_id = $2 and d.deleted_at is null
		  and ($3 = 0 or r.revision < $3)
		order by r.revision desc limit $4`,
		draftID, workspaceID, after, limit+1)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()

	var out []RevisionRow
	for rows.Next() {
		var r RevisionRow
		var body []byte
		if err := rows.Scan(&r.DraftID, &r.Revision, &r.RevisionHash, &body, &r.CreatedBy, &r.CreatedAt); err != nil {
			return nil, "", err
		}
		r.Body = body
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, "", err
	}
	next := ""
	if len(out) > limit {
		out = out[:limit]
		next = encodeRevisionCursor(out[len(out)-1].Revision)
	}
	return out, next, nil
}

// GetRevision returns one revision body by number.
func (s *Store) GetRevision(ctx context.Context, workspaceID, draftID string, revision int) (RevisionRow, error) {
	r, err := scanRevision(s.Pool.QueryRow(ctx, `select r.draft_id, r.revision, r.revision_hash, r.body, r.created_by, r.created_at
		from studio.draft_revisions r
		join studio.drafts d on d.id = r.draft_id
		where r.draft_id = $1 and d.workspace_id = $2 and d.deleted_at is null and r.revision = $3`,
		draftID, workspaceID, revision))
	if errors.Is(err, pgx.ErrNoRows) {
		return RevisionRow{}, ErrDraftNotFound
	}
	return r, err
}

// GetRevisionByHash resolves a content hash to its revision row.
func (s *Store) GetRevisionByHash(ctx context.Context, workspaceID, draftID, hash string) (RevisionRow, error) {
	r, err := scanRevision(s.Pool.QueryRow(ctx, `select r.draft_id, r.revision, r.revision_hash, r.body, r.created_by, r.created_at
		from studio.draft_revisions r
		join studio.drafts d on d.id = r.draft_id
		where r.draft_id = $1 and d.workspace_id = $2 and d.deleted_at is null and r.revision_hash = $3`,
		draftID, workspaceID, hash))
	if errors.Is(err, pgx.ErrNoRows) {
		return RevisionRow{}, ErrDraftNotFound
	}
	return r, err
}

func scanRevision(row pgx.Row) (RevisionRow, error) {
	var r RevisionRow
	var body []byte
	err := row.Scan(&r.DraftID, &r.Revision, &r.RevisionHash, &body, &r.CreatedBy, &r.CreatedAt)
	if err != nil {
		return RevisionRow{}, err
	}
	r.Body = body
	return r, nil
}

// PublishParams carries the requested publish: the revision to commit and
// the policy verdict the route layer obtained before the transition. The
// verdict strings are "clear" (commit) and "pending" (mark in-flight);
// a failed verdict never reaches the store — it mutates nothing.
type PublishParams struct {
	WorkspaceID   string
	DraftID       string
	RevisionHash  string
	Revision      int
	Verdict       string
	ReleaseDigest string
	At            time.Time
}

// ApplyPublish transitions the draft per the verdict inside a row lock.
// Content-hash idempotence holds: republishing an already-committed hash
// returns the committed revision instead of a conflict. A pending
// verdict records the in-flight hash so a different revision cannot
// race it; a matching hash re-answers pending.
func (s *Store) ApplyPublish(ctx context.Context, p PublishParams) (DraftRow, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return DraftRow{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // committed below or intentionally discarded

	var d DraftRow
	err = tx.QueryRow(ctx, `select id, workspace_id, status, published_digest, published_revision_hash, publishing_digest
		from studio.drafts where id = $1 and workspace_id = $2 and deleted_at is null for update`,
		p.DraftID, p.WorkspaceID).Scan(&d.ID, &d.WorkspaceID, &d.Status, &d.PublishedDigest, &d.PublishedRevisionHash, &d.PublishingDigest)
	if errors.Is(err, pgx.ErrNoRows) {
		return DraftRow{}, ErrDraftNotFound
	}
	if err != nil {
		return DraftRow{}, err
	}
	if d.Status == "published" {
		committedHash := d.PublishedRevisionHash
		if committedHash == nil {
			committedHash = d.PublishedDigest
		}
		if committedHash != nil && *committedHash == p.RevisionHash {
			d.Revision, d.RevisionHash = p.Revision, p.RevisionHash
			return d, tx.Commit(ctx)
		}
		return DraftRow{}, ErrDraftPublishState
	}
	if d.Status == "publishing" && (d.PublishingDigest == nil || *d.PublishingDigest != p.RevisionHash) {
		return DraftRow{}, ErrDraftPublishState
	}
	if p.Verdict == "pending" {
		if _, err := tx.Exec(ctx, `update studio.drafts
			set status = 'publishing', publishing_digest = $3, updated_at = $4
			where id = $1 and workspace_id = $2`,
			p.DraftID, p.WorkspaceID, p.RevisionHash, p.At,
		); err != nil {
			return DraftRow{}, err
		}
	} else {
		release := p.ReleaseDigest
		if release == "" {
			release = p.RevisionHash
		}
		if _, err := tx.Exec(ctx, `update studio.drafts
			set status = 'published', published_digest = $3, published_revision_hash = $4,
			    publishing_digest = null, updated_at = $5
			where id = $1 and workspace_id = $2`,
			p.DraftID, p.WorkspaceID, release, p.RevisionHash, p.At,
		); err != nil {
			return DraftRow{}, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return DraftRow{}, err
	}
	if p.Verdict == "pending" {
		d.Status = "publishing"
		inFlight := p.RevisionHash
		d.PublishingDigest = &inFlight
	} else {
		d.Status = "published"
		release := p.ReleaseDigest
		if release == "" {
			release = p.RevisionHash
		}
		committed := p.RevisionHash
		d.PublishedDigest, d.PublishedRevisionHash, d.PublishingDigest = &release, &committed, nil
	}
	d.Revision, d.RevisionHash = p.Revision, p.RevisionHash
	return d, nil
}

// mapConstraint translates unique-index violations into sentinel errors.
func mapConstraint(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		switch pgErr.ConstraintName {
		case "uq_draft_revisions_ws_hash":
			return ErrRevisionDuplicateHash
		case "drafts_workspace_id_name_key":
			return ErrDraftDuplicateName
		}
	}
	return err
}

func normalizeJSON(raw json.RawMessage) []byte {
	if len(raw) == 0 {
		return []byte("[]")
	}
	return raw
}

// Revision pages key on the revision number, not a uuid, so they carry a
// composition-scoped token rather than the shared page cursor.
type revisionCursor struct {
	R int `json:"r"`
}

func encodeRevisionCursor(rev int) string {
	b, _ := json.Marshal(revisionCursor{R: rev})
	return base64.RawURLEncoding.EncodeToString(b)
}

func decodeRevisionCursor(s string) (int, error) {
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return 0, ErrInvalidCursor
	}
	var c revisionCursor
	if json.Unmarshal(b, &c) != nil || c.R < 1 {
		return 0, ErrInvalidCursor
	}
	return c.R, nil
}
