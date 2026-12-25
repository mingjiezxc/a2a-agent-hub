package chat

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/mingjiezxc/a2a-agent-hub/internal/apperr"
	"github.com/mingjiezxc/a2a-agent-hub/internal/auth"
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
	"github.com/mingjiezxc/a2a-agent-hub/internal/httpx"
	"github.com/mingjiezxc/a2a-agent-hub/internal/turn"
)

// Register mounts the conversation and turn routes on mux.
func (s *Service) Register(mux *http.ServeMux) {
	mux.Handle("GET /api/conversations", auth.RequireUser(http.HandlerFunc(s.handleListConversations)))
	mux.Handle("POST /api/conversations", auth.RequireUser(http.HandlerFunc(s.handleCreateConversation)))
	mux.Handle("GET /api/conversations/{id}", auth.RequireUser(http.HandlerFunc(s.handleGetConversation)))
	mux.Handle("PATCH /api/conversations/{id}", auth.RequireUser(http.HandlerFunc(s.handlePatchConversation)))
	mux.Handle("DELETE /api/conversations/{id}", auth.RequireUser(http.HandlerFunc(s.handleDeleteConversation)))
	mux.Handle("POST /api/conversations/{id}/turns", auth.RequireUser(http.HandlerFunc(s.handleCreateTurn)))
	mux.Handle("GET /api/turns/{id}/stream", auth.RequireUser(http.HandlerFunc(s.handleTurnStream)))
	mux.Handle("POST /api/turns/{id}/cancel", auth.RequireUser(http.HandlerFunc(s.handleCancelTurn)))
	mux.Handle("POST /api/input-requests/{id}/answer", auth.RequireUser(http.HandlerFunc(s.handleAnswerInput)))
	mux.Handle("POST /api/input-requests/{id}/cancel", auth.RequireUser(http.HandlerFunc(s.handleCancelInput)))
}

func principalUser(r *http.Request) (domain.User, error) {
	p, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		return domain.User{}, apperr.Unauthorized("请先登录")
	}
	return p.User, nil
}

func (s *Service) handleListConversations(w http.ResponseWriter, r *http.Request) {
	user, err := principalUser(r)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	items, err := s.ListConversations(r.Context(), user.ID, r.URL.Query().Get("agent_id"))
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, items, "ok", httpx.TraceID(r.Context()))
}

func (s *Service) handleCreateConversation(w http.ResponseWriter, r *http.Request) {
	user, err := principalUser(r)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	var in CreateConversationInput
	if err := httpx.DecodeJSON(w, r, &in, 1<<20); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	dto, err := s.CreateConversation(r.Context(), user.ID, in)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, dto, "ok", httpx.TraceID(r.Context()))
}

func (s *Service) handleGetConversation(w http.ResponseWriter, r *http.Request) {
	user, err := principalUser(r)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	conv, messages, err := s.GetConversation(r.Context(), user.ID, r.PathValue("id"))
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"conversation": conv,
		"messages":     messages,
	}, "ok", httpx.TraceID(r.Context()))
}

func (s *Service) handlePatchConversation(w http.ResponseWriter, r *http.Request) {
	user, err := principalUser(r)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	var in struct {
		Title string `json:"title"`
	}
	if err := httpx.DecodeJSON(w, r, &in, 1<<20); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	dto, err := s.RenameConversation(r.Context(), user.ID, r.PathValue("id"), in.Title)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, dto, "ok", httpx.TraceID(r.Context()))
}

func (s *Service) handleDeleteConversation(w http.ResponseWriter, r *http.Request) {
	user, err := principalUser(r)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	if err := s.DeleteConversation(r.Context(), user.ID, r.PathValue("id")); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"deleted": true}, "ok", httpx.TraceID(r.Context()))
}

func (s *Service) handleCancelTurn(w http.ResponseWriter, r *http.Request) {
	user, err := principalUser(r)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	turnID := strings.TrimSpace(r.PathValue("id"))
	canceled, err := s.CancelTurn(r.Context(), user.ID, turnID)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"canceled": canceled, "turn_id": turnID}, "ok", httpx.TraceID(r.Context()))
}

