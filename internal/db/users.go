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

// DBTX is the subset of *sql.DB and *sql.Tx used by the repository helpers, so
// callers can pass either a pool or an open transaction.
type DBTX interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// rowScanner is implemented by *sql.Row and *sql.Rows.
type rowScanner interface {
	Scan(dest ...any) error
}

const userColumns = `id, lark_open_id, COALESCE(lark_union_id, ''), lark_user_id, name, avatar_url, email, tenant_key, role, source, status, created_at, last_login_at`

func scanUser(row rowScanner) (domain.User, error) {
	var (
		u         domain.User
		createdAt int64
		lastLogin sql.NullInt64
	)
	if err := row.Scan(
		&u.ID, &u.LarkOpenID, &u.LarkUnionID, &u.LarkUserID, &u.Name, &u.AvatarURL, &u.Email,
		&u.TenantKey, &u.Role, &u.Source, &u.Status, &createdAt, &lastLogin,
	); err != nil {
		return domain.User{}, err
	}
	u.CreatedAt = domain.Time(createdAt)
	if lastLogin.Valid {
		t := domain.Time(lastLogin.Int64)
		u.LastLoginAt = &t
	}
	return u, nil
}

// GetUserByID returns one user by primary key. sql.ErrNoRows is wrapped, so
// callers can test it with errors.Is.
func GetUserByID(ctx context.Context, q DBTX, id string) (domain.User, error) {
	u, err := scanUser(q.QueryRowContext(ctx, `SELECT `+userColumns+` FROM users WHERE id = ?`, id))
	if err != nil {
		return domain.User{}, fmt.Errorf("get user %s: %w", id, err)
	}
	return u, nil
}

// GetUserByOpenID returns one user by Lark open_id.
func GetUserByOpenID(ctx context.Context, q DBTX, openID string) (domain.User, error) {
	u, err := scanUser(q.QueryRowContext(ctx, `SELECT `+userColumns+` FROM users WHERE lark_open_id = ?`, openID))
	if err != nil {
		return domain.User{}, fmt.Errorf("get user by open_id: %w", err)
	}
	return u, nil
}

// GetUserByUnionID returns the user keyed by the tenant-wide Lark union id.
// An empty union id is reported as sql.ErrNoRows (there is no identity).
func GetUserByUnionID(ctx context.Context, q DBTX, unionID string) (domain.User, error) {
	unionID = strings.TrimSpace(unionID)
	if unionID == "" {
		return domain.User{}, fmt.Errorf("get user by union_id: %w", sql.ErrNoRows)
	}
	u, err := scanUser(q.QueryRowContext(ctx, `SELECT `+userColumns+` FROM users WHERE lark_union_id = ?`, unionID))
	if err != nil {
		return domain.User{}, fmt.Errorf("get user by union_id: %w", err)
	}
	return u, nil
}

// upsertAttempts is the number of identity resolutions tried before giving up;
// the second attempt covers a concurrent insert winning the unique index race.
const upsertAttempts = 2

