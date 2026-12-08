package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
)

// ErrLarkBindingNotFound is returned when a chat has no agent override.
var ErrLarkBindingNotFound = errors.New("db: lark chat binding not found")

// ErrLarkConversationNotFound is returned when a chat has no active
// conversation yet.
var ErrLarkConversationNotFound = errors.New("db: lark conversation not found")

// LarkBindingRepo persists the (app, chat) -> agent override and resolves the
// active Lark conversation for one chat. Conversations are keyed by
// (lark_app_id, lark_chat_id, agent_id) so that switching agents starts a new
// A2A context while group members share one conversation.
type LarkBindingRepo struct {
	db *sql.DB
}

func NewLarkBindingRepo(sqlDB *sql.DB) *LarkBindingRepo { return &LarkBindingRepo{db: sqlDB} }

// GetBinding returns the binding for one chat, or ErrLarkBindingNotFound.
func (r *LarkBindingRepo) GetBinding(ctx context.Context, appRecordID, chatID string) (domain.LarkChatBinding, error) {
	row := r.db.QueryRowContext(ctx, `SELECT id, lark_app_id, chat_id, COALESCE(user_id, ''),
		COALESCE(agent_id, ''), updated_at FROM lark_chat_bindings
		WHERE lark_app_id = ? AND chat_id = ?`, appRecordID, chatID)

	var (
		b       domain.LarkChatBinding
		updated int64
	)
	err := row.Scan(&b.ID, &b.LarkAppID, &b.ChatID, &b.UserID, &b.AgentID, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.LarkChatBinding{}, ErrLarkBindingNotFound
	}
	if err != nil {
		return domain.LarkChatBinding{}, fmt.Errorf("get lark chat binding: %w", err)
	}
	b.UpdatedAt = domain.Time(updated)
	return b, nil
}

// SaveBinding inserts or updates the binding for one chat.
func (r *LarkBindingRepo) SaveBinding(ctx context.Context, b domain.LarkChatBinding) error {
	if b.ID == "" {
		b.ID = domain.NewID("lcb")
	}
	if b.UpdatedAt.IsZero() {
		b.UpdatedAt = domain.Now()
	}
	_, err := r.db.ExecContext(ctx, `INSERT INTO lark_chat_bindings
		(id, lark_app_id, chat_id, user_id, agent_id, updated_at)
		VALUES (?,?,?,?,?,?)
		ON CONFLICT(lark_app_id, chat_id) DO UPDATE SET
			user_id = excluded.user_id,
			agent_id = excluded.agent_id,
			updated_at = excluded.updated_at`,
		b.ID, b.LarkAppID, b.ChatID, nullableLarkString(b.UserID), nullableLarkString(b.AgentID),
		domain.MS(b.UpdatedAt),
	)
	if err != nil {
		return fmt.Errorf("save lark chat binding: %w", err)
	}
	return nil
}

// SetBindingAgent records the per-chat agent override ("" clears it).
func (r *LarkBindingRepo) SetBindingAgent(ctx context.Context, appRecordID, chatID, userID, agentID string) error {
	return r.SaveBinding(ctx, domain.LarkChatBinding{
		ID:        domain.NewID("lcb"),
		LarkAppID: appRecordID,
		ChatID:    chatID,
		UserID:    userID,
		AgentID:   agentID,
		UpdatedAt: domain.Now(),
	})
}

// DeleteBinding removes the per-chat override.
func (r *LarkBindingRepo) DeleteBinding(ctx context.Context, appRecordID, chatID string) error {
	if _, err := r.db.ExecContext(ctx,
		`DELETE FROM lark_chat_bindings WHERE lark_app_id = ? AND chat_id = ?`,
		appRecordID, chatID); err != nil {
		return fmt.Errorf("delete lark chat binding: %w", err)
	}
	return nil
}

const larkConversationColumns = `id, user_id, agent_id, title, source, COALESCE(lark_app_id, ''),
	lark_chat_id, lark_thread_id, context_id, task_id, state, created_at, updated_at`