// handleTurnStream attaches to an already queued/running turn and replays the
// turn's buffered events from the start before following it live. It lets a
// Web tab follow a turn started elsewhere (Lark, MCP, or another tab) with the
// same process panel and streaming answer as a locally initiated turn.
func (s *Service) handleTurnStream(w http.ResponseWriter, r *http.Request) {
	user, err := principalUser(r)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	turnID := strings.TrimSpace(r.PathValue("id"))
	row, err := s.repo.getTurn(r.Context(), turnID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			httpx.WriteError(w, r, apperr.NotFound("回合不存在"))
			return
		}
		httpx.WriteError(w, r, apperr.Internal(err))
		return
	}
	// A shared Lark conversation may have been started by another member, so
	// the conversation owner may follow its turn as well as the turn's sender.
	if row.UserID != user.ID {
		if _, ownErr := s.ownedConversation(r.Context(), user.ID, row.ConversationID); ownErr != nil {
			httpx.WriteError(w, r, apperr.NotFound("回合不存在"))
			return
		}
	}
	hub := s.hub(turnID)
	if hub == nil {
		httpx.WriteError(w, r, apperr.NotFound("回合已结束，请刷新会话"))
		return
	}
	sse, err := httpx.NewSSE(w, r)
	if err != nil {
		httpx.WriteError(w, r, apperr.Internal(err))
		return
	}
	traceID := row.TraceID
	if traceID == "" {
		traceID = httpx.TraceID(r.Context())
	}
	s.streamTurnSSE(r.Context(), sse, &queuedAttempt{
		turnID:         row.ID,
		conversationID: row.ConversationID,
		userMessageID:  row.UserMessageID,
		traceID:        traceID,
		hub:            hub,
	})
}

// turnRequest is the POST /api/conversations/{id}/turns payload.
type turnRequest struct {
	Text      string `json:"text"`
	ContextID string `json:"context_id"`
	TaskID    string `json:"task_id"`
}

// inputDecisionRequest is the POST /api/input-requests/{id}/answer payload.
type inputDecisionRequest struct {
	Kind      turn.InputRequestKind       `json:"kind"`
	Approvals []turn.ToolApprovalDecision `json:"approvals"`
	Answers   [][]string                  `json:"answers"`
	Note      string                      `json:"note,omitempty"`
}

// sseEvent is one server-sent event queued for the client. It is also the
// payload type stored in a liveTurn's replay buffer.
type sseEvent struct {
	name string
	data any
}

const heartbeatInterval = 15 * time.Second

// turnEnqueueTimeout bounds detached claim/enqueue work. A browser may close
// the SSE connection immediately after sending (for example when switching
// sessions); the accepted turn or decision must still be persisted and run.
const turnEnqueueTimeout = 30 * time.Second

func (s *Service) handleCreateTurn(w http.ResponseWriter, r *http.Request) {
	user, err := principalUser(r)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	var body turnRequest
	if err := httpx.DecodeJSON(w, r, &body, 1<<20); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	if strings.TrimSpace(body.Text) == "" {
		httpx.WriteError(w, r, apperr.Invalid("消息内容不能为空"))
		return
	}
	row, err := s.ownedConversation(r.Context(), user.ID, r.PathValue("id"))
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}

	sse, err := httpx.NewSSE(w, r)
	if err != nil {
		httpx.WriteError(w, r, apperr.Internal(err))
		return
	}
	traceID := httpx.TraceID(r.Context())

	in := turn.Input{
		UserID:         user.ID,
		AgentID:        row.AgentID,
		ConversationID: row.ID,
		Text:           body.Text,
		// This endpoint is always the browser transport, even when the
		// conversation was originally created by Lark or MCP.
		Source:    turn.SourceWeb,
		ContextID: body.ContextID,
		TaskID:    body.TaskID,
	}
	beginCtx, cancelBegin := context.WithTimeout(context.WithoutCancel(r.Context()), turnEnqueueTimeout)
	defer cancelBegin()
	att, err := s.begin(beginCtx, in)
	if err != nil {
		ae := apperr.From(err)
		httpx.WriteSSEError(sse, int(ae.Code), ae.Message, traceID)
		return
	}
	s.streamTurnSSE(r.Context(), sse, att)
}

