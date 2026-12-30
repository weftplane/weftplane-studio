-- Publish handoff split: published_digest carries the release digest Core
-- returns, while published_revision_hash keeps content-hash idempotence
-- available for pre-Core rows.
alter table studio.drafts add column if not exists published_revision_hash text;
update studio.drafts set published_revision_hash = published_digest
  where status = 'published' and published_revision_hash is null;
