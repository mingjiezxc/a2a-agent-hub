package chat

import (
	"context"
	"fmt"
)

// TaskBridge adapts the chat service to the MCP gateway's TaskProvider shape
// (live A2A task lookup and cancellation keyed by agent id + task id).
//
// Wire it as:
//
//	mcp.NewGateway(mcp.Options{ ..., Tasks: chat.TaskBridge{Chat: chatSvc} })
type TaskBridge struct {
	Chat *Service
}

// GetTask implements the MCP TaskProvider interface.
func (b TaskBridge) GetTask(ctx context.Context, userID, agentID, taskID string) (any, error) {
	if b.Chat == nil {
		return nil, fmt.Errorf("chat 服务未配置，无法访问 Agent 任务")
	}
	return b.Chat.GetAgentTaskForUser(ctx, userID, agentID, taskID)
}

// CancelTask implements the MCP TaskProvider interface.
func (b TaskBridge) CancelTask(ctx context.Context, userID, agentID, taskID string) (any, error) {
	if b.Chat == nil {
		return nil, fmt.Errorf("chat 服务未配置，无法取消 Agent 任务")
	}
	return b.Chat.CancelAgentTaskForUser(ctx, userID, agentID, taskID)
}
