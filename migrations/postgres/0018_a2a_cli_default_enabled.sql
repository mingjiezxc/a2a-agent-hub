-- Inbound A2A (a2a CLI) access is enabled by default.
--
-- New agents use the new column default, and agents created before this
-- migration move to the enabled default as well. Authorization (PAT or
-- virtual token plus agent scope/ACL) is still required for every call.

SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '60s';

UPDATE agents SET a2a_cli_enabled = TRUE WHERE a2a_cli_enabled = FALSE;

ALTER TABLE agents
    ALTER COLUMN a2a_cli_enabled SET DEFAULT TRUE;
