package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
)

const agentgatewaySourceColumns = `s.id, s.name, s.cluster_id, s.namespace, s.gateway_name, s.gateway_class,
	s.enabled, s.status, s.status_detail, s.last_synced_at,
	COALESCE(s.created_by, ''), s.created_at, s.updated_at`

// ErrAgentgatewaySourceNotFound reports a missing agentgateway association.
var ErrAgentgatewaySourceNotFound = errors.New("agentgateway source not found")

func scanAgentgatewaySource(row rowScanner) (domain.AgentgatewaySource, error) {
	var (
		src          domain.AgentgatewaySource
		enabled      int
		lastSyncedAt sql.NullInt64
		createdAt    int64
		updatedAt    int64
	)
	if err := row.Scan(&src.ID, &src.Name, &src.ClusterID, &src.Namespace, &src.GatewayName, &src.GatewayClass,
		&enabled, &src.Status, &src.StatusDetail, &lastSyncedAt,
		&src.CreatedBy, &createdAt, &updatedAt); err != nil {
		return domain.AgentgatewaySource{}, err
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

// ListAgentgatewaySources returns every associated agentgateway gateway.
func ListAgentgatewaySources(ctx context.Context, q DBTX) ([]domain.AgentgatewaySource, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+agentgatewaySourceColumns+`
		FROM agentgateway_sources s ORDER BY s.created_at ASC, s.id ASC`)
	if err != nil {
		return nil, fmt.Errorf("list agentgateway sources: %w", err)
	}
	defer rows.Close()
	out := []domain.AgentgatewaySource{}
	for rows.Next() {
		src, err := scanAgentgatewaySource(rows)
		if err != nil {
			return nil, fmt.Errorf("scan agentgateway source: %w", err)
		}
		out = append(out, src)
	}
	return out, rows.Err()
}

// ListAgentgatewaySourcesByCluster returns the gateways associated with one
// Kube Admin cluster.
func ListAgentgatewaySourcesByCluster(ctx context.Context, q DBTX, clusterID string) ([]domain.AgentgatewaySource, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+agentgatewaySourceColumns+`
		FROM agentgateway_sources s WHERE s.cluster_id = ? ORDER BY s.created_at ASC, s.id ASC`, clusterID)
	if err != nil {
		return nil, fmt.Errorf("list cluster agentgateway sources: %w", err)
	}
	defer rows.Close()
	out := []domain.AgentgatewaySource{}
	for rows.Next() {
		src, err := scanAgentgatewaySource(rows)
		if err != nil {
			return nil, fmt.Errorf("scan cluster agentgateway source: %w", err)
		}
		out = append(out, src)
	}
	return out, rows.Err()
}

// GetAgentgatewaySource returns one association by id.
func GetAgentgatewaySource(ctx context.Context, q DBTX, id string) (domain.AgentgatewaySource, error) {
	row := q.QueryRowContext(ctx, `SELECT `+agentgatewaySourceColumns+`
		FROM agentgateway_sources s WHERE s.id = ?`, id)
	src, err := scanAgentgatewaySource(row)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.AgentgatewaySource{}, ErrAgentgatewaySourceNotFound
	}
	return src, err
}

// GetAgentgatewaySourceByName returns one association by display name.
func GetAgentgatewaySourceByName(ctx context.Context, q DBTX, name string) (domain.AgentgatewaySource, error) {
	row := q.QueryRowContext(ctx, `SELECT `+agentgatewaySourceColumns+`
		FROM agentgateway_sources s WHERE s.name = ?`, name)
	src, err := scanAgentgatewaySource(row)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.AgentgatewaySource{}, ErrAgentgatewaySourceNotFound
	}
	return src, err
}

// GetAgentgatewaySourceByNameInCluster returns a cluster-scoped gateway
// association by display name.
func GetAgentgatewaySourceByNameInCluster(ctx context.Context, q DBTX, clusterID, name string) (domain.AgentgatewaySource, error) {
	row := q.QueryRowContext(ctx, `SELECT `+agentgatewaySourceColumns+`
		FROM agentgateway_sources s WHERE s.cluster_id = ? AND s.name = ?`, clusterID, name)
	src, err := scanAgentgatewaySource(row)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.AgentgatewaySource{}, ErrAgentgatewaySourceNotFound
	}
	return src, err
}

// CreateAgentgatewaySource inserts an association.
func CreateAgentgatewaySource(ctx context.Context, q DBTX, src domain.AgentgatewaySource) error {
	_, err := q.ExecContext(ctx, `INSERT INTO agentgateway_sources (
		id, name, cluster_id, namespace, gateway_name, gateway_class, enabled,
		status, status_detail, last_synced_at, created_by, created_at, updated_at
	) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		src.ID, src.Name, src.ClusterID, src.Namespace, src.GatewayName, src.GatewayClass, boolToInt(src.Enabled),
		src.Status, src.StatusDetail, nullableMS(src.LastSyncedAt),
		nullableSourceString(src.CreatedBy), domain.MS(src.CreatedAt), domain.MS(src.UpdatedAt),
	)
	if err != nil {
		return fmt.Errorf("insert agentgateway source: %w", err)
	}
	return nil
}

// UpdateAgentgatewaySource rewrites mutable association fields.
func UpdateAgentgatewaySource(ctx context.Context, q DBTX, src domain.AgentgatewaySource) error {
	res, err := q.ExecContext(ctx, `UPDATE agentgateway_sources SET
		name = ?, gateway_class = ?, enabled = ?, status = ?, status_detail = ?,
		last_synced_at = ?, updated_at = ?
		WHERE id = ?`,
		src.Name, src.GatewayClass, boolToInt(src.Enabled), src.Status, src.StatusDetail,
		nullableMS(src.LastSyncedAt), domain.MS(src.UpdatedAt), src.ID,
	)
	if err != nil {
		return fmt.Errorf("update agentgateway source: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrAgentgatewaySourceNotFound
	}
	return nil
}

// UpdateAgentgatewaySourceStatus writes only the health fields.
func UpdateAgentgatewaySourceStatus(ctx context.Context, q DBTX, id, status, detail string, syncedAt time.Time) error {
	res, err := q.ExecContext(ctx, `UPDATE agentgateway_sources SET
		status = ?, status_detail = ?, last_synced_at = ?, updated_at = ?
		WHERE id = ?`,
		status, detail, domain.MS(syncedAt), domain.MS(syncedAt), id,
	)
	if err != nil {
		return fmt.Errorf("update agentgateway source status: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrAgentgatewaySourceNotFound
	}
	return nil
}

// DeleteAgentgatewaySource removes one association.
func DeleteAgentgatewaySource(ctx context.Context, q DBTX, id string) error {
	res, err := q.ExecContext(ctx, `DELETE FROM agentgateway_sources WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("delete agentgateway source: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrAgentgatewaySourceNotFound
	}
	return nil
}
