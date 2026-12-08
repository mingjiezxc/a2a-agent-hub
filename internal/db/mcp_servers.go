package db

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
)

const mcpServerColumns = `id, agent_id, name, url, headers_enc, enabled, tools_json, tools_refreshed_at, created_at, updated_at`

type mcpServerScanner interface {
	Scan(dest ...any) error
}

func scanMCPServer(sc mcpServerScanner) (domain.MCPServer, error) {
	var (
		s           domain.MCPServer
		enabled     int
		refreshedAt sql.NullInt64
		createdAt   int64
		updatedAt   int64
	)
	if err := sc.Scan(
		&s.ID, &s.AgentID, &s.Name, &s.URL, &s.HeadersEnc,
		&enabled, &s.ToolsJSON, &refreshedAt, &createdAt, &updatedAt,
	); err != nil {
		return domain.MCPServer{}, err
	}
	s.Enabled = enabled != 0
	if refreshedAt.Valid {
		v := domain.Time(refreshedAt.Int64)
		s.ToolsRefreshedAt = &v
	}
	s.CreatedAt = domain.Time(createdAt)
	s.UpdatedAt = domain.Time(updatedAt)
	return s, nil
}

// InsertMCPServer links an upstream MCP server to an agent.
func InsertMCPServer(ctx context.Context, sqlDB *sql.DB, s domain.MCPServer) error {
	_, err := sqlDB.ExecContext(ctx, `INSERT INTO mcp_servers
		(id, agent_id, name, url, headers_enc, enabled, tools_json, tools_refreshed_at, created_at, updated_at)
		VALUES (?,?,?,?,?,?,?,?,?,?)`,
		s.ID, s.AgentID, s.Name, s.URL, s.HeadersEnc, mcpBoolInt(s.Enabled), s.ToolsJSON,
		nullableMCPServerTime(s.ToolsRefreshedAt), domain.MS(s.CreatedAt), domain.MS(s.UpdatedAt),
	)
	if err != nil {
		return fmt.Errorf("insert mcp server: %w", err)
	}
	return nil
}

// GetMCPServer returns one upstream MCP server.
func GetMCPServer(ctx context.Context, sqlDB *sql.DB, id string) (domain.MCPServer, error) {
	row := sqlDB.QueryRowContext(ctx, `SELECT `+mcpServerColumns+` FROM mcp_servers WHERE id = ?`, id)
	return scanMCPServer(row)
}

// ListMCPServersByAgent returns all servers linked to an agent.
func ListMCPServersByAgent(ctx context.Context, sqlDB *sql.DB, agentID string) ([]domain.MCPServer, error) {
	rows, err := sqlDB.QueryContext(ctx, `SELECT `+mcpServerColumns+` FROM mcp_servers WHERE agent_id = ? ORDER BY name`, agentID)
	if err != nil {
		return nil, fmt.Errorf("list mcp servers: %w", err)
	}
	defer rows.Close()
	return collectMCPServers(rows)
}

// ListEnabledMCPServersByAgents returns enabled servers for the given agents.
// An empty agentIDs slice means every agent (matching the "all agents" token
// allowlist convention).
func ListEnabledMCPServersByAgents(ctx context.Context, sqlDB *sql.DB, agentIDs []string) ([]domain.MCPServer, error) {
	query := `SELECT ` + mcpServerColumns + ` FROM mcp_servers WHERE enabled = 1`
	args := make([]any, 0, len(agentIDs))
	if len(agentIDs) > 0 {
		placeholders := make([]string, len(agentIDs))
		for i, id := range agentIDs {
			placeholders[i] = "?"
			args = append(args, id)
		}
		query += ` AND agent_id IN (` + strings.Join(placeholders, ",") + `)`
	}
	query += ` ORDER BY agent_id, name`
	rows, err := sqlDB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list enabled mcp servers: %w", err)
	}
	defer rows.Close()
	return collectMCPServers(rows)
}

func collectMCPServers(rows *sql.Rows) ([]domain.MCPServer, error) {
	var out []domain.MCPServer
	for rows.Next() {
		s, err := scanMCPServer(rows)
		if err != nil {
			return nil, fmt.Errorf("scan mcp server: %w", err)
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// UpdateMCPServer updates the mutable fields of an upstream MCP server.
func UpdateMCPServer(ctx context.Context, sqlDB *sql.DB, s domain.MCPServer) error {
	_, err := sqlDB.ExecContext(ctx, `UPDATE mcp_servers
		SET name = ?, url = ?, headers_enc = ?, enabled = ?, updated_at = ?
		WHERE id = ?`,
		s.Name, s.URL, s.HeadersEnc, mcpBoolInt(s.Enabled), domain.MS(s.UpdatedAt), s.ID,
	)
	if err != nil {
		return fmt.Errorf("update mcp server: %w", err)
	}
	return nil
}

// UpdateMCPServerTools persists the refreshed tool catalogue.
func UpdateMCPServerTools(ctx context.Context, sqlDB *sql.DB, id, toolsJSON string, refreshedAt time.Time) error {
	_, err := sqlDB.ExecContext(ctx, `UPDATE mcp_servers
		SET tools_json = ?, tools_refreshed_at = ?, updated_at = ?
		WHERE id = ?`, toolsJSON, domain.MS(refreshedAt), domain.MS(refreshedAt), id)
	if err != nil {
		return fmt.Errorf("update mcp server tools: %w", err)
	}
	return nil
}

// DeleteMCPServer removes one upstream MCP server.
func DeleteMCPServer(ctx context.Context, sqlDB *sql.DB, id string) (bool, error) {
	res, err := sqlDB.ExecContext(ctx, `DELETE FROM mcp_servers WHERE id = ?`, id)
	if err != nil {
		return false, fmt.Errorf("delete mcp server: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("delete mcp server rows: %w", err)
	}
	return n > 0, nil
}

func nullableMCPServerTime(t *time.Time) sql.NullInt64 {
	if t == nil || t.IsZero() {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: t.UnixMilli(), Valid: true}
}

func mcpBoolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}
