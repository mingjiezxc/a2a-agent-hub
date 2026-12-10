-- A2A Agent Hub migration 0003: key Lark identities by union_id.
--
-- Lark open_id is per-app (the same person has a different open_id in every
-- app) while union_id and user_id are tenant-wide. Users are therefore keyed by
-- lark_union_id, unique where present; SQLite allows many NULLs for legacy and
-- dev rows. Existing data is cleaned first: empty union ids become NULL and
-- duplicate non-empty ids keep the earliest row (MIN(id)); the later rows are
-- detached so the unique index can be created.

ALTER TABLE users ADD COLUMN lark_user_id TEXT NOT NULL DEFAULT '';

UPDATE users SET lark_union_id = NULL WHERE lark_union_id = '';

UPDATE users SET lark_union_id = NULL
WHERE lark_union_id IS NOT NULL
  AND id NOT IN (
      SELECT MIN(id) FROM users WHERE lark_union_id IS NOT NULL GROUP BY lark_union_id
  );

CREATE UNIQUE INDEX idx_users_lark_union ON users(lark_union_id);
