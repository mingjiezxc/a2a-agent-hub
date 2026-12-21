-- Lark inbound attachments saved to object storage (RustFS / S3 compatible).
--
-- Metadata only lives here; the bytes live in the object store under
-- bucket/object_key. Rows survive conversation/message deletion (the
-- references become NULL) so the object store stays the source of truth and
-- no orphan cleanup is attempted by the database.

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '60s';

CREATE TABLE attachments (
    id              TEXT PRIMARY KEY,
    user_id         TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    conversation_id TEXT REFERENCES conversations(id) ON DELETE SET NULL,
    message_id      TEXT REFERENCES messages(id) ON DELETE SET NULL,
    source          TEXT NOT NULL DEFAULT 'lark',
    lark_app_id     TEXT REFERENCES lark_apps(id) ON DELETE SET NULL,
    lark_chat_id    TEXT NOT NULL DEFAULT '',
    lark_thread_id  TEXT NOT NULL DEFAULT '',
    lark_message_id TEXT NOT NULL DEFAULT '',
    lark_file_key   TEXT NOT NULL DEFAULT '',
    resource_type   TEXT NOT NULL DEFAULT 'file',
    kind            TEXT NOT NULL DEFAULT 'file',
    name            TEXT NOT NULL DEFAULT '',
    mime            TEXT NOT NULL DEFAULT '',
    size_bytes      BIGINT NOT NULL DEFAULT 0,
    sha256          TEXT NOT NULL DEFAULT '',
    bucket          TEXT NOT NULL DEFAULT '',
    object_key      TEXT NOT NULL DEFAULT '',
    created_at      BIGINT NOT NULL
);
CREATE INDEX idx_attachments_user ON attachments(user_id, created_at DESC);
CREATE INDEX idx_attachments_conversation ON attachments(conversation_id, created_at);
CREATE INDEX idx_attachments_message ON attachments(message_id);
CREATE UNIQUE INDEX idx_attachments_lark_key
    ON attachments(lark_app_id, lark_message_id, lark_file_key)
    WHERE lark_file_key <> '';
