-- A2A Agent Hub initial PostgreSQL + TimescaleDB schema.
--
-- Merged from the SQLite history (migrations/*.sql 0001-0003):
--   * every timestamp is BIGINT UTC milliseconds (kept in Go, no TIMESTAMPTZ);
--   * boolean-ish columns stay INTEGER 0/1 like the SQLite schema;
--   * log tables (audit_logs, usage_events, tool_calls) use a composite
--     (id, created_at) primary key because TimescaleDB requires the
--     partitioning column in every unique key, and are converted to
--     hypertables with one-day chunks.

CREATE TABLE users (
    id              TEXT PRIMARY KEY,
    lark_open_id    TEXT NOT NULL UNIQUE,
    lark_union_id   TEXT,
    lark_user_id    TEXT NOT NULL DEFAULT '',
    name            TEXT NOT NULL DEFAULT '',
    avatar_url      TEXT NOT NULL DEFAULT '',
    email           TEXT NOT NULL DEFAULT '',
    tenant_key      TEXT NOT NULL DEFAULT '',
    role            TEXT NOT NULL DEFAULT 'member' CHECK (role IN ('admin', 'member')),
    source          TEXT NOT NULL DEFAULT 'lark_oauth' CHECK (source IN ('lark_oauth', 'lark_bot', 'dev')),
    status          TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'disabled')),
    created_at      BIGINT NOT NULL,
    last_login_at   BIGINT
);
CREATE UNIQUE INDEX idx_users_lark_union ON users(lark_union_id);

CREATE TABLE sessions (
    id              TEXT PRIMARY KEY,
    user_id         TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    token_hash      TEXT NOT NULL UNIQUE,
    csrf_hash       TEXT NOT NULL,
    ip              TEXT NOT NULL DEFAULT '',
    user_agent      TEXT NOT NULL DEFAULT '',
    created_at      BIGINT NOT NULL,
    last_seen_at    BIGINT NOT NULL,
    expires_at      BIGINT NOT NULL,
    revoked_at      BIGINT
);
CREATE INDEX idx_sessions_user ON sessions(user_id);
CREATE INDEX idx_sessions_expires ON sessions(expires_at);

CREATE TABLE oauth_states (
    id              TEXT PRIMARY KEY,
    state_hash      TEXT NOT NULL UNIQUE,
    return_to       TEXT NOT NULL DEFAULT '/',
    created_at      BIGINT NOT NULL,
    expires_at      BIGINT NOT NULL,
    consumed_at     BIGINT
);
CREATE INDEX idx_oauth_states_expires ON oauth_states(expires_at);

CREATE TABLE agents (
    id                  TEXT PRIMARY KEY,
    name                TEXT NOT NULL,
    description         TEXT NOT NULL DEFAULT '',
    url                 TEXT NOT NULL,
    card_url            TEXT NOT NULL DEFAULT '',
    card_json           TEXT NOT NULL DEFAULT '',
    protocol_version    TEXT NOT NULL DEFAULT '',
    transport           TEXT NOT NULL DEFAULT '',
    status              TEXT NOT NULL DEFAULT 'unknown' CHECK (status IN ('online', 'offline', 'error', 'unknown')),
    status_detail       TEXT NOT NULL DEFAULT '',
    access_mode         TEXT NOT NULL DEFAULT 'open' CHECK (access_mode IN ('open', 'restricted')),
    auth_type           TEXT NOT NULL DEFAULT 'none' CHECK (auth_type IN ('none', 'bearer', 'header')),
    auth_header_name    TEXT NOT NULL DEFAULT '',
    auth_secret_enc     TEXT NOT NULL DEFAULT '',
    created_by          TEXT REFERENCES users(id) ON DELETE SET NULL,
    created_at          BIGINT NOT NULL,
    updated_at          BIGINT NOT NULL,
    last_checked_at     BIGINT
);
CREATE UNIQUE INDEX idx_agents_url ON agents(url);

CREATE TABLE lark_apps (
    id                      TEXT PRIMARY KEY,
    name                    TEXT NOT NULL,
    app_id                  TEXT NOT NULL UNIQUE,
    app_secret_enc          TEXT NOT NULL,
    verification_token_enc  TEXT NOT NULL DEFAULT '',
    encrypt_key_enc         TEXT NOT NULL DEFAULT '',
    mode                    TEXT NOT NULL DEFAULT 'ws' CHECK (mode IN ('ws', 'webhook')),
    brand                   TEXT NOT NULL DEFAULT 'feishu' CHECK (brand IN ('feishu', 'lark')),
    use_for_login           INTEGER NOT NULL DEFAULT 0,
    default_agent_id        TEXT REFERENCES agents(id) ON DELETE SET NULL,
    agent_ids_json          TEXT NOT NULL DEFAULT '[]',
    bot_open_id             TEXT NOT NULL DEFAULT '',
    bot_name                TEXT NOT NULL DEFAULT '',
    status                  TEXT NOT NULL DEFAULT 'inactive' CHECK (status IN ('inactive', 'connecting', 'active', 'error')),
    status_detail           TEXT NOT NULL DEFAULT '',
    enabled                 INTEGER NOT NULL DEFAULT 1,
    created_at              BIGINT NOT NULL,
    updated_at              BIGINT NOT NULL
);
CREATE UNIQUE INDEX idx_lark_apps_single_login ON lark_apps(use_for_login) WHERE use_for_login = 1;

CREATE TABLE conversations (
    id              TEXT PRIMARY KEY,
    user_id         TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    agent_id        TEXT NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
    title           TEXT NOT NULL DEFAULT '',
    source          TEXT NOT NULL DEFAULT 'web' CHECK (source IN ('web', 'lark', 'mcp')),
    lark_app_id     TEXT REFERENCES lark_apps(id) ON DELETE SET NULL,
    lark_chat_id    TEXT NOT NULL DEFAULT '',
    lark_thread_id  TEXT NOT NULL DEFAULT '',
    context_id      TEXT NOT NULL DEFAULT '',
    task_id         TEXT NOT NULL DEFAULT '',
    state           TEXT NOT NULL DEFAULT 'active' CHECK (state IN ('active', 'archived')),
    created_at      BIGINT NOT NULL,
    updated_at      BIGINT NOT NULL
);
CREATE INDEX idx_conversations_user ON conversations(user_id, updated_at DESC);
CREATE INDEX idx_conversations_agent ON conversations(agent_id, updated_at DESC);
CREATE INDEX idx_conversations_lark ON conversations(lark_app_id, lark_chat_id);

CREATE TABLE messages (
    id              TEXT PRIMARY KEY,
    conversation_id TEXT NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
    role            TEXT NOT NULL CHECK (role IN ('user', 'assistant', 'system')),
    content         TEXT NOT NULL DEFAULT '',
    parts_json      TEXT NOT NULL DEFAULT '[]',
    a2a_task_id     TEXT NOT NULL DEFAULT '',
    trace_id        TEXT NOT NULL DEFAULT '',
    usage_json      TEXT NOT NULL DEFAULT '',
    tools_json      TEXT NOT NULL DEFAULT '[]',
    error_code      TEXT NOT NULL DEFAULT '',
    created_at      BIGINT NOT NULL
);
CREATE INDEX idx_messages_conversation ON messages(conversation_id, created_at);

CREATE TABLE turns (
    id              TEXT PRIMARY KEY,
    conversation_id TEXT NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
    user_id         TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    agent_id        TEXT NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
    state           TEXT NOT NULL CHECK (state IN ('running', 'completed', 'failed', 'canceled', 'input_required')),
    trace_id        TEXT NOT NULL DEFAULT '',
    task_id         TEXT NOT NULL DEFAULT '',
    context_id      TEXT NOT NULL DEFAULT '',
    started_at      BIGINT NOT NULL,
    ended_at        BIGINT
);
CREATE INDEX idx_turns_conversation ON turns(conversation_id, started_at DESC);
CREATE INDEX idx_turns_state ON turns(state);

CREATE TABLE api_tokens (
    id              TEXT PRIMARY KEY,
    user_id         TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    name            TEXT NOT NULL,
    prefix          TEXT NOT NULL UNIQUE,
    token_hash      TEXT NOT NULL UNIQUE,
    scopes_json     TEXT NOT NULL DEFAULT '[]',
    agent_ids_json  TEXT NOT NULL DEFAULT '[]',
    created_at      BIGINT NOT NULL,
    expires_at      BIGINT,
    last_used_at    BIGINT,
    revoked_at      BIGINT
);
CREATE INDEX idx_api_tokens_user ON api_tokens(user_id);

CREATE TABLE agent_access_entries (
    agent_id    TEXT NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
    user_id     TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    effect      TEXT NOT NULL CHECK (effect IN ('allow', 'deny')),
    created_by  TEXT REFERENCES users(id) ON DELETE SET NULL,
    created_at  BIGINT NOT NULL,
    PRIMARY KEY (agent_id, user_id, effect)
);
CREATE INDEX idx_agent_access_user ON agent_access_entries(user_id, agent_id);

CREATE TABLE lark_chat_bindings (
    id              TEXT PRIMARY KEY,
    lark_app_id     TEXT NOT NULL REFERENCES lark_apps(id) ON DELETE CASCADE,
    chat_id         TEXT NOT NULL,
    user_id         TEXT REFERENCES users(id) ON DELETE SET NULL,
    agent_id        TEXT REFERENCES agents(id) ON DELETE SET NULL,
    updated_at      BIGINT NOT NULL,
    UNIQUE (lark_app_id, chat_id)
);

CREATE TABLE lark_events (
    event_id        TEXT PRIMARY KEY,
    app_id          TEXT NOT NULL,
    event_type      TEXT NOT NULL,
    received_at     BIGINT NOT NULL,
    expires_at      BIGINT NOT NULL
);
CREATE INDEX idx_lark_events_expires ON lark_events(expires_at);

CREATE TABLE mcp_servers (
    id                  TEXT PRIMARY KEY,
    agent_id            TEXT NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
    name                TEXT NOT NULL,
    url                 TEXT NOT NULL,
    headers_enc         TEXT NOT NULL DEFAULT '',
    enabled             INTEGER NOT NULL DEFAULT 1,
    tools_json          TEXT NOT NULL DEFAULT '[]',
    tools_refreshed_at  BIGINT,
    created_at          BIGINT NOT NULL,
    updated_at          BIGINT NOT NULL,
    UNIQUE (agent_id, name)
);
CREATE INDEX idx_mcp_servers_agent ON mcp_servers(agent_id);

-- Log tables: composite primary keys (id, created_at) so TimescaleDB can use
-- them as hypertables. No foreign keys here (log rows survive entity deletes).
CREATE TABLE tool_calls (
    id              TEXT NOT NULL,
    user_id         TEXT,
    agent_id        TEXT,
    conversation_id TEXT,
    turn_id         TEXT,
    source          TEXT NOT NULL DEFAULT 'mcp' CHECK (source IN ('mcp', 'agent', 'lark')),
    tool_name       TEXT NOT NULL,
    status          TEXT NOT NULL DEFAULT 'ok' CHECK (status IN ('ok', 'error')),
    duration_ms     INTEGER NOT NULL DEFAULT 0,
    trace_id        TEXT NOT NULL DEFAULT '',
    detail_json     TEXT NOT NULL DEFAULT '',
    created_at      BIGINT NOT NULL,
    PRIMARY KEY (id, created_at)
);
CREATE INDEX idx_tool_calls_created ON tool_calls(created_at DESC);
CREATE INDEX idx_tool_calls_agent ON tool_calls(agent_id, created_at DESC);
CREATE INDEX idx_tool_calls_user ON tool_calls(user_id, created_at DESC);
CREATE INDEX idx_tool_calls_name ON tool_calls(tool_name, created_at DESC);

CREATE TABLE usage_events (
    id              TEXT NOT NULL,
    user_id         TEXT,
    agent_id        TEXT,
    conversation_id TEXT,
    turn_id         TEXT,
    source          TEXT NOT NULL DEFAULT 'web' CHECK (source IN ('web', 'lark', 'mcp')),
    input_tokens    INTEGER NOT NULL DEFAULT 0,
    output_tokens   INTEGER NOT NULL DEFAULT 0,
    total_tokens    INTEGER NOT NULL DEFAULT 0,
    usage_source    TEXT NOT NULL DEFAULT 'unknown' CHECK (usage_source IN ('reported', 'unknown')),
    tools_json      TEXT NOT NULL DEFAULT '[]',
    trace_id        TEXT NOT NULL DEFAULT '',
    created_at      BIGINT NOT NULL,
    PRIMARY KEY (id, created_at)
);
CREATE INDEX idx_usage_created ON usage_events(created_at DESC);
CREATE INDEX idx_usage_user ON usage_events(user_id, created_at DESC);
CREATE INDEX idx_usage_agent ON usage_events(agent_id, created_at DESC);

CREATE TABLE audit_logs (
    id              TEXT NOT NULL,
    actor_user_id   TEXT,
    actor_type      TEXT NOT NULL DEFAULT 'user' CHECK (actor_type IN ('user', 'token', 'system', 'anonymous')),
    action          TEXT NOT NULL,
    target_type     TEXT NOT NULL DEFAULT '',
    target_id       TEXT NOT NULL DEFAULT '',
    outcome         TEXT NOT NULL DEFAULT 'success' CHECK (outcome IN ('success', 'failure')),
    reason          TEXT NOT NULL DEFAULT '',
    ip              TEXT NOT NULL DEFAULT '',
    user_agent      TEXT NOT NULL DEFAULT '',
    detail_json     TEXT NOT NULL DEFAULT '',
    trace_id        TEXT NOT NULL DEFAULT '',
    created_at      BIGINT NOT NULL,
    PRIMARY KEY (id, created_at)
);
CREATE INDEX idx_audit_created ON audit_logs(created_at DESC);
CREATE INDEX idx_audit_actor ON audit_logs(actor_user_id, created_at DESC);
CREATE INDEX idx_audit_action ON audit_logs(action, created_at DESC);

-- TimescaleDB: one-day chunks on the millisecond BIGINT time columns.
SELECT create_hypertable('audit_logs', 'created_at', chunk_time_interval => 86400000::bigint, if_not_exists => TRUE);
SELECT create_hypertable('usage_events', 'created_at', chunk_time_interval => 86400000::bigint, if_not_exists => TRUE);
SELECT create_hypertable('tool_calls', 'created_at', chunk_time_interval => 86400000::bigint, if_not_exists => TRUE);
