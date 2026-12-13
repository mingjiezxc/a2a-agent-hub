-- A2A Agent Hub migration 0006: default ACL for agents created by a source.
--
-- Mirrors migrations/postgres/0004_agent_source_access_mode.sql. Existing
-- sources adopt the restricted default; existing agents keep their own ACL.

ALTER TABLE agent_sources ADD COLUMN default_access_mode TEXT NOT NULL DEFAULT 'restricted'
    CHECK (default_access_mode IN ('open', 'restricted'));
