// Workflow persistence: one row per (workspace, name) holding the
// current revision; workflow_revisions is the append-only
// content-addressed history. Re-storing an identical spec is a no-op
// that answers the current revision — the hash, not the call count,
// decides whether a new revision exists.
package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// WorkflowRow is one workflow draft with its current revision pointer.
type WorkflowRow struct {
	ID           string
	WorkspaceID  string
	Name         string
	Revision     int
	RevisionHash string
	Spec         []byte
	CreatedBy    string
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

const workflowColumns = `id, workspace_id, name, revision, revision_hash, spec,
	created_by, created_at, updated_at`

// CreateWorkflowParams carries a validated spec and its canonical hash.
type CreateWorkflowParams struct {
	WorkspaceID  string
	Name         string
	CreatedBy    string
	RevisionHash string
	Spec         []byte
	At           time.Time
}

// CreateWorkflow stores revision 1 for a new (workspace, name) pair and
// forks the next immutable revision otherwise; a hash matching the
// current revision returns the stored row unchanged. The row is locked
// across the decision so concurrent forks allocate consecutive numbers.
func (s *Store) CreateWorkflow(ctx context.Context, p CreateWorkflowParams) (WorkflowRow, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return WorkflowRow{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // committed below or intentionally discarded

	var row WorkflowRow
	err = tx.QueryRow(ctx, `select `+workflowColumns+` from studio.workflows
		where workspace_id = $1 and name = $2 for update`,
		p.WorkspaceID, p.Name,
	).Scan(&row.ID, &row.WorkspaceID, &row.Name, &row.Revision, &row.RevisionHash,
		&row.Spec, &row.CreatedBy, &row.CreatedAt, &row.UpdatedAt)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		row = WorkflowRow{
			ID: UUIDv7(), WorkspaceID: p.WorkspaceID, Name: p.Name, Revision: 1,
			RevisionHash: p.RevisionHash, Spec: p.Spec, CreatedBy: p.CreatedBy,
			CreatedAt: p.At, UpdatedAt: p.At,
		}
		if _, err := tx.Exec(ctx, `insert into studio.workflows
				(id, workspace_id, name, revision, revision_hash, spec, created_by, created_at, updated_at)
				values ($1,$2,$3,$4,$5,$6,$7,$8,$8)`,
			row.ID, row.WorkspaceID, row.Name, row.Revision, row.RevisionHash,
			row.Spec, row.CreatedBy, row.CreatedAt,
		); err != nil {
			return WorkflowRow{}, err
		}
	case err != nil:
		return WorkflowRow{}, err
	case row.RevisionHash == p.RevisionHash:
		// Content-addressed no-op: the identical spec is already stored.
	default:
		if _, err := tx.Exec(ctx, `update studio.workflows set
				revision = $3, revision_hash = $4, spec = $5, updated_at = $6
				where id = $1 and workspace_id = $2`,
			row.ID, row.WorkspaceID, row.Revision+1, p.RevisionHash, p.Spec, p.At,
		); err != nil {
			return WorkflowRow{}, err
		}
		row.Revision++
		row.RevisionHash, row.Spec, row.UpdatedAt = p.RevisionHash, p.Spec, p.At
	}

	if _, err := tx.Exec(ctx, `insert into studio.workflow_revisions
			(workflow_id, revision, revision_hash, body, created_by, created_at)
			values ($1,$2,$3,$4,$5,$6)
			on conflict (workflow_id, revision) do nothing`,
		row.ID, row.Revision, row.RevisionHash, row.Spec, p.CreatedBy, p.At,
	); err != nil {
		return WorkflowRow{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return WorkflowRow{}, err
	}
	return row, nil
}

// ListWorkflows pages a workspace's workflow drafts newest-first on the
// shared keyset cursor; next is empty on the last page.
func (s *Store) ListWorkflows(ctx context.Context, workspaceID, cursor string, limit int) ([]WorkflowRow, string, error) {
	var after *time.Time
	var afterID *string
	if cursor != "" {
		t, id, err := DecodeCursor(cursor)
		if err != nil {
			return nil, "", ErrInvalidCursor
		}
		after, afterID = &t, &id
	}
	rows, err := s.Pool.Query(ctx, `select `+workflowColumns+` from studio.workflows
		where workspace_id = $1
		  and ($2::timestamptz is null or (created_at, id) < ($2::timestamptz, $3::uuid))
		order by created_at desc, id desc limit $4`,
		workspaceID, after, afterID, limit+1)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()

	var out []WorkflowRow
	for rows.Next() {
		var row WorkflowRow
		if err := rows.Scan(&row.ID, &row.WorkspaceID, &row.Name, &row.Revision,
			&row.RevisionHash, &row.Spec, &row.CreatedBy, &row.CreatedAt, &row.UpdatedAt); err != nil {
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
