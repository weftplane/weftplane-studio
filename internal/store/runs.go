// Run persistence: run records, per-case results, and redacted
// transcripts. Result rows are append-only during a run; transcript rows
// exist only when the manifest says so and carry no raw body — the
// persist path receives already-redacted fields (the ruleset pass is the
// route layer's job; see internal/runs). All queries are
// workspace-scoped: cross-workspace rows are absent, not forbidden.
package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// Run store errors: ErrRunNotFound maps to the generic 404, ErrRunState
// to a 409 (terminal immutability or a lost race on the guarded status).
var (
	ErrRunNotFound = errors.New("store: run not found")
	ErrRunState    = errors.New("store: run state conflict")
)

// Run statuses (openapi Run.status).
const (
	RunQueued       = "queued"
	RunProvisioning = "provisioning"
	RunRunning      = "running"
	RunFinalizing   = "finalizing"
	RunSucceeded    = "succeeded"
	RunFailed       = "failed"
	RunExpired      = "expired"
	RunCancelled    = "cancelled"
)

// FailureModifier values on terminal failures. budget-exhausted marks a
// run that ended because its budget closed: partial results are
// retained and the run reads incomplete.
const (
	FailureModifierNone   = "none"
	FailureModifierBudget = "budget-exhausted"
)

// runTransitions is the run state machine (§5.2): queued → provisioning
// → running → finalizing → a terminal state, with cancel landing on
// cancelled from any live state. Terminal states list no exits — that is
// the immutability guarantee.
var runTransitions = map[string][]string{
	RunQueued:       {RunProvisioning, RunCancelled},
	RunProvisioning: {RunRunning, RunFailed, RunCancelled},
	RunRunning:      {RunFinalizing, RunFailed, RunExpired, RunCancelled},
	RunFinalizing:   {RunSucceeded, RunFailed, RunExpired, RunCancelled},
}

// CanTransitionRun reports whether the from→to pair is a legal run
// transition. Unknown statuses deny.
func CanTransitionRun(from, to string) bool {
	for _, t := range runTransitions[from] {
		if t == to {
			return true
		}
	}
	return false
}

// RunIsTerminal reports whether the status is final; terminal runs are
// immutable on every path.
func RunIsTerminal(status string) bool {
	switch status {
	case RunSucceeded, RunFailed, RunExpired, RunCancelled:
		return true
	}
	return false
}

// RunRow is one run record. Manifest is the verbatim accepted jsonb;
// AppliedBudget carries the clamped caps actually enforced.
type RunRow struct {
	ID              string
	WorkspaceID     string
	Manifest        []byte
	CandidateRef    string
	BaselineRef     *string
	Status          string
	FailureModifier string
	Incomplete      bool
	SandboxRef      *string
	AppliedBudget   []byte
	CreatedBy       string
	CreatedAt       time.Time
	StartedAt       *time.Time
	EndedAt         *time.Time
	Score           *RunScore
}

// RunScore is the aggregate over a run's result rows; nil while no
// results exist.
type RunScore struct {
	PassRate  float64
	PerGrader map[string]float64
}

const runColumns = `id, workspace_id, manifest, candidate_ref, baseline_ref, status,
	incomplete, sandbox_ref, applied_budget, failure_modifier, created_by,
	created_at, started_at, ended_at`

// CreateRunParams carries a validated submit. IdempotencyKey binds the
// unsafe-method replay key: a retried submit maps to the same run id.
type CreateRunParams struct {
	ID             string
	WorkspaceID    string
	Manifest       []byte
	CandidateRef   string
	BaselineRef    *string
	AppliedBudget  []byte
	IdempotencyKey *string
	CreatedBy      string
	CreatedAt      time.Time
}

// CreateRun inserts a queued run. A replay racing the unique
// (workspace, idempotency-key) index resolves to the already-stored run
// so a crashed submit cannot double-provision a sandbox.
func (s *Store) CreateRun(ctx context.Context, p CreateRunParams) (RunRow, error) {
	var row RunRow
	err := s.Pool.QueryRow(ctx, `insert into studio.runs
		(id, workspace_id, manifest, candidate_ref, baseline_ref, status, incomplete,
		 idempotency_key, created_by, created_at, applied_budget)
		values ($1,$2,$3,$4,$5,'queued',false,$6,$7,$8,$9)
		on conflict (workspace_id, idempotency_key) where idempotency_key is not null do nothing
		returning `+runColumns,
		p.ID, p.WorkspaceID, p.Manifest, p.CandidateRef, p.BaselineRef, p.IdempotencyKey,
		p.CreatedBy, p.CreatedAt, p.AppliedBudget,
	).Scan(&row.ID, &row.WorkspaceID, &row.Manifest, &row.CandidateRef, &row.BaselineRef,
		&row.Status, &row.Incomplete, &row.SandboxRef, &row.AppliedBudget,
		&row.FailureModifier, &row.CreatedBy, &row.CreatedAt, &row.StartedAt, &row.EndedAt)
	if errors.Is(err, pgx.ErrNoRows) && p.IdempotencyKey != nil {
		return s.getRunByKey(ctx, p.WorkspaceID, *p.IdempotencyKey)
	}
	return row, err
}