func scanLarkConversation(row larkRowScanner) (domain.Conversation, error) {
	var (
		c       domain.Conversation
		created int64
		updated int64
	)
	err := row.Scan(&c.ID, &c.UserID, &c.AgentID, &c.Title, &c.Source, &c.LarkAppID,
		&c.LarkChatID, &c.LarkThreadID, &c.ContextID, &c.TaskID, &c.State, &created, &updated)
	if err != nil {
		return domain.Conversation{}, err
	}
	c.CreatedAt = domain.Time(created)
	c.UpdatedAt = domain.Time(updated)
	return c, nil
}

// ActiveConversation returns the newest active Lark conversation for a chat and
// agent. An empty agentID matches any agent.
func (r *LarkBindingRepo) ActiveConversation(ctx context.Context, appRecordID, chatID, agentID string) (domain.Conversation, error) {
	query := `SELECT ` + larkConversationColumns + ` FROM conversations
		WHERE lark_app_id = ? AND lark_chat_id = ? AND state = 'active'`
	args := []any{appRecordID, chatID}
	if agentID != "" {
		query += ` AND agent_id = ?`
		args = append(args, agentID)
	}
	query += ` ORDER BY updated_at DESC, created_at DESC LIMIT 1`

	row := r.db.QueryRowContext(ctx, query, args...)
	c, err := scanLarkConversation(row)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Conversation{}, ErrLarkConversationNotFound
	}
	if err != nil {
		return domain.Conversation{}, fmt.Errorf("get lark conversation: %w", err)
	}
	return c, nil
}

// CreateConversation inserts a Lark-sourced conversation owned by userID.
func (r *LarkBindingRepo) CreateConversation(ctx context.Context, c domain.Conversation) error {
	if c.ID == "" {
		c.ID = domain.NewID("cv")
	}
	if c.Source == "" {
		c.Source = domain.SourceLark
	}
	if c.State == "" {
		c.State = "active"
	}
	if c.CreatedAt.IsZero() {
		c.CreatedAt = domain.Now()
	}
	if c.UpdatedAt.IsZero() {
		c.UpdatedAt = c.CreatedAt
	}
	_, err := r.db.ExecContext(ctx, `INSERT INTO conversations
		(id, user_id, agent_id, title, source, lark_app_id, lark_chat_id, lark_thread_id,
		 context_id, task_id, state, created_at, updated_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		c.ID, c.UserID, c.AgentID, c.Title, c.Source, nullableLarkString(c.LarkAppID),
		c.LarkChatID, c.LarkThreadID, c.ContextID, c.TaskID, c.State,
		domain.MS(c.CreatedAt), domain.MS(c.UpdatedAt),
	)
	if err != nil {
		return fmt.Errorf("create lark conversation: %w", err)
	}
	return nil
}

// ArchiveConversation marks a conversation archived so the next message starts
// a fresh A2A context (/new).
func (r *LarkBindingRepo) ArchiveConversation(ctx context.Context, conversationID string) error {
	if _, err := r.db.ExecContext(ctx,
		`UPDATE conversations SET state = 'archived', updated_at = ? WHERE id = ?`,
		domain.MS(domain.Now()), conversationID); err != nil {
		return fmt.Errorf("archive lark conversation: %w", err)
	}
	return nil
}

// UpdateA2AState stores the A2A context/task ids reported by a turn so the next
// message in the same chat continues the same A2A context.
func (r *LarkBindingRepo) UpdateA2AState(ctx context.Context, conversationID, contextID, taskID string) error {
	if conversationID == "" {
		return nil
	}
	if _, err := r.db.ExecContext(ctx, `UPDATE conversations SET
			context_id = CASE WHEN ? <> '' THEN ? ELSE context_id END,
			task_id = CASE WHEN ? <> '' THEN ? ELSE task_id END,
			updated_at = ?
		WHERE id = ?`,
		contextID, contextID, taskID, taskID, domain.MS(domain.Now()), conversationID); err != nil {
		return fmt.Errorf("update lark conversation state: %w", err)
	}
	return nil
}

// GetConversation returns one conversation by id.
func (r *LarkBindingRepo) GetConversation(ctx context.Context, conversationID string) (domain.Conversation, error) {
	row := r.db.QueryRowContext(ctx, `SELECT `+larkConversationColumns+` FROM conversations WHERE id = ?`, conversationID)
	c, err := scanLarkConversation(row)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Conversation{}, ErrLarkConversationNotFound
	}
	if err != nil {
		return domain.Conversation{}, fmt.Errorf("get conversation: %w", err)
	}
	return c, nil
}
