-- Composition tables: drafts and their immutable, content-addressed
-- revisions. All primary keys are app-generated UUIDv7.

create table if not exists studio.drafts (
  id               uuid primary key,
  workspace_id     uuid not null,
  project_id       uuid,
  name             text not null,
  status           text not null default 'draft'
                   check (status in ('draft','ready','publishing','published','failed')),
  published_digest text,                          -- set on successful publish
  created_by       text not null,
  created_at       timestamptz not null default now(),
  updated_at       timestamptz not null default now(),
  deleted_at       timestamptz,
  unique (workspace_id, name)
);
create index if not exists idx_drafts_workspace
  on studio.drafts (workspace_id, created_at desc);

-- Revisions are never mutated in place: edits fork a new row, and the
-- unique revision_hash makes content addressing enforceable (optimistic
-- concurrency keys on it). There is no update path in the store.
create table if not exists studio.draft_revisions (
  draft_id      uuid not null references studio.drafts(id),
  revision      integer not null check (revision > 0),
  revision_hash text not null check (revision_hash like 'sha256:%'),
  body          jsonb not null,                  -- canonical JSON of base+values+pieces
  created_by    text not null,
  created_at    timestamptz not null default now(),
  primary key (draft_id, revision)
);
create unique index if not exists uq_draft_revisions_hash
  on studio.draft_revisions (revision_hash);
create index if not exists idx_draft_revisions_draft
  on studio.draft_revisions (draft_id, created_at desc);

grant select, insert, update, delete on all tables in schema studio to studio;
