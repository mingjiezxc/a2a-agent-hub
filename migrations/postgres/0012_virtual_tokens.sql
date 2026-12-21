-- Admin-managed virtual tokens for machine integrations such as ops
-- webhooks. Each token has a hidden service identity so conversations and
-- A2A tasks can reuse the existing ownership model without becoming a human
-- login or inheriting the creator's permissions.

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '60s';

ALTER TABLE users DROP CONSTRAINT IF EXISTS users_source_check;
ALTER TABLE users
    ADD CONSTRAINT users_source_check
    CHECK (source IN ('lark_oauth', 'lark_bot', 'dev', 'virtual')) NOT VALID;
ALTER TABLE users VALIDATE CONSTRAINT users_source_check;

CREATE TABLE virtual_tokens (
    id              TEXT PRIMARY KEY,
    name            TEXT NOT NULL,
    prefix          TEXT NOT NULL UNIQUE,
    token_hash      TEXT NOT NULL UNIQUE,
    actor_user_id   TEXT NOT NULL UNIQUE REFERENCES users(id) ON DELETE CASCADE,
    created_by      TEXT REFERENCES users(id) ON DELETE SET NULL,
    created_at      BIGINT NOT NULL,
    updated_at      BIGINT NOT NULL,
    last_used_at    BIGINT,
    revoked_at      BIGINT
);
CREATE INDEX idx_virtual_tokens_created ON virtual_tokens(created_at DESC);

CREATE TABLE virtual_token_agents (
    virtual_token_id TEXT NOT NULL REFERENCES virtual_tokens(id) ON DELETE CASCADE,
    agent_id         TEXT NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
    PRIMARY KEY (virtual_token_id, agent_id)
);
CREATE INDEX idx_virtual_token_agents_agent ON virtual_token_agents(agent_id);