// streamTurnSSE follows one queued/running turn as server-sent events. The turn
// itself runs on the chat scheduler, so a client disconnect stops only this
// subscription and never cancels the turn.
func (s *Service) streamTurnSSE(ctx context.Context, sse *httpx.SSE, att *queuedAttempt) {
	if err := sse.Event("turn.start", map[string]any{
		"turn_id":         att.turnID,
		"conversation_id": att.conversationID,
		"message_id":      att.userMessageID,
		"trace_id":        att.traceID,
		"state":           string(turn.StateQueued),
	}); err != nil {
		// The client is already gone; the queued turn still runs in background.
		return
	}

	ticker := time.NewTicker(heartbeatInterval)
	defer ticker.Stop()
	cursor := 0
	for {
		pending, done, res, runErr, wait := att.hub.poll(cursor)
		for _, ev := range pending {
			cursor++
			if err := sse.Event(ev.name, ev.data); err != nil {
				return
			}
		}
		if done {
			if runErr != nil {
				code, message := failureDetails(runErr, res.State)
				_ = sse.Event("error", map[string]any{
					"code":     code,
					"message":  message,
					"trace_id": att.traceID,
				})
				return
			}
			_ = sse.Event("done", map[string]any{
				"turn_id":         att.turnID,
				"conversation_id": att.conversationID,
				"message_id":      res.MessageID,
				"task_id":         res.TaskID,
				"context_id":      res.ContextID,
				"state":           string(res.State),
				"usage":           res.Usage,
				"tools":           res.Tools,
				"text":            res.Text,
				"thoughts":        res.Thoughts,
				"trace_id":        att.traceID,
				"pending_input":   pendingInputDTO(res.Pending, att.turnID, att.conversationID),
			})
			return
		}
		select {
		case <-wait:
		case <-ticker.C:
			if err := sse.Comment("ping"); err != nil {
				return
			}
		case <-ctx.Done():
			return
		}
	}
}

func pendingInputDTO(req *turn.InputRequest, turnID, conversationID string) *turn.InputRecordDTO {
	dto := req.DTO()
	if dto == nil {
		return nil
	}
	dto.TurnID = turnID
	dto.ConversationID = conversationID
	return dto
}

// handleAnswerInput validates and claims a structured decision, then streams
// the resumed turn over SSE. Claiming before begin means a double click fails
// before any new turn row exists.
func (s *Service) handleAnswerInput(w http.ResponseWriter, r *http.Request) {
	user, err := principalUser(r)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	var body inputDecisionRequest
	if err := httpx.DecodeJSON(w, r, &body, 1<<20); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	recordID := strings.TrimSpace(r.PathValue("id"))
	sse, err := httpx.NewSSE(w, r)
	if err != nil {
		httpx.WriteError(w, r, apperr.Internal(err))
		return
	}
	traceID := httpx.TraceID(r.Context())
	opCtx, cancelOp := context.WithTimeout(context.WithoutCancel(r.Context()), turnEnqueueTimeout)
	defer cancelOp()
	in, err := s.ClaimInputRequest(opCtx, user.ID, turn.SourceWeb, recordID, turn.InputDecision{
		Kind:      body.Kind,
		Approvals: body.Approvals,
		Answers:   body.Answers,
		Note:      body.Note,
	})
	if err != nil {
		ae := apperr.From(err)
		httpx.WriteSSEError(sse, int(ae.Code), ae.Message, traceID)
		return
	}
	att, err := s.begin(opCtx, in)
	if err != nil {
		ae := apperr.From(err)
		httpx.WriteSSEError(sse, int(ae.Code), ae.Message, traceID)
		return
	}
	if in.Decision != nil {
		s.notifyInputCardAnswered(in.InputRequestID, *in.Decision, att.turnID)
	}
	s.streamTurnSSE(r.Context(), sse, att)
}

// handleCancelInput closes an open confirmation request and cancels its
// upstream paused task.
func (s *Service) handleCancelInput(w http.ResponseWriter, r *http.Request) {
	user, err := principalUser(r)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	recordID := strings.TrimSpace(r.PathValue("id"))
	if err := s.CancelInputRequest(r.Context(), user.ID, recordID); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	s.notifyInputCardCanceled(recordID)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"canceled":   true,
		"request_id": recordID,
	}, "ok", httpx.TraceID(r.Context()))
}
