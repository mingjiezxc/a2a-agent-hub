-- Agent sources: a kagent (or future source) deployment the console mirrors.
--
-- A source is discovered through the Kubernetes API with a read-only
-- ServiceAccount; the agents it owns are linked through source_id/source_ref
-- so a re-sync is idempotent and a manual edit of the hub row survives.
-- source_meta is a whitelisted JSON snapshot (no prompts, env or secret refs).

CREATE TABLE agent_sources (
    id             TEXT PRIMARY KEY,
    name           TEXT NOT NULL,
    kind           TEXT NOT NULL DEFAULT 'kagent' CHECK (kind IN ('kagent')),
    namespace      TEXT NOT NULL DEFAULT 'kagent',
    controller_url TEXT NOT NULL,
    sync_interval  INTEGER NOT NULL DEFAULT 300,
    enabled        INTEGER NOT NULL DEFAULT 1,
    status         TEXT NOT NULL DEFAULT 'unknown' CHECK (status IN ('ok', 'error', 'unknown')),
    status_detail  TEXT NOT NULL DEFAULT '',
    last_synced_at BIGINT,
    created_by     TEXT REFERENCES users(id) ON DELETE SET NULL,
    created_at     BIGINT NOT NULL,
    updated_at     BIGINT NOT NULL
);
CREATE UNIQUE INDEX idx_agent_sources_name ON agent_sources(name);
CREATE UNIQUE INDEX idx_agent_sources_target ON agent_sources(namespace, controller_url);

ALTER TABLE agents ADD COLUMN source_id TEXT REFERENCES agent_sources(id) ON DELETE SET NULL;
ALTER TABLE agents ADD COLUMN source_ref TEXT NOT NULL DEFAULT '';
ALTER TABLE agents ADD COLUMN source_state TEXT NOT NULL DEFAULT ''
    CHECK (source_state IN ('', 'active', 'missing'));
ALTER TABLE agents ADD COLUMN source_meta TEXT NOT NULL DEFAULT '';

CREATE UNIQUE INDEX idx_agents_source_ref ON agents(source_id, source_ref)
    WHERE source_id IS NOT NULL;
