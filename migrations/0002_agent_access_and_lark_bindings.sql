-- A2A Agent Hub migration 0002: per-agent user ACL and Lark multi-agent bindings.
-- Additive only: no column is dropped or rewritten, so an older binary keeps
-- working against this schema (its ACL checks simply do not apply).
--
-- agents.access_mode / agent_access_entries model the ACL:
--   open       everyone may use the agent, a deny entry still wins
--   restricted only users with an allow entry may use it, deny wins as well
-- lark_apps.agent_ids_json stores the bound agents as a JSON string array,
-- following the api_tokens.agent_ids_json convention.

ALTER TABLE agents ADD COLUMN access_mode TEXT NOT NULL DEFAULT 'open'
    CHECK (access_mode IN ('open','restricted'));

CREATE TABLE agent_access_entries (
    agent_id TEXT NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
    user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    effect TEXT NOT NULL CHECK (effect IN ('allow','deny')),
    created_by TEXT REFERENCES users(id) ON DELETE SET NULL,
    created_at INTEGER NOT NULL,
    PRIMARY KEY (agent_id, user_id, effect)
);

CREATE INDEX idx_agent_access_user ON agent_access_entries(user_id, agent_id);

ALTER TABLE lark_apps ADD COLUMN agent_ids_json TEXT NOT NULL DEFAULT '[]';
