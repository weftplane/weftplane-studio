-- Studio schema bootstrap. Single-writer posture: the studio DB role holds
-- privileges on exactly this schema and nothing else in the database. The
-- DSN Secret carries the login credentials; this migration ensures the
-- role and its schema grants exist so the schema is owner-scoped from
-- first boot. Provisioning a login role with CREATEROLE is a deployment
-- step (see chart/README.md) — a migration cannot mint credential
-- material.
do $$
begin
  if not exists (select 1 from pg_roles where rolname = 'studio') then
    create role studio nologin;
  end if;
end $$;

grant usage on schema studio to studio;
