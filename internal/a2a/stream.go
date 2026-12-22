package a2a

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aclient"

	"github.com/mingjiezxc/a2a-agent-hub/internal/turn"
)

// Outbound trace/identity headers documented in docs/otlp-conventions.md.
const (
	HeaderTraceparent = "traceparent"
	HeaderUserID      = "x-a2a-hub-user-id"
	HeaderAgentID     = "x-a2a-hub-agent-id"
	HeaderTurnID      = "x-a2a-hub-turn-id"
)

// ErrTaskFailed reports that the agent finished a task in a failed state.
var ErrTaskFailed = errors.New("Agent 任务执行失败")

// TaskTracker is an optional Sink extension. When the sink implements it, the
// caller reports task/context ids as soon as the agent announces them, which
// lets the chat service cancel a running task by id.
type TaskTracker interface {
	OnTaskInfo(ctx context.Context, taskID, contextID string)
}

// CallMeta carries per-turn identity, trace context and auth for outbound calls.
type CallMeta struct {
	UserID      string
	AgentID     string
	TurnID      string
	TraceID     string
	Traceparent string
	// Auth is applied per call so a cached client never pins a stale secret.
	Auth Auth
	// HITL requests the kagent human-in-the-loop extension for this call.
	// Only interactive entry points (Web/Lark) set it; inbound A2A and MCP
	// turns must keep their plain-text continuation semantics.
	HITL bool
}

