-- A2A Agent Hub migration 0005: agent sources and their agent links.
--
-- Mirrors migrations/postgres/0003_agent_sources.sql for the legacy SQLite
-- path. The added columns are nullable/defaulted, so existing rows keep working
-- and a source can be deleted without touching the agents it discovered.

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
    last_synced_at INTEGER,
    created_by     TEXT REFERENCES users(id) ON DELETE SET NULL,
    created_at     INTEGER NOT NULL,
    updated_at     INTEGER NOT NULL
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
