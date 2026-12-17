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

const inputRequestColumns = `id, turn_id, conversation_id, user_id, agent_id, task_id,
	context_id, kind, request_id, payload_json, status, lark_app_id, lark_chat_id,
	lark_thread_id, lark_message_id, lark_card_id, lark_card_seq, answered_turn_id,
	decision_json, created_at, answered_at`

func scanInputRequest(sc interface{ Scan(...any) error }) (*turn.InputRecord, error) {
	var (
		rec          turn.InputRecord
		kind         string
		requestID    string
		payloadJSON  string
		decisionJSON string
		createdAt    int64
		answeredAt   sql.NullInt64
	)
	if err := sc.Scan(
		&rec.ID, &rec.TurnID, &rec.ConversationID, &rec.UserID, &rec.AgentID,
		&rec.TaskID, &rec.ContextID, &kind, &requestID, &payloadJSON, &rec.Status,
		&rec.LarkAppID, &rec.LarkChatID, &rec.LarkThreadID, &rec.LarkMessageID,
		&rec.LarkCardID, &rec.LarkCardSeq, &rec.AnsweredTurnID, &decisionJSON,
		&createdAt, &answeredAt,
	); err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(payloadJSON), &rec.Request); err != nil {
		rec.Request = turn.InputRequest{
			Kind:        turn.InputRequestKind(kind),
			ID:          requestID,
			TaskID:      rec.TaskID,
			ContextID:   rec.ContextID,
			Raw:         json.RawMessage(payloadJSON),
			UnknownType: kind,
		}
		rec.Request.Kind = turn.InputRequestUnknown
	}
	rec.Request.RecordID = rec.ID
	if rec.Request.TaskID == "" {
		rec.Request.TaskID = rec.TaskID
	}
	if rec.Request.ContextID == "" {
		rec.Request.ContextID = rec.ContextID
	}
	if strings.TrimSpace(decisionJSON) != "" {
		var decision turn.InputDecision
		if err := json.Unmarshal([]byte(decisionJSON), &decision); err == nil {
			rec.Decision = &decision
		}
	}
	rec.CreatedAt = domain.Time(createdAt)
	if answeredAt.Valid {
		when := domain.Time(answeredAt.Int64)
		rec.AnsweredAt = &when
	}
	return &rec, nil
}

// createInputRequest supersedes any open request in the conversation and
// inserts the new one in one transaction, keeping the one-open invariant even
// if two pauses race.
func (r *repo) createInputRequest(ctx context.Context, rec turn.InputRecord) error {
	payload, err := json.Marshal(rec.Request)
	if err != nil {
		return fmt.Errorf("marshal input request: %w", err)
	}
	decisionJSON := ""
	if rec.Decision != nil {
		raw, err := json.Marshal(rec.Decision)
		if err != nil {
			return fmt.Errorf("marshal input decision: %w", err)
		}
		decisionJSON = string(raw)
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin input request tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `UPDATE turn_input_requests
		SET status = 'superseded', answered_at = ?
		WHERE conversation_id = ? AND status = 'open'`,
		domain.MS(rec.CreatedAt), rec.ConversationID); err != nil {
		return fmt.Errorf("supersede open input requests: %w", err)
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO turn_input_requests
		(id, turn_id, conversation_id, user_id, agent_id, task_id, context_id,
		 kind, request_id, payload_json, status, lark_app_id, lark_chat_id,
		 lark_thread_id, lark_message_id, lark_card_id, lark_card_seq, answered_turn_id,
		 decision_json, created_at, answered_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		rec.ID, rec.TurnID, rec.ConversationID, rec.UserID, rec.AgentID,
		rec.TaskID, rec.ContextID, string(rec.Request.Kind), rec.Request.ID,
		string(payload), rec.Status, rec.LarkAppID, rec.LarkChatID, rec.LarkThreadID,
		rec.LarkMessageID, rec.LarkCardID, rec.LarkCardSeq, rec.AnsweredTurnID,
		decisionJSON, domain.MS(rec.CreatedAt), nullableTime(rec.AnsweredAt))
	if err != nil {
		return fmt.Errorf("insert input request: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit input request: %w", err)
	}
	return nil
}

func (r *repo) getInputRequest(ctx context.Context, id string) (*turn.InputRecord, error) {
	row := r.db.QueryRowContext(ctx, `SELECT `+inputRequestColumns+`
		FROM turn_input_requests WHERE id = ?`, id)
	rec, err := scanInputRequest(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get input request: %w", err)
	}
	return rec, nil
}

func (r *repo) openInputRequest(ctx context.Context, conversationID string) (*turn.InputRecord, error) {
	row := r.db.QueryRowContext(ctx, `SELECT `+inputRequestColumns+`
		FROM turn_input_requests WHERE conversation_id = ? AND status = 'open'
		ORDER BY created_at DESC, id DESC LIMIT 1`, conversationID)
	rec, err := scanInputRequest(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("open input request: %w", err)
	}
	return rec, nil
}

func (r *repo) inputRequestByLarkMessage(ctx context.Context, appID, chatID, messageID string) (*turn.InputRecord, error) {
	row := r.db.QueryRowContext(ctx, `SELECT `+inputRequestColumns+`
		FROM turn_input_requests
		WHERE lark_app_id = ? AND lark_chat_id = ? AND lark_message_id = ?
		ORDER BY created_at DESC, id DESC LIMIT 1`, appID, chatID, messageID)
	rec, err := scanInputRequest(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("input request by lark message: %w", err)
	}
	return rec, nil
}

// claimInputRequest flips one open request to the target status. The WHERE
// clause makes the transition atomic so two clicks or submissions cannot both
// win.
func (r *repo) claimInputRequest(ctx context.Context, id, status, decisionJSON, answeredTurnID string, now time.Time) (bool, error) {
	res, err := r.db.ExecContext(ctx, `UPDATE turn_input_requests
		SET status = ?, decision_json = ?, answered_turn_id = ?, answered_at = ?
		WHERE id = ? AND status = 'open'`,
		status, decisionJSON, answeredTurnID, domain.MS(now), id)
	if err != nil {
		return false, fmt.Errorf("claim input request: %w", err)
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

func (r *repo) attachLarkCard(ctx context.Context, id, appID, chatID, threadID, messageID, cardID string, seq int64) error {
	if _, err := r.db.ExecContext(ctx, `UPDATE turn_input_requests
		SET lark_app_id = ?, lark_chat_id = ?, lark_thread_id = ?, lark_message_id = ?,
			lark_card_id = ?, lark_card_seq = ?
		WHERE id = ?`,
		appID, chatID, threadID, messageID, cardID, seq, id); err != nil {
		return fmt.Errorf("attach lark card to input request: %w", err)
	}
	return nil
}

// setAnsweredTurn links the turn created by the submitted decision. It is
// separate from claim because the turn id is only known after begin.
func (r *repo) setAnsweredTurn(ctx context.Context, id, turnID string) error {
	if _, err := r.db.ExecContext(ctx, `UPDATE turn_input_requests
		SET answered_turn_id = ? WHERE id = ?`, turnID, id); err != nil {
		return fmt.Errorf("link answered turn: %w", err)
	}
	return nil
}

func (r *repo) supersedeOpenInputRequests(ctx context.Context, conversationID string, now time.Time) error {
	if _, err := r.db.ExecContext(ctx, `UPDATE turn_input_requests
		SET status = 'superseded', answered_at = ?
		WHERE conversation_id = ? AND status = 'open'`,
		domain.MS(now), conversationID); err != nil {
		return fmt.Errorf("supersede input requests: %w", err)
	}
	return nil
}
