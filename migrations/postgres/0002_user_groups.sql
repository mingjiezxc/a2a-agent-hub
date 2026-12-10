-- A2A Agent Hub PostgreSQL migration 0002: user groups, group agent ACLs and
-- the default-group flag. Mirrors SQLite 0004; timestamps stay BIGINT
-- milliseconds and booleans stay INTEGER 0/1, matching the rest of this schema.

CREATE TABLE user_groups (
    id          TEXT PRIMARY KEY,
    name        TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    is_default  INTEGER NOT NULL DEFAULT 0 CHECK (is_default IN (0,1)),
    created_by  TEXT REFERENCES users(id) ON DELETE SET NULL,
    created_at  BIGINT NOT NULL,
    updated_at  BIGINT NOT NULL
);

-- Names are unique case-insensitively. lower() folds the full Unicode range
-- where SQLite's NOCASE only folds ASCII; the difference only shows up for
-- non-ASCII case variants.
CREATE UNIQUE INDEX idx_user_groups_name ON user_groups (lower(name));

CREATE TABLE user_group_members (
    group_id   TEXT NOT NULL REFERENCES user_groups(id) ON DELETE CASCADE,
    user_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    created_by TEXT REFERENCES users(id) ON DELETE SET NULL,
    created_at BIGINT NOT NULL,
    PRIMARY KEY (group_id, user_id)
);

CREATE INDEX idx_user_group_members_user ON user_group_members(user_id, group_id);

CREATE TABLE agent_group_access_entries (
    agent_id   TEXT NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
    group_id   TEXT NOT NULL REFERENCES user_groups(id) ON DELETE CASCADE,
    effect     TEXT NOT NULL CHECK (effect IN ('allow','deny')),
    created_by TEXT REFERENCES users(id) ON DELETE SET NULL,
    created_at BIGINT NOT NULL,
    PRIMARY KEY (agent_id, group_id, effect)
);

CREATE INDEX idx_agent_group_access_group ON agent_group_access_entries(group_id, agent_id);
