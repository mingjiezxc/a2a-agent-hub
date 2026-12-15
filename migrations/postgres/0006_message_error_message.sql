-- Persist the human-readable failure reason next to error_code so the
-- conversation page can explain a failed reply after reload.
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '60s';
ALTER TABLE messages ADD COLUMN error_message TEXT NOT NULL DEFAULT '';
