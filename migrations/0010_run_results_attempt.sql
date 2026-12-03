-- The runs lane writes one run_results row per case attempt (repeats;
-- flakiness is computed from them), but 0004 never carried the attempt
-- column the store selects and inserts — the first real RecordCase
-- failed with SQLSTATE 42703. Add it now. Default 1 names the common
-- single attempt; no backfill is needed because every insert with the
-- missing column failed, so no rows can exist without it.
alter table studio.run_results add column if not exists attempt integer not null default 1;
