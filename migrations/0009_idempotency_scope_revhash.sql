-- Rider hardening: revision content hashes are workspace-scoped -- a
-- globally unique hash leaks cross-workspace existence through the
-- distinctive 409 and blocks identical configs in distinct workspaces.
-- The quota index backs the per-scope recorded-response cap.
alter table studio.draft_revisions add column if not exists workspace_id uuid;

update studio.draft_revisions dr set workspace_id = d.workspace_id
	from studio.drafts d
	where dr.draft_id = d.id and dr.workspace_id is null;

alter table studio.draft_revisions alter column workspace_id set not null;

drop index if exists studio.uq_draft_revisions_hash;
create unique index if not exists uq_draft_revisions_ws_hash
	on studio.draft_revisions (workspace_id, revision_hash);

create index if not exists idx_write_idempotency_scope
	on studio.write_idempotency (scope, created_at);
