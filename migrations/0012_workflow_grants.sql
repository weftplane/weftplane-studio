-- 0008 created the workflow tables without the runtime-role grant the
-- earlier schema migrations carried; grant them so the NOLOGIN studio
-- role can read and write workflow rows and their revisions.
grant select, insert, update, delete on table studio.workflows, studio.workflow_revisions to studio;
