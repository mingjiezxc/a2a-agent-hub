package db

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
)

const toolCallColumns = `id, user_id, agent_id, conversation_id, turn_id, source, tool_name, status, duration_ms, trace_id, detail_json, created_at`

// ToolCallQuery filters tool_calls rows. Zero values mean "no filter". The
// keyset fields implement the /api/usage/events cursor.
type ToolCallQuery struct {
	UserID          string
	AgentID         string
	ToolName        string
	Status          string
	FromMS          int64
	ToMS            int64
	BeforeCreatedMS int64
	BeforeID        string
	Limit           int
}

// ToolNameCount is one row of the by-tool aggregate.
type ToolNameCount struct {
	Tool  string
	Calls int64
}

func scanToolCall(sc interface{ Scan(...any) error }) (domain.ToolCall, error) {
	var (
		c         domain.ToolCall
		createdAt int64
	)
	if err := sc.Scan(
		&c.ID, &c.UserID, &c.AgentID, &c.ConversationID, &c.TurnID,
		&c.Source, &c.ToolName, &c.Status, &c.DurationMS, &c.TraceID,
		&c.DetailJSON, &createdAt,
	); err != nil {
		return domain.ToolCall{}, err
	}
	c.CreatedAt = domain.Time(createdAt)
	return c, nil
}

// InsertToolCall appends one observed tool invocation.
func InsertToolCall(ctx context.Context, sqlDB *sql.DB, c domain.ToolCall) error {
	if c.Source == "" {
		c.Source = domain.SourceMCP
	}
	if c.Status == "" {
		c.Status = "ok"
	}
	if c.CreatedAt.IsZero() {
		c.CreatedAt = domain.Now()
	}
	_, err := sqlDB.ExecContext(ctx, `INSERT INTO tool_calls
		(id, user_id, agent_id, conversation_id, turn_id, source, tool_name, status, duration_ms, trace_id, detail_json, created_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?)`,
		c.ID, c.UserID, c.AgentID, c.ConversationID, c.TurnID, c.Source, c.ToolName,
		c.Status, c.DurationMS, c.TraceID, c.DetailJSON, domain.MS(c.CreatedAt),
	)
	if err != nil {
		return fmt.Errorf("insert tool call: %w", err)
	}
	return nil
}

func toolCallWhere(q ToolCallQuery) (string, []any) {
	var (
		clauses []string
		args    []any
	)
	if q.UserID != "" {
		clauses = append(clauses, "user_id = ?")
		args = append(args, q.UserID)
	}
	if q.AgentID != "" {
		clauses = append(clauses, "agent_id = ?")
		args = append(args, q.AgentID)
	}
	if q.ToolName != "" {
		clauses = append(clauses, "tool_name = ?")
		args = append(args, q.ToolName)
	}
	if q.Status != "" {
		clauses = append(clauses, "status = ?")
		args = append(args, q.Status)
	}
	if q.FromMS > 0 {
		clauses = append(clauses, "created_at >= ?")
		args = append(args, q.FromMS)
	}
	if q.ToMS > 0 {
		clauses = append(clauses, "created_at <= ?")
		args = append(args, q.ToMS)
	}
	if q.BeforeCreatedMS > 0 {
		clauses = append(clauses, "(created_at < ? OR (created_at = ? AND id < ?))")
		args = append(args, q.BeforeCreatedMS, q.BeforeCreatedMS, q.BeforeID)
	}
	if len(clauses) == 0 {
		return "", args
	}
	return " WHERE " + strings.Join(clauses, " AND "), args
}

// ListToolCalls returns tool calls newest first.
func ListToolCalls(ctx context.Context, sqlDB *sql.DB, q ToolCallQuery) ([]domain.ToolCall, error) {
	limit := q.Limit
	if limit <= 0 {
		limit = 100
	}
	if limit > 500 {
		limit = 500
	}
	where, args := toolCallWhere(q)
	args = append(args, limit)
	rows, err := sqlDB.QueryContext(ctx,
		`SELECT `+toolCallColumns+` FROM tool_calls`+where+` ORDER BY created_at DESC, id DESC LIMIT ?`, args...)
	if err != nil {
		return nil, fmt.Errorf("list tool calls: %w", err)
	}
	defer rows.Close()
	var out []domain.ToolCall
	for rows.Next() {
		c, err := scanToolCall(rows)
		if err != nil {
			return nil, fmt.Errorf("scan tool call: %w", err)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// CountToolCalls counts matching tool calls.
func CountToolCalls(ctx context.Context, sqlDB *sql.DB, q ToolCallQuery) (int64, error) {
	where, args := toolCallWhere(q)
	var n int64
	if err := sqlDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM tool_calls`+where, args...).Scan(&n); err != nil {
		return 0, fmt.Errorf("count tool calls: %w", err)
	}
	return n, nil
}

// ToolCallCountsByTool groups tool calls by tool name, busiest first.
func ToolCallCountsByTool(ctx context.Context, sqlDB *sql.DB, q ToolCallQuery) ([]ToolNameCount, error) {
	where, args := toolCallWhere(q)
	rows, err := sqlDB.QueryContext(ctx,
		`SELECT tool_name, COUNT(*) AS calls FROM tool_calls`+where+
			` GROUP BY tool_name ORDER BY calls DESC, tool_name LIMIT 100`, args...)
	if err != nil {
		return nil, fmt.Errorf("tool calls by tool: %w", err)
	}
	defer rows.Close()
	var out []ToolNameCount
	for rows.Next() {
		var r ToolNameCount
		if err := rows.Scan(&r.Tool, &r.Calls); err != nil {
			return nil, fmt.Errorf("scan tool calls by tool: %w", err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ToolCallCountsByAgent groups tool calls by agent.
func ToolCallCountsByAgent(ctx context.Context, sqlDB *sql.DB, q ToolCallQuery) (map[string]int64, error) {
	where, args := toolCallWhere(q)
	rows, err := sqlDB.QueryContext(ctx,
		`SELECT COALESCE(agent_id, ''), COUNT(*) FROM tool_calls`+where+` GROUP BY agent_id`, args...)
	if err != nil {
		return nil, fmt.Errorf("tool calls by agent: %w", err)
	}
	defer rows.Close()
	out := make(map[string]int64)
	for rows.Next() {
		var (
			agentID string
			calls   int64
		)
		if err := rows.Scan(&agentID, &calls); err != nil {
			return nil, fmt.Errorf("scan tool calls by agent: %w", err)
		}
		out[agentID] = calls
	}
	return out, rows.Err()
}