// UpsertUser inserts a user or refreshes the Lark profile of the existing one.
//
// Lark identities are keyed by lark_union_id first: a non-empty union id
// resolves the row and only its profile is refreshed (open_id is filled only
// when the stored one is empty, because open_id is per-app). Without a union hit
// the row is looked up by lark_open_id, which completes the union/user ids of a
// legacy row; otherwise a new row is inserted. Role, source and status are never
// changed here, and empty profile fields never clear stored values.
//
// The second result reports whether the row was created, so the caller can run
// first-login side effects such as joining the user to the default groups.
func UpsertUser(ctx context.Context, q DBTX, u domain.User) (domain.User, bool, error) {
	u.LarkOpenID = strings.TrimSpace(u.LarkOpenID)
	u.LarkUnionID = strings.TrimSpace(u.LarkUnionID)
	u.LarkUserID = strings.TrimSpace(u.LarkUserID)
	u.Name = strings.TrimSpace(u.Name)
	u.AvatarURL = strings.TrimSpace(u.AvatarURL)
	u.Email = strings.TrimSpace(u.Email)
	u.TenantKey = strings.TrimSpace(u.TenantKey)
	if u.LarkOpenID == "" && u.LarkUnionID == "" {
		return domain.User{}, false, fmt.Errorf("upsert user: lark_open_id and lark_union_id are both empty")
	}
	if u.ID == "" {
		u.ID = domain.NewID("u")
	}
	if u.Role == "" {
		u.Role = domain.RoleMember
	}
	if u.Source == "" {
		u.Source = domain.SourceDev
	}
	if u.Status == "" {
		u.Status = "active"
	}
	if u.CreatedAt.IsZero() {
		u.CreatedAt = domain.Now()
	}

	for attempt := 0; attempt < upsertAttempts; attempt++ {
		existing, found, err := resolveUserIdentity(ctx, q, u)
		if err != nil {
			return domain.User{}, false, err
		}
		if found {
			updated, err := refreshUserProfile(ctx, q, existing, u)
			if err == nil {
				return updated, false, nil
			}
			if !isUserUniqueConflict(err) {
				return domain.User{}, false, err
			}
			// Another row claimed the open_id/union_id between resolve and
			// update; resolve again with the now-committed identity.
			continue
		}
		stored, err := insertUser(ctx, q, u)
		if err == nil {
			return stored, true, nil
		}
		if !isUserUniqueConflict(err) {
			return domain.User{}, false, err
		}
	}
	return domain.User{}, false, fmt.Errorf("upsert user: identity still conflicts after %d attempts", upsertAttempts)
}

// resolveUserIdentity finds the row a Lark identity belongs to: union_id first,
// then the per-app open_id.
func resolveUserIdentity(ctx context.Context, q DBTX, u domain.User) (domain.User, bool, error) {
	if u.LarkUnionID != "" {
		existing, err := GetUserByUnionID(ctx, q, u.LarkUnionID)
		if err == nil {
			return existing, true, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return domain.User{}, false, err
		}
	}
	if u.LarkOpenID != "" {
		existing, err := GetUserByOpenID(ctx, q, u.LarkOpenID)
		if err == nil {
			return existing, true, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return domain.User{}, false, err
		}
	}
	return domain.User{}, false, nil
}

// refreshUserProfile updates only the profile columns of an existing row.
func refreshUserProfile(ctx context.Context, q DBTX, existing, u domain.User) (domain.User, error) {
	updated, err := scanUser(q.QueryRowContext(ctx, `UPDATE users SET
			lark_open_id  = CASE WHEN lark_open_id = '' THEN ? ELSE lark_open_id END,
			lark_union_id = CASE WHEN ? <> '' THEN ? ELSE lark_union_id END,
			lark_user_id  = CASE WHEN ? <> '' THEN ? ELSE lark_user_id END,
			name          = CASE WHEN ? <> '' THEN ? ELSE name END,
			avatar_url    = CASE WHEN ? <> '' THEN ? ELSE avatar_url END,
			email         = CASE WHEN ? <> '' THEN ? ELSE email END,
			tenant_key    = CASE WHEN ? <> '' THEN ? ELSE tenant_key END
		WHERE id = ?
		RETURNING `+userColumns,
		u.LarkOpenID,
		u.LarkUnionID, u.LarkUnionID,
		u.LarkUserID, u.LarkUserID,
		u.Name, u.Name,
		u.AvatarURL, u.AvatarURL,
		u.Email, u.Email,
		u.TenantKey, u.TenantKey,
		existing.ID))
	if err != nil {
		return domain.User{}, fmt.Errorf("upsert user: refresh profile: %w", err)
	}
	return updated, nil
}

