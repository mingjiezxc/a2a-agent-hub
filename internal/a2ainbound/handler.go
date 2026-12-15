package a2ainbound

import (
	"context"
	"fmt"
	"iter"
	"strings"

	sdka2a "github.com/a2aproject/a2a-go/v2/a2a"
	asrv "github.com/a2aproject/a2a-go/v2/a2asrv"

	"github.com/mingjiezxc/a2a-agent-hub/internal/auth"
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
)

// inboundHandler adds auth scopes and Hub conversation binding around the
// library RequestHandler. Task ownership and persistence live in taskStore.
type inboundHandler struct {
	asrv.RequestHandler
	chat ChatProvider
}

func (h *inboundHandler) SendMessage(ctx context.Context, req *sdka2a.SendMessageRequest) (sdka2a.SendMessageResult, error) {
	if err := h.prepareSend(ctx, req); err != nil {
		return nil, err
	}
	return h.RequestHandler.SendMessage(ctx, req)
}

func (h *inboundHandler) SendStreamingMessage(ctx context.Context, req *sdka2a.SendMessageRequest) iter.Seq2[sdka2a.Event, error] {
	return func(yield func(sdka2a.Event, error) bool) {
		if err := h.prepareSend(ctx, req); err != nil {
			yield(nil, err)
			return
		}
		for ev, err := range h.RequestHandler.SendStreamingMessage(ctx, req) {
			if !yield(ev, err) {
				return
			}
		}
	}
}

func (h *inboundHandler) GetTask(ctx context.Context, req *sdka2a.GetTaskRequest) (*sdka2a.Task, error) {
	if err := requireScope(ctx, domain.ScopeTasksRead); err != nil {
		return nil, err
	}
	return h.RequestHandler.GetTask(ctx, req)
}

func (h *inboundHandler) ListTasks(ctx context.Context, req *sdka2a.ListTasksRequest) (*sdka2a.ListTasksResponse, error) {
	if err := requireScope(ctx, domain.ScopeTasksRead); err != nil {
		return nil, err
	}
	return h.RequestHandler.ListTasks(ctx, req)
}

func (h *inboundHandler) CancelTask(ctx context.Context, req *sdka2a.CancelTaskRequest) (*sdka2a.Task, error) {
	if err := requireScope(ctx, domain.ScopeChatWrite); err != nil {
		return nil, err
	}
	if req == nil || req.ID == "" {
		return nil, fmt.Errorf("%w: task id is required", sdka2a.ErrInvalidParams)
	}
	// Authorize against the scoped store before the library resolves a live
	// execution by raw task id. Without this a leaked id could cancel another
	// user's or another agent's running task.
	if _, err := h.RequestHandler.GetTask(ctx, &sdka2a.GetTaskRequest{ID: req.ID}); err != nil {
		return nil, err
	}
	return h.RequestHandler.CancelTask(ctx, req)
}

func (h *inboundHandler) SubscribeToTask(ctx context.Context, req *sdka2a.SubscribeToTaskRequest) iter.Seq2[sdka2a.Event, error] {
	return func(yield func(sdka2a.Event, error) bool) {
		if err := requireScope(ctx, domain.ScopeTasksRead); err != nil {
			yield(nil, err)
			return
		}
		if req == nil || req.ID == "" {
			yield(nil, fmt.Errorf("%w: task id is required", sdka2a.ErrInvalidParams))
			return
		}
		// The library resubscribes by task ID against its live execution map
		// without an ownership check, so authorize through the scoped store
		// first. This prevents leaking another user's or agent's event stream.
		if _, err := h.RequestHandler.GetTask(ctx, &sdka2a.GetTaskRequest{ID: req.ID}); err != nil {
			yield(nil, err)
			return
		}
		for ev, err := range h.RequestHandler.SubscribeToTask(ctx, req) {
			if !yield(ev, err) {
				return
			}
		}
	}
}

func (h *inboundHandler) GetExtendedAgentCard(ctx context.Context, req *sdka2a.GetExtendedAgentCardRequest) (*sdka2a.AgentCard, error) {
	if err := requireScope(ctx, domain.ScopeAgentsRead); err != nil {
		return nil, err
	}
	return h.RequestHandler.GetExtendedAgentCard(ctx, req)
}

func (h *inboundHandler) prepareSend(ctx context.Context, req *sdka2a.SendMessageRequest) error {
	if err := requireScope(ctx, domain.ScopeChatWrite); err != nil {
		return err
	}
	if req == nil || req.Message == nil {
		return fmt.Errorf("%w: message is required", sdka2a.ErrInvalidParams)
	}
	msg := req.Message
	if msg.ID == "" {
		return fmt.Errorf("%w: messageId is required", sdka2a.ErrInvalidParams)
	}
	if msg.Role == "" {
		return fmt.Errorf("%w: role is required", sdka2a.ErrInvalidParams)
	}
	if len(msg.Parts) == 0 {
		return fmt.Errorf("%w: parts are required", sdka2a.ErrInvalidParams)
	}
	if _, err := messageText(msg); err != nil {
		return err
	}
	if msg.TaskID != "" {
		// The library loads the task and verifies history/context. The store
		// adds the caller and agent scope check.
		return nil
	}
	p, ok := auth.PrincipalFrom(ctx)
	if !ok {
		return sdka2a.ErrUnauthenticated
	}
	agentID, ok := agentIDFrom(ctx)
	if !ok {
		return sdka2a.ErrUnauthenticated
	}
	conversationID, err := h.chat.ResolveA2AContext(ctx, p.User.ID, agentID, strings.TrimSpace(msg.ContextID))
	if err != nil {
		return asA2AError(err)
	}
	msg.ContextID = conversationID
	return nil
}

func messageText(msg *sdka2a.Message) (string, error) {
	if msg == nil {
		return "", fmt.Errorf("%w: message is required", sdka2a.ErrInvalidParams)
	}
	var b strings.Builder
	for _, part := range msg.Parts {
		if part == nil {
			continue
		}
		text, ok := part.Content.(sdka2a.Text)
		if !ok {
			return "", fmt.Errorf("%w: only text parts are supported", sdka2a.ErrInvalidParams)
		}
		b.WriteString(string(text))
	}
	text := strings.TrimSpace(b.String())
	if text == "" {
		return "", fmt.Errorf("%w: message text is required", sdka2a.ErrInvalidParams)
	}
	return text, nil
}
