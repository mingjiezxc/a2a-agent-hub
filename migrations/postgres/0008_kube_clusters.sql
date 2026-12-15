-- Kube Admin multi-cluster connections.
--
-- Admin-managed clusters store only metadata here; bearer tokens and client
-- certificate material live encrypted in kube_cluster_credentials. The Hub's
-- own ServiceAccount remains the built-in "incluster" connection. Existing
-- kagent/agentgateway associations are backfilled to it so upgrades keep
-- working before page-managed namespaces are configured.

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '60s';

CREATE TABLE kube_clusters (
    id                     TEXT PRIMARY KEY,
    name                   TEXT NOT NULL,
    auth_type              TEXT NOT NULL CHECK (auth_type IN ('in_cluster', 'kubeconfig', 'api_token')),
    api_server             TEXT NOT NULL DEFAULT '',
    kubeconfig_context     TEXT NOT NULL DEFAULT '',
    discovery_namespaces   TEXT NOT NULL DEFAULT '[]',
    write_namespaces       TEXT NOT NULL DEFAULT '[]',
    namespaces_initialized INTEGER NOT NULL DEFAULT 1,
    last_test_status       TEXT NOT NULL DEFAULT 'unknown' CHECK (last_test_status IN ('unknown', 'ok', 'error')),
    last_test_detail       TEXT NOT NULL DEFAULT '',
    last_tested_at         BIGINT,
    created_by             TEXT REFERENCES users(id) ON DELETE SET NULL,
    created_at             BIGINT NOT NULL,
    updated_at             BIGINT NOT NULL
);

CREATE UNIQUE INDEX idx_kube_clusters_name ON kube_clusters(name);

CREATE TABLE kube_cluster_credentials (
    cluster_id     TEXT PRIMARY KEY REFERENCES kube_clusters(id) ON DELETE CASCADE,
    credential_enc TEXT NOT NULL,
    updated_at     BIGINT NOT NULL
);

INSERT INTO kube_clusters (
    id, name, auth_type, api_server, discovery_namespaces, write_namespaces,
    namespaces_initialized, last_test_status, created_at, updated_at
) VALUES (
    'incluster', '当前集群', 'in_cluster', '', '[]', '[]',
    0, 'unknown',
    (EXTRACT(EPOCH FROM clock_timestamp()) * 1000)::BIGINT,
    (EXTRACT(EPOCH FROM clock_timestamp()) * 1000)::BIGINT
);

ALTER TABLE agent_sources ADD COLUMN cluster_id TEXT NOT NULL DEFAULT 'incluster'
    REFERENCES kube_clusters(id);

DROP INDEX IF EXISTS idx_agent_sources_name;
DROP INDEX IF EXISTS idx_agent_sources_target;
CREATE UNIQUE INDEX idx_agent_sources_cluster_name ON agent_sources(cluster_id, name);
CREATE UNIQUE INDEX idx_agent_sources_cluster_target ON agent_sources(cluster_id, namespace, controller_url);

ALTER TABLE agentgateway_sources ADD COLUMN cluster_id TEXT NOT NULL DEFAULT 'incluster'
    REFERENCES kube_clusters(id);

DROP INDEX IF EXISTS idx_agentgateway_sources_name;
DROP INDEX IF EXISTS idx_agentgateway_sources_target;
CREATE UNIQUE INDEX idx_agentgateway_sources_cluster_name ON agentgateway_sources(cluster_id, name);
CREATE UNIQUE INDEX idx_agentgateway_sources_cluster_target ON agentgateway_sources(cluster_id, namespace, gateway_name);
