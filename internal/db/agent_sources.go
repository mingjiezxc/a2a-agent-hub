package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
)

const agentSourceColumns = `s.id, s.name, s.kind, s.cluster_id, s.namespace, s.controller_url,
	s.console_url, s.sync_interval, s.default_access_mode, s.enabled, s.status, s.status_detail, s.last_synced_at,
	COALESCE(s.created_by, ''), s.created_at, s.updated_at,
	(SELECT COUNT(*) FROM agents a WHERE a.source_id = s.id AND a.source_state = 'active'),
	(SELECT COUNT(*) FROM agents a WHERE a.source_id = s.id AND a.source_state = 'missing')`

func scanAgentSource(row rowScanner) (domain.AgentSource, error) {
	var (
		src          domain.AgentSource
		enabled      int
		lastSyncedAt sql.NullInt64
		createdAt    int64
		updatedAt    int64
	)
	if err := row.Scan(&src.ID, &src.Name, &src.Kind, &src.ClusterID, &src.Namespace, &src.ControllerURL,
		&src.ConsoleURL, &src.SyncInterval, &src.DefaultAccessMode, &enabled, &src.Status, &src.StatusDetail, &lastSyncedAt,
		&src.CreatedBy, &createdAt, &updatedAt, &src.AgentCount, &src.MissingCount); err != nil {
		return domain.AgentSource{}, err
	}
	src.Enabled = enabled != 0
	if lastSyncedAt.Valid {
		v := domain.Time(lastSyncedAt.Int64)
		src.LastSyncedAt = &v
	}
	src.CreatedAt = domain.Time(createdAt)
	src.UpdatedAt = domain.Time(updatedAt)
	return src, nil
}

// ListAgentSources returns every source with its linked/missing agent counts.
func ListAgentSources(ctx context.Context, q DBTX) ([]domain.AgentSource, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+agentSourceColumns+` FROM agent_sources s
		ORDER BY s.created_at ASC, s.id ASC`)
	if err != nil {
		return nil, fmt.Errorf("list agent sources: %w", err)
	}
	defer rows.Close()

	out := []domain.AgentSource{}
	for rows.Next() {
		src, err := scanAgentSource(rows)
		if err != nil {
			return nil, fmt.Errorf("scan agent source: %w", err)
		}
		out = append(out, src)
	}
	return out, rows.Err()
}

// ListAgentSourcesByCluster returns the kagent sources attached to one Kube
// Admin cluster.
func ListAgentSourcesByCluster(ctx context.Context, q DBTX, clusterID string) ([]domain.AgentSource, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+agentSourceColumns+` FROM agent_sources s
		WHERE s.cluster_id = ? ORDER BY s.created_at ASC, s.id ASC`, clusterID)
	if err != nil {
		return nil, fmt.Errorf("list cluster agent sources: %w", err)
	}
	defer rows.Close()
	out := []domain.AgentSource{}
	for rows.Next() {
		src, err := scanAgentSource(rows)
		if err != nil {
			return nil, fmt.Errorf("scan cluster agent source: %w", err)
		}
		out = append(out, src)
	}
	return out, rows.Err()
}

// GetAgentSource returns one source by id.
func GetAgentSource(ctx context.Context, q DBTX, id string) (domain.AgentSource, error) {
	row := q.QueryRowContext(ctx, `SELECT `+agentSourceColumns+` FROM agent_sources s WHERE s.id = ?`, id)
	src, err := scanAgentSource(row)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.AgentSource{}, ErrAgentSourceNotFound
	}
	return src, err
}

// GetAgentSourceByName returns one source by display name.
func GetAgentSourceByName(ctx context.Context, q DBTX, name string) (domain.AgentSource, error) {
	row := q.QueryRowContext(ctx, `SELECT `+agentSourceColumns+` FROM agent_sources s WHERE s.name = ?`, name)
	src, err := scanAgentSource(row)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.AgentSource{}, ErrAgentSourceNotFound
	}
	return src, err
}

// GetAgentSourceByNameInCluster returns a cluster-scoped source by name.
func GetAgentSourceByNameInCluster(ctx context.Context, q DBTX, clusterID, name string) (domain.AgentSource, error) {
	row := q.QueryRowContext(ctx, `SELECT `+agentSourceColumns+` FROM agent_sources s
		WHERE s.cluster_id = ? AND s.name = ?`, clusterID, name)
	src, err := scanAgentSource(row)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.AgentSource{}, ErrAgentSourceNotFound
	}
	return src, err
}

// ErrAgentSourceNotFound reports a missing source row.
var ErrAgentSourceNotFound = errors.New("agent source not found")

