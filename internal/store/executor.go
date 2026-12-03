// Additive executor-side store surface: the writes and reads the §5.2
// lifecycle driver needs beyond the route layer's Backend. Every write
// is workspace-scoped and refuses terminal rows, so terminal immutability
// holds on this path too.
package store

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"
)

// ErrRevisionNotFound reports no draft revision with the cited content
// hash in the workspace: the candidate reference does not resolve.
var ErrRevisionNotFound = errors.New("store: no revision with that content hash")

// liveRunStatuses is the set a run may be written in; terminal rows are
// immutable on every path.
const liveRunStatuses = `('queued','provisioning','running','finalizing')`

// SetRunSandboxRef records the sandbox namespace a provisioning run
// requested. A zero-rows update means the run is absent or already
// terminal — ErrRunState either way.
func (s *Store) SetRunSandboxRef(ctx context.Context, workspaceID, runID, ref string) error {
	tag, err := s.Pool.Exec(ctx, `update studio.runs set sandbox_ref = $3
		where id = $1 and workspace_id = $2 and status in `+liveRunStatuses,
		runID, workspaceID, ref)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrRunState
	}
	return nil
}

// SetRunIncomplete marks a run whose results are partial (§4.8): the
// budget closed before every case was graded.
func (s *Store) SetRunIncomplete(ctx context.Context, workspaceID, runID string) error {
	tag, err := s.Pool.Exec(ctx, `update studio.runs set incomplete = true
		where id = $1 and workspace_id = $2 and status in `+liveRunStatuses,
		runID, workspaceID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrRunState
	}
	return nil
}

// RevisionBodyByHash resolves a candidate draftRevision (§4.4) to its
// canonical revision body — the bytes whose sha256 is the cited digest.
// The hash is content-derived, so any row carrying it holds the same
// bytes; the newest is returned.
func (s *Store) RevisionBodyByHash(ctx context.Context, workspaceID, hash string) ([]byte, error) {
	var body []byte
	err := s.Pool.QueryRow(ctx, `select body from studio.draft_revisions
		where workspace_id = $1 and revision_hash = $2
		order by created_at desc limit 1`, workspaceID, hash,
	).Scan(&body)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrRevisionNotFound
	}
	if err != nil {
		return nil, err
	}
	return body, nil
}

// ListLiveRuns returns up to limit runs in a drivable state, oldest
// first: the sweep claims queued work and redrives interrupted runs.
func (s *Store) ListLiveRuns(ctx context.Context, limit int) ([]RunRow, error) {
	if limit < 1 {
		limit = 1
	}
	rows, err := s.Pool.Query(ctx, `select `+runColumns+` from studio.runs
		where status in `+liveRunStatuses+`
		order by created_at asc, id asc limit $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RunRow
	for rows.Next() {
		var r RunRow
		if err := rows.Scan(&r.ID, &r.WorkspaceID, &r.Manifest, &r.CandidateRef,
			&r.BaselineRef, &r.Status, &r.Incomplete, &r.SandboxRef,
			&r.AppliedBudget, &r.FailureModifier, &r.CreatedBy,
			&r.CreatedAt, &r.StartedAt, &r.EndedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// RecordEvent appends one operational event row (§8.4): request-id
// correlated, explicitly not audit. Payload must be JSON or empty.
func (s *Store) RecordEvent(ctx context.Context, requestID, actor, kind string, payload map[string]any) error {
	var raw []byte
	if len(payload) > 0 {
		b, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		raw = b
	}
	_, err := s.Pool.Exec(ctx, `insert into studio.events (id, request_id, actor, kind, payload)
		values ($1, $2, $3, $4, $5)`,
		UUIDv7(), requestID, actor, kind, raw)
	return err
}
