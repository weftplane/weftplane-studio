-- Draft-level columns the composition surface needs beyond the base
-- draft table: attached eval-set references (test matrix metadata, not
-- revision content) and the in-flight publish pointer so a second
-- publish for a different revision is refused while one is pending.
alter table studio.drafts
  add column if not exists eval_set_refs jsonb not null default '[]';
alter table studio.drafts
  add column if not exists publishing_digest text;

grant select, insert, update, delete on all tables in schema studio to studio;
