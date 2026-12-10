-- A2A Agent Hub migration 0004: user groups, group agent ACLs and the
-- default-group flag.
--
-- user_groups is an admin-managed set of hub users. is_default marks a group
-- every newly created user joins automatically (Lark OAuth first login, Lark
-- bot first contact, dev login), which is how a fresh Feishu user receives
-- access to the agents that already allow the group.
--
-- agent_group_access_entries mirrors agent_access_entries for groups; both are
-- read together when an agent ACL is evaluated, and a deny entry wins.

CREATE TABLE user_groups (
    id          TEXT PRIMARY KEY,
    name        TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    is_default  INTEGER NOT NULL DEFAULT 0 CHECK (is_default IN (0,1)),
    created_by  TEXT REFERENCES users(id) ON DELETE SET NULL,
    created_at  INTEGER NOT NULL,
    updated_at  INTEGER NOT NULL
);

-- Names are unique case-insensitively (NOCASE folds ASCII; the behaviour test
-- in internal/db pins it).
CREATE UNIQUE INDEX idx_user_groups_name ON user_groups(name COLLATE NOCASE);

CREATE TABLE user_group_members (
    group_id   TEXT NOT NULL REFERENCES user_groups(id) ON DELETE CASCADE,
    user_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    created_by TEXT REFERENCES users(id) ON DELETE SET NULL,
    created_at INTEGER NOT NULL,
    PRIMARY KEY (group_id, user_id)
);

CREATE INDEX idx_user_group_members_user ON user_group_members(user_id, group_id);

CREATE TABLE agent_group_access_entries (
    agent_id   TEXT NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
    group_id   TEXT NOT NULL REFERENCES user_groups(id) ON DELETE CASCADE,
    effect     TEXT NOT NULL CHECK (effect IN ('allow','deny')),
    created_by TEXT REFERENCES users(id) ON DELETE SET NULL,
    created_at INTEGER NOT NULL,
    PRIMARY KEY (agent_id, group_id, effect)
);

CREATE INDEX idx_agent_group_access_group ON agent_group_access_entries(group_id, agent_id);
