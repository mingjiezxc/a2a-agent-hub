// Package turn defines the transport-agnostic chat turn contract shared by
// the web, Lark and MCP entry points.
package turn

import (
	"context"
	"time"
)

type Source string

const (
	SourceWeb  Source = "web"
	SourceLark Source = "lark"
	SourceMCP  Source = "mcp"
)

type State string

const (
	StateSubmitted     State = "submitted"
	StateWorking       State = "working"
	StateInputRequired State = "input_required"
	StateCompleted     State = "completed"
	StateFailed        State = "failed"
	StateCanceled      State = "canceled"
)

// Input describes one user turn.
type Input struct {
	UserID         string
	AgentID        string
	ConversationID string
	Text           string
	Source         Source

	// ContextID continues a multi-turn A2A context.
	ContextID string
	// TaskID continues an interrupted/input-required A2A task.
	TaskID string

	// Lark metadata is set for bot-initiated turns.
	LarkAppID     string
	LarkChatID    string
	LarkThreadID  string
	LarkMessageID string
}

// Usage is token usage reported by an agent. Source is "reported" or "unknown".
type Usage struct {
	InputTokens  int    `json:"input_tokens"`
	OutputTokens int    `json:"output_tokens"`
	TotalTokens  int    `json:"total_tokens"`
	Source       string `json:"source"`
}

// Artifact is a non-text A2A artifact surfaced to a sink.
type Artifact struct {
	Name string `json:"name,omitempty"`
	MIME string `json:"mime,omitempty"`
	Text string `json:"text,omitempty"`
	URL  string `json:"url,omitempty"`
}

// ToolCall is a tool invocation observed during a turn.
type ToolCall struct {
	Name       string `json:"name"`
	Status     string `json:"status"`
	Source     string `json:"source"`
	DurationMS int    `json:"duration_ms,omitempty"`
}

// Sink receives streaming turn events. Implementations must be safe for the
// single goroutine that runs the turn.
type Sink interface {
	Status(ctx context.Context, state State, detail string) error
	Delta(ctx context.Context, text string) error
	Artifact(ctx context.Context, a Artifact) error
	Tool(ctx context.Context, t ToolCall) error
	Usage(ctx context.Context, u Usage) error
}

// ThoughtSink is an optional Sink extension. When a sink implements it, agent
// reasoning is delivered through Thought instead of Delta so it can be rendered
// apart from the answer. Sinks that do not implement it keep the historical
// behaviour: the text is streamed into the answer.
type ThoughtSink interface {
	Thought(ctx context.Context, text string) error
}

// Result is returned after a turn finishes.
type Result struct {
	ConversationID string
	MessageID      string
	TaskID         string
	ContextID      string
	State          State
	Text           string
	Usage          Usage
	Tools          []ToolCall
	TraceID        string
	StartedAt      time.Time
	FinishedAt     time.Time
}

// Runner executes a turn for any entry point.
type Runner interface {
	Run(ctx context.Context, in Input, sink Sink) (Result, error)
}

// NoopSink discards all events.
type NoopSink struct{}

func (NoopSink) Status(context.Context, State, string) error { return nil }
func (NoopSink) Delta(context.Context, string) error         { return nil }
func (NoopSink) Artifact(context.Context, Artifact) error    { return nil }
func (NoopSink) Tool(context.Context, ToolCall) error        { return nil }
func (NoopSink) Usage(context.Context, Usage) error          { return nil }
