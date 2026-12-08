package db

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
)

const sessionColumns = `id, user_id, token_hash, csrf_hash, ip, user_agent, created_at, last_seen_at, expires_at, revoked_at`

func scanSession(row rowScanner) (domain.Session, error) {
	var (
		s          domain.Session
		created    int64
		lastSeen   int64
		expires    int64
		revokedRaw sql.NullInt64
	)
	if err := row.Scan(
		&s.ID, &s.UserID, &s.TokenHash, &s.CSRFHash, &s.IP, &s.UserAgent,
		&created, &lastSeen, &expires, &revokedRaw,
	); err != nil {
		return domain.Session{}, err
	}
	s.CreatedAt = domain.Time(created)
	s.LastSeenAt = domain.Time(lastSeen)
	s.ExpiresAt = domain.Time(expires)
	if revokedRaw.Valid {
		s.RevokedAt = domain.Time(revokedRaw.Int64)
	}
	return s, nil
}

// InsertSession stores a new browser session.
func InsertSession(ctx context.Context, q DBTX, s domain.Session) error {
	if s.ID == "" || s.UserID == "" || s.TokenHash == "" || s.CSRFHash == "" {
		return fmt.Errorf("insert session: missing required fields")
	}
	now := s.CreatedAt
	if now.IsZero() {
		now = domain.Now()
	}
	lastSeen := s.LastSeenAt
	if lastSeen.IsZero() {
		lastSeen = now
	}
	if _, err := q.ExecContext(ctx, `INSERT INTO sessions
		(id, user_id, token_hash, csrf_hash, ip, user_agent, created_at, last_seen_at, expires_at)
		VALUES (?,?,?,?,?,?,?,?,?)`,
		s.ID, s.UserID, s.TokenHash, s.CSRFHash, s.IP, s.UserAgent,
		domain.MS(now), domain.MS(lastSeen), domain.MS(s.ExpiresAt)); err != nil {
		return fmt.Errorf("insert session: %w", err)
	}
	return nil
}

// GetSessionByTokenHash looks a session up by its SHA-256 token hash.
func GetSessionByTokenHash(ctx context.Context, q DBTX, tokenHash string) (domain.Session, error) {
	s, err := scanSession(q.QueryRowContext(ctx,
		`SELECT `+sessionColumns+` FROM sessions WHERE token_hash = ?`, tokenHash))
	if err != nil {
		return domain.Session{}, fmt.Errorf("get session: %w", err)
	}
	return s, nil
}

// UpdateSessionCSRF replaces the stored CSRF hash (used when the CSRF cookie
// must be rotated).
func UpdateSessionCSRF(ctx context.Context, q DBTX, id, csrfHash string) error {
	if _, err := q.ExecContext(ctx,
		`UPDATE sessions SET csrf_hash = ? WHERE id = ? AND revoked_at IS NULL`, csrfHash, id); err != nil {
		return fmt.Errorf("update session csrf: %w", err)
	}
	return nil
}

// TouchSessionSeen records the last time a session was used.
func TouchSessionSeen(ctx context.Context, q DBTX, id string, seen time.Time) error {
	if _, err := q.ExecContext(ctx,
		`UPDATE sessions SET last_seen_at = ? WHERE id = ? AND revoked_at IS NULL`, domain.MS(seen), id); err != nil {
		return fmt.Errorf("touch session: %w", err)
	}
	return nil
}

// RevokeSession marks one session as revoked. Revoking twice is a no-op.
func RevokeSession(ctx context.Context, q DBTX, id string, at time.Time) error {
	if _, err := q.ExecContext(ctx,
		`UPDATE sessions SET revoked_at = ? WHERE id = ? AND revoked_at IS NULL`, domain.MS(at), id); err != nil {
		return fmt.Errorf("revoke session: %w", err)
	}
	return nil
}

// RevokeUserSessions revokes every live session of a user.
func RevokeUserSessions(ctx context.Context, q DBTX, userID string, at time.Time) error {
	if _, err := q.ExecContext(ctx,
		`UPDATE sessions SET revoked_at = ? WHERE user_id = ? AND revoked_at IS NULL`, domain.MS(at), userID); err != nil {
		return fmt.Errorf("revoke user sessions: %w", err)
	}
	return nil
}

// DeleteExpiredSessions removes revoked or expired rows older than the cutoff.
func DeleteExpiredSessions(ctx context.Context, q DBTX, before time.Time) (int64, error) {
	res, err := q.ExecContext(ctx,
		`DELETE FROM sessions WHERE expires_at < ? OR (revoked_at IS NOT NULL AND revoked_at < ?)`,
		domain.MS(before), domain.MS(before))
	if err != nil {
		return 0, fmt.Errorf("delete expired sessions: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("delete expired sessions rows: %w", err)
	}
	return n, nil
}
