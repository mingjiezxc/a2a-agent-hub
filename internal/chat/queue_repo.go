package chat

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
	"github.com/mingjiezxc/a2a-agent-hub/internal/turn"
)

type queuedHead struct {
	TurnID         string
	ConversationID string
	UserID         string
	AgentID        string
	TraceID        string
	UserMessageID  string
	PayloadJSON    string
	Priority       int
	AfterTurnID    string
	CreatedAt      int64
}

func (h queuedHead) input() (turn.Input, error) {
	var in turn.Input
	if strings.TrimSpace(h.PayloadJSON) == "" {
		return in, fmt.Errorf("queued input payload is empty")
	}
	if err := json.Unmarshal([]byte(h.PayloadJSON), &in); err != nil {
		return in, fmt.Errorf("decode queued input: %w", err)
	}
	return in, nil
}

func marshalQueuedInput(in turn.Input) (string, error) {
	raw, err := json.Marshal(in)
	if err != nil {
		return "", fmt.Errorf("marshal queued input: %w", err)
	}
	return string(raw), nil
}

// insertQueuedTurn writes the turn row and its queue entry atomically. The user
// message itself is inserted first so a failed turn can never reference a
// missing message.
func (r *repo) insertQueuedTurn(ctx context.Context, t domain.Turn, payloadJSON string, priority int, afterTurnID string, createdAt time.Time) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin queue turn tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `INSERT INTO turns
		(id, conversation_id, user_id, agent_id, state, trace_id, task_id, context_id,
		 user_message_id, started_at, ended_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?)`,
		t.ID, t.ConversationID, t.UserID, t.AgentID, t.State, t.TraceID, t.TaskID, t.ContextID,
		t.UserMessageID, domain.MS(t.StartedAt), nullableTime(t.EndedAt)); err != nil {
		return fmt.Errorf("insert queued turn: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO turn_queue
		(turn_id, conversation_id, priority, after_turn_id, payload_json, user_message_id, created_at)
		VALUES (?,?,?,?,?,?,?)`,
		t.ID, t.ConversationID, priority, afterTurnID, payloadJSON, t.UserMessageID, domain.MS(createdAt)); err != nil {
		return fmt.Errorf("insert turn queue row: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit queued turn: %w", err)
	}
	return nil
}

func (r *repo) peekQueueHead(ctx context.Context, conversationID string) (*queuedHead, error) {
	return scanQueuedHead(r.db.QueryRowContext(ctx, `SELECT q.turn_id, q.conversation_id, t.user_id,
		t.agent_id, t.trace_id, COALESCE(NULLIF(t.user_message_id, ''), q.user_message_id),
		q.payload_json, q.priority, q.after_turn_id, q.created_at
		FROM turn_queue q JOIN turns t ON t.id = q.turn_id
		WHERE q.conversation_id = ? ORDER BY q.priority, q.seq LIMIT 1`, conversationID))
}

func (r *repo) queuedConversations(ctx context.Context) ([]string, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT conversation_id FROM turn_queue
		GROUP BY conversation_id ORDER BY MIN(seq)`)
	if err != nil {
		return nil, fmt.Errorf("list queued conversations: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

func scanQueuedHead(sc interface{ Scan(...any) error }) (*queuedHead, error) {
	var h queuedHead
	if err := sc.Scan(&h.TurnID, &h.ConversationID, &h.UserID, &h.AgentID, &h.TraceID,
		&h.UserMessageID, &h.PayloadJSON, &h.Priority, &h.AfterTurnID, &h.CreatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return &h, nil
}

// promoteQueuedTurn atomically promotes the named head of the queue to running.
// It refuses when the conversation already has a running turn or an open HITL
// request, leaving the queue row untouched for a later wake-up.
func (r *repo) promoteQueuedTurn(ctx context.Context, conversationID, turnID, taskID, contextID, traceID string, priority int, now time.Time) (bool, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("begin promote turn tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var headID string
	err = tx.QueryRowContext(ctx, `SELECT turn_id FROM turn_queue
		WHERE conversation_id = ? ORDER BY priority, seq LIMIT 1 FOR UPDATE`, conversationID).Scan(&headID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("lock queue head: %w", err)
	}
	if headID != turnID {
		return false, nil
	}
	var one int
	err = tx.QueryRowContext(ctx, `SELECT 1 FROM turns
		WHERE conversation_id = ? AND state = 'running' LIMIT 1`, conversationID).Scan(&one)
	if err == nil {
		return false, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return false, fmt.Errorf("check running turn: %w", err)
	}
	if priority > 0 {
		err = tx.QueryRowContext(ctx, `SELECT 1 FROM turn_input_requests
			WHERE conversation_id = ? AND status = 'open' LIMIT 1`, conversationID).Scan(&one)
		if err == nil {
			return false, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return false, fmt.Errorf("check open input request: %w", err)
		}

	}
	res, err := tx.ExecContext(ctx, `UPDATE turns
		SET state = 'running', task_id = ?, context_id = ?, trace_id = ?, started_at = ?
		WHERE id = ? AND state = 'queued'`,
		taskID, contextID, traceID, domain.MS(now), turnID)
	if err != nil {
		return false, fmt.Errorf("mark turn running: %w", err)
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return false, nil
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM turn_queue WHERE turn_id = ?`, turnID); err != nil {
		return false, fmt.Errorf("delete promoted queue row: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("commit promoted turn: %w", err)
	}
	return true, nil
}

// takeQueuedTurn removes a still-queued turn from the queue and marks it with
// the provided terminal state. It returns the queue row so the caller can
// finalize the user-visible message and any live subscriber. Promotion racing
// this call leaves the turn running and returns false.
func (r *repo) takeQueuedTurn(ctx context.Context, turnID, state string, now time.Time) (*queuedHead, bool, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, false, fmt.Errorf("begin take queued turn tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	head, err := scanQueuedHead(tx.QueryRowContext(ctx, `SELECT q.turn_id, q.conversation_id, t.user_id,
		t.agent_id, t.trace_id, COALESCE(NULLIF(t.user_message_id, ''), q.user_message_id),
		q.payload_json, q.priority, q.after_turn_id, q.created_at
		FROM turn_queue q JOIN turns t ON t.id = q.turn_id
		WHERE q.turn_id = ? AND t.state = 'queued'
		FOR UPDATE OF q, t`, turnID))
	if err != nil {
		return nil, false, err
	}
	if head == nil {
		return nil, false, nil
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM turn_queue WHERE turn_id = ?`, turnID); err != nil {
		return nil, false, fmt.Errorf("delete queued turn: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE turns SET state = ?, ended_at = ?
		WHERE id = ? AND state = 'queued'`, state, domain.MS(now), turnID); err != nil {
		return nil, false, fmt.Errorf("finish queued turn: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, false, fmt.Errorf("commit taken queued turn: %w", err)
	}
	return head, true, nil
}

// latestTurnExcluding returns the newest turn other than excludeID. Continuation
// is decided at promotion time, when the promoted turn itself is already stored.
func (r *repo) latestTurnExcluding(ctx context.Context, conversationID, excludeID string) (*domain.Turn, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT id, conversation_id, user_id, agent_id, state,
		trace_id, task_id, context_id, started_at, ended_at FROM turns
		WHERE conversation_id = ? AND id <> ? AND state <> 'queued'
		ORDER BY started_at DESC, id DESC LIMIT 1`,
		conversationID, excludeID)
	if err != nil {
		return nil, fmt.Errorf("latest turn: %w", err)
	}
	defer rows.Close()
	if !rows.Next() {
		return nil, rows.Err()
	}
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
	return &t, nil
}

func (r *repo) conversationHasRunningTurn(ctx context.Context, conversationID string) (bool, error) {
	var one int
	err := r.db.QueryRowContext(ctx, `SELECT 1 FROM turns
		WHERE conversation_id = ? AND state = 'running' LIMIT 1`, conversationID).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

func (r *repo) conversationHasQueuedTurns(ctx context.Context, conversationID string) (bool, error) {
	var one int
	err := r.db.QueryRowContext(ctx, `SELECT 1 FROM turns
		WHERE conversation_id = ? AND state = 'queued' LIMIT 1`, conversationID).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// recoverInterruptedTurns marks running turns left by a previous process as
// failed and records an assistant error message so the history explains the
// interruption. Queued rows are left untouched for the scheduler to resume.
func (r *repo) recoverInterruptedTurns(ctx context.Context, now time.Time) (int, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT id, conversation_id, trace_id
		FROM turns WHERE state = 'running' ORDER BY started_at ASC`)
	if err != nil {
		return 0, fmt.Errorf("list interrupted turns: %w", err)
	}
	type interrupted struct{ id, conversationID, traceID string }
	var pending []interrupted
	for rows.Next() {
		var it interrupted
		if err := rows.Scan(&it.id, &it.conversationID, &it.traceID); err != nil {
			_ = rows.Close()
			return 0, err
		}
		pending = append(pending, it)
	}
	if err := rows.Close(); err != nil {
		return 0, err
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	count := 0
	for _, it := range pending {
		res, err := r.db.ExecContext(ctx, `UPDATE turns SET state = 'failed', ended_at = ?
			WHERE id = ? AND state = 'running'`, domain.MS(now), it.id)
		if err != nil {
			return count, fmt.Errorf("mark interrupted turn failed: %w", err)
		}
		if n, _ := res.RowsAffected(); n == 0 {
			continue
		}
		count++
		assistant := domain.Message{
			ID:             domain.NewID("msg"),
			ConversationID: it.conversationID,
			Role:           "assistant",
			Content:        "",
			PartsJSON:      "[]",
			TraceID:        it.traceID,
			UsageJSON:      marshalUsage(turn.Usage{Source: domain.UsageSourceUnknown}),
			ToolsJSON:      "[]",
			ErrorCode:      fmt.Sprintf("%d", 1008),
			ErrorMessage:   "服务重启，回复已中断，请重新发送。",
			CreatedAt:      now,
		}
		if err := r.insertMessage(ctx, assistant); err != nil {
			return count, err
		}
		_ = r.touchConversation(ctx, it.conversationID, now)
	}
	if _, err := r.db.ExecContext(ctx, `DELETE FROM turn_queue q
		WHERE NOT EXISTS (SELECT 1 FROM turns t WHERE t.id = q.turn_id AND t.state = 'queued')`); err != nil {
		return count, fmt.Errorf("prune stale queue rows: %w", err)
	}
	return count, nil
}

func (r *repo) getQueuedTurn(ctx context.Context, turnID string) (*queuedHead, error) {
	return scanQueuedHead(r.db.QueryRowContext(ctx, `SELECT q.turn_id, q.conversation_id, t.user_id,
		t.agent_id, t.trace_id, COALESCE(NULLIF(t.user_message_id, ''), q.user_message_id),
		q.payload_json, q.priority, q.after_turn_id, q.created_at
		FROM turn_queue q JOIN turns t ON t.id = q.turn_id
		WHERE q.turn_id = ?`, turnID))
}

func (r *repo) queuedFollowUpIDs(ctx context.Context, parentTurnID string) ([]string, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT turn_id FROM turn_queue
		WHERE after_turn_id = ? ORDER BY seq`, parentTurnID)
	if err != nil {
		return nil, fmt.Errorf("list queued follow-ups: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// queueSummaries returns the running and queued turns of one conversation for
// the conversation DTO. Ordered queued turns carry a 1-based queue position.
func (r *repo) queueSummaries(ctx context.Context, conversationID string) (active *turnSummary, queued []turnSummary, err error) {
	rows, err := r.db.QueryContext(ctx, `SELECT t.id, t.state, COALESCE(m.content, ''), t.started_at
		FROM turns t LEFT JOIN messages m ON m.id = t.user_message_id
		WHERE t.conversation_id = ? AND t.state IN ('running', 'queued')
		ORDER BY CASE t.state WHEN 'running' THEN 0 ELSE 1 END, t.started_at, t.id`, conversationID)
	if err != nil {
		return nil, nil, fmt.Errorf("list turn queue summaries: %w", err)
	}
	defer rows.Close()
	queued = []turnSummary{}
	position := 0
	for rows.Next() {
		var (
			item      turnSummary
			startedAt int64
		)
		if err := rows.Scan(&item.TurnID, &item.State, &item.Text, &startedAt); err != nil {
			return nil, nil, err
		}
		item.CreatedAt = domain.Time(startedAt)
		if item.State == domain.TurnRunning {
			copy := item
			active = &copy
			continue
		}
		position++
		item.QueuePosition = position
		queued = append(queued, item)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	return active, queued, nil
}

// queueSummariesForConversations returns active/queued summaries for a batch of
// conversation ids in one query (used by the conversation list).
func (r *repo) queueSummariesForConversations(ctx context.Context, ids []string) (map[string]*turnSummary, map[string][]turnSummary, error) {
	active := make(map[string]*turnSummary)
	queued := make(map[string][]turnSummary)
	if len(ids) == 0 {
		return active, queued, nil
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	args := make([]any, 0, len(ids))
	for _, id := range ids {
		args = append(args, id)
	}
	rows, err := r.db.QueryContext(ctx, `SELECT t.conversation_id, t.id, t.state,
		COALESCE(m.content, ''), t.started_at
		FROM turns t LEFT JOIN messages m ON m.id = t.user_message_id
		WHERE t.conversation_id IN (`+placeholders+`) AND t.state IN ('running', 'queued')
		ORDER BY t.conversation_id, CASE t.state WHEN 'running' THEN 0 ELSE 1 END, t.started_at, t.id`, args...)
	if err != nil {
		return nil, nil, fmt.Errorf("list turn queue summaries: %w", err)
	}
	defer rows.Close()
	positions := make(map[string]int)
	for rows.Next() {
		var (
			convID    string
			item      turnSummary
			startedAt int64
		)
		if err := rows.Scan(&convID, &item.TurnID, &item.State, &item.Text, &startedAt); err != nil {
			return nil, nil, err
		}
		item.CreatedAt = domain.Time(startedAt)
		if item.State == domain.TurnRunning {
			copy := item
			active[convID] = &copy
			continue
		}
		positions[convID]++
		item.QueuePosition = positions[convID]
		queued[convID] = append(queued[convID], item)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	return active, queued, nil
}
