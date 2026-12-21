package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
)

// userGroupColumns is the shared select list of the group readers. The two
// correlated subqueries carry the counts the admin console shows: group
// members and the agents whose ACL references the group.
const userGroupColumns = `g.id, g.name, g.description, g.is_default, COALESCE(g.created_by, ''),
	g.created_at, g.updated_at,
	(SELECT COUNT(*) FROM user_group_members m WHERE m.group_id = g.id),
	(SELECT COUNT(*) FROM agent_group_access_entries e WHERE e.group_id = g.id)`

// userGroupMemberColumns prefixes userColumns so the members join can select
// users without colliding with the membership table's own created_at column.
const userGroupMemberColumns = `u.id, u.lark_open_id, COALESCE(u.lark_union_id, ''), u.lark_user_id,
	u.name, u.avatar_url, u.email, u.tenant_key, u.role, u.source, u.status, u.created_at,
	u.last_login_at`

func scanUserGroup(row rowScanner) (domain.UserGroup, error) {
	var (
		group     domain.UserGroup
		isDefault int
		createdAt int64
		updatedAt int64
	)
	if err := row.Scan(&group.ID, &group.Name, &group.Description, &isDefault,
		&group.CreatedBy, &createdAt, &updatedAt, &group.MemberCount, &group.AgentCount); err != nil {
		return domain.UserGroup{}, err
	}
	group.IsDefault = isDefault != 0
	group.CreatedAt = domain.Time(createdAt)
	group.UpdatedAt = domain.Time(updatedAt)
	return group, nil
}

// ListUserGroups returns every group ordered by name, with member and agent
// reference counts resolved in the same query.
func ListUserGroups(ctx context.Context, q DBTX) ([]domain.UserGroup, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+userGroupColumns+
		` FROM user_groups g ORDER BY g.name ASC, g.id ASC`)
	if err != nil {
		return nil, fmt.Errorf("list user groups: %w", err)
	}
	defer rows.Close()

	groups := []domain.UserGroup{}
	for rows.Next() {
		group, err := scanUserGroup(rows)
		if err != nil {
			return nil, fmt.Errorf("scan user group: %w", err)
		}
		groups = append(groups, group)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list user groups: %w", err)
	}
	return groups, nil
}

// GetUserGroup loads one group. A missing row is reported as an error wrapping
// sql.ErrNoRows so callers can map it to 404.
func GetUserGroup(ctx context.Context, q DBTX, id string) (domain.UserGroup, error) {
	group, err := scanUserGroup(q.QueryRowContext(ctx,
		`SELECT `+userGroupColumns+` FROM user_groups g WHERE g.id = ?`, id))
	if err != nil {
		return domain.UserGroup{}, fmt.Errorf("get user group %s: %w", id, err)
	}
	return group, nil
}

