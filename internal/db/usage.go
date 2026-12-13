package db

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
)

const usageEventColumns = `id, user_id, agent_id, conversation_id, turn_id, source, input_tokens, output_tokens, total_tokens, usage_source, tools_json, trace_id, created_at`

// UsageQuery filters usage_events rows. Zero values mean "no filter". The
// keyset fields implement the /api/usage/events cursor.
type UsageQuery struct {
	UserID          string
	AgentID         string
	FromMS          int64
	ToMS            int64
	BeforeCreatedMS int64
	BeforeID        string
	Limit           int
}

// UsageTotals is the top-level usage summary.
type UsageTotals struct {
	Turns         int64
	InputTokens   int64
	OutputTokens  int64
	TotalTokens   int64
	ReportedTurns int64
}

// AgentUsageRow is one by-agent aggregate.
type AgentUsageRow struct {
	AgentID     string
	AgentName   string
	Turns       int64
	TotalTokens int64
}

// UserUsageRow is one by-user aggregate.
type UserUsageRow struct {
	UserID      string
	UserName    string
	Turns       int64
	TotalTokens int64
}

func scanUsageEvent(sc interface{ Scan(...any) error }) (domain.UsageEvent, error) {
	var (
		u         domain.UsageEvent
		createdAt int64
	)
	if err := sc.Scan(
		&u.ID, &u.UserID, &u.AgentID, &u.ConversationID, &u.TurnID, &u.Source,
		&u.InputTokens, &u.OutputTokens, &u.TotalTokens, &u.UsageSource,
		&u.ToolsJSON, &u.TraceID, &createdAt,
	); err != nil {
		return domain.UsageEvent{}, err
	}
	u.CreatedAt = domain.Time(createdAt)
	return u, nil
}

