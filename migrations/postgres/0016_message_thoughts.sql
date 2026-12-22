-- Persist the reasoning stream of an assistant message so the web console can
-- show the same collapsed process panel after a reload.
--
-- Older rows keep the empty default and render no thoughts section.

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '60s';

ALTER TABLE messages
    ADD COLUMN thoughts_json TEXT NOT NULL DEFAULT '';
