-- Persist the human-readable failure reason next to error_code so the
-- conversation page can explain a failed reply after reload.
ALTER TABLE messages ADD COLUMN error_message TEXT NOT NULL DEFAULT '';
