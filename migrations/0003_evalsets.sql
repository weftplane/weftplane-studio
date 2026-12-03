-- Eval sets and their frozen versions. Published versions are immutable:
-- runs cite set@version, and a mutation of a cited version would falsify
-- every result taken against it.

create table if not exists studio.eval_sets (
  id           uuid primary key,
  workspace_id uuid not null,
  name         text not null,
  created_by   text not null,
  created_at   timestamptz not null default now(),
  updated_at   timestamptz not null default now(),
  unique (workspace_id, name)
);
create index if not exists idx_eval_sets_workspace
  on studio.eval_sets (workspace_id, created_at desc);

create table if not exists studio.eval_set_versions (
  set_id       uuid not null references studio.eval_sets(id),
  version      integer not null check (version > 0),
  status       text not null default 'draft' check (status in ('draft','published')),
  body         jsonb not null,                   -- cases inline; bounded by validation (max 2 MiB)
  published_at timestamptz,
  published_by text,
  created_at   timestamptz not null default now(),
  primary key (set_id, version)
);
create index if not exists idx_eval_set_versions_set
  on studio.eval_set_versions (set_id, version desc);

grant select, insert, update, delete on all tables in schema studio to studio;