func (s *Store) getRunByKey(ctx context.Context, workspaceID, key string) (RunRow, error) {
	var row RunRow
	err := s.Pool.QueryRow(ctx, `select `+runColumns+` from studio.runs
		where workspace_id = $1 and idempotency_key = $2`, workspaceID, key,
	).Scan(&row.ID, &row.WorkspaceID, &row.Manifest, &row.CandidateRef, &row.BaselineRef,
		&row.Status, &row.Incomplete, &row.SandboxRef, &row.AppliedBudget,
		&row.FailureModifier, &row.CreatedBy, &row.CreatedAt, &row.StartedAt, &row.EndedAt)
	return row, err
}

// GetRun fetches one run with its score aggregate; a run outside the
// workspace is absent.
func (s *Store) GetRun(ctx context.Context, workspaceID, runID string) (RunRow, error) {
	var row RunRow
	var passRate *float64
	var perGrader []byte
	err := s.Pool.QueryRow(ctx, `select r.id, r.workspace_id, r.manifest, r.candidate_ref,
			r.baseline_ref, r.status, r.incomplete, r.sandbox_ref, r.applied_budget,
			r.failure_modifier, r.created_by, r.created_at, r.started_at, r.ended_at,
			(select case when count(*) = 0 then null
				else avg(case when passed then 1.0 else 0.0 end) end
			  from studio.run_results where run_id = r.id),
			coalesce((select jsonb_object_agg(g.grader_id, g.rate) from (
				select grader_id, avg(case when passed then 1.0 else 0.0 end) as rate
				from studio.run_results where run_id = r.id group by grader_id) g), '{}'::jsonb)
		from studio.runs r
		where r.id = $1 and r.workspace_id = $2`, runID, workspaceID,
	).Scan(&row.ID, &row.WorkspaceID, &row.Manifest, &row.CandidateRef, &row.BaselineRef,
		&row.Status, &row.Incomplete, &row.SandboxRef, &row.AppliedBudget,
		&row.FailureModifier, &row.CreatedBy, &row.CreatedAt, &row.StartedAt, &row.EndedAt,
		&passRate, &perGrader)
	if errors.Is(err, pgx.ErrNoRows) {
		return RunRow{}, ErrRunNotFound
	}
	if err != nil {
		return RunRow{}, err
	}
	if passRate != nil {
		grades := map[string]float64{}
		if len(perGrader) > 0 {
			_ = json.Unmarshal(perGrader, &grades)
		}
		row.Score = &RunScore{PassRate: *passRate, PerGrader: grades}
	}
	return row, nil
}

