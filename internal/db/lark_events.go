package db

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
)

// DefaultLarkEventTTL bounds how long inbound event ids are remembered for
// de-duplication. Feishu redelivers an event for up to about 24 hours.
const DefaultLarkEventTTL = 72 * time.Hour

// LarkEventRepo records inbound event keys so that redelivered events and
// repeated message ids are processed at most once.
type LarkEventRepo struct {
	db *sql.DB
}

func NewLarkEventRepo(sqlDB *sql.DB) *LarkEventRepo { return &LarkEventRepo{db: sqlDB} }

// Mark inserts key once and reports whether this call inserted it. The insert
// is idempotent, so concurrent duplicates resolve to a single true.
func (r *LarkEventRepo) Mark(ctx context.Context, key, appID, eventType string, ttl time.Duration) (bool, error) {
	if key == "" {
		return false, fmt.Errorf("mark lark event: empty key")
	}
	if ttl <= 0 {
		ttl = DefaultLarkEventTTL
	}
	now := domain.Now()
	res, err := r.db.ExecContext(ctx, `INSERT INTO lark_events
		(event_id, app_id, event_type, received_at, expires_at) VALUES (?,?,?,?,?)
		ON CONFLICT (event_id) DO NOTHING`,
		key, appID, eventType, domain.MS(now), domain.MS(now.Add(ttl)))
	if err != nil {
		return false, fmt.Errorf("mark lark event: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("mark lark event: %w", err)
	}
	return n > 0, nil
}

// Prune deletes expired keys and returns the number of removed rows.
func (r *LarkEventRepo) Prune(ctx context.Context) (int64, error) {
	res, err := r.db.ExecContext(ctx, `DELETE FROM lark_events WHERE expires_at < ?`, domain.MS(domain.Now()))
	if err != nil {
		return 0, fmt.Errorf("prune lark events: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("prune lark events: %w", err)
	}
	return n, nil
}

// Count reports how many keys are currently stored (used by tests/diagnostics).
func (r *LarkEventRepo) Count(ctx context.Context) (int, error) {
	var n int
	if err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM lark_events`).Scan(&n); err != nil {
		return 0, fmt.Errorf("count lark events: %w", err)
	}
	return n, nil
}
