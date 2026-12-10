package mcp

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"time"

	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mingjiezxc/a2a-agent-hub/internal/apperr"
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
	"github.com/mingjiezxc/a2a-agent-hub/internal/turn"
)

func stringProperty() map[string]any { return map[string]any{"type": "string"} }

func objectSchema(props map[string]any, required ...string) map[string]any {
	if props == nil {
		props = map[string]any{}
	}
	schema := map[string]any{"type": "object", "properties": props}
	if len(required) > 0 {
		schema["required"] = required
	}
	return schema
}

// addCoreTools registers the five hub tools documented in the API contract.
func (g *Gateway) addCoreTools(s *sdkmcp.Server) {
	s.AddTool(&sdkmcp.Tool{
		Name:        "list_agents",
		Description: "列出当前凭据可访问的 A2A Agent（id、名称、状态、技能）。",
		InputSchema: objectSchema(nil),
	}, g.handleListAgents)

	s.AddTool(&sdkmcp.Tool{
		Name:        "get_agent_card",
		Description: "获取一个 Agent 的 Agent Card（可用 id 或唯一名称指定）。",
		InputSchema: objectSchema(map[string]any{"agent": stringProperty()}, "agent"),
	}, g.handleGetAgentCard)

	s.AddTool(&sdkmcp.Tool{
		Name:        "send_message",
		Description: "向一个 Agent 发送文本消息并等待本轮结果。可传 conversation_id/context_id/task_id 继续上下文。",
		InputSchema: objectSchema(map[string]any{
			"agent":           stringProperty(),
			"message":         stringProperty(),
			"conversation_id": stringProperty(),
			"context_id":      stringProperty(),
			"task_id":         stringProperty(),
		}, "agent", "message"),
	}, g.handleSendMessage)

	s.AddTool(&sdkmcp.Tool{
		Name:        "get_task",
		Description: "查询一个 A2A 任务的状态与最近结果。",
		InputSchema: objectSchema(map[string]any{
			"agent":   stringProperty(),
			"task_id": stringProperty(),
		}, "agent", "task_id"),
	}, g.handleGetTask)

	s.AddTool(&sdkmcp.Tool{
		Name:        "cancel_task",
		Description: "取消一个仍在运行或等待输入的 A2A 任务。",
		InputSchema: objectSchema(map[string]any{
			"agent":   stringProperty(),
			"task_id": stringProperty(),
		}, "agent", "task_id"),
	}, g.handleCancelTask)
}

type agentCardArgs struct {
	Agent string `json:"agent"`
}

type sendMessageArgs struct {
	Agent          string `json:"agent"`
	Message        string `json:"message"`
	ConversationID string `json:"conversation_id"`
	ContextID      string `json:"context_id"`
	TaskID         string `json:"task_id"`
}

type taskArgs struct {
	Agent  string `json:"agent"`
	TaskID string `json:"task_id"`
}

func decodeToolArgs(req *sdkmcp.CallToolRequest, dst any) error {
	if req == nil || req.Params == nil || len(req.Params.Arguments) == 0 {
		return nil
	}
	if err := json.Unmarshal(req.Params.Arguments, dst); err != nil {
		return apperr.Invalid("参数格式错误: " + err.Error())
	}
	return nil
}

func (g *Gateway) handleListAgents(ctx context.Context, req *sdkmcp.CallToolRequest) (*sdkmcp.CallToolResult, error) {
	p, ok := principalOf(ctx, req)
	if !ok {
		return errorResult("未认证的调用"), nil
	}
	res := g.instrument(ctx, p, "list_agents", "mcp", "", "", g.headerOf(req), func(ctx context.Context) (*sdkmcp.CallToolResult, error) {
		if !p.HasScope(domain.ScopeAgentsRead) {
			return errorResult("缺少 scope: " + domain.ScopeAgentsRead), nil
		}
		agents, err := g.allowedAgents(ctx, p)
		if err != nil {
			return errorResult(err.Error()), nil
		}
		summaries := make([]map[string]any, 0, len(agents))
		for _, a := range agents {
			summaries = append(summaries, agentSummary(a))
		}
		return textResult(map[string]any{"agents": summaries}), nil
	})
	return res, nil
}

