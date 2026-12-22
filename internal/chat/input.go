package chat

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"time"

	"github.com/mingjiezxc/a2a-agent-hub/internal/apperr"
	"github.com/mingjiezxc/a2a-agent-hub/internal/turn"
)

// ErrInputNotFound hides whether a request exists for another user.
var ErrInputNotFound = apperr.NotFound("确认请求不存在")

// ErrInputNotOpen reports a stale, already answered, or canceled request.
var ErrInputNotOpen = apperr.Conflict("该确认请求已处理或已过期")

// OpenInputForConversation returns the conversation's open structured request,
// or nil when there is none. Callers must have checked conversation access.
func (s *Service) OpenInputForConversation(ctx context.Context, conversationID string) (*turn.InputRecord, error) {
	if strings.TrimSpace(conversationID) == "" {
		return nil, nil
	}
	rec, err := s.repo.openInputRequest(ctx, conversationID)
	if err != nil {
		return nil, apperr.Internal(err)
	}
	return rec, nil
}

// PendingInputByLarkMessage resolves the request owning a Lark card message.
// The app/chat match prevents a callback from another conversation from
// claiming it by reusing a message id.
func (s *Service) PendingInputByLarkMessage(ctx context.Context, appID, chatID, messageID string) (*turn.InputRecord, error) {
	if strings.TrimSpace(appID) == "" || strings.TrimSpace(chatID) == "" || strings.TrimSpace(messageID) == "" {
		return nil, nil
	}
	rec, err := s.repo.inputRequestByLarkMessage(ctx, strings.TrimSpace(appID), strings.TrimSpace(chatID), strings.TrimSpace(messageID))
	if err != nil {
		return nil, apperr.Internal(err)
	}
	return rec, nil
}

// AttachLarkCard records the Lark message and CardKit card ids after the
// confirmation UI is in place. The message id finds the request on a later
// callback; the card id and sequence let that callback update the original
// card in place. No request id supplied by the client is trusted.
func (s *Service) AttachLarkCard(ctx context.Context, recordID, appID, chatID, threadID, messageID, cardID string, seq int64) error {
	if strings.TrimSpace(recordID) == "" || strings.TrimSpace(messageID) == "" {
		return apperr.Invalid("确认请求或卡片消息为空")
	}
	if err := s.repo.attachLarkCard(ctx, recordID, strings.TrimSpace(appID), strings.TrimSpace(chatID), strings.TrimSpace(threadID), strings.TrimSpace(messageID), strings.TrimSpace(cardID), seq); err != nil {
		return apperr.Internal(err)
	}
	return nil
}

// ClaimInputRequest validates a user's decision against the stored request and
// atomically flips it open -> answered. The returned Input is ready to pass to
// Run: it carries the exact upstream task/context and the canonical summary.
// A duplicate or stale submission fails with ErrInputNotOpen before any turn
// row is created.
func (s *Service) ClaimInputRequest(ctx context.Context, userID string, source turn.Source, recordID string, decision turn.InputDecision) (turn.Input, error) {
	userID = strings.TrimSpace(userID)
	recordID = strings.TrimSpace(recordID)
	if userID == "" {
		return turn.Input{}, apperr.Unauthorized("请先登录")
	}
	if !source.Interactive() {
		return turn.Input{}, apperr.Invalid("该入口不支持提交确认决定")
	}
	if recordID == "" {
		return turn.Input{}, apperr.Invalid("缺少确认请求 id")
	}
	s.mu.Lock()
	shuttingDown := s.shuttingDown
	s.mu.Unlock()
	if shuttingDown {
		return turn.Input{}, apperr.Conflict("服务正在关闭，请稍后重试")
	}
	rec, err := s.repo.getInputRequest(ctx, recordID)
	if err != nil {
		return turn.Input{}, apperr.Internal(err)
	}
	if rec == nil || rec.UserID != userID {
		return turn.Input{}, ErrInputNotFound
	}
	if rec.Status != turn.InputStatusOpen {
		return turn.Input{}, ErrInputNotOpen
	}
	row, err := s.repo.getConversation(ctx, rec.ConversationID)
	if err != nil {
		return turn.Input{}, ErrInputNotFound
	}
	if source == turn.SourceWeb && row.UserID != userID {
		return turn.Input{}, ErrInputNotFound
	}
	if rec.Request.Kind == turn.InputRequestUnknown {
		return turn.Input{}, apperr.Invalid("该请求类型暂不支持提交决定，请取消后重新发起")
	}
	if err := s.ensureAgentAccess(ctx, userID, rec.AgentID); err != nil {
		return turn.Input{}, err
	}
	if strings.TrimSpace(rec.Request.TaskID) == "" {
		return turn.Input{}, apperr.Conflict("该确认请求缺少上游任务，无法继续")
	}
	turn.FillDecisionIDs(&rec.Request, &decision)
	if err := turn.ValidateInputDecision(&rec.Request, &decision); err != nil {
		return turn.Input{}, apperr.Invalid(err.Error())
	}
	summary := turn.DecisionSummary(&rec.Request, &decision)
	if summary == "" {
		return turn.Input{}, apperr.Invalid("无法生成决定摘要")
	}
	raw, err := json.Marshal(decision)
	if err != nil {
		return turn.Input{}, apperr.Internal(err)
	}
	claimed, err := s.repo.claimInputRequest(ctx, rec.ID, turn.InputStatusAnswered, string(raw), "", s.now())
	if err != nil {
		return turn.Input{}, apperr.Internal(err)
	}
	if !claimed {
		return turn.Input{}, ErrInputNotOpen
	}
	return turn.Input{
		UserID:         userID,
		AgentID:        rec.AgentID,
		ConversationID: rec.ConversationID,
		Text:           summary,
		Source:         source,
		ContextID:      rec.ContextID,
		TaskID:         rec.TaskID,
		Decision:       &decision,
		InputRequestID: rec.ID,
		LarkAppID:      rec.LarkAppID,
		LarkChatID:     rec.LarkChatID,
		LarkThreadID:   rec.LarkThreadID,
	}, nil
}

