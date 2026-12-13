// Package usage defines the usage/tool-call recording contract.
package usage

import (
	"context"

	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
)

// TurnUsage is one turn's token usage report.
type TurnUsage struct {
	UserID         string
	AgentID        string
	ConversationID string
	TurnID         string
	// TaskID links the turns of one A2A task. Cumulative reports cover the
	// task lifetime and are converted to this turn's delta before storage.
	TaskID       string
	Source       string
	InputTokens  int
	OutputTokens int
	TotalTokens  int
	UsageSource  string
	ToolsJSON    string
	TraceID      string
	Cumulative   bool
}

type Recorder interface {
	RecordTurn(ctx context.Context, u TurnUsage) error
	RecordTool(ctx context.Context, t domain.ToolCall) error
}

type Noop struct{}

func (Noop) RecordTurn(context.Context, TurnUsage) error       { return nil }
func (Noop) RecordTool(context.Context, domain.ToolCall) error { return nil }