// initialUserName fills a missing display name with the preferred Lark identity
// (union_id > lark_user_id > open_id) so a brand-new row is never blank. Only
// inserts use it: profile refreshes keep the stored name unless a non-empty one
// is supplied, which is what preserves a resolved contact name.
func initialUserName(u domain.User) string {
	if name := strings.TrimSpace(u.Name); name != "" {
		return name
	}
	for _, candidate := range []string{u.LarkUnionID, u.LarkUserID, u.LarkOpenID} {
		if candidate = strings.TrimSpace(candidate); candidate != "" {
			return candidate
		}
	}
	return ""
}

// insertUser inserts a new identity row; an empty union id is stored as NULL so
// the unique index tolerates any number of legacy/dev users.
func insertUser(ctx context.Context, q DBTX, u domain.User) (domain.User, error) {
	var unionID any
	if u.LarkUnionID != "" {
		unionID = u.LarkUnionID
	}
	var lastLogin any
	if u.LastLoginAt != nil {
		lastLogin = domain.MS(*u.LastLoginAt)
	}
	stored, err := scanUser(q.QueryRowContext(ctx, `INSERT INTO users
		(id, lark_open_id, lark_union_id, lark_user_id, name, avatar_url, email, tenant_key, role, source, status, created_at, last_login_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)
		RETURNING `+userColumns,
		u.ID, u.LarkOpenID, unionID, u.LarkUserID, initialUserName(u), u.AvatarURL, u.Email, u.TenantKey,
		u.Role, u.Source, u.Status, domain.MS(u.CreatedAt), lastLogin))
	if err != nil {
		return domain.User{}, fmt.Errorf("upsert user: insert: %w", err)
	}
	return stored, nil
}

// isUserUniqueConflict reports a unique-constraint failure on users.
func isUserUniqueConflict(err error) bool { return IsUniqueViolation(err) }