// TraceHeaders renders the W3C and hub identity headers for one call.
func (m CallMeta) TraceHeaders() map[string]string {
	out := make(map[string]string, 4)
	if m.Traceparent != "" {
		out[HeaderTraceparent] = m.Traceparent
	}
	if m.UserID != "" {
		out[HeaderUserID] = m.UserID
	}
	if m.AgentID != "" {
		out[HeaderAgentID] = m.AgentID
	}
	if m.TurnID != "" {
		out[HeaderTurnID] = m.TurnID
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// NewUserMessage builds the outbound user message including hub metadata.
func NewUserMessage(text, contextID, taskID string, meta CallMeta) *a2a.Message {
	return NewUserMessageWithAttachments(text, contextID, taskID, meta, nil)
}

// MessageAttachment is one inbound attachment sent with a user message. Data,
// when non-empty, is inlined as an A2A raw file part; the metadata entry is
// always included so an agent can reach the original object.
type MessageAttachment struct {
	ID        string
	Name      string
	Kind      string
	MIME      string
	SizeBytes int64
	SHA256    string
	Bucket    string
	ObjectKey string
	URL       string
	Data      []byte
}

// NewUserMessageWithAttachments builds the outbound user message including
// hub metadata and any saved attachments. Text is always the first part; each
// attachment with inline bytes follows as a raw file part. The attachment
// metadata is recorded under a2a_hub.attachments so metadata-only delivery and
// larger files remain visible to the agent.
func NewUserMessageWithAttachments(text, contextID, taskID string, meta CallMeta, attachments []MessageAttachment) *a2a.Message {
	parts := make(a2a.ContentParts, 0, len(attachments)+1)
	parts = append(parts, a2a.NewTextPart(text))
	for _, att := range attachments {
		if len(att.Data) == 0 {
			continue
		}
		part := a2a.NewRawPart(att.Data)
		part.Filename = attachmentFilename(att)
		part.MediaType = attachmentMediaType(att)
		part.Metadata = map[string]any{
			"a2a_hub/attachment_id":   att.ID,
			"a2a_hub/attachment_kind": att.Kind,
		}
		parts = append(parts, part)
	}
	msg := a2a.NewMessage(a2a.MessageRoleUser, parts...)
	msg.ContextID = contextID
	msg.TaskID = a2a.TaskID(taskID)
	msg.Metadata = hubMetadataWithAttachments(meta, attachments)
	return msg
}

func attachmentFilename(att MessageAttachment) string {
	if name := strings.TrimSpace(att.Name); name != "" {
		return name
	}
	if kind := strings.TrimSpace(att.Kind); kind != "" {
		return kind
	}
	return "file"
}

func attachmentMediaType(att MessageAttachment) string {
	if mimeType := strings.TrimSpace(att.MIME); mimeType != "" {
		return mimeType
	}
	return "application/octet-stream"
}

// serviceParams merges agent auth and trace headers for a single call.
func (c *Caller) serviceParams(meta CallMeta) a2aclient.ServiceParams {
	params := a2aclient.ServiceParams{}
	for key, value := range meta.Auth.serviceParams() {
		params[key] = value
	}
	for key, value := range meta.TraceHeaders() {
		params.Append(key, value)
	}
	// Extensions are sent as one comma-separated header value. Sending one
	// HTTP header field per extension would be legal, but many servers read
	// only the first field with Header.Get and would miss HITL or usage.
	extensions := make([]string, 0, 2)
	if hasAgentExtension(c.card, kagentUsageExtensionKey) {
		extensions = append(extensions, kagentUsageExtensionKey)
	}
	if meta.HITL && hasAgentExtension(c.card, kagentHITLExtensionKey) {
		extensions = append(extensions, kagentHITLExtensionKey)
	}
	if len(extensions) > 0 {
		params[strings.ToLower(a2a.SvcParamExtensions)] = []string{strings.Join(extensions, ", ")}
	}
	if len(params) == 0 {
		return nil
	}
	return params
}

// SendTurn sends one user message and streams the agent response into sink.
// The returned Result always carries the task/context ids, the final state and
// any reported usage.
func (c *Caller) SendTurn(ctx context.Context, msg *a2a.Message, meta CallMeta, sink turn.Sink) (turn.Result, error) {
	if sink == nil {
		sink = turn.NoopSink{}
	}
	started := time.Now().UTC()
	acc := newAccumulator(sink)
	acc.res.StartedAt = started
	acc.res.TraceID = meta.TraceID

	ctx = a2aclient.AttachServiceParams(ctx, c.serviceParams(meta))
	req := &a2a.SendMessageRequest{Message: msg, Metadata: msg.Metadata}

	if c.streaming {
		for event, err := range c.client.SendStreamingMessage(ctx, req) {
			if err != nil {
				return acc.finish(ctx, err)
			}
			if err := acc.consume(ctx, event); err != nil {
				return acc.finish(ctx, err)
			}
		}
		return acc.finish(ctx, nil)
	}

	result, err := c.client.SendMessage(ctx, req)
	if err != nil {
		return acc.finish(ctx, err)
	}
	if result != nil {
		if err := acc.consume(ctx, result); err != nil {
			return acc.finish(ctx, err)
		}
	}
	return acc.finish(ctx, nil)
}

type accumulator struct {
	sink turn.Sink
	res  turn.Result

	text   strings.Builder
	status strings.Builder

	terminal  bool
	lastState turn.State
	lastNote  string

	seenMessages map[string]struct{}
	// artifact text is de-duplicated per channel so one artifact can carry
	// both reasoning and answer parts without polluting the other.
	answerText         map[string]string
	thoughtText        map[string]string
	reasoningArtifacts map[string]struct{}
	thoughtSink        turn.ThoughtSink
	hasThoughtSink     bool
	toolProgressSink   turn.ToolProgressSink
	thoughts           strings.Builder
	reported           bool
	tools              []turn.ToolCall
	seenTools          map[string]struct{}
	events             int

	// Function-call data parts are correlated with their responses by id (or
	// name when the agent omits ids) so each tool is counted once.
	pendingTools  map[string]*pendingTool
	pendingByName map[string]*pendingTool
	toolOrder     []string
	seenCalls     map[string]struct{}
	seenResults   map[string]struct{}

	// pending is the structured pause request attached to the latest
	// input-required status message, if the agent declared the HITL extension.
	pending *turn.InputRequest
}

// pendingTool is a function call waiting for its response.
type pendingTool struct {
	key     string
	id      string
	name    string
	args    json.RawMessage
	started time.Time
}

func newAccumulator(sink turn.Sink) *accumulator {
	thought, hasThought := turn.ResolveThoughtSink(sink)
	progress, _ := turn.ResolveToolProgressSink(sink)
	return &accumulator{
		sink:               sink,
		seenMessages:       make(map[string]struct{}),
		answerText:         make(map[string]string),
		thoughtText:        make(map[string]string),
		reasoningArtifacts: make(map[string]struct{}),
		thoughtSink:        thought,
		hasThoughtSink:     hasThought,
		toolProgressSink:   progress,
		seenTools:          make(map[string]struct{}),
		pendingTools:       make(map[string]*pendingTool),
		pendingByName:      make(map[string]*pendingTool),
		seenCalls:          make(map[string]struct{}),
		seenResults:        make(map[string]struct{}),
	}
}

func (a *accumulator) consume(ctx context.Context, event a2a.Event) error {
	if event == nil {
		return nil
	}
	a.events++
	switch e := event.(type) {
	case *a2a.Message:
		if err := a.usageAndTools(ctx, e.Metadata); err != nil {
			return err
		}
		if err := a.message(ctx, e, true); err != nil {
			return err
		}
		// A bare message is a terminal response for a non-task interaction.
		return a.setState(ctx, turn.StateCompleted, "")
	case *a2a.Task:
		a.applyIDs(ctx, string(e.ID), e.ContextID)
		if err := a.usageAndTools(ctx, taskMetas(e.Metadata, e.Status.Message)...); err != nil {
			return err
		}
		state, detail := taskState(e.Status.State, e.Status.Message, a.separatesThoughts())
		if state != "" {
			if err := a.setState(ctx, state, detail); err != nil {
				return err
			}
		}
		a.observeHITL(state, e.Status.Message)
		if e.Status.Message != nil {
			if err := a.message(ctx, e.Status.Message, state == turn.StateInputRequired); err != nil {
				return err
			}
		}
		for _, artifact := range e.Artifacts {
			if artifact == nil || artifact.ID == "" {
				continue
			}
			if err := a.artifact(ctx, artifact); err != nil {
				return err
			}
		}
		return nil
	case *a2a.TaskStatusUpdateEvent:
		a.applyIDs(ctx, string(e.TaskID), e.ContextID)
		if err := a.usageAndTools(ctx, taskMetas(e.Metadata, e.Status.Message)...); err != nil {
			return err
		}
		state, detail := taskState(e.Status.State, e.Status.Message, a.separatesThoughts())
		if state != "" {
			if err := a.setState(ctx, state, detail); err != nil {
				return err
			}
		}
		a.observeHITL(state, e.Status.Message)
		if e.Status.Message != nil {
			if err := a.message(ctx, e.Status.Message, state == turn.StateInputRequired); err != nil {
				return err
			}
		}
		return nil
	case *a2a.TaskArtifactUpdateEvent:
		a.applyIDs(ctx, string(e.TaskID), e.ContextID)
		metas := []map[string]any{e.Metadata}
		if e.Artifact != nil {
			metas = append(metas, e.Artifact.Metadata)
		}
		if err := a.usageAndTools(ctx, metas...); err != nil {
			return err
		}
		if e.Artifact != nil {
			if err := a.artifactUpdate(ctx, e.Artifact, e.Append); err != nil {
				return err
			}
		}
		return nil
	default:
		return nil
	}
}

// taskMetas combines event metadata with the status message metadata, where
// some agents report usage.
func taskMetas(eventMeta map[string]any, msg *a2a.Message) []map[string]any {
	metas := []map[string]any{eventMeta}
	if msg != nil {
		metas = append(metas, msg.Metadata)
	}
	return metas
}

func (a *accumulator) applyIDs(ctx context.Context, taskID, contextID string) {
	changed := false
	if taskID != "" && taskID != a.res.TaskID {
		a.res.TaskID = taskID
		changed = true
	}
	if contextID != "" && contextID != a.res.ContextID {
		a.res.ContextID = contextID
		changed = true
	}
	if !changed {
		return
	}
	if tracker, ok := a.sink.(TaskTracker); ok {
		tracker.OnTaskInfo(ctx, a.res.TaskID, a.res.ContextID)
	}
}

// message records an agent message. emit=false keeps status-note text out of
// the answer stream (it is only used as a fallback when the agent produced no
// artifact text at all).
func (a *accumulator) message(ctx context.Context, msg *a2a.Message, emit bool) error {
	if msg == nil {
		return nil
	}
	if msg.ID != "" {
		if _, seen := a.seenMessages[msg.ID]; seen {
			return nil
		}
		a.seenMessages[msg.ID] = struct{}{}
		if msg.Role == a2a.MessageRoleAgent {
			a.res.MessageID = msg.ID
		}
	}
	for _, part := range msg.Parts {
		if part == nil {
			continue
		}
		if text := part.Text(); text != "" {
			if a.separatesThoughts() && IsThoughtPart(part) {
				if err := a.thought(ctx, text); err != nil {
					return err
				}
				continue
			}
			if !emit {
				a.status.WriteString(text)
				continue
			}
			if err := a.delta(ctx, text); err != nil {
				return err
			}
			continue
		}
		if id, name, args, ok := PartFunctionCall(part); ok {
			if err := a.callTool(ctx, id, name, args); err != nil {
				return err
			}
			continue
		}
		if id, name, result, errText, ok := PartFunctionResponse(part); ok {
			if err := a.resultTool(ctx, id, name, result, errText); err != nil {
				return err
			}
			continue
		}
		if artifact, ok := partArtifact(part, ""); ok {
			if err := a.sink.Artifact(ctx, artifact); err != nil {
				return err
			}
		}
	}
	return nil
}

// observeHITL records or clears the structured pause payload carried by a
// status message. An input-required message without a usable HITL payload is a
// legacy pause: it clears the structured request so the caller keeps the old
// plain-text continuation path. A nil message (a task snapshot with no status
// message) leaves the previous observation intact.
func (a *accumulator) observeHITL(state turn.State, msg *a2a.Message) {
	if state != "" && state != turn.StateInputRequired {
		a.pending = nil
		return
	}
	if state != turn.StateInputRequired || msg == nil {
		return
	}
	req, found := ParseHITLRequest(msg)
	if !found {
		a.pending = nil
		return
	}
	req.TaskID = a.res.TaskID
	req.ContextID = a.res.ContextID
	a.pending = req
}

func (a *accumulator) artifact(ctx context.Context, artifact *a2a.Artifact) error {
	return a.artifactUpdate(ctx, artifact, false)
}

// artifactUpdate handles both incremental chunks (append=true) and full
// snapshots (append=false). Some agents, including kagent, send the same full
// text twice: a non-final snapshot and a final one with lastChunk=true. The
// second must not be appended again, so for a snapshot we emit only the suffix
// beyond what was already shown. Non-prefix replacements cannot be retracted
// through the append-only turn sink; they are ignored rather than duplicated.
//
// Text parts marked as reasoning (kagent.dev/a2a/thought) and artifacts whose
// name marks reasoning are routed to the thought channel instead of the answer.
func (a *accumulator) artifactUpdate(ctx context.Context, artifact *a2a.Artifact, appendMode bool) error {
	if artifact == nil {
		return nil
	}
	key := string(artifact.ID)
	if key == "" {
		key = artifact.Name
	}
	separate := a.separatesThoughts()
	if separate && IsReasoningArtifact(artifact.Name) && key != "" {
		a.reasoningArtifacts[key] = struct{}{}
	}
	_, reasoning := a.reasoningArtifacts[key]
	reasoning = separate && (reasoning || IsReasoningArtifact(artifact.Name))
	var answer, thought strings.Builder
	parts := make([]*a2a.Part, 0, len(artifact.Parts))
	for _, part := range artifact.Parts {
		if part == nil {
			continue
		}
		if text := part.Text(); text != "" {
			if reasoning || (separate && IsThoughtPart(part)) {
				thought.WriteString(text)
			} else {
				answer.WriteString(text)
			}
			continue
		}
		if id, name, args, ok := PartFunctionCall(part); ok {
			if err := a.callTool(ctx, id, name, args); err != nil {
				return err
			}
			continue
		}
		if id, name, result, errText, ok := PartFunctionResponse(part); ok {
			if err := a.resultTool(ctx, id, name, result, errText); err != nil {
				return err
			}
			continue
		}
		parts = append(parts, part)
	}

	if err := a.emitArtifactText(ctx, key, a.answerText, answer.String(), appendMode, false); err != nil {
		return err
	}
	if err := a.emitArtifactText(ctx, key, a.thoughtText, thought.String(), appendMode, true); err != nil {
		return err
	}

	for _, part := range parts {
		if surfaced, ok := partArtifact(part, artifact.Name); ok {
			if err := a.sink.Artifact(ctx, surfaced); err != nil {
				return err
			}
		}
	}
	return a.usageAndTools(ctx, artifact.Metadata)
}

// emitArtifactText applies the snapshot/chunk de-duplication rules to one
// channel (answer or thought) and forwards only the new suffix.
func (a *accumulator) emitArtifactText(ctx context.Context, key string, seen map[string]string, full string, appendMode, thought bool) error {
	if key == "" {
		if full == "" {
			return nil
		}
		// No artifact id: cannot distinguish a snapshot from a chunk, so keep
		// the historical append behavior.
		if thought {
			return a.thought(ctx, full)
		}
		return a.delta(ctx, full)
	}
	old := seen[key]
	var emit string
	keepBaseline := false
	switch {
	case appendMode:
		emit = full
	case strings.HasPrefix(full, old):
		emit = full[len(old):]
	case old == "":
		emit = full
	default:
		// The agent replaced the artifact with unrelated content (or a later
		// snapshot omits this channel). There is no retraction primitive in
		// turn.Sink; keep the old text and its baseline instead of duplicating
		// or re-emitting both versions.
		emit = ""
		keepBaseline = true
	}
	if appendMode {
		seen[key] = old + full
	} else if !keepBaseline {
		seen[key] = full
	}
	if emit == "" {
		return nil
	}
	if thought {
		return a.thought(ctx, emit)
	}
	return a.delta(ctx, emit)
}

func (a *accumulator) delta(ctx context.Context, text string) error {
	if text == "" {
		return nil
	}
	a.text.WriteString(text)
	return a.sink.Delta(ctx, text)
}

// separatesThoughts reports whether the sink can render reasoning separately.
// Sinks without ThoughtSink keep the historical behaviour: everything streams
// into the answer in part order.
func (a *accumulator) separatesThoughts() bool { return a.hasThoughtSink }

// thought forwards reasoning text to a sink that can render it separately; the
// answer buffer stays clean. Sinks without ThoughtSink keep the old behaviour
// and receive the text as answer deltas.
func (a *accumulator) thought(ctx context.Context, text string) error {
	if text == "" {
		return nil
	}
	if a.thoughtSink != nil {
		a.thoughts.WriteString(text)
		return a.thoughtSink.Thought(ctx, text)
	}
	return a.delta(ctx, text)
}

// callTool records a function call until its response (or the end of the turn)
// arrives, so repeated task snapshots do not double count it.
func (a *accumulator) callTool(ctx context.Context, id, name string, args json.RawMessage) error {
	key := id
	if key == "" {
		key = "name:" + name
	}
	if _, seen := a.seenCalls[key]; seen {
		return nil
	}
	if _, done := a.seenResults[key]; done {
		// The response arrived before the call snapshot; do not add a
		// second "called" record for an already completed invocation.
		return nil
	}
	if name != "" {
		if _, done := a.seenResults["name:"+name]; done {
			return nil
		}
	}
	a.seenCalls[key] = struct{}{}
	pending := &pendingTool{key: key, id: id, name: name, args: args, started: time.Now()}
	a.pendingTools[key] = pending
	if name != "" {
		a.pendingByName[name] = pending
	}
	a.toolOrder = append(a.toolOrder, key)
	if a.toolProgressSink != nil {
		started := turn.ToolCall{ID: toolCallID(id, name), Name: name, Status: "running", Source: "agent", Args: args}
		if err := a.toolProgressSink.ToolStarted(ctx, started); err != nil {
			return err
		}
	}
	return nil
}

// resultTool emits a completed tool call, correlated with its pending call when
// possible so the panel can show a duration. A response may carry only the call
// id; the pending call supplies the display name and arguments.
func (a *accumulator) resultTool(ctx context.Context, id, name string, result json.RawMessage, errText string) error {
	key := id
	if key == "" {
		key = "name:" + name
	}
	if _, seen := a.seenResults[key]; seen {
		return nil
	}
	pending := a.matchPending(id, name)
	if name == "" {
		if pending == nil {
			// Nothing to correlate and no display name: ignore the response
			// instead of surfacing a nameless tool.
			return nil
		}
		name = pending.name
	}
	a.seenResults[key] = struct{}{}
	status := "ok"
	if errText != "" {
		status = "error"
	}
	tool := turn.ToolCall{ID: toolCallID(id, name), Name: name, Status: status, Source: "agent", Result: result, Error: errText}
	if pending != nil {
		// Also remember the call's own key so a repeated call snapshot cannot
		// start a second pending record.
		a.seenResults[pending.key] = struct{}{}
		delete(a.pendingTools, pending.key)
		if p := a.pendingByName[pending.name]; p == pending {
			delete(a.pendingByName, pending.name)
		}
		tool.Name = pending.name
		tool.ID = toolCallID(pending.id, pending.name)
		tool.Args = pending.args
		tool.DurationMS = int(time.Since(pending.started).Milliseconds())
	} else if tool.ID == "" {
		tool.ID = toolCallID("", name)
	}
	a.tools = append(a.tools, tool)
	return a.sink.Tool(ctx, tool)
}

// matchPending correlates a response with an in-flight call. The id is the
// primary key; a name or a single in-flight call covers responses that only
// carry one side of the pair.
func (a *accumulator) matchPending(id, name string) *pendingTool {
	if id != "" {
		if pending := a.pendingTools[id]; pending != nil {
			return pending
		}
	}
	if name != "" {
		if pending := a.pendingByName[name]; pending != nil {
			return pending
		}
		if pending := a.pendingTools["name:"+name]; pending != nil {
			return pending
		}
	}
	if len(a.pendingTools) == 1 {
		for _, pending := range a.pendingTools {
			return pending
		}
	}
	return nil
}

// flushPendingTools emits calls that never received a response as "called".
// Sink errors are reported to the caller but a failure here must not prevent
// the result from being assembled; callers treat the tool list as observations.
func (a *accumulator) flushPendingTools(ctx context.Context) error {
	for _, key := range a.toolOrder {
		pending, ok := a.pendingTools[key]
		if !ok {
			continue
		}
		delete(a.pendingTools, key)
		if p := a.pendingByName[pending.name]; p == pending {
			delete(a.pendingByName, pending.name)
		}
		tool := turn.ToolCall{ID: toolCallID(pending.id, pending.name), Name: pending.name, Status: "called", Source: "agent", Args: pending.args}
		a.tools = append(a.tools, tool)
		if err := a.sink.Tool(ctx, tool); err != nil {
			return err
		}
	}
	return nil
}

// toolCallID returns the stable invocation id shared by the running event and
// its completion. Agents that omit ids are keyed by name, matching correlation.
func toolCallID(id, name string) string {
	if id != "" {
		return id
	}
	if name != "" {
		return "name:" + name
	}
	return ""
}

func (a *accumulator) setState(ctx context.Context, state turn.State, detail string) error {
	if state == "" {
		return nil
	}
	if state == a.lastState && detail == a.lastNote {
		return nil
	}
	a.lastState = state
	a.lastNote = detail
	a.res.State = state
	if isTerminal(state) {
		a.terminal = true
	} else if state == turn.StateInputRequired {
		a.terminal = true
	}
	return a.sink.Status(ctx, state, detail)
}

func (a *accumulator) usageAndTools(ctx context.Context, metas ...map[string]any) error {
	if usage, ok := ExtractUsage(metas...); ok {
		// Keep the largest report; some agents repeat cumulative totals.
		if usage.TotalTokens >= a.res.Usage.TotalTokens {
			a.res.Usage = usage
		}
		a.reported = true
		if err := a.sink.Usage(ctx, usage); err != nil {
			return err
		}
	}
	// Metadata-declared tools and function-call parts use different identity
	// schemes; an agent that reports both can show one invocation twice. Treat
	// the list as an observation log, not a unique call count.
	for _, tool := range ExtractTools(metas...) {
		key := tool.Name + "|" + tool.Status + "|" + fmt.Sprint(tool.DurationMS)
		if _, ok := a.seenTools[key]; ok {
			continue
		}
		a.seenTools[key] = struct{}{}
		a.tools = append(a.tools, tool)
		if err := a.sink.Tool(ctx, tool); err != nil {
			return err
		}
	}
	return nil
}

func (a *accumulator) finish(ctx context.Context, err error) (turn.Result, error) {
	a.res.FinishedAt = time.Now().UTC()
	// Calls that never got a response are still part of the turn's process log.
	_ = a.flushPendingTools(ctx)
	if a.text.Len() == 0 && a.status.Len() > 0 {
		// Some agents only carry the answer in the final status message.
		a.text.WriteString(a.status.String())
		_ = a.sink.Delta(ctx, a.status.String())
	}
	a.res.Text = a.text.String()
	a.res.Thoughts = a.thoughts.String()
	a.res.Tools = a.tools
	if a.reported {
		a.res.Usage = turn.Usage{
			InputTokens:  a.res.Usage.InputTokens,
			OutputTokens: a.res.Usage.OutputTokens,
			TotalTokens:  a.res.Usage.TotalTokens,
			Source:       "reported",
			Cumulative:   a.res.Usage.Cumulative,
		}
	} else {
		a.res.Usage = turn.Usage{Source: "unknown"}
	}

	if err != nil {
		switch {
		case errors.Is(err, context.Canceled):
			a.res.State = turn.StateCanceled
			_ = a.sink.Status(ctx, turn.StateCanceled, "已取消")
			if !a.reported {
				_ = a.sink.Usage(ctx, a.res.Usage)
			}
			return a.res, nil
		case errors.Is(err, context.DeadlineExceeded):
			a.res.State = turn.StateFailed
			detail := "Agent 响应超时"
			_ = a.sink.Status(ctx, turn.StateFailed, detail)
			if !a.reported {
				_ = a.sink.Usage(ctx, a.res.Usage)
			}
			return a.res, fmt.Errorf("%w: %s", ErrTaskFailed, detail)
		default:
			a.res.State = turn.StateFailed
			detail := err.Error()
			_ = a.sink.Status(ctx, turn.StateFailed, detail)
			if !a.reported {
				_ = a.sink.Usage(ctx, a.res.Usage)
			}
			return a.res, err
		}
	}
	if a.res.Pending == nil && a.res.State == turn.StateInputRequired && a.pending != nil {
		a.pending.TaskID = a.res.TaskID
		a.pending.ContextID = a.res.ContextID
		a.res.Pending = a.pending
	}

	if a.res.State == "" {
		if a.events == 0 {
			a.res.State = turn.StateFailed
			return a.res, fmt.Errorf("%w: Agent 未返回任何事件", ErrTaskFailed)
		}
		// Be lenient with agents that close a stream without a terminal status.
		a.res.State = turn.StateCompleted
		_ = a.sink.Status(ctx, turn.StateCompleted, "")
	}
	if a.res.State == turn.StateFailed {
		detail := a.lastNote
		if detail == "" {
			detail = "未知错误"
		}
		return a.res, fmt.Errorf("%w: %s", ErrTaskFailed, detail)
	}
	if !a.reported {
		_ = a.sink.Usage(ctx, a.res.Usage)
	}
	return a.res, nil
}

func isTerminal(state turn.State) bool {
	switch state {
	case turn.StateCompleted, turn.StateFailed, turn.StateCanceled:
		return true
	}
	return false
}

// taskState maps an A2A task state to the turn contract state. When the sink
// renders reasoning separately, thought parts are excluded from the visible
// detail so they cannot leak into the footer.
func taskState(state a2a.TaskState, msg *a2a.Message, skipThoughts bool) (turn.State, string) {
	detail := ""
	if msg != nil {
		var b strings.Builder
		for _, part := range msg.Parts {
			if part == nil {
				continue
			}
			if skipThoughts && IsThoughtPart(part) {
				continue
			}
			b.WriteString(part.Text())
		}
		detail = b.String()
	}
	switch state {
	case a2a.TaskStateSubmitted:
		return turn.StateSubmitted, detail
	case a2a.TaskStateWorking:
		return turn.StateWorking, detail
	case a2a.TaskStateInputRequired:
		return turn.StateInputRequired, detail
	case a2a.TaskStateAuthRequired:
		return turn.StateInputRequired, detail
	case a2a.TaskStateCompleted:
		return turn.StateCompleted, detail
	case a2a.TaskStateCanceled:
		return turn.StateCanceled, detail
	case a2a.TaskStateFailed, a2a.TaskStateRejected:
		return turn.StateFailed, detail
	default:
		return "", ""
	}
}

func partArtifact(part *a2a.Part, name string) (turn.Artifact, bool) {
	if part == nil {
		return turn.Artifact{}, false
	}
	artifact := turn.Artifact{Name: name, MIME: part.MediaType}
	if url := string(part.URL()); url != "" {
		artifact.URL = url
		return artifact, true
	}
	if data := part.Data(); data != nil {
		raw, err := json.Marshal(data)
		if err != nil {
			return turn.Artifact{}, false
		}
		artifact.Text = string(raw)
		if artifact.MIME == "" {
			artifact.MIME = "application/json"
		}
		return artifact, true
	}
	if raw := part.Raw(); len(raw) > 0 {
		artifact.Text = string(raw)
		return artifact, true
	}
	return turn.Artifact{}, false
}
