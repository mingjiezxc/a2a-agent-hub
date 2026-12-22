-- The Lark resource dedupe key must not depend on a mutable FK: lark_app_id is
-- ON DELETE SET NULL, so keying on it let deleting one app collapse two rows
-- onto the same key and fail with a unique violation. A Lark message id and
-- file key identify one resource globally per tenant, so the dedupe index and
-- lookup use only (lark_message_id, lark_file_key).

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '60s';

DROP INDEX IF EXISTS idx_attachments_lark_key;
CREATE UNIQUE INDEX idx_attachments_lark_key
    ON attachments(lark_message_id, lark_file_key)
    WHERE lark_file_key <> '';