func (g *Gateway) handleGetAgentCard(ctx context.Context, req *sdkmcp.CallToolRequest) (*sdkmcp.CallToolResult, error) {
	p, ok := principalOf(ctx, req)
	if !ok {
		return errorResult("未认证的调用"), nil
	}
	var args agentCardArgs
	if err := decodeToolArgs(req, &args); err != nil {
		return errorResult(err.Error()), nil
	}
	res := g.instrument(ctx, p, "get_agent_card", "mcp", "", "", g.headerOf(req), func(ctx context.Context) (*sdkmcp.CallToolResult, error) {
		if !p.HasScope(domain.ScopeAgentsRead) {
			return errorResult("缺少 scope: " + domain.ScopeAgentsRead), nil
		}
		a, err := g.resolveAgent(ctx, args.Agent)
		if err != nil {
			return errorResult(err.Error()), nil
		}
		if err := g.ensureAgentAccess(ctx, p, a.ID); err != nil {
			return errorResult(err.Error()), nil
		}
		out := map[string]any{
			"agent_id":         a.ID,
			"name":             a.Name,
			"url":              a.URL,
			"card_url":         a.CardURL,
			"status":           a.Status,
			"status_detail":    a.StatusDetail,
			"protocol_version": a.ProtocolVersion,
			"transport":        a.Transport,
		}
		if strings.TrimSpace(a.CardJSON) != "" && json.Valid([]byte(a.CardJSON)) {
			var card any
			if err := json.Unmarshal([]byte(a.CardJSON), &card); err == nil {
				out["card"] = card
			}
		}
		return textResult(out), nil
	})
	return res, nil
}

func (g *Gateway) handleSendMessage(ctx context.Context, req *sdkmcp.CallToolRequest) (*sdkmcp.CallToolResult, error) {
	p, ok := principalOf(ctx, req)
	if !ok {
		return errorResult("未认证的调用"), nil
	}
	var args sendMessageArgs
	if err := decodeToolArgs(req, &args); err != nil {
		return errorResult(err.Error()), nil
	}
	res := g.instrument(ctx, p, "send_message", "mcp", "", "", g.headerOf(req), func(ctx context.Context) (*sdkmcp.CallToolResult, error) {
		if !p.HasScope(domain.ScopeChatWrite) {
			return errorResult("缺少 scope: " + domain.ScopeChatWrite), nil
		}
		if strings.TrimSpace(args.Message) == "" {
			return errorResult("message 不能为空"), nil
		}
		a, err := g.resolveAgent(ctx, args.Agent)
		if err != nil {
			return errorResult(err.Error()), nil
		}
		if err := g.ensureAgentAccess(ctx, p, a.ID); err != nil {
			return errorResult(err.Error()), nil
		}
		if g.runner == nil {
			return errorResult("聊天服务未配置"), nil
		}
		in := turn.Input{
			UserID:         p.User.ID,
			AgentID:        a.ID,
			ConversationID: strings.TrimSpace(args.ConversationID),
			Text:           args.Message,
			Source:         turn.SourceMCP,
			ContextID:      strings.TrimSpace(args.ContextID),
			TaskID:         strings.TrimSpace(args.TaskID),
		}
		result, err := g.runner.Run(ctx, in, turn.NoopSink{})
		if err != nil {
			return errorResult("发送消息失败: " + err.Error()), nil
		}
		// The chat service creates the conversation when none was supplied;
		// prefer the id it reports and fall back to the caller's input.
		if result.ConversationID == "" {
			result.ConversationID = in.ConversationID
		}
		if result.TaskID != "" {
			g.mem.remember(p.User.ID, a.ID, result)
		}
		if result.Usage.Source == "" {
			result.Usage.Source = domain.UsageSourceUnknown
		}
		if result.Tools == nil {
			result.Tools = []turn.ToolCall{}
		}
		return textResult(sendMessageResponse{
			Message:        result.Text,
			State:          string(result.State),
			TaskID:         result.TaskID,
			ContextID:      result.ContextID,
			MessageID:      result.MessageID,
			ConversationID: result.ConversationID,
			Usage:          result.Usage,
			Tools:          result.Tools,
			TraceID:        result.TraceID,
			StartedAt:      result.StartedAt,
			FinishedAt:     result.FinishedAt,
		}), nil
	})
	return res, nil
}

