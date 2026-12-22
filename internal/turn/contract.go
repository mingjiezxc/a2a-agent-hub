// Package turn defines the transport-agnostic chat turn contract shared by
// the web, Lark and MCP entry points.
package turn

import (
	"context"
	"encoding/json"
	"time"
)

type Source string

const (
	SourceWeb  Source = "web"
	SourceLark Source = "lark"
	SourceMCP  Source = "mcp"
	SourceA2A  Source = "a2a"
)

type State string

const (
	StateSubmitted     State = "submitted"
	StateQueued        State = "queued"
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
	// ForceNewTask suppresses the automatic continuation of an input-required
	// conversation turn. Inbound A2A tasks use it so a new A2A task in the
	// same context cannot accidentally resume the previous task.
	ForceNewTask bool

	// Decision carries a structured answer to a paused HITL request. When set,
	// InputRequestID identifies the Hub record that was claimed for it; Text is
	// the server-generated human-readable summary and TaskID/ContextID come
	// from that record rather than from the conversation's latest task.
	Decision       *InputDecision
	InputRequestID string

	// Lark metadata is set for bot-initiated turns.
	LarkAppID     string
	LarkChatID    string
	LarkThreadID  string
	LarkMessageID string

	// Attachments carries inbound files already saved to object storage.
	// Empty for entry points without attachments.
	Attachments []Attachment
}

// Attachment is one saved inbound file attached to a turn. URL is the
// authenticated hub download path; ObjectKey is the object-store key.
type Attachment struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	MIME      string `json:"mime"`
	SizeBytes int64  `json:"size_bytes"`
	SHA256    string `json:"sha256"`
	Bucket    string `json:"bucket,omitempty"`
	ObjectKey string `json:"object_key,omitempty"`
	URL       string `json:"url,omitempty"`
}

// Usage is token usage reported by an agent. Source is "reported" or "unknown".
type Usage struct {
	InputTokens  int    `json:"input_tokens"`
	OutputTokens int    `json:"output_tokens"`
	TotalTokens  int    `json:"total_tokens"`
	Source       string `json:"source"`
	// Cumulative marks a report that covers the whole A2A task lifetime
	// (kagent's token-usage extension) rather than this turn alone. It stays
	// out of the JSON payload; the usage recorder uses it to subtract the
	// earlier turns so per-turn accounting is not double counted.
	Cumulative bool `json:"-"`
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
	// ID identifies one invocation. It is the upstream function call id when
	// the agent provides one, otherwise a stable name key, so a running call
	// and its completion can be merged by consumers.
	ID         string `json:"id,omitempty"`
	Name       string `json:"name"`
	Status     string `json:"status"`
	Source     string `json:"source"`
	DurationMS int    `json:"duration_ms,omitempty"`
	// Args, Result and Error carry the tool's input and output when the
	// upstream agent exposes them. They are optional so old records stay
	// compatible; the web console renders them in full, while the Lark card
	// keeps its own compact rendering and 30 KB budget.
	Args   json.RawMessage `json:"args,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  string          `json:"error,omitempty"`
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

// ToolProgressSink is an optional Sink extension notified when an agent starts
// a tool call, before its function response arrives. Sinks that render tools
// live can implement it; others keep receiving only completed Tool events.
type ToolProgressSink interface {
	ToolStarted(ctx context.Context, t ToolCall) error
}

// SinkUnwrapper is implemented by sinks that decorate another sink (task
// tracking, instrumentation). It lets optional extensions be resolved through
// the wrapper chain.
type SinkUnwrapper interface {
	Unwrap() Sink
}

// TurnStartSink is an optional Sink extension notified with the Hub turn ID
// once a turn has been registered. It lets transports keep a cancellation
// handle for a turn that is still executing.
type TurnStartSink interface {
	TurnStarted(turnID, conversationID string)
}

// ResolveTurnStartSink walks SinkUnwrapper chains to find TurnStartSink.
func ResolveTurnStartSink(s Sink) (TurnStartSink, bool) {
	for depth := 0; s != nil && depth < 16; depth++ {
		if started, ok := s.(TurnStartSink); ok {
			return started, true
		}
		unwrapper, ok := s.(SinkUnwrapper)
		if !ok {
			return nil, false
		}
		s = unwrapper.Unwrap()
	}
	return nil, false
}

// ResolveThoughtSink walks SinkUnwrapper chains and returns the first sink that
// can render reasoning separately. It returns false when no sink in the chain
// implements ThoughtSink.
func ResolveThoughtSink(s Sink) (ThoughtSink, bool) {
	const maxDepth = 16
	for depth := 0; s != nil && depth < maxDepth; depth++ {
		if thought, ok := s.(ThoughtSink); ok {
			return thought, true
		}
		unwrapper, ok := s.(SinkUnwrapper)
		if !ok {
			return nil, false
		}
		s = unwrapper.Unwrap()
	}
	return nil, false
}

// ResolveToolProgressSink walks SinkUnwrapper chains and returns the first sink
// that can render a tool call as soon as it starts.
func ResolveToolProgressSink(s Sink) (ToolProgressSink, bool) {
	const maxDepth = 16
	for depth := 0; s != nil && depth < maxDepth; depth++ {
		if progress, ok := s.(ToolProgressSink); ok {
			return progress, true
		}
		unwrapper, ok := s.(SinkUnwrapper)
		if !ok {
			return nil, false
		}
		s = unwrapper.Unwrap()
	}
	return nil, false
}

// Result is returned after a turn finishes.
type Result struct {
	ConversationID string
	MessageID      string
	TaskID         string
	ContextID      string
	State          State
	Text           string
	// Thoughts is the reasoning text routed to a ThoughtSink sink. It is kept
	// apart from Text so persisted history can show the process panel.
	Thoughts   string
	Usage      Usage
	Tools      []ToolCall
	TraceID    string
	StartedAt  time.Time
	FinishedAt time.Time
	// Pending is set when the upstream task paused waiting for structured
	// input. It is nil for legacy text-only input-required pauses.
	Pending *InputRequest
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
