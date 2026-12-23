package chat

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/mingjiezxc/a2a-agent-hub/internal/apperr"
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
)

// ErrNotFound is returned when a conversation or turn does not exist.
var ErrNotFound = apperr.NotFound("会话不存在")

const conversationColumns = `c.id, c.user_id, c.agent_id, c.title, c.source, c.lark_app_id,
	c.lark_chat_id, c.lark_thread_id, c.context_id, c.task_id, c.state, c.created_at, c.updated_at`

type repo struct {
	db *sql.DB
}

// conversationRow is a conversation joined with its agent name and last message.
type conversationRow struct {
	domain.Conversation
	AgentName   string
	LastMessage string
}

func (r *repo) createConversation(ctx context.Context, c domain.Conversation) error {
	_, err := r.db.ExecContext(ctx, `INSERT INTO conversations
		(id, user_id, agent_id, title, source, lark_app_id, lark_chat_id, lark_thread_id,
		 context_id, task_id, state, created_at, updated_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		c.ID, c.UserID, c.AgentID, c.Title, c.Source, nullableString(c.LarkAppID),
		c.LarkChatID, c.LarkThreadID, c.ContextID, c.TaskID, c.State,
		domain.MS(c.CreatedAt), domain.MS(c.UpdatedAt))
	if err != nil {
		return fmt.Errorf("insert conversation: %w", err)
	}
	return nil
}

func (r *repo) getConversation(ctx context.Context, id string) (*conversationRow, error) {
	row := r.db.QueryRowContext(ctx, `SELECT `+conversationColumns+`,
		COALESCE(a.name, '') AS agent_name,
		COALESCE((SELECT m.content FROM messages m WHERE m.conversation_id = c.id
			ORDER BY m.created_at DESC, m.id DESC LIMIT 1), '') AS last_message
		FROM conversations c LEFT JOIN agents a ON a.id = c.agent_id
		WHERE c.id = ?`, id)
	out, err := scanConversation(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (r *repo) listConversations(ctx context.Context, userID, agentID string) ([]conversationRow, error) {
	query := `SELECT ` + conversationColumns + `,
		COALESCE(a.name, '') AS agent_name,
		COALESCE((SELECT m.content FROM messages m WHERE m.conversation_id = c.id
			ORDER BY m.created_at DESC, m.id DESC LIMIT 1), '') AS last_message
		FROM conversations c LEFT JOIN agents a ON a.id = c.agent_id
		WHERE c.user_id = ?`
	args := []any{userID}
	if strings.TrimSpace(agentID) != "" {
		query += ` AND c.agent_id = ?`
		args = append(args, agentID)
	}
	query += ` ORDER BY c.updated_at DESC, c.id DESC`
	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list conversations: %w", err)
	}
	defer rows.Close()
	var out []conversationRow
	for rows.Next() {
		row, err := scanConversation(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *row)
	}
	return out, rows.Err()
}

// findLarkConversation returns the newest conversation for a Lark chat, with an
// optional thread filter.
func (r *repo) findLarkConversation(ctx context.Context, userID, appID, chatID, threadID string) (*conversationRow, error) {
	query := `SELECT ` + conversationColumns + `,
		COALESCE(a.name, '') AS agent_name,
		COALESCE((SELECT m.content FROM messages m WHERE m.conversation_id = c.id
			ORDER BY m.created_at DESC, m.id DESC LIMIT 1), '') AS last_message
		FROM conversations c LEFT JOIN agents a ON a.id = c.agent_id
		WHERE c.lark_app_id = ? AND c.lark_chat_id = ?`
	args := []any{appID, chatID}
	if strings.TrimSpace(userID) != "" {
		query += ` AND c.user_id = ?`
		args = append(args, userID)
	}
	if strings.TrimSpace(threadID) != "" {
		query += ` AND c.lark_thread_id = ?`
		args = append(args, threadID)
	}
	query += ` ORDER BY c.updated_at DESC, c.id DESC LIMIT 1`
	row, err := scanConversation(r.db.QueryRowContext(ctx, query, args...))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return row, nil
}

// findLatestBySource returns the newest conversation for a (user, agent, source).
func (r *repo) findLatestBySource(ctx context.Context, userID, agentID, source string) (*conversationRow, error) {
	row, err := scanConversation(r.db.QueryRowContext(ctx, `SELECT `+conversationColumns+`,
		COALESCE(a.name, '') AS agent_name,
		COALESCE((SELECT m.content FROM messages m WHERE m.conversation_id = c.id
			ORDER BY m.created_at DESC, m.id DESC LIMIT 1), '') AS last_message
		FROM conversations c LEFT JOIN agents a ON a.id = c.agent_id
		WHERE c.user_id = ? AND c.agent_id = ? AND c.source = ?
		ORDER BY c.updated_at DESC, c.id DESC LIMIT 1`, userID, agentID, source))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return row, nil
}

func (r *repo) updateConversation(ctx context.Context, c domain.Conversation) error {
	res, err := r.db.ExecContext(ctx, `UPDATE conversations SET
		title = ?, context_id = ?, task_id = ?, state = ?, updated_at = ?
		WHERE id = ?`,
		c.Title, c.ContextID, c.TaskID, c.State, domain.MS(c.UpdatedAt), c.ID)
	if err != nil {
		return fmt.Errorf("update conversation: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// clearConversationTask clears the resumable task binding only when it still
// matches the caller's expected task. A concurrent turn that rebound the
// conversation is never overwritten.
func (r *repo) clearConversationTask(ctx context.Context, userID, agentID, conversationID, taskID string, now time.Time) (bool, error) {
	res, err := r.db.ExecContext(ctx, `UPDATE conversations SET task_id = '', updated_at = ?
		WHERE id = ? AND user_id = ? AND agent_id = ? AND task_id = ?`,
		domain.MS(now), conversationID, userID, agentID, taskID)
	if err != nil {
		return false, fmt.Errorf("clear conversation task binding: %w", err)
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

func (r *repo) deleteConversation(ctx context.Context, id string) error {
	res, err := r.db.ExecContext(ctx, `DELETE FROM conversations WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("delete conversation: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (r *repo) touchConversation(ctx context.Context, id string, updatedAt time.Time) error {
	if _, err := r.db.ExecContext(ctx, `UPDATE conversations SET updated_at = ? WHERE id = ?`,
		domain.MS(updatedAt), id); err != nil {
		return fmt.Errorf("touch conversation: %w", err)
	}
	return nil
}

func (r *repo) insertMessage(ctx context.Context, m domain.Message) error {
	parts := m.PartsJSON
	if strings.TrimSpace(parts) == "" {
		parts = "[]"
	}
	tools := m.ToolsJSON
	if strings.TrimSpace(tools) == "" {
		tools = "[]"
	}
	_, err := r.db.ExecContext(ctx, `INSERT INTO messages
		(id, conversation_id, role, content, parts_json, a2a_task_id, trace_id,
		 usage_json, tools_json, thoughts_json, error_code, error_message, created_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		m.ID, m.ConversationID, m.Role, m.Content, parts, m.A2ATaskID, m.TraceID,
		m.UsageJSON, tools, m.ThoughtsJSON, m.ErrorCode, m.ErrorMessage, domain.MS(m.CreatedAt))
	if err != nil {
		return fmt.Errorf("insert message: %w", err)
	}
	return nil
}

func (r *repo) listMessages(ctx context.Context, conversationID string) ([]domain.Message, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT id, conversation_id, role, content, parts_json,
		a2a_task_id, trace_id, usage_json, tools_json, thoughts_json, error_code, error_message, created_at
		FROM messages WHERE conversation_id = ? ORDER BY created_at ASC, id ASC`, conversationID)
	if err != nil {
		return nil, fmt.Errorf("list messages: %w", err)
	}
	defer rows.Close()
	var out []domain.Message
	for rows.Next() {
		var (
			m         domain.Message
			createdAt int64
		)
		if err := rows.Scan(&m.ID, &m.ConversationID, &m.Role, &m.Content, &m.PartsJSON,
			&m.A2ATaskID, &m.TraceID, &m.UsageJSON, &m.ToolsJSON, &m.ThoughtsJSON, &m.ErrorCode, &m.ErrorMessage, &createdAt); err != nil {
			return nil, err
		}
		m.CreatedAt = domain.Time(createdAt)
		out = append(out, m)
	}
	return out, rows.Err()
}

func (r *repo) insertTurn(ctx context.Context, t domain.Turn) error {
	_, err := r.db.ExecContext(ctx, `INSERT INTO turns
		(id, conversation_id, user_id, agent_id, state, trace_id, task_id, context_id,
		 user_message_id, started_at, ended_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?)`,
		t.ID, t.ConversationID, t.UserID, t.AgentID, t.State, t.TraceID, t.TaskID, t.ContextID,
		t.UserMessageID, domain.MS(t.StartedAt), nullableTime(t.EndedAt))
	if err != nil {
		return fmt.Errorf("insert turn: %w", err)
	}
	return nil
}

func (r *repo) finishTurn(ctx context.Context, t domain.Turn) error {
	res, err := r.db.ExecContext(ctx, `UPDATE turns SET state = ?, trace_id = ?, task_id = ?,
		context_id = ?, ended_at = ? WHERE id = ?`,
		t.State, t.TraceID, t.TaskID, t.ContextID, nullableTime(t.EndedAt), t.ID)
	if err != nil {
		return fmt.Errorf("finish turn: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (r *repo) getTurn(ctx context.Context, id string) (*domain.Turn, error) {
	var (
		t         domain.Turn
		startedAt int64
		endedAt   sql.NullInt64
	)
	err := r.db.QueryRowContext(ctx, `SELECT id, conversation_id, user_id, agent_id, state,
		trace_id, task_id, context_id, user_message_id, started_at, ended_at FROM turns WHERE id = ?`, id).
		Scan(&t.ID, &t.ConversationID, &t.UserID, &t.AgentID, &t.State,
			&t.TraceID, &t.TaskID, &t.ContextID, &t.UserMessageID, &startedAt, &endedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	t.StartedAt = domain.Time(startedAt)
	if endedAt.Valid {
		ended := domain.Time(endedAt.Int64)
		t.EndedAt = &ended
	}
	return &t, nil
}

func (r *repo) listTurns(ctx context.Context, conversationID string, limit int) ([]domain.Turn, error) {
	if limit <= 0 {
		limit = 20
	}
	rows, err := r.db.QueryContext(ctx, `SELECT id, conversation_id, user_id, agent_id, state,
		trace_id, task_id, context_id, started_at, ended_at FROM turns
		WHERE conversation_id = ? ORDER BY started_at DESC, id DESC LIMIT ?`, conversationID, limit)
	if err != nil {
		return nil, fmt.Errorf("list turns: %w", err)
	}
	defer rows.Close()
	var out []domain.Turn
	for rows.Next() {
		var (
			t         domain.Turn
			startedAt int64
			endedAt   sql.NullInt64
		)
		if err := rows.Scan(&t.ID, &t.ConversationID, &t.UserID, &t.AgentID, &t.State,
			&t.TraceID, &t.TaskID, &t.ContextID, &startedAt, &endedAt); err != nil {
			return nil, err
		}
		t.StartedAt = domain.Time(startedAt)
		if endedAt.Valid {
			ended := domain.Time(endedAt.Int64)
			t.EndedAt = &ended
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (r *repo) turnCount(ctx context.Context, conversationID string) (int, error) {
	var n int
	if err := r.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM turns WHERE conversation_id = ?`,
		conversationID).Scan(&n); err != nil {
		return 0, fmt.Errorf("count turns: %w", err)
	}
	return n, nil
}

type conversationScanner interface {
	Scan(dest ...any) error
}

func scanConversation(row conversationScanner) (*conversationRow, error) {
	var (
		c         conversationRow
		larkAppID sql.NullString
		createdAt int64
		updatedAt int64
	)
	err := row.Scan(&c.ID, &c.UserID, &c.AgentID, &c.Title, &c.Source, &larkAppID,
		&c.LarkChatID, &c.LarkThreadID, &c.ContextID, &c.TaskID, &c.State,
		&createdAt, &updatedAt, &c.AgentName, &c.LastMessage)
	if err != nil {
		return nil, err
	}
	c.LarkAppID = larkAppID.String
	c.CreatedAt = domain.Time(createdAt)
	c.UpdatedAt = domain.Time(updatedAt)
	return &c, nil
}

func nullableString(s string) any {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return s
}

func nullableTime(t *time.Time) any {
	if t == nil || t.IsZero() {
		return nil
	}
	return domain.MS(*t)
}
