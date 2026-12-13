-- Default ACL for agents created by a source sync.
--
-- The setting is applied at creation only: an existing agent keeps its own
-- access_mode/entries so a re-sync never overwrites a manual ACL. The default is
-- "restricted" so a newly discovered kagent Agent is not exposed to every hub
-- user until an admin grants it; the console can switch a source to "open".

ALTER TABLE agent_sources ADD COLUMN default_access_mode TEXT NOT NULL DEFAULT 'restricted'
    CHECK (default_access_mode IN ('open', 'restricted'));
