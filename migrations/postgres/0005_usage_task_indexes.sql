-- kagent's cumulative usage is de-duplicated by task, so both sides of the
-- turns/usage_events join need an index.
--
-- On a large existing deployment build these out-of-band first:
--   CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_turns_task ON turns(task_id);
--   CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_usage_turn ON usage_events(turn_id);
-- The migration runner wraps this file in one transaction, where CONCURRENTLY
-- is unavailable; fail fast instead of queueing writes behind a long build.
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '60s';
CREATE INDEX IF NOT EXISTS idx_turns_task ON turns(task_id);
CREATE INDEX IF NOT EXISTS idx_usage_turn ON usage_events(turn_id);
