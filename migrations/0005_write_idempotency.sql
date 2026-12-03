-- Replay keys for unsafe composition writes. The contract gives
-- Idempotency-Key a 24 h window: a retried publish or revision save maps
-- to the same outcome instead of double-applying. Scope is per route +
-- resource so a key reused across resources cannot replay cross-context.
create table if not exists studio.write_idempotency (
  key        text not null,
  scope      text not null,
  body_hash  text not null default '',
  status     integer not null,
  body       jsonb not null,
  created_at timestamptz not null default now(),
  primary key (key, scope)
);
create index if not exists idx_write_idempotency_expiry
  on studio.write_idempotency (created_at);

grant select, insert, update, delete on all tables in schema studio to studio;