// CancelInputRequest closes an open request and best-effort cancels the
// upstream task it was waiting on. Closing locally is the guarantee the user
// observes; an upstream cancel failure is logged because the request can no
// longer be answered from this Hub.
func (s *Service) CancelInputRequest(ctx context.Context, userID, recordID string) error {
	userID = strings.TrimSpace(userID)
	recordID = strings.TrimSpace(recordID)
	if userID == "" {
		return apperr.Unauthorized("请先登录")
	}
	if recordID == "" {
		return apperr.Invalid("缺少确认请求 id")
	}
	rec, err := s.repo.getInputRequest(ctx, recordID)
	if err != nil {
		return apperr.Internal(err)
	}
	if rec == nil || rec.UserID != userID {
		return ErrInputNotFound
	}
	if rec.Status == turn.InputStatusCanceled {
		return nil
	}
	if rec.Status != turn.InputStatusOpen {
		return ErrInputNotOpen
	}
	claimed, err := s.repo.claimInputRequest(ctx, rec.ID, turn.InputStatusCanceled, "", "", s.now())
	if err != nil {
		return apperr.Internal(err)
	}
	if !claimed {
		return ErrInputNotOpen
	}
	if turnID := strings.TrimSpace(rec.TurnID); turnID != "" {
		followCtx, cancelFollow := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		s.cancelFollowUpsForTurn(followCtx, turnID)
		if err := followCtx.Err(); err != nil {
			slog.Warn("chat: cancel follow-ups for canceled input request incomplete",
				"turn_id", turnID, "error", err)
		}
		cancelFollow()
	}
	if strings.TrimSpace(rec.TaskID) == "" {
		return nil
	}
	cancelCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	if _, err := s.CancelAgentTask(cancelCtx, rec.AgentID, rec.TaskID); err != nil {
		slog.Warn("chat: cancel upstream paused task failed",
			"request_id", rec.ID, "agent_id", rec.AgentID, "task_id", rec.TaskID, "error", err)
	}
	cancel()
	row, err := s.repo.getConversation(ctx, rec.ConversationID)
	if err != nil {
		slog.Warn("chat: load conversation for canceled input request failed",
			"request_id", rec.ID, "conversation_id", rec.ConversationID, "error", err)
		return nil
	}
	if _, err := s.repo.clearConversationTask(context.WithoutCancel(ctx), row.UserID, row.AgentID, row.ID, rec.TaskID, s.now()); err != nil {
		slog.Warn("chat: clear task binding for canceled input request failed",
			"request_id", rec.ID, "conversation_id", rec.ConversationID, "error", err)
	}
	return nil
}
