-- Structured human-in-the-loop pause requests.
--
-- A kagent task that waits for tool approval or a user question is an
-- input-required turn with a HITL payload in the status message. The Hub
-- persists one row per paused turn so the Web page and a Lark card can render
-- the request after a restart, and so a submitted decision can be correlated
-- and claimed exactly once. Only one request per conversation may be open.

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '60s';

CREATE TABLE turn_input_requests (
    id               TEXT PRIMARY KEY,
    turn_id          TEXT NOT NULL UNIQUE REFERENCES turns(id) ON DELETE CASCADE,
    conversation_id  TEXT NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
    user_id          TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    agent_id         TEXT NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
    task_id          TEXT NOT NULL,
    context_id       TEXT NOT NULL DEFAULT '',
    kind             TEXT NOT NULL CHECK (kind IN ('tool_approval', 'ask_user', 'unknown')),
    request_id       TEXT NOT NULL DEFAULT '',
    payload_json     TEXT NOT NULL,
    status           TEXT NOT NULL DEFAULT 'open' CHECK (status IN ('open', 'answered', 'canceled', 'superseded')),
    lark_app_id      TEXT NOT NULL DEFAULT '',
    lark_chat_id     TEXT NOT NULL DEFAULT '',
    lark_thread_id   TEXT NOT NULL DEFAULT '',
    lark_message_id  TEXT NOT NULL DEFAULT '',
    answered_turn_id TEXT NOT NULL DEFAULT '',
    decision_json    TEXT NOT NULL DEFAULT '',
    created_at       BIGINT NOT NULL,
    answered_at      BIGINT
);

CREATE INDEX idx_turn_input_requests_conversation
    ON turn_input_requests(conversation_id, created_at DESC);
CREATE UNIQUE INDEX idx_turn_input_requests_one_open
    ON turn_input_requests(conversation_id) WHERE status = 'open';
CREATE INDEX idx_turn_input_requests_lark_message
    ON turn_input_requests(lark_message_id) WHERE lark_message_id <> '';
