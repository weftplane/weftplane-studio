-- Run-level enforcement record. applied_budget carries the clamped caps
-- actually enforced (min of the manifest and the workspace policy
-- ceiling) so the run view shows what was applied, not what was asked.
-- failure_modifier marks the terminal failure cause (budget-exhausted)
-- without widening the status vocabulary: the run itself is failed, the
-- modifier explains why.

alter table studio.runs add column if not exists applied_budget jsonb not null default '{}';
alter table studio.runs add column if not exists failure_modifier text not null default 'none';
