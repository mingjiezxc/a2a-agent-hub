-- Locate the original streaming CardKit card that carries the HITL form.
--
-- A confirmation form is embedded into the assistant's own streaming card
-- instead of being sent as a second message. The callback needs the CardKit
-- card id and the last sequence used on it to update that card in place, so
-- the request row stores both alongside the Lark message id.

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '60s';

ALTER TABLE turn_input_requests
    ADD COLUMN lark_card_id TEXT NOT NULL DEFAULT '',
    ADD COLUMN lark_card_seq BIGINT NOT NULL DEFAULT 0;