// CreateUserGroup inserts the group and its members in one transaction, so a
// half-created group is never visible.
func CreateUserGroup(ctx context.Context, sqlDB *sql.DB, group domain.UserGroup, memberIDs []string) (domain.UserGroup, error) {
	tx, err := sqlDB.BeginTx(ctx, nil)
	if err != nil {
		return domain.UserGroup{}, fmt.Errorf("create user group %s: %w", group.ID, err)
	}
	defer func() { _ = tx.Rollback() }()

	now := domain.MS(group.CreatedAt)
	if now == 0 {
		now = domain.MS(domain.Now())
	}
	updated := domain.MS(group.UpdatedAt)
	if updated == 0 {
		updated = now
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO user_groups
		(id, name, description, is_default, created_by, created_at, updated_at)
		VALUES (?,?,?,?,?,?,?)`,
		group.ID, group.Name, group.Description, boolInt(group.IsDefault),
		nullableAccessString(group.CreatedBy), now, updated); err != nil {
		return domain.UserGroup{}, fmt.Errorf("create user group %s: %w", group.ID, err)
	}
	if err := insertGroupMembers(ctx, tx, group.ID, memberIDs, group.CreatedBy, now); err != nil {
		return domain.UserGroup{}, err
	}
	if err := tx.Commit(); err != nil {
		return domain.UserGroup{}, fmt.Errorf("create user group %s: %w", group.ID, err)
	}
	return GetUserGroup(ctx, sqlDB, group.ID)
}

// UpdateUserGroup rewrites the group fields and, when memberIDs is non-nil,
// replaces the whole membership set in the same transaction. A nil memberIDs
// keeps the stored members; an empty slice clears them. actorID is recorded as
// created_by of the newly inserted members.
func UpdateUserGroup(ctx context.Context, sqlDB *sql.DB, id, name, description string,
	isDefault bool, memberIDs []string, actorID string) (domain.UserGroup, error) {
	tx, err := sqlDB.BeginTx(ctx, nil)
	if err != nil {
		return domain.UserGroup{}, fmt.Errorf("update user group %s: %w", id, err)
	}
	defer func() { _ = tx.Rollback() }()

	var exists int
	err = tx.QueryRowContext(ctx, `SELECT 1 FROM user_groups WHERE id = ?`, id).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.UserGroup{}, fmt.Errorf("update user group %s: %w", id, sql.ErrNoRows)
	}
	if err != nil {
		return domain.UserGroup{}, fmt.Errorf("update user group %s: %w", id, err)
	}

	now := domain.MS(domain.Now())
	if _, err := tx.ExecContext(ctx, `UPDATE user_groups
		SET name = ?, description = ?, is_default = ?, updated_at = ? WHERE id = ?`,
		name, description, boolInt(isDefault), now, id); err != nil {
		return domain.UserGroup{}, fmt.Errorf("update user group %s: %w", id, err)
	}
	if memberIDs != nil {
		if err := replaceGroupMembers(ctx, tx, id, memberIDs, actorID, now); err != nil {
			return domain.UserGroup{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return domain.UserGroup{}, fmt.Errorf("update user group %s: %w", id, err)
	}
	return GetUserGroup(ctx, sqlDB, id)
}

// replaceGroupMembers makes the membership set exactly memberIDs while keeping
// the rows that stay: an automatic membership keeps its NULL created_by marker
// instead of being rewritten with the acting admin. New rows record the actor.
func replaceGroupMembers(ctx context.Context, tx *sql.Tx, groupID string, memberIDs []string,
	createdBy string, at int64) error {
	keep := make([]string, 0, len(memberIDs))
	seen := make(map[string]struct{}, len(memberIDs))
	for _, raw := range memberIDs {
		userID := strings.TrimSpace(raw)
		if userID == "" {
			continue
		}
		if _, dupe := seen[userID]; dupe {
			continue
		}
		seen[userID] = struct{}{}
		keep = append(keep, userID)
	}
	if len(keep) == 0 {
		if _, err := tx.ExecContext(ctx,
			`DELETE FROM user_group_members WHERE group_id = ?`, groupID); err != nil {
			return fmt.Errorf("replace group members %s: clear: %w", groupID, err)
		}
		return nil
	}

	placeholders := make([]string, len(keep))
	args := make([]any, 0, len(keep)+1)
	args = append(args, groupID)
	for i, userID := range keep {
		placeholders[i] = "?"
		args = append(args, userID)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM user_group_members
		WHERE group_id = ? AND user_id NOT IN (`+strings.Join(placeholders, ",")+`)`,
		args...); err != nil {
		return fmt.Errorf("replace group members %s: prune: %w", groupID, err)
	}
	for _, userID := range keep {
		if _, err := tx.ExecContext(ctx, `INSERT INTO user_group_members
			(group_id, user_id, created_by, created_at) VALUES (?,?,?,?)
			ON CONFLICT DO NOTHING`,
			groupID, userID, nullableAccessString(createdBy), at); err != nil {
			return fmt.Errorf("replace group members %s: add %s: %w", groupID, userID, err)
		}
	}
	return nil
}

// DeleteUserGroup removes the group and reports how many agent ACL entries the
// ON DELETE CASCADE removed with it. A missing group wraps sql.ErrNoRows.
func DeleteUserGroup(ctx context.Context, sqlDB *sql.DB, id string) (int, error) {
	tx, err := sqlDB.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("delete user group %s: %w", id, err)
	}
	defer func() { _ = tx.Rollback() }()

	var exists int
	err = tx.QueryRowContext(ctx, `SELECT 1 FROM user_groups WHERE id = ?`, id).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("delete user group %s: %w", id, sql.ErrNoRows)
	}
	if err != nil {
		return 0, fmt.Errorf("delete user group %s: %w", id, err)
	}

	var affected int
	if err := tx.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM agent_group_access_entries WHERE group_id = ?`, id).Scan(&affected); err != nil {
		return 0, fmt.Errorf("delete user group %s: count agents: %w", id, err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM user_groups WHERE id = ?`, id); err != nil {
		return 0, fmt.Errorf("delete user group %s: %w", id, err)
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("delete user group %s: %w", id, err)
	}
	return affected, nil
}

