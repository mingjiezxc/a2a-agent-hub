-- Make the Lark resource dedupe index NULL-safe: lark_app_id is nullable
-- (ON DELETE SET NULL), and the plain unique index treated NULL as distinct so
-- a re-delivered event could store a duplicate object after its app row was
-- deleted. The lookup already uses COALESCE(lark_app_id, '').

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '60s';

DROP INDEX IF EXISTS idx_attachments_lark_key;
CREATE UNIQUE INDEX idx_attachments_lark_key
    ON attachments(COALESCE(lark_app_id, ''), lark_message_id, lark_file_key)
    WHERE lark_file_key <> '';
