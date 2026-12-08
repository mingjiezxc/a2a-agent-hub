package db

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
)

const oauthStateColumns = `id, state_hash, return_to, created_at, expires_at, consumed_at`

func scanOAuthState(row rowScanner) (domain.OAuthState, error) {
	var (
		st          domain.OAuthState
		created     int64
		expires     int64
		consumedRaw sql.NullInt64
	)
	if err := row.Scan(&st.ID, &st.StateHash, &st.ReturnTo, &created, &expires, &consumedRaw); err != nil {
		return domain.OAuthState{}, err
	}
	st.CreatedAt = domain.Time(created)
	st.ExpiresAt = domain.Time(expires)
	if consumedRaw.Valid {
		st.Consumed = domain.Time(consumedRaw.Int64)
	}
	return st, nil
}

// InsertOAuthState stores a one-time OAuth state record.
func InsertOAuthState(ctx context.Context, q DBTX, st domain.OAuthState) error {
	if st.ID == "" || st.StateHash == "" {
		return fmt.Errorf("insert oauth state: missing required fields")
	}
	if st.ReturnTo == "" {
		st.ReturnTo = "/"
	}
	created := st.CreatedAt
	if created.IsZero() {
		created = domain.Now()
	}
	if _, err := q.ExecContext(ctx, `INSERT INTO oauth_states
		(id, state_hash, return_to, created_at, expires_at)
		VALUES (?,?,?,?,?)`,
		st.ID, st.StateHash, st.ReturnTo, domain.MS(created), domain.MS(st.ExpiresAt)); err != nil {
		return fmt.Errorf("insert oauth state: %w", err)
	}
	return nil
}

// ConsumeOAuthState atomically marks a live state as consumed and returns it.
// A second call with the same hash fails with sql.ErrNoRows, so a replayed
// callback cannot create another session.
func ConsumeOAuthState(ctx context.Context, q DBTX, stateHash string, now time.Time) (domain.OAuthState, error) {
	res, err := q.ExecContext(ctx, `UPDATE oauth_states SET consumed_at = ?
		WHERE state_hash = ? AND consumed_at IS NULL AND expires_at > ?`,
		domain.MS(now), stateHash, domain.MS(now))
	if err != nil {
		return domain.OAuthState{}, fmt.Errorf("consume oauth state: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return domain.OAuthState{}, fmt.Errorf("consume oauth state rows: %w", err)
	}
	if n == 0 {
		return domain.OAuthState{}, sql.ErrNoRows
	}
	st, err := scanOAuthState(q.QueryRowContext(ctx,
		`SELECT `+oauthStateColumns+` FROM oauth_states WHERE state_hash = ?`, stateHash))
	if err != nil {
		return domain.OAuthState{}, fmt.Errorf("load consumed oauth state: %w", err)
	}
	return st, nil
}

// DeleteExpiredOAuthStates removes states that expired before the cutoff.
func DeleteExpiredOAuthStates(ctx context.Context, q DBTX, before time.Time) (int64, error) {
	res, err := q.ExecContext(ctx, `DELETE FROM oauth_states WHERE expires_at < ?`, domain.MS(before))
	if err != nil {
		return 0, fmt.Errorf("delete expired oauth states: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("delete expired oauth states rows: %w", err)
	}
	return n, nil
}