// ListUserGroupMembers returns the members of one group as user briefs, ordered
// by name so the console lists them predictably.
func ListUserGroupMembers(ctx context.Context, q DBTX, groupID string) ([]domain.UserBrief, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+userGroupMemberColumns+`
		FROM user_group_members m
		JOIN users u ON u.id = m.user_id
		WHERE m.group_id = ? AND u.source <> ?
		ORDER BY u.name ASC, u.id ASC`, groupID, domain.UserSourceVirtual)
	if err != nil {
		return nil, fmt.Errorf("list user group members %s: %w", groupID, err)
	}
	defer rows.Close()

	members := []domain.UserBrief{}
	for rows.Next() {
		user, err := scanUser(rows)
		if err != nil {
			return nil, fmt.Errorf("scan user group member %s: %w", groupID, err)
		}
		members = append(members, domain.Brief(user))
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list user group members %s: %w", groupID, err)
	}
	return members, nil
}

// MissingGroupIDs returns the ids from groupIDs that do not exist, preserving the
// caller's order. It reads only the id column, bounded by the request size.
func MissingGroupIDs(ctx context.Context, q DBTX, groupIDs []string) ([]string, error) {
	ids := uniqueNonEmpty(groupIDs)
	if len(ids) == 0 {
		return []string{}, nil
	}
	placeholders := make([]string, len(ids))
	args := make([]any, len(ids))
	for i, id := range ids {
		placeholders[i] = "?"
		args[i] = id
	}
	rows, err := q.QueryContext(ctx,
		`SELECT id FROM user_groups WHERE id IN (`+strings.Join(placeholders, ",")+`)`, args...)
	if err != nil {
		return nil, fmt.Errorf("missing group ids: %w", err)
	}
	defer rows.Close()
	found := make(map[string]struct{}, len(ids))
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scan group id: %w", err)
		}
		found[id] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("missing group ids: %w", err)
	}
	missing := make([]string, 0, len(ids))
	for _, id := range ids {
		if _, ok := found[id]; !ok {
			missing = append(missing, id)
		}
	}
	return missing, nil
}

// ListUserGroupIDs returns the ids of the groups one user belongs to. It feeds
// the ACL decision, which resolves group entries against the caller's groups.
func ListUserGroupIDs(ctx context.Context, q DBTX, userID string) (map[string]struct{}, error) {
	ids := make(map[string]struct{})
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return ids, nil
	}
	rows, err := q.QueryContext(ctx,
		`SELECT group_id FROM user_group_members WHERE user_id = ?`, userID)
	if err != nil {
		return nil, fmt.Errorf("list user group ids %s: %w", userID, err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scan user group id %s: %w", userID, err)
		}
		ids[id] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list user group ids %s: %w", userID, err)
	}
	return ids, nil
}

// JoinDefaultGroups adds the user to every group flagged is_default in one
// statement. It is idempotent (ON CONFLICT DO NOTHING) and reports the number of
// memberships it inserted, so callers can log a no-op. The membership rows carry
// no created_by: automatic joins are system actions.
func JoinDefaultGroups(ctx context.Context, q DBTX, userID string, at time.Time) (int, error) {
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return 0, errors.New("join default groups: user id is empty")
	}
	moment := domain.MS(at)
	if moment == 0 {
		moment = domain.MS(domain.Now())
	}
	res, err := q.ExecContext(ctx, `INSERT INTO user_group_members
		(group_id, user_id, created_by, created_at)
		SELECT g.id, ?, NULL, ? FROM user_groups g WHERE g.is_default = 1
		ON CONFLICT DO NOTHING`, userID, moment)
	if err != nil {
		return 0, fmt.Errorf("join default groups %s: %w", userID, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("join default groups %s rows: %w", userID, err)
	}
	return int(n), nil
}

// insertGroupMembers writes one row per member, skipping blanks and duplicates,
// inside the caller's transaction.
func insertGroupMembers(ctx context.Context, tx *sql.Tx, groupID string, memberIDs []string,
	createdBy string, at int64) error {
	seen := make(map[string]struct{}, len(memberIDs))
	for _, raw := range memberIDs {
		userID := strings.TrimSpace(raw)
		if userID == "" {
			continue
		}
		if _, dupe := seen[userID]; dupe {
			continue
		}
		seen[userID] = struct{}{}
		if _, err := tx.ExecContext(ctx, `INSERT INTO user_group_members
			(group_id, user_id, created_by, created_at) VALUES (?,?,?,?)`,
			groupID, userID, nullableAccessString(createdBy), at); err != nil {
			return fmt.Errorf("add group member %s: %w", userID, err)
		}
	}
	return nil
}

// boolInt renders a boolean as the INTEGER 0/1 both dialects store (the same
// convention as mcp_servers.enabled), keeping scans dialect-agnostic.
func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}