func (g *Gateway) handleGetTask(ctx context.Context, req *sdkmcp.CallToolRequest) (*sdkmcp.CallToolResult, error) {
	p, ok := principalOf(ctx, req)
	if !ok {
		return errorResult("未认证的调用"), nil
	}
	var args taskArgs
	if err := decodeToolArgs(req, &args); err != nil {
		return errorResult(err.Error()), nil
	}
	res := g.instrument(ctx, p, "get_task", "mcp", "", "", g.headerOf(req), func(ctx context.Context) (*sdkmcp.CallToolResult, error) {
		if !p.HasScope(domain.ScopeTasksRead) {
			return errorResult("缺少 scope: " + domain.ScopeTasksRead), nil
		}
		taskID := strings.TrimSpace(args.TaskID)
		if taskID == "" {
			return errorResult("task_id 不能为空"), nil
		}
		a, err := g.resolveAgent(ctx, args.Agent)
		if err != nil {
			return errorResult(err.Error()), nil
		}
		if err := g.ensureAgentAccess(ctx, p, a.ID); err != nil {
			return errorResult(err.Error()), nil
		}
		view, err := g.getTask(ctx, p.User.ID, a.ID, taskID)
		if err != nil {
			return errorResult(err.Error()), nil
		}
		return textResult(view), nil
	})
	return res, nil
}

func (g *Gateway) handleCancelTask(ctx context.Context, req *sdkmcp.CallToolRequest) (*sdkmcp.CallToolResult, error) {
	p, ok := principalOf(ctx, req)
	if !ok {
		return errorResult("未认证的调用"), nil
	}
	var args taskArgs
	if err := decodeToolArgs(req, &args); err != nil {
		return errorResult(err.Error()), nil
	}
	res := g.instrument(ctx, p, "cancel_task", "mcp", "", "", g.headerOf(req), func(ctx context.Context) (*sdkmcp.CallToolResult, error) {
		if !p.HasScope(domain.ScopeChatWrite) {
			return errorResult("缺少 scope: " + domain.ScopeChatWrite), nil
		}
		taskID := strings.TrimSpace(args.TaskID)
		if taskID == "" {
			return errorResult("task_id 不能为空"), nil
		}
		a, err := g.resolveAgent(ctx, args.Agent)
		if err != nil {
			return errorResult(err.Error()), nil
		}
		if err := g.ensureAgentAccess(ctx, p, a.ID); err != nil {
			return errorResult(err.Error()), nil
		}
		view, err := g.cancelTask(ctx, p.User.ID, a.ID, taskID)
		if err != nil {
			return errorResult(err.Error()), nil
		}
		return textResult(view), nil
	})
	return res, nil
}

func (g *Gateway) getTask(ctx context.Context, userID, agentID, taskID string) (any, error) {
	if g.tasks != nil {
		return g.tasks.GetTask(ctx, userID, agentID, taskID)
	}
	rec, ok := g.mem.get(userID, agentID, taskID)
	if !ok {
		return nil, apperr.NotFound("任务不存在: " + taskID)
	}
	return rec.view(), nil
}

func (g *Gateway) cancelTask(ctx context.Context, userID, agentID, taskID string) (any, error) {
	if g.tasks != nil {
		return g.tasks.CancelTask(ctx, userID, agentID, taskID)
	}
	existing, ok := g.mem.get(userID, agentID, taskID)
	if !ok {
		return nil, apperr.NotFound("任务不存在: " + taskID)
	}
	if isFinalState(existing.Result.State) {
		return nil, apperr.Conflict("任务已结束，无法取消")
	}
	rec, _ := g.mem.cancel(userID, agentID, taskID)
	return rec.view(), nil
}

