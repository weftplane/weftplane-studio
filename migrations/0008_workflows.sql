-- Workflow authoring: specs are validated and stored, never executed —
-- there is no run surface for workflows. One row per (workspace, name)
-- holds the current revision; workflow_revisions is the append-only
-- content-addressed history, the same revision discipline as drafts.

create table if not exists studio.workflows (
  id            uuid primary key,
  workspace_id  uuid not null,
  name          text not null,
  revision      integer not null,
  revision_hash text not null,
  spec          jsonb not null,
  created_by    text not null,
  created_at    timestamptz not null default now(),
  updated_at    timestamptz not null default now()
);
create unique index if not exists uq_workflows_ws_name
  on studio.workflows (workspace_id, name);

create table if not exists studio.workflow_revisions (
  workflow_id   uuid not null references studio.workflows(id),
  revision      integer not null,
  revision_hash text not null,
  body          jsonb not null,
  created_by    text not null,
  created_at    timestamptz not null default now(),
  unique (workflow_id, revision)
);
