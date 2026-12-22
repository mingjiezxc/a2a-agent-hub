package chat

import (
	"context"
	"strings"

	"github.com/mingjiezxc/a2a-agent-hub/internal/apperr"
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
	"github.com/mingjiezxc/a2a-agent-hub/internal/turn"
)

// CreateConversationInput is the POST /api/conversations payload.
type CreateConversationInput struct {
	AgentID string `json:"agent_id"`
	Title   string `json:"title"`
}

// ListConversations returns the caller's conversations, newest first.
func (s *Service) ListConversations(ctx context.Context, userID, agentID string) ([]ConversationDTO, error) {
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return nil, apperr.Unauthorized("请先登录")
	}
	rows, err := s.repo.listConversations(ctx, userID, agentID)
	if err != nil {
		return nil, apperr.Internal(err)
	}
	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.ID)
	}
	activeMap, queuedMap, err := s.repo.queueSummariesForConversations(ctx, ids)
	if err != nil {
		return nil, apperr.Internal(err)
	}
	out := make([]ConversationDTO, 0, len(rows))
	for _, row := range rows {
		dto := ConversationOf(row)
		dto.ActiveTurn = activeMap[row.ID]
		dto.QueuedTurns = queuedMap[row.ID]
		out = append(out, dto)
	}
	return out, nil
}

// GetConversation returns one owned conversation plus its messages.
func (s *Service) GetConversation(ctx context.Context, userID, id string) (*ConversationDTO, []MessageDTO, error) {
	row, err := s.ownedConversation(ctx, userID, id)
	if err != nil {
		return nil, nil, err
	}
	messages, err := s.repo.listMessages(ctx, row.ID)
	if err != nil {
		return nil, nil, apperr.Internal(err)
	}
	dtos := make([]MessageDTO, 0, len(messages))
	for _, m := range messages {
		dtos = append(dtos, MessageOf(m))
	}
	dto := ConversationOf(*row)
	active, queued, err := s.repo.queueSummaries(ctx, row.ID)
	if err != nil {
		return nil, nil, apperr.Internal(err)
	}
	dto.ActiveTurn = active
	dto.QueuedTurns = queued
	open, err := s.repo.openInputRequest(ctx, row.ID)
	if err != nil {
		return nil, nil, apperr.Internal(err)
	}
	if open != nil {
		dto.PendingInput = open.DTO()
		dto.WaitingForInput = true
	} else if latest, err := s.latestTurn(ctx, row.ID); err == nil && latest != nil &&
		latest.State == domain.TurnInputRequired && strings.TrimSpace(row.TaskID) != "" {
		dto.WaitingForInput = true
	}
	return &dto, dtos, nil
}

// ConversationRecord returns the raw conversation row for other services.
func (s *Service) ConversationRecord(ctx context.Context, id string) (*domain.Conversation, error) {
	row, err := s.repo.getConversation(ctx, id)
	if err != nil {
		return nil, err
	}
	out := row.Conversation
	return &out, nil
}

// CreateConversation creates an empty web conversation.
func (s *Service) CreateConversation(ctx context.Context, userID string, in CreateConversationInput) (*ConversationDTO, error) {
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return nil, apperr.Unauthorized("请先登录")
	}
	agentID := strings.TrimSpace(in.AgentID)
	if agentID == "" {
		return nil, apperr.Invalid("agent_id 不能为空")
	}
	agent, err := s.agents.Get(ctx, agentID)
	if err != nil {
		return nil, err
	}
	if err := s.ensureAgentAccess(ctx, userID, agent.ID); err != nil {
		return nil, err
	}
	conv, err := s.createConversation(ctx, ConversationParams{
		UserID:  userID,
		AgentID: agentID,
		Source:  turn.SourceWeb,
		Title:   in.Title,
	})
	if err != nil {
		return nil, err
	}
	row := conversationRow{Conversation: *conv, AgentName: agent.Name}
	dto := ConversationOf(row)
	return &dto, nil
}

// RenameConversation updates a conversation title.
func (s *Service) RenameConversation(ctx context.Context, userID, id, title string) (*ConversationDTO, error) {
	title = strings.TrimSpace(title)
	if title == "" {
		return nil, apperr.Invalid("标题不能为空")
	}
	if runes := []rune(title); len(runes) > 200 {
		title = string(runes[:200])
	}
	row, err := s.ownedConversation(ctx, userID, id)
	if err != nil {
		return nil, err
	}
	row.Title = title
	row.UpdatedAt = s.now()
	if err := s.repo.updateConversation(ctx, row.Conversation); err != nil {
		return nil, apperr.Internal(err)
	}
	dto := ConversationOf(*row)
	return &dto, nil
}

// DeleteConversation removes an owned conversation and its messages/turns.
func (s *Service) DeleteConversation(ctx context.Context, userID, id string) error {
	row, err := s.ownedConversation(ctx, userID, id)
	if err != nil {
		return err
	}
	if _, ok := s.lookupRunningForConversation(row.ID); ok {
		return apperr.Conflict("该会话有正在进行的回复，请先取消")
	}
	if busy, err := s.conversationBusy(ctx, row.ID); err != nil {
		return apperr.Internal(err)
	} else if busy {
		return apperr.Conflict("该会话有排队或正在进行的回复，请先取消")
	}
	if err := s.repo.deleteConversation(ctx, row.ID); err != nil {
		if err == ErrNotFound {
			return ErrNotFound
		}
		return apperr.Internal(err)
	}
	return nil
}

func (s *Service) lookupRunningForConversation(conversationID string) (*runningTurn, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, rt := range s.running {
		if rt.ConversationID == conversationID {
			return rt, true
		}
	}
	return nil, false
}

func (s *Service) ownedConversation(ctx context.Context, userID, id string) (*conversationRow, error) {
	userID = strings.TrimSpace(userID)
	id = strings.TrimSpace(id)
	if userID == "" {
		return nil, apperr.Unauthorized("请先登录")
	}
	if id == "" {
		return nil, ErrNotFound
	}
	row, err := s.repo.getConversation(ctx, id)
	if err != nil {
		return nil, err
	}
	if row.UserID != userID {
		return nil, ErrNotFound
	}
	return row, nil
}
