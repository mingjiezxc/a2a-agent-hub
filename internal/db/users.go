package db

import (
	"context"
	"database/sql"
	"fmt"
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

const userColumns = `id, lark_open_id, COALESCE(lark_union_id, ''), name, avatar_url, email, tenant_key, role, source, status, created_at, last_login_at`

func scanUser(row rowScanner) (domain.User, error) {
	var (
		u         domain.User
		createdAt int64
		lastLogin sql.NullInt64
	)
	if err := row.Scan(
		&u.ID, &u.LarkOpenID, &u.LarkUnionID, &u.Name, &u.AvatarURL, &u.Email,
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

// UpsertUser inserts a user or refreshes the Lark profile fields of an existing
// user keyed by lark_open_id. Role, source and status of an existing row are
// preserved; the up-to-date row is returned.
func UpsertUser(ctx context.Context, q DBTX, u domain.User) (domain.User, error) {
	if u.LarkOpenID == "" {
		return domain.User{}, fmt.Errorf("upsert user: lark_open_id is empty")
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
	var lastLogin any
	if u.LastLoginAt != nil {
		lastLogin = domain.MS(*u.LastLoginAt)
	}
	stored, err := scanUser(q.QueryRowContext(ctx, `INSERT INTO users
		(id, lark_open_id, lark_union_id, name, avatar_url, email, tenant_key, role, source, status, created_at, last_login_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(lark_open_id) DO UPDATE SET
			lark_union_id = excluded.lark_union_id,
			name          = excluded.name,
			avatar_url    = excluded.avatar_url,
			email         = excluded.email,
			tenant_key    = excluded.tenant_key
		RETURNING `+userColumns,
		u.ID, u.LarkOpenID, u.LarkUnionID, u.Name, u.AvatarURL, u.Email, u.TenantKey,
		u.Role, u.Source, u.Status, domain.MS(u.CreatedAt), lastLogin))
	if err != nil {
		return domain.User{}, fmt.Errorf("upsert user: %w", err)
	}
	return stored, nil
}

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

// SetUserStatus updates a user's status (active/disabled).
func SetUserStatus(ctx context.Context, q DBTX, id, status string) error {
	if _, err := q.ExecContext(ctx, `UPDATE users SET status = ? WHERE id = ?`, status, id); err != nil {
		return fmt.Errorf("set user status: %w", err)
	}
	return nil
}

// ListUsers returns all users ordered by creation time (oldest first).
func ListUsers(ctx context.Context, q DBTX) ([]domain.User, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+userColumns+` FROM users ORDER BY created_at ASC, id ASC`)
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