// CreateAgentSource inserts a source.
func CreateAgentSource(ctx context.Context, q DBTX, src domain.AgentSource) error {
	_, err := q.ExecContext(ctx, `INSERT INTO agent_sources (
		id, name, kind, cluster_id, namespace, controller_url, console_url, sync_interval, default_access_mode, enabled,
		status, status_detail, last_synced_at, created_by, created_at, updated_at
	) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		src.ID, src.Name, src.Kind, src.ClusterID, src.Namespace, src.ControllerURL, src.ConsoleURL, src.SyncInterval, src.DefaultAccessMode,
		boolToInt(src.Enabled), src.Status, src.StatusDetail, nullableMS(src.LastSyncedAt),
		nullableSourceString(src.CreatedBy), domain.MS(src.CreatedAt), domain.MS(src.UpdatedAt),
	)
	if err != nil {
		return fmt.Errorf("insert agent source: %w", err)
	}
	return nil
}

// UpdateAgentSource rewrites the mutable source fields.
func UpdateAgentSource(ctx context.Context, q DBTX, src domain.AgentSource) error {
	res, err := q.ExecContext(ctx, `UPDATE agent_sources SET
		name = ?, namespace = ?, controller_url = ?, console_url = ?, sync_interval = ?, default_access_mode = ?, enabled = ?,
		status = ?, status_detail = ?, last_synced_at = ?, updated_at = ?
		WHERE id = ?`,
		src.Name, src.Namespace, src.ControllerURL, src.ConsoleURL, src.SyncInterval, src.DefaultAccessMode, boolToInt(src.Enabled),
		src.Status, src.StatusDetail, nullableMS(src.LastSyncedAt), domain.MS(src.UpdatedAt), src.ID,
	)
	if err != nil {
		return fmt.Errorf("update agent source: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrAgentSourceNotFound
	}
	return nil
}

// UpdateAgentSourceSyncState writes only the sync-owned columns. A running sync
// must never rewrite name/namespace/controller_url/enabled: an admin PATCH
// accepted during the run would otherwise be silently reverted.
func UpdateAgentSourceSyncState(ctx context.Context, q DBTX, id, status, detail string, syncedAt, updatedAt time.Time) error {
	res, err := q.ExecContext(ctx, `UPDATE agent_sources SET
		status = ?, status_detail = ?, last_synced_at = ?, updated_at = ?
		WHERE id = ?`,
		status, detail, domain.MS(syncedAt), domain.MS(updatedAt), id,
	)
	if err != nil {
		return fmt.Errorf("update agent source sync state: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrAgentSourceNotFound
	}
	return nil
}

// DeleteAgentSource removes one source.
func DeleteAgentSource(ctx context.Context, q DBTX, id string) error {
	res, err := q.ExecContext(ctx, `DELETE FROM agent_sources WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("delete agent source: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrAgentSourceNotFound
	}
	return nil
}

// DueAgentSources returns enabled sources whose next sync is due at nowMS.
// A source that never synced is always due.
func DueAgentSources(ctx context.Context, q DBTX, nowMS int64) ([]domain.AgentSource, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+agentSourceColumns+` FROM agent_sources s
		WHERE s.enabled = 1
		  AND (s.last_synced_at IS NULL OR s.last_synced_at + s.sync_interval * 1000 <= ?)
		ORDER BY s.last_synced_at IS NULL DESC, s.last_synced_at ASC`, nowMS)
	if err != nil {
		return nil, fmt.Errorf("list due agent sources: %w", err)
	}
	defer rows.Close()

	out := []domain.AgentSource{}
	for rows.Next() {
		src, err := scanAgentSource(rows)
		if err != nil {
			return nil, fmt.Errorf("scan due agent source: %w", err)
		}
		out = append(out, src)
	}
	return out, rows.Err()
}

// ClearAgentSourceLinks unlinks every agent of a source without deleting the
// agents (their conversations and ACLs stay intact).
func ClearAgentSourceLinks(ctx context.Context, q DBTX, sourceID string, now time.Time) (int64, error) {
	res, err := q.ExecContext(ctx, `UPDATE agents SET
		source_id = NULL, source_ref = '', source_state = '', source_meta = '', updated_at = ?
		WHERE source_id = ?`, domain.MS(now), sourceID)
	if err != nil {
		return 0, fmt.Errorf("clear agent source links: %w", err)
	}
	n, _ := res.RowsAffected()
	return n, nil
}

func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func nullableMS(t *time.Time) any {
	if t == nil || t.IsZero() {
		return nil
	}
	return domain.MS(*t)
}

func nullableSourceString(v string) any {
	if v == "" {
		return nil
	}
	return v
}
