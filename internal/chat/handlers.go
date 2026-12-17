package chat

import (
	"context"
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
}

// sseEvent is one server-sent event queued for the client.
type sseEvent struct {
	name string
	data any
}

// chanSink turns sink callbacks into queued SSE events.
type chanSink struct {
	ch  chan<- sseEvent
	ctx context.Context
}

func (s *chanSink) emit(name string, data any) error {
	select {
	case s.ch <- sseEvent{name: name, data: data}:
		return nil
	case <-s.ctx.Done():
		return s.ctx.Err()
	}
}

func (s *chanSink) Status(ctx context.Context, state turn.State, detail string) error {
	return s.emit("status", map[string]any{"state": string(state), "detail": detail})
}

func (s *chanSink) Delta(ctx context.Context, text string) error {
	return s.emit("delta", map[string]any{"text": text})
}

func (s *chanSink) Artifact(ctx context.Context, a turn.Artifact) error {
	return s.emit("artifact", a)
}

func (s *chanSink) Tool(ctx context.Context, t turn.ToolCall) error {
	return s.emit("tool", t)
}

func (s *chanSink) Usage(ctx context.Context, u turn.Usage) error {
	return s.emit("usage", u)
}

const heartbeatInterval = 15 * time.Second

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
	st, err := s.begin(r.Context(), in)
	if err != nil {
		ae := apperr.From(err)
		httpx.WriteSSEError(sse, int(ae.Code), ae.Message, traceID)
		return
	}
	s.streamTurnSSE(r.Context(), sse, traceID, st)
}

// streamTurnSSE publishes one started turn as server-sent events. It is shared
// by a new message and by a structured decision answering a paused task.
func (s *Service) streamTurnSSE(ctx context.Context, sse *httpx.SSE, traceID string, st *turnState) {
	if err := sse.Event("turn.start", map[string]any{
		"turn_id":         st.turnID,
		"conversation_id": st.conversation.ID,
		"message_id":      st.userMsgID,
		"trace_id":        st.traceID,
	}); err != nil {
		// The client is already gone: close the turn instead of leaving it
		// running forever.
		s.abandon(st)
		return
	}

	events := make(chan sseEvent, 64)
	sink := &chanSink{ch: events, ctx: st.ctx}
	go func() {
		defer close(events)
		res, runErr := s.execute(st, sink)
		// execute cancels the turn context on return; the terminal event must
		// still be queued.
		if runErr != nil {
			code, message := failureDetails(runErr, res.State)
			queue(events, sseEvent{name: "error", data: map[string]any{
				"code":     code,
				"message":  message,
				"trace_id": traceID,
			}})
			return
		}
		queue(events, sseEvent{name: "done", data: map[string]any{
			"turn_id":         st.turnID,
			"conversation_id": res.ConversationID,
			"message_id":      res.MessageID,
			"task_id":         res.TaskID,
			"context_id":      res.ContextID,
			"state":           string(res.State),
			"usage":           res.Usage,
			"tools":           res.Tools,
			"text":            res.Text,
			"trace_id":        res.TraceID,
			"pending_input":   pendingInputDTO(res.Pending, st.turnID, st.conversation.ID),
		}})
	}()

	ticker := time.NewTicker(heartbeatInterval)
	defer ticker.Stop()
	for {
		select {
		case ev, ok := <-events:
			if !ok {
				return
			}
			if err := sse.Event(ev.name, ev.data); err != nil {
				return
			}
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
	in, err := s.ClaimInputRequest(r.Context(), user.ID, turn.SourceWeb, recordID, turn.InputDecision{
		Kind:      body.Kind,
		Approvals: body.Approvals,
		Answers:   body.Answers,
	})
	if err != nil {
		ae := apperr.From(err)
		httpx.WriteSSEError(sse, int(ae.Code), ae.Message, traceID)
		return
	}
	st, err := s.begin(r.Context(), in)
	if err != nil {
		ae := apperr.From(err)
		httpx.WriteSSEError(sse, int(ae.Code), ae.Message, traceID)
		return
	}
	s.streamTurnSSE(r.Context(), sse, traceID, st)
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
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"canceled":   true,
		"request_id": recordID,
	}, "ok", httpx.TraceID(r.Context()))
}

// queue delivers a terminal event without blocking forever if the client is
// gone and the buffer is full.
func queue(ch chan<- sseEvent, ev sseEvent) {
	select {
	case ch <- ev:
	case <-time.After(time.Second):
	}
}
