-- Kube Admin associations and the configurable Kagent UI entry link.

ALTER TABLE agent_sources ADD COLUMN console_url TEXT NOT NULL DEFAULT '';

CREATE TABLE agentgateway_sources (
    id             TEXT PRIMARY KEY,
    name           TEXT NOT NULL,
    namespace      TEXT NOT NULL,
    gateway_name   TEXT NOT NULL,
    gateway_class  TEXT NOT NULL DEFAULT '',
    enabled        INTEGER NOT NULL DEFAULT 1,
    status         TEXT NOT NULL DEFAULT 'unknown' CHECK (status IN ('ok', 'error', 'unknown', 'missing')),
    status_detail  TEXT NOT NULL DEFAULT '',
    last_synced_at BIGINT,
    created_by     TEXT REFERENCES users(id) ON DELETE SET NULL,
    created_at     BIGINT NOT NULL,
    updated_at     BIGINT NOT NULL
);

CREATE UNIQUE INDEX idx_agentgateway_sources_name ON agentgateway_sources(name);
CREATE UNIQUE INDEX idx_agentgateway_sources_target ON agentgateway_sources(namespace, gateway_name);
