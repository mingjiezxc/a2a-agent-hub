package db

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
)

const apiTokenColumns = `id, user_id, name, prefix, token_hash, scopes_json, agent_ids_json, created_at, expires_at, last_used_at, revoked_at`

type apiTokenScanner interface {
	Scan(dest ...any) error
}

// scanAPIToken maps one api_tokens row. Timestamps are stored as UTC ms and
// nullable columns become nil pointers.
func scanAPIToken(sc apiTokenScanner) (domain.APIToken, error) {
	var (
		t                                domain.APIToken
		createdAt                        int64
		expiresAt, lastUsedAt, revokedAt sql.NullInt64
	)
	if err := sc.Scan(
		&t.ID, &t.UserID, &t.Name, &t.Prefix, &t.TokenHash,
		&t.ScopesJSON, &t.AgentIDs, &createdAt,
		&expiresAt, &lastUsedAt, &revokedAt,
	); err != nil {
		return domain.APIToken{}, err
	}
	t.CreatedAt = domain.Time(createdAt)
	if expiresAt.Valid {
		v := domain.Time(expiresAt.Int64)
		t.ExpiresAt = &v
	}
	if lastUsedAt.Valid {
		v := domain.Time(lastUsedAt.Int64)
		t.LastUsedAt = &v
	}
	if revokedAt.Valid {
		v := domain.Time(revokedAt.Int64)
		t.RevokedAt = &v
	}
	return t, nil
}

// InsertAPIToken stores a personal access token. Only the SHA-256 digest is
// persisted; the plaintext token never reaches this layer.
func InsertAPIToken(ctx context.Context, sqlDB *sql.DB, t domain.APIToken) error {
	_, err := sqlDB.ExecContext(ctx, `INSERT INTO api_tokens
		(id, user_id, name, prefix, token_hash, scopes_json, agent_ids_json, created_at, expires_at, last_used_at, revoked_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?)`,
		t.ID, t.UserID, t.Name, t.Prefix, t.TokenHash, t.ScopesJSON, t.AgentIDs,
		domain.MS(t.CreatedAt), nullableAPITokenTime(t.ExpiresAt), nullableAPITokenTime(t.LastUsedAt), nullableAPITokenTime(t.RevokedAt),
	)
	if err != nil {
		return fmt.Errorf("insert api token: %w", err)
	}
	return nil
}

// GetAPITokenByPrefix looks up a token by its public prefix.
func GetAPITokenByPrefix(ctx context.Context, sqlDB *sql.DB, prefix string) (domain.APIToken, error) {
	row := sqlDB.QueryRowContext(ctx, `SELECT `+apiTokenColumns+` FROM api_tokens WHERE prefix = ?`, prefix)
	return scanAPIToken(row)
}

// GetAPITokenByID looks up a token by id.
func GetAPITokenByID(ctx context.Context, sqlDB *sql.DB, id string) (domain.APIToken, error) {
	row := sqlDB.QueryRowContext(ctx, `SELECT `+apiTokenColumns+` FROM api_tokens WHERE id = ?`, id)
	return scanAPIToken(row)
}

// ListAPITokensByUser returns all tokens (including revoked/expired) of a user.
func ListAPITokensByUser(ctx context.Context, sqlDB *sql.DB, userID string) ([]domain.APIToken, error) {
	rows, err := sqlDB.QueryContext(ctx, `SELECT `+apiTokenColumns+` FROM api_tokens WHERE user_id = ? ORDER BY created_at DESC`, userID)
	if err != nil {
		return nil, fmt.Errorf("list api tokens: %w", err)
	}
	defer rows.Close()
	var out []domain.APIToken
	for rows.Next() {
		t, err := scanAPIToken(rows)
		if err != nil {
			return nil, fmt.Errorf("scan api token: %w", err)
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// RevokeAPIToken revokes one token owned by userID. It reports whether a row
// was actually updated (false means not found, already revoked, or not owned).
func RevokeAPIToken(ctx context.Context, sqlDB *sql.DB, id, userID string, revokedAt int64) (bool, error) {
	res, err := sqlDB.ExecContext(ctx, `UPDATE api_tokens SET revoked_at = ?
		WHERE id = ? AND user_id = ? AND revoked_at IS NULL`, revokedAt, id, userID)
	if err != nil {
		return false, fmt.Errorf("revoke api token: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("revoke api token rows: %w", err)
	}
	return n > 0, nil
}

// TouchAPITokenLastUsed records the most recent successful authentication.
func TouchAPITokenLastUsed(ctx context.Context, sqlDB *sql.DB, id string, at int64) error {
	_, err := sqlDB.ExecContext(ctx, `UPDATE api_tokens SET last_used_at = ? WHERE id = ? AND (last_used_at IS NULL OR last_used_at < ?)`, at, id, at)
	if err != nil {
		return fmt.Errorf("touch api token: %w", err)
	}
	return nil
}

func nullableAPITokenTime(t *time.Time) sql.NullInt64 {
	if t == nil || t.IsZero() {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: t.UnixMilli(), Valid: true}
}
