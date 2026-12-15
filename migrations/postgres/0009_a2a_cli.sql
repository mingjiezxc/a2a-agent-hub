-- Inbound A2A (a2a CLI) access.
--
-- Each agent opts in from the console. a2a_tasks persists the protocol-level
-- task documents and links them to the Hub conversation that executed them.
-- Sources gain "a2a" so CLI-initiated turns are distinguishable in history and
-- usage.

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '60s';

ALTER TABLE agents
    ADD COLUMN a2a_cli_enabled BOOLEAN NOT NULL DEFAULT FALSE;

CREATE TABLE a2a_tasks (
    id                  TEXT PRIMARY KEY,
    user_id             TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    agent_id            TEXT NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
    conversation_id     TEXT NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
    upstream_task_id    TEXT NOT NULL DEFAULT '',
    upstream_context_id TEXT NOT NULL DEFAULT '',
    state               TEXT NOT NULL DEFAULT '',
    version             BIGINT NOT NULL DEFAULT 1,
    task_json           TEXT NOT NULL,
    created_at          BIGINT NOT NULL,
    updated_at          BIGINT NOT NULL
);

CREATE INDEX idx_a2a_tasks_owner ON a2a_tasks(user_id, agent_id, updated_at DESC, id DESC);
CREATE INDEX idx_a2a_tasks_conversation ON a2a_tasks(conversation_id);

ALTER TABLE conversations DROP CONSTRAINT IF EXISTS conversations_source_check;
ALTER TABLE conversations
    ADD CONSTRAINT conversations_source_check CHECK (source IN ('web', 'lark', 'mcp', 'a2a')) NOT VALID;
ALTER TABLE conversations VALIDATE CONSTRAINT conversations_source_check;

ALTER TABLE usage_events DROP CONSTRAINT IF EXISTS usage_events_source_check;
ALTER TABLE usage_events
    ADD CONSTRAINT usage_events_source_check CHECK (source IN ('web', 'lark', 'mcp', 'a2a')) NOT VALID;
ALTER TABLE usage_events VALIDATE CONSTRAINT usage_events_source_check;