// SetUserRole updates a user's role and reports whether the row changed.
func SetUserRole(ctx context.Context, q DBTX, id, role string) (bool, error) {
	res, err := q.ExecContext(ctx, `UPDATE users SET role = ? WHERE id = ? AND role <> ?`, role, id, role)
	if err != nil {
		return false, fmt.Errorf("set user role: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("set user role rows: %w", err)
	}
	return n > 0, nil
}

// PromoteFirstOAuthUserToAdmin promotes the user to admin only when the hub has
// no admin yet. The check and the update are one statement so concurrent first
// logins cannot bootstrap two admins.
func PromoteFirstOAuthUserToAdmin(ctx context.Context, q DBTX, id string) (bool, error) {
	res, err := q.ExecContext(ctx, `UPDATE users SET role = 'admin'
		WHERE id = ? AND role <> 'admin'
		  AND NOT EXISTS (SELECT 1 FROM users WHERE role = 'admin')`, id)
	if err != nil {
		return false, fmt.Errorf("bootstrap admin: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("bootstrap admin rows: %w", err)
	}
	return n > 0, nil
}

// TouchUserLogin records a successful login timestamp.
func TouchUserLogin(ctx context.Context, q DBTX, id string, at time.Time) error {
	if _, err := q.ExecContext(ctx, `UPDATE users SET last_login_at = ? WHERE id = ?`, domain.MS(at), id); err != nil {
		return fmt.Errorf("touch user login: %w", err)
	}
	return nil
}

// ErrLastAdmin is returned when an update would leave the hub without an active
// administrator.
var ErrLastAdmin = errors.New("last active admin")

// activeUserStatus is the users.status value that may administer the hub.
const activeUserStatus = "active"

// SetUserRoleStatus writes only the columns the caller asked to change (nil
// means "keep"), so a concurrent update to the other column is never reverted.
// It refuses to remove the last active administrator (ErrLastAdmin) and reports a
// missing row with a wrapped sql.ErrNoRows. The count-then-update window accepts
// a benign race: two admins demoting each other at the same moment could still
// pass, which the single-administrator console tolerates.
func SetUserRoleStatus(ctx context.Context, sqlDB *sql.DB, id string, role, status *string) error {
	if role == nil && status == nil {
		return fmt.Errorf("set user role status %s: no column to update", id)
	}
	tx, err := sqlDB.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("set user role status %s: %w", id, err)
	}
	defer func() { _ = tx.Rollback() }()

	var currentRole, currentStatus string
	err = tx.QueryRowContext(ctx,
		`SELECT role, status FROM users WHERE id = ?`, id).Scan(&currentRole, &currentStatus)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("set user role status %s: %w", id, sql.ErrNoRows)
	}
	if err != nil {
		return fmt.Errorf("set user role status %s: %w", id, err)
	}

	nextRole, nextStatus := currentRole, currentStatus
	if role != nil {
		nextRole = *role
	}
	if status != nil {
		nextStatus = *status
	}
	losesActiveAdmin := currentRole == domain.RoleAdmin && currentStatus == activeUserStatus &&
		(nextRole != domain.RoleAdmin || nextStatus != activeUserStatus)
	if losesActiveAdmin {
		var remaining int
		if err := tx.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM users WHERE role = 'admin' AND status = ? AND id <> ?`,
			activeUserStatus, id).Scan(&remaining); err != nil {
			return fmt.Errorf("set user role status %s: count admins: %w", id, err)
		}
		if remaining == 0 {
			return ErrLastAdmin
		}
	}

	var roleArg, statusArg any
	if role != nil {
		roleArg = *role
	}
	if status != nil {
		statusArg = *status
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE users SET role = COALESCE(?, role), status = COALESCE(?, status) WHERE id = ?`,
		roleArg, statusArg, id); err != nil {
		return fmt.Errorf("set user role status %s: %w", id, err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("set user role status %s: %w", id, err)
	}
	return nil
}

// SetUserStatus updates a user's status (active/disabled).
func SetUserStatus(ctx context.Context, q DBTX, id, status string) error {
	if _, err := q.ExecContext(ctx, `UPDATE users SET status = ? WHERE id = ?`, status, id); err != nil {
		return fmt.Errorf("set user status: %w", err)
	}
	return nil
}

// MissingUserIDs returns the ids from userIDs that are not human users,
// preserving the caller's order. Hidden virtual-token service identities are
// deliberately reported as missing so groups and ACLs cannot reference them.
// It reads only the id column and is bounded by the request size, so validating
// a large ACL does not scan the whole user directory.
func MissingUserIDs(ctx context.Context, q DBTX, userIDs []string) ([]string, error) {
	ids := uniqueNonEmpty(userIDs)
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
		`SELECT id FROM users WHERE id IN (`+strings.Join(placeholders, ",")+`) AND source <> ?`,
		append(args, domain.UserSourceVirtual)...)
	if err != nil {
		return nil, fmt.Errorf("missing user ids: %w", err)
	}
	defer rows.Close()
	found := make(map[string]struct{}, len(ids))
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scan user id: %w", err)
		}
		found[id] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("missing user ids: %w", err)
	}
	missing := make([]string, 0, len(ids))
	for _, id := range ids {
		if _, ok := found[id]; !ok {
			missing = append(missing, id)
		}
	}
	return missing, nil
}

// ListUsers returns human users ordered by creation time (oldest first).
// Hidden virtual-token service identities are excluded from admin-facing lists.
func ListUsers(ctx context.Context, q DBTX) ([]domain.User, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+userColumns+` FROM users WHERE source <> ? ORDER BY created_at ASC, id ASC`, domain.UserSourceVirtual)
	if err != nil {
		return nil, fmt.Errorf("list users: %w", err)
	}
	defer rows.Close()
	var out []domain.User
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, fmt.Errorf("scan user: %w", err)
		}
		out = append(out, u)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list users: %w", err)
	}
	return out, nil
}