// InsertUsageEvent appends one per-turn usage report.
func InsertUsageEvent(ctx context.Context, sqlDB *sql.DB, u domain.UsageEvent) error {
	if u.Source == "" {
		u.Source = domain.SourceWeb
	}
	if u.UsageSource == "" {
		u.UsageSource = domain.UsageSourceUnknown
	}
	if u.ToolsJSON == "" {
		u.ToolsJSON = "[]"
	}
	if u.CreatedAt.IsZero() {
		u.CreatedAt = domain.Now()
	}
	_, err := sqlDB.ExecContext(ctx, `INSERT INTO usage_events
		(id, user_id, agent_id, conversation_id, turn_id, source, input_tokens, output_tokens, total_tokens, usage_source, tools_json, trace_id, created_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		u.ID, u.UserID, u.AgentID, u.ConversationID, u.TurnID, u.Source,
		u.InputTokens, u.OutputTokens, u.TotalTokens, u.UsageSource,
		u.ToolsJSON, u.TraceID, domain.MS(u.CreatedAt),
	)
	if err != nil {
		return fmt.Errorf("insert usage event: %w", err)
	}
	return nil
}

func usageWhere(q UsageQuery) (string, []any) {
	var (
		clauses []string
		args    []any
	)
	if q.UserID != "" {
		clauses = append(clauses, "ue.user_id = ?")
		args = append(args, q.UserID)
	}
	if q.AgentID != "" {
		clauses = append(clauses, "ue.agent_id = ?")
		args = append(args, q.AgentID)
	}
	if q.FromMS > 0 {
		clauses = append(clauses, "ue.created_at >= ?")
		args = append(args, q.FromMS)
	}
	if q.ToMS > 0 {
		clauses = append(clauses, "ue.created_at <= ?")
		args = append(args, q.ToMS)
	}
	if q.BeforeCreatedMS > 0 {
		clauses = append(clauses, "(ue.created_at < ? OR (ue.created_at = ? AND ue.id < ?))")
		args = append(args, q.BeforeCreatedMS, q.BeforeCreatedMS, q.BeforeID)
	}
	if len(clauses) == 0 {
		return "", args
	}
	return " WHERE " + strings.Join(clauses, " AND "), args
}

// SumUsage aggregates token usage for the given filter.
func SumUsage(ctx context.Context, sqlDB *sql.DB, q UsageQuery) (UsageTotals, error) {
	where, args := usageWhere(q)
	var t UsageTotals
	err := sqlDB.QueryRowContext(ctx, `SELECT
			COUNT(*),
			COALESCE(SUM(ue.input_tokens), 0)::BIGINT,
			COALESCE(SUM(ue.output_tokens), 0)::BIGINT,
			COALESCE(SUM(ue.total_tokens), 0)::BIGINT,
			COALESCE(SUM(CASE WHEN ue.usage_source = 'reported' THEN 1 ELSE 0 END), 0)::BIGINT
		FROM usage_events ue`+where, args...).Scan(
		&t.Turns, &t.InputTokens, &t.OutputTokens, &t.TotalTokens, &t.ReportedTurns,
	)
	if err != nil {
		return UsageTotals{}, fmt.Errorf("sum usage: %w", err)
	}
	return t, nil
}

// TokenTotals is a lean token-only aggregate.
type TokenTotals struct {
	InputTokens  int64
	OutputTokens int64
	TotalTokens  int64
}

// TaskUsagePrior sums the usage already recorded for the earlier turns of one
// A2A task, excluding excludeTurnID. kagent's token-usage extension reports a
// task-lifetime cumulative total, so a resumed turn subtracts these counts
// before the message, usage row and OTLP export are written. The task id is
// agent-generated, so the lookup is scoped by agent rather than by conversation
// or user: a task can be resumed from another conversation, and a Lark group
// chat can continue it as a different member.
//
// The join is intentionally lossy: turns rows cascade when a conversation,
// user or agent is deleted while usage_events rows survive, so a task resumed
// after such a delete loses its prior baseline and is recorded as if it were
// new. Adding task_id to usage_events would make the aggregate independent of
// turn retention; that is a schema change this fix deliberately avoids.
func TaskUsagePrior(ctx context.Context, sqlDB *sql.DB, agentID, taskID, excludeTurnID string) (TokenTotals, error) {
	var t TokenTotals
	taskID = strings.TrimSpace(taskID)
	if taskID == "" {
		return t, nil
	}
	err := sqlDB.QueryRowContext(ctx, `SELECT
			COALESCE(SUM(ue.input_tokens), 0),
			COALESCE(SUM(ue.output_tokens), 0),
			COALESCE(SUM(ue.total_tokens), 0)
		FROM usage_events ue
		JOIN turns t ON t.id = ue.turn_id
		WHERE t.task_id = ? AND t.agent_id = ? AND ue.turn_id <> ?`,
		taskID, agentID, excludeTurnID).Scan(
		&t.InputTokens, &t.OutputTokens, &t.TotalTokens,
	)
	if err != nil {
		return TokenTotals{}, fmt.Errorf("task usage prior: %w", err)
	}
	return t, nil
}

// UsageByAgent aggregates usage per agent, with the joined agent name.
func UsageByAgent(ctx context.Context, sqlDB *sql.DB, q UsageQuery) ([]AgentUsageRow, error) {
	where, args := usageWhere(q)
	rows, err := sqlDB.QueryContext(ctx, `SELECT
			COALESCE(ue.agent_id, ''),
			COALESCE(a.name, ''),
			COUNT(*),
			COALESCE(SUM(ue.total_tokens), 0)::BIGINT
		FROM usage_events ue
		LEFT JOIN agents a ON a.id = ue.agent_id`+where+`
		GROUP BY ue.agent_id, a.name
		ORDER BY COUNT(*) DESC, ue.agent_id
		LIMIT 100`, args...)
	if err != nil {
		return nil, fmt.Errorf("usage by agent: %w", err)
	}
	defer rows.Close()
	var out []AgentUsageRow
	for rows.Next() {
		var r AgentUsageRow
		if err := rows.Scan(&r.AgentID, &r.AgentName, &r.Turns, &r.TotalTokens); err != nil {
			return nil, fmt.Errorf("scan usage by agent: %w", err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// UsageByUser aggregates usage per user, with the joined user name.
func UsageByUser(ctx context.Context, sqlDB *sql.DB, q UsageQuery) ([]UserUsageRow, error) {
	where, args := usageWhere(q)
	rows, err := sqlDB.QueryContext(ctx, `SELECT
			COALESCE(ue.user_id, ''),
			COALESCE(u.name, ''),
			COUNT(*),
			COALESCE(SUM(ue.total_tokens), 0)::BIGINT
		FROM usage_events ue
		LEFT JOIN users u ON u.id = ue.user_id`+where+`
		GROUP BY ue.user_id, u.name
		ORDER BY COUNT(*) DESC, ue.user_id
		LIMIT 100`, args...)
	if err != nil {
		return nil, fmt.Errorf("usage by user: %w", err)
	}
	defer rows.Close()
	var out []UserUsageRow
	for rows.Next() {
		var r UserUsageRow
		if err := rows.Scan(&r.UserID, &r.UserName, &r.Turns, &r.TotalTokens); err != nil {
			return nil, fmt.Errorf("scan usage by user: %w", err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// UserNamesByIDs returns the display name of each requested user id.
func UserNamesByIDs(ctx context.Context, q DBTX, ids []string) (map[string]string, error) {
	return namesByIDs(ctx, q, "users", ids, "user")
}

// AgentNamesByIDs returns the display name of each requested agent id.
func AgentNamesByIDs(ctx context.Context, q DBTX, ids []string) (map[string]string, error) {
	return namesByIDs(ctx, q, "agents", ids, "agent")
}

// namesByIDs reads id -> name from one of the name-carrying tables. The table
// name comes from this package, never from user input.
func namesByIDs(ctx context.Context, q DBTX, table string, ids []string, label string) (map[string]string, error) {
	out := make(map[string]string)
	unique := uniqueNonEmpty(ids)
	if len(unique) == 0 {
		return out, nil
	}
	placeholders := make([]string, len(unique))
	args := make([]any, len(unique))
	for i, id := range unique {
		placeholders[i] = "?"
		args[i] = id
	}
	rows, err := q.QueryContext(ctx, `SELECT id, name FROM `+table+` WHERE id IN (`+
		strings.Join(placeholders, ",")+`)`, args...)
	if err != nil {
		return nil, fmt.Errorf("list %s names: %w", label, err)
	}
	defer rows.Close()
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, fmt.Errorf("scan %s name: %w", label, err)
		}
		out[id] = name
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list %s names: %w", label, err)
	}
	return out, nil
}

// ListUsageEvents returns usage rows newest first.
func ListUsageEvents(ctx context.Context, sqlDB *sql.DB, q UsageQuery) ([]domain.UsageEvent, error) {
	limit := q.Limit
	if limit <= 0 {
		limit = 100
	}
	if limit > 500 {
		limit = 500
	}
	where, args := usageWhere(q)
	args = append(args, limit)
	rows, err := sqlDB.QueryContext(ctx,
		`SELECT `+usageEventColumns+` FROM usage_events ue`+where+` ORDER BY ue.created_at DESC, ue.id DESC LIMIT ?`, args...)
	if err != nil {
		return nil, fmt.Errorf("list usage events: %w", err)
	}
	defer rows.Close()
	var out []domain.UsageEvent
	for rows.Next() {
		u, err := scanUsageEvent(rows)
		if err != nil {
			return nil, fmt.Errorf("scan usage event: %w", err)
		}
		out = append(out, u)
	}
	return out, rows.Err()
}
