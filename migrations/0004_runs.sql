-- Run records, per-case results, redacted transcripts, and the local
-- operational event log. The events table is append-only and explicitly
-- operational (request-id correlated traceability), not a durable audit
-- chain — audit stays with Core and Gate.

create table if not exists studio.runs (
  id               uuid primary key,
  workspace_id     uuid not null,
  manifest         jsonb not null,               -- stored verbatim as accepted
  candidate_ref    text not null,                -- sha256:... (draft revision or release digest)
  baseline_ref     text,
  status           text not null default 'queued'
                   check (status in ('queued','provisioning','running','finalizing',
                                     'succeeded','failed','expired','cancelled')),
  incomplete       boolean not null default false,
  sandbox_ref      text,
  idempotency_key  text,                          -- unsafe-method replay maps to the same run id
  created_by       text not null,
  created_at       timestamptz not null default now(),
  started_at       timestamptz,
  ended_at         timestamptz
);
create index if not exists idx_runs_workspace
  on studio.runs (workspace_id, created_at desc);
create unique index if not exists uq_runs_idempotency
  on studio.runs (workspace_id, idempotency_key) where idempotency_key is not null;

-- Append-only during a run; the read path paginates. Repeats yield one
-- row per attempt (flakiness is computed from them), so the key is a
-- surrogate id, not (run, case, grader).
create table if not exists studio.run_results (
  id          uuid primary key,
  run_id      uuid not null references studio.runs(id),
  case_id     text not null,
  grader_id   text not null,
  score       numeric not null,
  passed      boolean not null,
  reason      text not null default '',          -- grader prose, redacted before storage
  latency_ms  integer,
  token_usage jsonb not null default '{}',
  cost_micros bigint,
  recorded_at timestamptz not null default now()
);
create index if not exists idx_run_results_run
  on studio.run_results (run_id, case_id, recorded_at);

-- Transcripts are stored only when the manifest says so, and always
-- redacted: there is no raw body column, so unredacted text has nowhere
-- to persist.
create table if not exists studio.transcripts (
  id                uuid primary key,
  run_id            uuid not null references studio.runs(id),
  case_id           text not null,
  seq               integer not null check (seq >= 0),
  role              text not null,
  body_redacted     text not null,
  char_count        integer not null check (char_count >= 0),
  truncated         boolean not null default false,
  redaction_ruleset integer not null
);
create index if not exists idx_transcripts_run_case
  on studio.transcripts (run_id, case_id, seq);

create table if not exists studio.events (
  id         uuid primary key,
  ts         timestamptz not null default now(),
  request_id text not null,
  actor      text not null,
  kind       text not null,
  payload    jsonb not null default '{}'
);
create index if not exists idx_events_ts on studio.events (ts);

grant select, insert, update, delete on all tables in schema studio to studio;
