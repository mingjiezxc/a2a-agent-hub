-- Durable per-conversation turn queue.
--
-- A conversation has at most one running turn; later messages wait in
-- turn_queue in FIFO order (decisions answering a paused HITL request jump
-- ahead with priority 0). The queue row carries the private input snapshot and
-- disappears when the turn is promoted or canceled, while turns.state keeps
-- queued rows visible for history and restart recovery.

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '60s';

ALTER TABLE turns DROP CONSTRAINT IF EXISTS turns_state_check;
ALTER TABLE turns
    ADD CONSTRAINT turns_state_check
    CHECK (state IN ('queued', 'running', 'completed', 'failed', 'canceled', 'input_required'));

-- Old builds had no per-conversation running guard. Keep the newest running
-- turn if a race ever produced duplicates, then enforce the invariant.
WITH ranked AS (
    SELECT id,
           row_number() OVER (PARTITION BY conversation_id ORDER BY started_at DESC, id DESC) AS rn
    FROM turns
    WHERE state = 'running'
)
UPDATE turns
SET state = 'failed',
    ended_at = COALESCE(ended_at, started_at)
WHERE id IN (SELECT id FROM ranked WHERE rn > 1);

CREATE UNIQUE INDEX idx_turns_one_running
    ON turns(conversation_id)
    WHERE state = 'running';

ALTER TABLE turns
    ADD COLUMN user_message_id TEXT NOT NULL DEFAULT '';

CREATE TABLE turn_queue (
    seq              BIGSERIAL PRIMARY KEY,
    turn_id          TEXT NOT NULL UNIQUE REFERENCES turns(id) ON DELETE CASCADE,
    conversation_id  TEXT NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
    priority         SMALLINT NOT NULL DEFAULT 2,
    after_turn_id    TEXT NOT NULL DEFAULT '',
    payload_json     TEXT NOT NULL,
    user_message_id  TEXT NOT NULL DEFAULT '',
    created_at       BIGINT NOT NULL
);

CREATE INDEX idx_turn_queue_order
    ON turn_queue(conversation_id, priority, seq);
CREATE INDEX idx_turn_queue_turn
    ON turn_queue(turn_id);