// ListRuns pages a workspace's runs newest-first on the shared keyset
// cursor; next is empty on the last page.
func (s *Store) ListRuns(ctx context.Context, workspaceID, cursor string, limit int) ([]RunRow, string, error) {
	// The keyset bind is NULL on the first page — an empty-string uuid bind
	// is a 22P02 at the server ('' is not a uuid), so the cursor leg rides
	// pointers the OR-gate below skips when unset.
	var after *time.Time
	var afterID *string
	if cursor != "" {
		t, id, err := DecodeCursor(cursor)
		if err != nil {
			return nil, "", ErrInvalidCursor
		}
		after, afterID = &t, &id
	}
	rows, err := s.Pool.Query(ctx, `select `+runColumns+` from studio.runs
		where workspace_id = $1
		  and ($2::timestamptz is null or (created_at, id) < ($2::timestamptz, $3::uuid))
		order by created_at desc, id desc limit $4`,
		workspaceID, after, afterID, limit+1)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()

	var out []RunRow
	for rows.Next() {
		var row RunRow
		if err := rows.Scan(&row.ID, &row.WorkspaceID, &row.Manifest, &row.CandidateRef,
			&row.BaselineRef, &row.Status, &row.Incomplete, &row.SandboxRef,
			&row.AppliedBudget, &row.FailureModifier, &row.CreatedBy,
			&row.CreatedAt, &row.StartedAt, &row.EndedAt); err != nil {
			return nil, "", err
		}
		out = append(out, row)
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

// CountActiveRuns reports runs currently holding a sandbox
// (provisioning or running): the workspace's concurrent-sandbox load.
// Queued runs wait — they consume no sandbox slot.
func (s *Store) CountActiveRuns(ctx context.Context, workspaceID string) (int, error) {
	var n int
	err := s.Pool.QueryRow(ctx, `select count(*) from studio.runs
		where workspace_id = $1 and status in ($2, $3)`,
		workspaceID, RunProvisioning, RunRunning).Scan(&n)
	return n, err
}

// TransitionRunParams carries a guarded status move. From must match the
// row's current status (the CAS that makes terminal states immutable);
// FailureModifier rides a move onto failed only.
type TransitionRunParams struct {
	WorkspaceID     string
	RunID           string
	From            string
	To              string
	FailureModifier string
	At              time.Time
}

// TransitionRun moves a run's status under its own row lock. The
// transition pair is validated against the state machine before the
// update, so a terminal row can never be revived.
func (s *Store) TransitionRun(ctx context.Context, p TransitionRunParams) (RunRow, error) {
	if !CanTransitionRun(p.From, p.To) {
		return RunRow{}, ErrRunState
	}
	if p.FailureModifier != FailureModifierNone {
		if p.To != RunFailed {
			return RunRow{}, ErrRunState
		}
	} else {
		p.FailureModifier = FailureModifierNone
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return RunRow{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // committed below or intentionally discarded

	var cur string
	err = tx.QueryRow(ctx,
		`select status from studio.runs where id = $1 and workspace_id = $2 for update`,
		p.RunID, p.WorkspaceID).Scan(&cur)
	if errors.Is(err, pgx.ErrNoRows) {
		return RunRow{}, ErrRunNotFound
	}
	if err != nil {
		return RunRow{}, err
	}
	if cur != p.From {
		return RunRow{}, ErrRunState
	}
	if _, err := tx.Exec(ctx, `update studio.runs set
			status = $3,
			started_at = case when $3 = 'running' then coalesce(started_at, $4) else started_at end,
			ended_at = case when $3 in ('succeeded','failed','expired','cancelled') then $4 else ended_at end,
			failure_modifier = $5
		where id = $1 and workspace_id = $2 and status = $6`,
		p.RunID, p.WorkspaceID, p.To, p.At, p.FailureModifier, p.From,
	); err != nil {
		return RunRow{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return RunRow{}, err
	}
	row, err := s.GetRun(ctx, p.WorkspaceID, p.RunID)
	if err != nil {
		return RunRow{}, err
	}
	row.Score = nil // transitions do not re-aggregate; callers wanting the score re-read
	return row, nil
}

// RunResultRow is one grader verdict on one case attempt.
type RunResultRow struct {
	ID         string
	RunID      string
	CaseID     string
	GraderID   string
	Attempt    int
	Score      float64
	Passed     bool
	Reason     string
	LatencyMS  int64
	TokenUsage []byte
	CostMicros *int64
	RecordedAt time.Time
}

const runResultColumns = `id, run_id, case_id, grader_id, attempt, score, passed,
	reason, latency_ms, token_usage, cost_micros, recorded_at`

// ListRunResults pages a run's results newest-first on the shared
// keyset cursor (append-only during the run).
func (s *Store) ListRunResults(ctx context.Context, runID, cursor string, limit int) ([]RunResultRow, string, error) {
	// Same NULL-bind contract as ListRuns: the first page carries no
	// cursor, and '' is not a uuid.
	var after *time.Time
	var afterID *string
	if cursor != "" {
		t, id, err := DecodeCursor(cursor)
		if err != nil {
			return nil, "", ErrInvalidCursor
		}
		after, afterID = &t, &id
	}
	rows, err := s.Pool.Query(ctx, `select `+runResultColumns+` from studio.run_results
		where run_id = $1
		  and ($2::timestamptz is null or (recorded_at, id) < ($2::timestamptz, $3::uuid))
		order by recorded_at desc, id desc limit $4`,
		runID, after, afterID, limit+1)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()
	out, err := scanResults(rows)
	if err != nil {
		return nil, "", err
	}
	next := ""
	if len(out) > limit {
		last := out[limit-1]
		out = out[:limit]
		next = EncodeCursor(last.RecordedAt, last.ID)
	}
	return out, next, nil
}

// AllRunResults returns a run's full result set in recorded order — the
// compare path needs every row of both runs, not a page.
func (s *Store) AllRunResults(ctx context.Context, runID string) ([]RunResultRow, error) {
	rows, err := s.Pool.Query(ctx, `select `+runResultColumns+` from studio.run_results
		where run_id = $1 order by recorded_at asc, id asc`, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanResults(rows)
}

func scanResults(rows pgx.Rows) ([]RunResultRow, error) {
	var out []RunResultRow
	for rows.Next() {
		var r RunResultRow
		if err := rows.Scan(&r.ID, &r.RunID, &r.CaseID, &r.GraderID, &r.Attempt,
			&r.Score, &r.Passed, &r.Reason, &r.LatencyMS, &r.TokenUsage,
			&r.CostMicros, &r.RecordedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// TranscriptRow is one redacted transcript message. There is no raw body
// column — nothing unredacted has anywhere to persist.
type TranscriptRow struct {
	ID        string
	RunID     string
	CaseID    string
	Seq       int
	Role      string
	Body      string
	CharCount int
	Truncated bool
	Ruleset   int
}

// RunTranscript returns the stored transcript messages of one case in
// sequence order; an empty slice means nothing was stored.
func (s *Store) RunTranscript(ctx context.Context, workspaceID, runID, caseID string) ([]TranscriptRow, error) {
	rows, err := s.Pool.Query(ctx, `select t.id, t.run_id, t.case_id, t.seq, t.role,
			t.body_redacted, t.char_count, t.truncated, t.redaction_ruleset
		from studio.transcripts t
		join studio.runs r on r.id = t.run_id
		where t.run_id = $1 and r.workspace_id = $2 and t.case_id = $3
		order by t.seq asc`, runID, workspaceID, caseID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TranscriptRow
	for rows.Next() {
		var t TranscriptRow
		if err := rows.Scan(&t.ID, &t.RunID, &t.CaseID, &t.Seq, &t.Role,
			&t.Body, &t.CharCount, &t.Truncated, &t.Ruleset); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// ResultInsert is one prepared result row; Reason must already be
// redacted (the route layer applies the ruleset — grading does too; this
// is the last gate before the row lands).
type ResultInsert struct {
	CaseID     string
	GraderID   string
	Attempt    int
	Score      float64
	Passed     bool
	Reason     string
	LatencyMS  int64
	TokenUsage []byte
	CostMicros *int64
}

// TranscriptInsert is one prepared transcript message; BodyRedacted must
// already have passed the ruleset with its stamp and cap applied.
type TranscriptInsert struct {
	CaseID    string
	Seq       int
	Role      string
	Body      string
	CharCount int
	Truncated bool
	Ruleset   int
}

// CaseRecordParams persists one case atomically: its result rows and,
// when the manifest says so, its transcript messages. A refusal upstream
// sends nothing here — a case is never partially persisted.
type CaseRecordParams struct {
	RunID      string
	Results    []ResultInsert
	Transcript []TranscriptInsert
}

// RecordCase writes one case's results and transcript in a single
// transaction so a failure mid-case leaves no partial rows.
func (s *Store) RecordCase(ctx context.Context, p CaseRecordParams) error {
	if len(p.Results) == 0 && len(p.Transcript) == 0 {
		return nil
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // committed below or intentionally discarded

	for i := range p.Results {
		r := &p.Results[i]
		if _, err := tx.Exec(ctx, `insert into studio.run_results
				(id, run_id, case_id, grader_id, attempt, score, passed, reason,
				 latency_ms, token_usage, cost_micros, recorded_at)
				values ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,now())`,
			UUIDv7(), p.RunID, r.CaseID, r.GraderID, r.Attempt, r.Score, r.Passed,
			r.Reason, r.LatencyMS, r.TokenUsage, r.CostMicros,
		); err != nil {
			return err
		}
	}
	for i := range p.Transcript {
		t := &p.Transcript[i]
		if _, err := tx.Exec(ctx, `insert into studio.transcripts
				(id, run_id, case_id, seq, role, body_redacted, char_count, truncated, redaction_ruleset)
				values ($1,$2,$3,$4,$5,$6,$7,$8,$9)`,
			UUIDv7(), p.RunID, t.CaseID, t.Seq, t.Role, t.Body, t.CharCount, t.Truncated, t.Ruleset,
		); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}