func isFinalState(s turn.State) bool {
	switch s {
	case turn.StateCompleted, turn.StateFailed, turn.StateCanceled:
		return true
	}
	return false
}

// ── Agent DTO helpers ───────────────────────────────────────────────────────

func agentSummary(a domain.Agent) map[string]any {
	out := map[string]any{
		"id":               a.ID,
		"name":             a.Name,
		"description":      a.Description,
		"url":              a.URL,
		"card_url":         a.CardURL,
		"status":           a.Status,
		"protocol_version": a.ProtocolVersion,
		"transport":        a.Transport,
	}
	if strings.TrimSpace(a.CardJSON) != "" {
		var card map[string]any
		if err := json.Unmarshal([]byte(a.CardJSON), &card); err == nil {
			if v, ok := card["skills"]; ok {
				out["skills"] = v
			}
			if v, ok := card["capabilities"]; ok {
				out["capabilities"] = v
			}
		}
	}
	return out
}

// ── send_message response ───────────────────────────────────────────────────

type sendMessageResponse struct {
	Message        string          `json:"message"`
	State          string          `json:"state"`
	TaskID         string          `json:"task_id,omitempty"`
	ContextID      string          `json:"context_id,omitempty"`
	MessageID      string          `json:"message_id,omitempty"`
	ConversationID string          `json:"conversation_id,omitempty"`
	Usage          turn.Usage      `json:"usage"`
	Tools          []turn.ToolCall `json:"tools"`
	TraceID        string          `json:"trace_id,omitempty"`
	StartedAt      time.Time       `json:"started_at,omitempty"`
	FinishedAt     time.Time       `json:"finished_at,omitempty"`
}

// ── In-memory task registry ─────────────────────────────────────────────────

type memoryTask struct {
	UserID  string
	AgentID string
	Result  turn.Result
}

func (t memoryTask) view() map[string]any {
	out := map[string]any{
		"task_id":         t.Result.TaskID,
		"agent_id":        t.AgentID,
		"state":           string(t.Result.State),
		"message":         t.Result.Text,
		"context_id":      t.Result.ContextID,
		"message_id":      t.Result.MessageID,
		"conversation_id": t.Result.ConversationID,
		"usage":           t.Result.Usage,
		"tools":           t.Result.Tools,
		"trace_id":        t.Result.TraceID,
		"started_at":      t.Result.StartedAt,
		"finished_at":     t.Result.FinishedAt,
	}
	return out
}

type memoryTasks struct {
	mu    sync.Mutex
	tasks map[string]memoryTask
	order []string
}

func newMemoryTasks() *memoryTasks {
	return &memoryTasks{tasks: make(map[string]memoryTask)}
}

func (m *memoryTasks) remember(userID, agentID string, result turn.Result) {
	if result.TaskID == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.tasks[result.TaskID]; !exists {
		m.order = append(m.order, result.TaskID)
	}
	m.tasks[result.TaskID] = memoryTask{UserID: userID, AgentID: agentID, Result: result}
	for len(m.order) > 1000 {
		oldest := m.order[0]
		m.order = m.order[1:]
		delete(m.tasks, oldest)
	}
}

func (m *memoryTasks) get(userID, agentID, taskID string) (memoryTask, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.tasks[taskID]
	if !ok || t.UserID != userID || t.AgentID != agentID {
		return memoryTask{}, false
	}
	return t, true
}

func (m *memoryTasks) cancel(userID, agentID, taskID string) (memoryTask, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.tasks[taskID]
	if !ok || t.UserID != userID || t.AgentID != agentID {
		return memoryTask{}, false
	}
	if isFinalState(t.Result.State) {
		return t, true
	}
	t.Result.State = turn.StateCanceled
	m.tasks[taskID] = t
	return t, true
}
