-- kagent's cumulative usage is de-duplicated by task, so both sides of the
-- turns/usage_events join need an index.
CREATE INDEX IF NOT EXISTS idx_turns_task ON turns(task_id);
CREATE INDEX IF NOT EXISTS idx_usage_turn ON usage_events(turn_id);
