package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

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

// ListRecentConversations returns the newest conversations for one chat,
// optionally restricted to one agent (empty agentID matches all agents).
// Archived conversations are included so a user can switch back to an older
// context.
func (r *LarkBindingRepo) ListRecentConversations(ctx context.Context, appRecordID, chatID, agentID string, limit int) ([]domain.Conversation, error) {
	query := `SELECT ` + larkConversationColumns + ` FROM conversations
		WHERE lark_app_id = ? AND lark_chat_id = ?`
	args := []any{appRecordID, chatID}
	if agentID != "" {
		query += ` AND agent_id = ?`
		args = append(args, agentID)
	}
	query += ` ORDER BY updated_at DESC, created_at DESC, id DESC`
	if limit > 0 {
		query += ` LIMIT ?`
		args = append(args, limit)
	}
	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list recent lark conversations: %w", err)
	}
	out := make([]domain.Conversation, 0)
	for rows.Next() {
		c, err := scanLarkConversation(rows)
		if err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("scan lark conversation: %w", err)
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, fmt.Errorf("iterate lark conversations: %w", err)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("close lark conversations: %w", err)
	}
	if len(out) == 0 {
		return out, nil
	}

	// Enrich with live turn activity so callers can distinguish an archived
	// chat binding from a session that still has a running or queued turn.
	ids := make([]string, 0, len(out))
	index := make(map[string]int, len(out))
	for i := range out {
		ids = append(ids, out[i].ID)
		index[out[i].ID] = i
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	statusArgs := make([]any, 0, len(ids))
	for _, id := range ids {
		statusArgs = append(statusArgs, id)
	}
	statusRows, err := r.db.QueryContext(ctx, `SELECT conversation_id, state, COUNT(*)
		FROM turns
		WHERE conversation_id IN (`+placeholders+`) AND state IN (?, ?)
		GROUP BY conversation_id, state`, append(statusArgs, domain.TurnRunning, domain.TurnQueued)...)
	if err != nil {
		return nil, fmt.Errorf("list conversation turn states: %w", err)
	}
	defer statusRows.Close()
	for statusRows.Next() {
		var (
			conversationID string
			state          string
			count          int
		)
		if err := statusRows.Scan(&conversationID, &state, &count); err != nil {
			return nil, fmt.Errorf("scan conversation turn state: %w", err)
		}
		i, ok := index[conversationID]
		if !ok {
			continue
		}
		switch state {
		case domain.TurnRunning:
			out[i].RunningTurn = true
		case domain.TurnQueued:
			out[i].QueuedTurnCount = count
		}
	}
	if err := statusRows.Err(); err != nil {
		return nil, fmt.Errorf("iterate conversation turn states: %w", err)
	}
	return out, nil
}

// ArchiveActiveConversations marks every active conversation of one chat as
// archived and returns how many rows changed. An empty agentID matches all
// agents.
func (r *LarkBindingRepo) ArchiveActiveConversations(ctx context.Context, appRecordID, chatID, agentID string) (int, error) {
	query := `UPDATE conversations SET state = 'archived', updated_at = ?
		WHERE lark_app_id = ? AND lark_chat_id = ? AND state = 'active'`
	args := []any{domain.MS(domain.Now()), appRecordID, chatID}
	if agentID != "" {
		query += ` AND agent_id = ?`
		args = append(args, agentID)
	}
	res, err := r.db.ExecContext(ctx, query, args...)
	if err != nil {
		return 0, fmt.Errorf("archive active lark conversations: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("archive active lark conversations rows: %w", err)
	}
	return int(n), nil
}

// ActivateConversationInChat atomically switches the active conversation for
// one chat and agent: it verifies the target belongs to that chat/agent,
// archives the target's active siblings, then activates the target. It
// reports false when the target is not found or does not match the given
// app/chat/agent.
func (r *LarkBindingRepo) ActivateConversationInChat(ctx context.Context, appRecordID, chatID, agentID, conversationID string) (bool, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("begin switch conversation: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	// Lock every row of the chat/agent lane in a deterministic order before
	// reading or updating. Locking only the target leaves a READ COMMITTED race
	// where two concurrent switches can each archive a stale "active" sibling
	// and leave two active sessions; the ordered lock also avoids deadlocks.
	lockRows, err := tx.QueryContext(ctx,
		`SELECT id FROM conversations
		 WHERE lark_app_id = ? AND lark_chat_id = ? AND agent_id = ?
		 ORDER BY id FOR UPDATE`,
		appRecordID, chatID, agentID)
	if err != nil {
		return false, fmt.Errorf("lock chat conversations: %w", err)
	}
	for lockRows.Next() {
	}
	if err := lockRows.Err(); err != nil {
		_ = lockRows.Close()
		return false, fmt.Errorf("lock chat conversations: %w", err)
	}
	_ = lockRows.Close()

	target, err := scanLarkConversation(tx.QueryRowContext(ctx,
		`SELECT `+larkConversationColumns+` FROM conversations WHERE id = ?`, conversationID))
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("load switch target: %w", err)
	}
	if target.LarkAppID != appRecordID || target.LarkChatID != chatID || target.AgentID != agentID {
		return false, nil
	}

	now := domain.MS(domain.Now())
	if _, err := tx.ExecContext(ctx,
		`UPDATE conversations SET state = 'archived', updated_at = ?
		 WHERE lark_app_id = ? AND lark_chat_id = ? AND agent_id = ? AND state = 'active' AND id <> ?`,
		now, appRecordID, chatID, agentID, conversationID); err != nil {
		return false, fmt.Errorf("archive sibling conversations: %w", err)
	}
	// Give the target a strictly later timestamp so it sorts first in
	// ListRecentConversations even when siblings were archived in the same ms.
	if _, err := tx.ExecContext(ctx,
		`UPDATE conversations SET state = 'active', updated_at = ? WHERE id = ?`,
		now+1, conversationID); err != nil {
		return false, fmt.Errorf("activate conversation: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("commit switch conversation: %w", err)
	}
	return true, nil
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
			task_id = ?,
			updated_at = ?
		WHERE id = ?`,
		contextID, contextID, taskID, domain.MS(domain.Now()), conversationID); err != nil {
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
