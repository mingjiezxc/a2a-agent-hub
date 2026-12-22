package a2a

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"

	"github.com/mingjiezxc/a2a-agent-hub/internal/turn"
)

// recordingSink captures every sink callback for assertions.
type recordingSink struct {
	mu        sync.Mutex
	statuses  []turn.State
	details   []string
	deltas    []string
	artifacts []turn.Artifact
	tools     []turn.ToolCall
	usages    []turn.Usage
	failAfter int
}

func (s *recordingSink) Status(_ context.Context, state turn.State, detail string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.statuses = append(s.statuses, state)
	s.details = append(s.details, detail)
	return nil
}

func (s *recordingSink) Delta(_ context.Context, text string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.deltas = append(s.deltas, text)
	return nil
}

func (s *recordingSink) Artifact(_ context.Context, a turn.Artifact) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.artifacts = append(s.artifacts, a)
	return nil
}

func (s *recordingSink) Tool(_ context.Context, t turn.ToolCall) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tools = append(s.tools, t)
	return nil
}

func (s *recordingSink) Usage(_ context.Context, u turn.Usage) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.usages = append(s.usages, u)
	return nil
}

func (s *recordingSink) text() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return strings.Join(s.deltas, "")
}

func (s *recordingSink) hasDelta() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.deltas) > 0
}

func TestSendTurnStreamingEcho(t *testing.T) {
	agentServer := newFakeAgent(t, echoExecutor(t), true)
	factory := newFactory(t, true)
	caller := mustCaller(t, factory, targetFor(agentServer, Auth{}))

	sink := &recordingSink{}
	msg := NewUserMessage("你好", "", "", CallMeta{UserID: "u_1", AgentID: "ag_test", TurnID: "tr_1", TraceID: "trace-1"})
	result, err := caller.SendTurn(context.Background(), msg, CallMeta{UserID: "u_1", AgentID: "ag_test", TurnID: "tr_1", TraceID: "trace-1"}, sink)
	if err != nil {
		t.Fatalf("send turn: %v", err)
	}
	if result.State != turn.StateCompleted {
		t.Fatalf("state = %q", result.State)
	}
	if result.Text != "Hello, 你好" {
		t.Fatalf("text = %q", result.Text)
	}
	if result.TaskID == "" || result.ContextID == "" {
		t.Fatalf("task/context ids missing: %+v", result)
	}
	if result.Usage.InputTokens != 128 || result.Usage.OutputTokens != 64 || result.Usage.TotalTokens != 192 || result.Usage.Source != "reported" {
		t.Fatalf("usage = %+v", result.Usage)
	}
	if len(result.Tools) != 1 || result.Tools[0].Name != "web_search" || result.Tools[0].DurationMS != 120 || result.Tools[0].Source != "agent" {
		t.Fatalf("tools = %+v", result.Tools)
	}
	if len(sink.deltas) < 2 {
		t.Fatalf("expected incremental deltas, got %v", sink.deltas)
	}
	if len(sink.statuses) == 0 || sink.statuses[len(sink.statuses)-1] != turn.StateCompleted {
		t.Fatalf("statuses = %v", sink.statuses)
	}
	if got := agentServer.lastHeader(HeaderUserID); got != "u_1" {
		t.Fatalf("x-a2a-hub-user-id = %q", got)
	}
	if got := agentServer.lastHeader(HeaderAgentID); got != "ag_test" {
		t.Fatalf("x-a2a-hub-agent-id = %q", got)
	}
	if got := agentServer.lastHeader(HeaderTurnID); got != "tr_1" {
		t.Fatalf("x-a2a-hub-turn-id = %q", got)
	}
}

func TestSendTurnPropagatesAuthHeader(t *testing.T) {
	agentServer := newFakeAgent(t, echoExecutor(t), true)
	factory := newFactory(t, true)
	caller := mustCaller(t, factory, targetFor(agentServer, Auth{}))

	meta := CallMeta{UserID: "u_1", AgentID: "ag_test", Auth: Auth{Type: AuthBearer, Token: "abc123"}}
	msg := NewUserMessage("hi", "", "", meta)
	if _, err := caller.SendTurn(context.Background(), msg, meta, turn.NoopSink{}); err != nil {
		t.Fatalf("send turn: %v", err)
	}
	if got := agentServer.lastHeader("Authorization"); got != "Bearer abc123" {
		t.Fatalf("authorization = %q", got)
	}

	custom := CallMeta{UserID: "u_1", AgentID: "ag_test", Auth: Auth{Type: AuthHeader, HeaderName: "X-Api-Key", Token: "k-1"}}
	if _, err := caller.SendTurn(context.Background(), NewUserMessage("hi", "", "", custom), custom, turn.NoopSink{}); err != nil {
		t.Fatalf("send turn with header auth: %v", err)
	}
	if got := agentServer.lastHeader("X-Api-Key"); got != "k-1" {
		t.Fatalf("x-api-key = %q", got)
	}
}

func TestSendTurnActivatesKagentUsageExtension(t *testing.T) {
	agentServer := newFakeAgentWithExtensions(t, echoExecutor(t), true,
		a2a.AgentExtension{URI: kagentUsageExtensionKey, Description: "Task-lifetime token usage"})
	factory := newFactory(t, true)
	caller := mustCaller(t, factory, targetFor(agentServer, Auth{}))

	meta := CallMeta{UserID: "u_1", AgentID: "ag_test", TurnID: "tr_1"}
	if _, err := caller.SendTurn(context.Background(), NewUserMessage("hi", "", "", meta), meta, turn.NoopSink{}); err != nil {
		t.Fatalf("send turn: %v", err)
	}
	if got := agentServer.lastHeader(a2a.SvcParamExtensions); got != kagentUsageExtensionKey {
		t.Fatalf("A2A-Extensions = %q; want %q", got, kagentUsageExtensionKey)
	}
}

func TestSendTurnSkipsUnadvertisedUsageExtension(t *testing.T) {
	agentServer := newFakeAgent(t, echoExecutor(t), true)
	factory := newFactory(t, true)
	caller := mustCaller(t, factory, targetFor(agentServer, Auth{}))

	if _, err := caller.SendTurn(context.Background(), NewUserMessage("hi", "", "", CallMeta{}), CallMeta{}, turn.NoopSink{}); err != nil {
		t.Fatalf("send turn: %v", err)
	}
	if got := agentServer.lastHeader(a2a.SvcParamExtensions); got != "" {
		t.Fatalf("A2A-Extensions = %q; want no activation", got)
	}
}

func TestSendTurnReadsKagentUsageExtension(t *testing.T) {
	agentServer := newFakeAgentWithExtensions(t, kagentUsageExecutor(t), true,
		a2a.AgentExtension{URI: kagentUsageExtensionKey})
	factory := newFactory(t, true)
	caller := mustCaller(t, factory, targetFor(agentServer, Auth{}))

	result, err := caller.SendTurn(context.Background(), NewUserMessage("hi", "", "", CallMeta{}), CallMeta{}, turn.NoopSink{})
	if err != nil {
		t.Fatalf("send turn: %v", err)
	}
	want := turn.Usage{InputTokens: 1300, OutputTokens: 250, TotalTokens: 1550, Source: "reported", Cumulative: true}
	if result.Usage != want {
		t.Fatalf("usage = %+v; want %+v", result.Usage, want)
	}
}

func TestAccumulatorReadsKagentUsageFromTaskMetadata(t *testing.T) {
	acc := newAccumulator(&recordingSink{})
	task := &a2a.Task{
		ID:        "task-1",
		ContextID: "ctx-1",
		Metadata: map[string]any{
			kagentUsageExtensionKey: map[string]any{
				"inputTokens":     float64(1300),
				"outputTokens":    float64(210),
				"reasoningTokens": float64(40),
				"totalTokens":     float64(1550),
			},
		},
		Status: a2a.TaskStatus{State: a2a.TaskStateCompleted},
	}
	if err := acc.consume(context.Background(), task); err != nil {
		t.Fatalf("consume task: %v", err)
	}
	result, err := acc.finish(context.Background(), nil)
	if err != nil {
		t.Fatalf("finish: %v", err)
	}
	want := turn.Usage{InputTokens: 1300, OutputTokens: 250, TotalTokens: 1550, Source: "reported", Cumulative: true}
	if result.Usage != want {
		t.Fatalf("usage = %+v; want %+v", result.Usage, want)
	}
}

func TestSendTurnInputRequired(t *testing.T) {
	agentServer := newFakeAgent(t, echoExecutor(t), true)
	factory := newFactory(t, true)
	caller := mustCaller(t, factory, targetFor(agentServer, Auth{}))

	sink := &recordingSink{}
	result, err := caller.SendTurn(context.Background(), NewUserMessage("input_required", "", "", CallMeta{}), CallMeta{}, sink)
	if err != nil {
		t.Fatalf("send turn: %v", err)
	}
	if result.State != turn.StateInputRequired {
		t.Fatalf("state = %q", result.State)
	}
	if result.TaskID == "" {
		t.Fatal("expected a task id for the paused task")
	}
	if !strings.Contains(result.Text, "请补充城市信息") {
		t.Fatalf("text = %q", result.Text)
	}
	// Unknown usage must be recorded as unknown, never estimated.
	if result.Usage.Source != "unknown" || result.Usage.TotalTokens != 0 {
		t.Fatalf("usage = %+v", result.Usage)
	}
}

func TestSendTurnFailedState(t *testing.T) {
	agentServer := newFakeAgent(t, echoExecutor(t), true)
	factory := newFactory(t, true)
	caller := mustCaller(t, factory, targetFor(agentServer, Auth{}))

	result, err := caller.SendTurn(context.Background(), NewUserMessage("fail", "", "", CallMeta{}), CallMeta{}, turn.NoopSink{})
	if err == nil {
		t.Fatal("expected an error for a failed task")
	}
	if !errors.Is(err, ErrTaskFailed) {
		t.Fatalf("error = %v", err)
	}
	if result.State != turn.StateFailed {
		t.Fatalf("state = %q", result.State)
	}
}

func TestSendTurnCanceledByContext(t *testing.T) {
	agentServer := newFakeAgent(t, cancelableExecutor(t), true)
	factory := newFactory(t, true)
	caller := mustCaller(t, factory, targetFor(agentServer, Auth{}))

	ctx, cancel := context.WithCancel(context.Background())
	sink := &recordingSink{}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for !sink.hasDelta() {
			time.Sleep(5 * time.Millisecond)
		}
		cancel()
	}()
	result, err := caller.SendTurn(ctx, NewUserMessage("slow", "", "", CallMeta{}), CallMeta{}, sink)
	<-done
	if err != nil {
		t.Fatalf("cancel should not surface an error: %v", err)
	}
	if result.State != turn.StateCanceled {
		t.Fatalf("state = %q", result.State)
	}
	if result.Text != "partial " {
		t.Fatalf("text = %q", result.Text)
	}
}

func TestSendTurnNonStreaming(t *testing.T) {
	agentServer := newFakeAgent(t, echoExecutor(t), false)
	factory := newFactory(t, true)
	caller := mustCaller(t, factory, targetFor(agentServer, Auth{}))
	if caller.Streaming() {
		t.Fatal("expected a non-streaming caller")
	}
	sink := &recordingSink{}
	result, err := caller.SendTurn(context.Background(), NewUserMessage("你好", "", "", CallMeta{}), CallMeta{}, sink)
	if err != nil {
		t.Fatalf("send turn: %v", err)
	}
	if result.State != turn.StateCompleted {
		t.Fatalf("state = %q", result.State)
	}
	if result.Text != "Hello, 你好" {
		t.Fatalf("text = %q", result.Text)
	}
	if result.Usage.TotalTokens != 192 {
		t.Fatalf("usage = %+v", result.Usage)
	}
}

func TestSendTurnLegacyV03(t *testing.T) {
	legacyServer := newLegacyFakeAgent(t, echoExecutor(t))
	factory := newFactory(t, true)
	caller := mustCaller(t, factory, targetFor(legacyServer, Auth{}))
	if !caller.Legacy() {
		t.Fatal("expected a legacy (v0.3) caller")
	}
	sink := &recordingSink{}
	result, err := caller.SendTurn(context.Background(), NewUserMessage("你好", "", "", CallMeta{}), CallMeta{}, sink)
	if err != nil {
		t.Fatalf("send legacy turn: %v", err)
	}
	if result.State != turn.StateCompleted {
		t.Fatalf("state = %q", result.State)
	}
	if !strings.Contains(result.Text, "Hello, ") || !strings.Contains(result.Text, "你好") {
		t.Fatalf("text = %q", result.Text)
	}
}

// taskIDSink records the first task id the caller reports.
type taskIDSink struct {
	sink   *recordingSink
	taskID chan string
	once   sync.Once
}

func (s *taskIDSink) Status(ctx context.Context, state turn.State, detail string) error {
	return s.sink.Status(ctx, state, detail)
}

func (s *taskIDSink) Delta(ctx context.Context, text string) error {
	return s.sink.Delta(ctx, text)
}

func (s *taskIDSink) Artifact(ctx context.Context, a turn.Artifact) error {
	return s.sink.Artifact(ctx, a)
}

func (s *taskIDSink) Tool(ctx context.Context, t turn.ToolCall) error {
	return s.sink.Tool(ctx, t)
}

func (s *taskIDSink) Usage(ctx context.Context, u turn.Usage) error {
	return s.sink.Usage(ctx, u)
}

func (s *taskIDSink) OnTaskInfo(ctx context.Context, taskID, contextID string) {
	if taskID == "" {
		return
	}
	s.once.Do(func() { s.taskID <- taskID })
}

var _ turn.Sink = (*taskIDSink)(nil)
var _ TaskTracker = (*taskIDSink)(nil)

func TestGetTaskAndCancelTask(t *testing.T) {
	agentServer := newFakeAgent(t, cancelableExecutor(t), true)
	factory := newFactory(t, true)
	caller := mustCaller(t, factory, targetFor(agentServer, Auth{}))

	ctx := context.Background()
	sink := &taskIDSink{sink: &recordingSink{}, taskID: make(chan string, 1)}
	streamCtx, cancelStream := context.WithCancel(ctx)
	defer cancelStream()

	runErr := make(chan error, 1)
	go func() {
		_, err := caller.SendTurn(streamCtx, NewUserMessage("slow", "", "", CallMeta{}), CallMeta{}, sink)
		runErr <- err
	}()

	var taskID string
	select {
	case taskID = <-sink.taskID:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for the task id")
	}

	task, err := caller.GetTask(ctx, taskID)
	if err != nil {
		t.Fatalf("get task: %v", err)
	}
	if string(task.ID) != taskID {
		t.Fatalf("task id = %q", task.ID)
	}
	if err := caller.CancelTask(ctx, taskID); err != nil {
		t.Fatalf("cancel task: %v", err)
	}
	select {
	case <-runErr:
	case <-time.After(5 * time.Second):
		t.Fatal("stream did not finish after cancel")
	}
	cancelStream()
}

func TestAccumulatorReadsStatusMessageMetadata(t *testing.T) {
	sink := &recordingSink{}
	acc := newAccumulator(sink)
	msg := a2a.NewMessage(a2a.MessageRoleAgent, a2a.NewTextPart("全部完成"))
	msg.ID = "msg-1"
	msg.Metadata = map[string]any{
		"usage": map[string]any{"input_tokens": 5, "output_tokens": 7},
		"tools": []any{map[string]any{"name": "lookup", "status": "ok"}},
	}
	event := &a2a.TaskStatusUpdateEvent{
		TaskID:    "task-1",
		ContextID: "ctx-1",
		Status:    a2a.TaskStatus{State: a2a.TaskStateCompleted, Message: msg},
	}
	if err := acc.consume(context.Background(), event); err != nil {
		t.Fatalf("consume: %v", err)
	}
	res, err := acc.finish(context.Background(), nil)
	if err != nil {
		t.Fatalf("finish: %v", err)
	}
	if res.Usage.InputTokens != 5 || res.Usage.OutputTokens != 7 || res.Usage.TotalTokens != 12 || res.Usage.Source != "reported" {
		t.Fatalf("usage = %+v", res.Usage)
	}
	if len(res.Tools) != 1 || res.Tools[0].Name != "lookup" {
		t.Fatalf("tools = %+v", res.Tools)
	}
	if res.TaskID != "task-1" || res.ContextID != "ctx-1" {
		t.Fatalf("ids = %q/%q", res.TaskID, res.ContextID)
	}
	// The completion note becomes the answer only when nothing else streamed.
	if res.Text != "全部完成" {
		t.Fatalf("text = %q", res.Text)
	}
}

func TestAccumulatorDeduplicatesReplacementArtifactSnapshot(t *testing.T) {
	sink := &recordingSink{}
	acc := newAccumulator(sink)
	ctx := context.Background()
	artifact := &a2a.Artifact{ID: "art-1", Parts: []*a2a.Part{a2a.NewTextPart("OK")}}
	if err := acc.consume(ctx, &a2a.TaskArtifactUpdateEvent{TaskID: "t", ContextID: "c", Artifact: artifact}); err != nil {
		t.Fatal(err)
	}
	// kagent sends the same snapshot again with lastChunk=true and append=false.
	if err := acc.consume(ctx, &a2a.TaskArtifactUpdateEvent{TaskID: "t", ContextID: "c", Artifact: artifact, LastChunk: true}); err != nil {
		t.Fatal(err)
	}
	res, err := acc.finish(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Text != "OK" {
		t.Fatalf("text = %q, want OK", res.Text)
	}
	if got := sink.text(); got != "OK" {
		t.Fatalf("deltas = %q, want OK", got)
	}
}

func TestAccumulatorAppendsIncrementalArtifactChunks(t *testing.T) {
	sink := &recordingSink{}
	acc := newAccumulator(sink)
	ctx := context.Background()
	for _, chunk := range []string{"A", "B", "C"} {
		if err := acc.consume(ctx, &a2a.TaskArtifactUpdateEvent{
			TaskID: "t", ContextID: "c",
			Artifact: &a2a.Artifact{ID: "art-2", Parts: []*a2a.Part{a2a.NewTextPart(chunk)}},
			Append:   true,
		}); err != nil {
			t.Fatal(err)
		}
	}
	res, err := acc.finish(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Text != "ABC" {
		t.Fatalf("text = %q, want ABC", res.Text)
	}
}

// thoughtSink also implements turn.ThoughtSink so reasoning stays out of the
// answer.
type thoughtSink struct {
	*recordingSink

	mu       sync.Mutex
	thoughts []string
}

func newThoughtSink() *thoughtSink {
	return &thoughtSink{recordingSink: &recordingSink{}}
}

func (s *thoughtSink) Thought(_ context.Context, text string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.thoughts = append(s.thoughts, text)
	return nil
}

func (s *thoughtSink) thoughtText() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return strings.Join(s.thoughts, "")
}

func thoughtPart(text string) *a2a.Part {
	part := a2a.NewTextPart(text)
	part.SetMeta(kagentThoughtKey, true)
	return part
}

func functionPart(id, name, partType string) *a2a.Part {
	part := a2a.NewDataPart(map[string]any{"id": id, "name": name})
	part.SetMeta(kagentPartTypeKey, partType)
	return part
}

func artifactEvent(id string, appendMode bool, parts ...*a2a.Part) *a2a.TaskArtifactUpdateEvent {
	return &a2a.TaskArtifactUpdateEvent{
		TaskID:    "task-1",
		ContextID: "ctx-1",
		Append:    appendMode,
		Artifact:  &a2a.Artifact{ID: a2a.ArtifactID(id), Parts: parts},
	}
}

func TestAccumulatorRoutesThoughtPartsToThoughtSink(t *testing.T) {
	sink := newThoughtSink()
	acc := newAccumulator(sink)
	ctx := context.Background()
	if err := acc.consume(ctx, artifactEvent("art-1", false, thoughtPart("先想一想"), a2a.NewTextPart("最终答案"))); err != nil {
		t.Fatal(err)
	}
	res, err := acc.finish(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := sink.text(); got != "最终答案" {
		t.Fatalf("answer deltas = %q", got)
	}
	if got := sink.thoughtText(); got != "先想一想" {
		t.Fatalf("thought stream = %q", got)
	}
	if res.Text != "最终答案" {
		t.Fatalf("result text = %q, want the answer only", res.Text)
	}
}

func TestAccumulatorThoughtFallsBackToDeltasWithoutThoughtSink(t *testing.T) {
	sink := &recordingSink{}
	acc := newAccumulator(sink)
	ctx := context.Background()
	if err := acc.consume(ctx, artifactEvent("art-1", false, thoughtPart("思考"), a2a.NewTextPart("答案"))); err != nil {
		t.Fatal(err)
	}
	if got := sink.text(); got != "思考答案" {
		t.Fatalf("compat deltas = %q", got)
	}
}

func TestAccumulatorRoutesReasoningNamedArtifact(t *testing.T) {
	sink := newThoughtSink()
	acc := newAccumulator(sink)
	ctx := context.Background()
	event := &a2a.TaskArtifactUpdateEvent{
		TaskID: "task-1", ContextID: "ctx-1",
		Artifact: &a2a.Artifact{ID: "art-1", Name: "thoughts", Parts: []*a2a.Part{a2a.NewTextPart("推理")}},
	}
	if err := acc.consume(ctx, event); err != nil {
		t.Fatal(err)
	}
	if got := sink.text(); got != "" {
		t.Fatalf("answer = %q, want empty", got)
	}
	if got := sink.thoughtText(); got != "推理" {
		t.Fatalf("thought = %q", got)
	}
}

func TestAccumulatorSeparatesChannelsPerArtifact(t *testing.T) {
	sink := newThoughtSink()
	acc := newAccumulator(sink)
	ctx := context.Background()
	// A non-final snapshot followed by the final snapshot of the same artifact.
	if err := acc.consume(ctx, artifactEvent("art-1", false, thoughtPart("想"), a2a.NewTextPart("答"))); err != nil {
		t.Fatal(err)
	}
	if err := acc.consume(ctx, artifactEvent("art-1", false, thoughtPart("想清楚"), a2a.NewTextPart("答案"))); err != nil {
		t.Fatal(err)
	}
	if got := sink.text(); got != "答案" {
		t.Fatalf("answer = %q, want the suffix only", got)
	}
	if got := sink.thoughtText(); got != "想清楚" {
		t.Fatalf("thought = %q, want the suffix only", got)
	}
}

func TestAccumulatorFunctionCallsBecomeTools(t *testing.T) {
	sink := &recordingSink{}
	acc := newAccumulator(sink)
	ctx := context.Background()
	if err := acc.consume(ctx, artifactEvent("art-1", false,
		functionPart("call-1", "lookup", partTypeFunctionCall),
		a2a.NewTextPart("查询结果"))); err != nil {
		t.Fatal(err)
	}
	// A repeated call part must not double count.
	if err := acc.consume(ctx, artifactEvent("art-1", false,
		functionPart("call-1", "lookup", partTypeFunctionCall),
		a2a.NewTextPart("查询结果"))); err != nil {
		t.Fatal(err)
	}
	if err := acc.consume(ctx, artifactEvent("art-1", false,
		functionPart("call-1", "lookup", partTypeFunctionResponse),
		a2a.NewTextPart("查询结果"))); err != nil {
		t.Fatal(err)
	}
	res, err := acc.finish(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(sink.tools) != 1 || sink.tools[0].Name != "lookup" || sink.tools[0].Status != "ok" {
		t.Fatalf("tools = %+v", sink.tools)
	}
	if len(res.Tools) != 1 || res.Tools[0].Name != "lookup" {
		t.Fatalf("result tools = %+v", res.Tools)
	}
}

func TestAccumulatorMarksUnansweredCallsAsCalled(t *testing.T) {
	sink := &recordingSink{}
	acc := newAccumulator(sink)
	ctx := context.Background()
	if err := acc.consume(ctx, artifactEvent("art-1", false,
		functionPart("call-9", "fetch", partTypeFunctionCall))); err != nil {
		t.Fatal(err)
	}
	res, err := acc.finish(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Tools) != 1 || res.Tools[0].Status != "called" {
		t.Fatalf("tools = %+v", res.Tools)
	}
}

// sinkWrapper mimics the chat service's instrumentation/tracking decorators.
type sinkWrapper struct {
	turn.Sink
}

func (w sinkWrapper) Unwrap() turn.Sink { return w.Sink }

func TestAccumulatorResolvesThoughtSinkThroughWrappers(t *testing.T) {
	inner := newThoughtSink()
	acc := newAccumulator(sinkWrapper{Sink: sinkWrapper{Sink: inner}})
	ctx := context.Background()
	if err := acc.consume(ctx, artifactEvent("art-1", false, thoughtPart("思考"), a2a.NewTextPart("答案"))); err != nil {
		t.Fatal(err)
	}
	if got := inner.text(); got != "答案" {
		t.Fatalf("answer = %q, want the answer only", got)
	}
	if got := inner.thoughtText(); got != "思考" {
		t.Fatalf("thought = %q", got)
	}
}

func TestAccumulatorKeepsThoughtOutOfStatusDetail(t *testing.T) {
	sink := newThoughtSink()
	acc := newAccumulator(sink)
	ctx := context.Background()
	msg := a2a.NewMessage(a2a.MessageRoleAgent, thoughtPart("内部推理"), a2a.NewTextPart("执行失败：上游超时"))
	event := &a2a.TaskStatusUpdateEvent{
		TaskID:    "task-1",
		ContextID: "ctx-1",
		Status: a2a.TaskStatus{
			State:   a2a.TaskStateFailed,
			Message: msg,
		},
	}
	if err := acc.consume(ctx, event); err != nil {
		t.Fatal(err)
	}
	if len(sink.details) == 0 {
		t.Fatal("expected a status detail")
	}
	detail := sink.details[len(sink.details)-1]
	if strings.Contains(detail, "内部推理") {
		t.Errorf("reasoning leaked into the status detail: %q", detail)
	}
	if !strings.Contains(detail, "上游超时") {
		t.Errorf("status detail lost the error text: %q", detail)
	}
	if got := sink.thoughtText(); got != "内部推理" {
		t.Errorf("thought stream = %q", got)
	}
}

func TestAccumulatorCorrelatesIdOnlyResponses(t *testing.T) {
	sink := &recordingSink{}
	acc := newAccumulator(sink)
	ctx := context.Background()
	if err := acc.consume(ctx, artifactEvent("art-1", false,
		functionPart("call-1", "lookup", partTypeFunctionCall))); err != nil {
		t.Fatal(err)
	}
	response := a2a.NewDataPart(map[string]any{"id": "call-1"})
	response.SetMeta(kagentPartTypeKey, partTypeFunctionResponse)
	if err := acc.consume(ctx, artifactEvent("art-1", false, response)); err != nil {
		t.Fatal(err)
	}
	res, err := acc.finish(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Tools) != 1 || res.Tools[0].Name != "lookup" || res.Tools[0].Status != "ok" {
		t.Fatalf("tools = %+v, want one correlated lookup/ok", res.Tools)
	}
}

func TestAccumulatorIgnoresLateCallAfterResponse(t *testing.T) {
	sink := &recordingSink{}
	acc := newAccumulator(sink)
	ctx := context.Background()
	if err := acc.consume(ctx, artifactEvent("art-1", false,
		functionPart("call-1", "lookup", partTypeFunctionResponse))); err != nil {
		t.Fatal(err)
	}
	// A later snapshot repeats the call; it must not add a second record.
	if err := acc.consume(ctx, artifactEvent("art-1", false,
		functionPart("call-1", "lookup", partTypeFunctionCall))); err != nil {
		t.Fatal(err)
	}
	res, err := acc.finish(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Tools) != 1 || res.Tools[0].Status != "ok" {
		t.Fatalf("tools = %+v, want a single ok record", res.Tools)
	}
}

func TestAccumulatorKeepsReasoningClassificationAcrossChunks(t *testing.T) {
	sink := newThoughtSink()
	acc := newAccumulator(sink)
	ctx := context.Background()
	first := artifactEvent("art-1", false, a2a.NewTextPart("第一段"))
	first.Artifact.Name = "thoughts"
	if err := acc.consume(ctx, first); err != nil {
		t.Fatal(err)
	}
	// Streaming follow-ups often omit the artifact name.
	second := artifactEvent("art-1", true, a2a.NewTextPart("第二段"))
	if err := acc.consume(ctx, second); err != nil {
		t.Fatal(err)
	}
	if err := acc.consume(ctx, artifactEvent("art-2", false, a2a.NewTextPart("答案"))); err != nil {
		t.Fatal(err)
	}
	if got := sink.text(); got != "答案" {
		t.Fatalf("answer = %q, want the answer only", got)
	}
	if got := sink.thoughtText(); got != "第一段第二段" {
		t.Fatalf("thought = %q, want both chunks", got)
	}
}

func TestAccumulatorKeepsBaselineWhenSnapshotOmitsChannel(t *testing.T) {
	sink := newThoughtSink()
	acc := newAccumulator(sink)
	ctx := context.Background()
	if err := acc.consume(ctx, artifactEvent("art-1", false, thoughtPart("想"), a2a.NewTextPart("答"))); err != nil {
		t.Fatal(err)
	}
	// A snapshot with only the thought channel must not wipe the answer
	// baseline, otherwise the final snapshot is re-emitted in full.
	if err := acc.consume(ctx, artifactEvent("art-1", false, thoughtPart("想法"))); err != nil {
		t.Fatal(err)
	}
	if err := acc.consume(ctx, artifactEvent("art-1", false, thoughtPart("想法"), a2a.NewTextPart("答案"))); err != nil {
		t.Fatal(err)
	}
	if got := sink.text(); got != "答案" {
		t.Fatalf("answer = %q, want no duplication", got)
	}
	if got := sink.thoughtText(); got != "想法" {
		t.Fatalf("thought = %q", got)
	}
}

func TestAccumulatorCorrelatesNameOnlyCallWithIdOnlyResponse(t *testing.T) {
	sink := &recordingSink{}
	acc := newAccumulator(sink)
	ctx := context.Background()
	call := a2a.NewDataPart(map[string]any{"name": "fetch"})
	call.SetMeta(kagentPartTypeKey, partTypeFunctionCall)
	response := a2a.NewDataPart(map[string]any{"id": "call-9"})
	response.SetMeta(kagentPartTypeKey, partTypeFunctionResponse)
	if err := acc.consume(ctx, artifactEvent("art-1", false, call)); err != nil {
		t.Fatal(err)
	}
	if err := acc.consume(ctx, artifactEvent("art-1", false, response)); err != nil {
		t.Fatal(err)
	}
	res, err := acc.finish(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Tools) != 1 || res.Tools[0].Name != "fetch" || res.Tools[0].Status != "ok" {
		t.Fatalf("tools = %+v, want one correlated fetch/ok", res.Tools)
	}
}

func TestAccumulatorCorrelatesIdCallWithNameOnlyResponse(t *testing.T) {
	sink := &recordingSink{}
	acc := newAccumulator(sink)
	ctx := context.Background()
	if err := acc.consume(ctx, artifactEvent("art-1", false,
		functionPart("call-1", "lookup", partTypeFunctionCall))); err != nil {
		t.Fatal(err)
	}
	response := a2a.NewDataPart(map[string]any{"name": "lookup"})
	response.SetMeta(kagentPartTypeKey, partTypeFunctionResponse)
	if err := acc.consume(ctx, artifactEvent("art-1", false, response)); err != nil {
		t.Fatal(err)
	}
	res, err := acc.finish(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Tools) != 1 || res.Tools[0].Name != "lookup" || res.Tools[0].Status != "ok" {
		t.Fatalf("tools = %+v, want one correlated lookup/ok", res.Tools)
	}
}

type progressSink struct {
	recordingSink
	started  []turn.ToolCall
	thoughts []string
}

func (s *progressSink) ToolStarted(_ context.Context, t turn.ToolCall) error {
	s.started = append(s.started, t)
	return nil
}

func (s *progressSink) Thought(_ context.Context, text string) error {
	s.thoughts = append(s.thoughts, text)
	return nil
}

func TestAccumulatorEmitsToolStartedAndResultThoughts(t *testing.T) {
	sink := &progressSink{recordingSink: recordingSink{}}
	acc := newAccumulator(sink)
	ctx := context.Background()
	if err := acc.consume(ctx, artifactEvent("art-1", false,
		thoughtPart("先想"),
		functionPart("call-7", "lookup", partTypeFunctionCall),
		a2a.NewTextPart("答案"))); err != nil {
		t.Fatal(err)
	}
	if len(sink.started) != 1 || sink.started[0].ID != "call-7" || sink.started[0].Name != "lookup" ||
		sink.started[0].Status != "running" {
		t.Fatalf("tool started = %+v", sink.started)
	}
	// Repeating the call snapshot must not emit a second running event.
	if err := acc.consume(ctx, artifactEvent("art-1", true,
		functionPart("call-7", "lookup", partTypeFunctionCall))); err != nil {
		t.Fatal(err)
	}
	if len(sink.started) != 1 {
		t.Fatalf("duplicate running events: %+v", sink.started)
	}
	response := a2a.NewDataPart(map[string]any{"id": "call-7"})
	response.SetMeta(kagentPartTypeKey, partTypeFunctionResponse)
	if err := acc.consume(ctx, artifactEvent("art-1", true, response)); err != nil {
		t.Fatal(err)
	}
	res, err := acc.finish(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(sink.tools) != 1 || sink.tools[0].ID != "call-7" || sink.tools[0].Name != "lookup" ||
		sink.tools[0].Status != "ok" {
		t.Fatalf("completed tool = %+v", sink.tools)
	}
	if res.Thoughts != "先想" {
		t.Fatalf("result thoughts = %q", res.Thoughts)
	}
}

func TestAccumulatorCarriesToolArgsResultAndError(t *testing.T) {
	sink := &progressSink{recordingSink: recordingSink{}}
	acc := newAccumulator(sink)
	ctx := context.Background()

	call := a2a.NewDataPart(map[string]any{
		"id": "call-9", "name": "run_shell", "args": map[string]any{"cmd": "echo hello"},
	})
	call.SetMeta(kagentPartTypeKey, partTypeFunctionCall)
	if err := acc.consume(ctx, artifactEvent("art-1", false, call)); err != nil {
		t.Fatal(err)
	}
	if len(sink.started) != 1 || string(sink.started[0].Args) != `{"cmd":"echo hello"}` {
		t.Fatalf("running args = %+v", sink.started)
	}

	response := a2a.NewDataPart(map[string]any{
		"id": "call-9", "response": map[string]any{"stdout": "hello\n"},
	})
	response.SetMeta(kagentPartTypeKey, partTypeFunctionResponse)
	if err := acc.consume(ctx, artifactEvent("art-1", true, response)); err != nil {
		t.Fatal(err)
	}
	res, err := acc.finish(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := turn.ToolCall{
		ID: "call-9", Name: "run_shell", Status: "ok", Source: "agent",
		Args: json.RawMessage(`{"cmd":"echo hello"}`),
		Result: json.RawMessage(`{"stdout":"hello\n"}`),
	}
	if len(res.Tools) != 1 || string(res.Tools[0].Args) != string(want.Args) ||
		string(res.Tools[0].Result) != string(want.Result) || res.Tools[0].Status != "ok" {
		t.Fatalf("result tools = %+v", res.Tools)
	}
	if len(sink.tools) != 1 || string(sink.tools[0].Args) != string(want.Args) ||
		string(sink.tools[0].Result) != string(want.Result) {
		t.Fatalf("sink tools = %+v", sink.tools)
	}
}

func TestAccumulatorKeepsPendingToolArgs(t *testing.T) {
	sink := newThoughtSink()
	acc := newAccumulator(sink)
	ctx := context.Background()

	call := a2a.NewDataPart(map[string]any{
		"id": "call-10", "name": "run_shell", "args": map[string]any{"cmd": "sleep 1"},
	})
	call.SetMeta(kagentPartTypeKey, partTypeFunctionCall)
	if err := acc.consume(ctx, artifactEvent("art-1", false, call)); err != nil {
		t.Fatal(err)
	}
	res, err := acc.finish(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Tools) != 1 || res.Tools[0].Status != "called" ||
		string(res.Tools[0].Args) != `{"cmd":"sleep 1"}` {
		t.Fatalf("flushed tools = %+v", res.Tools)
	}
}

func TestAccumulatorKeepsFullThoughtStream(t *testing.T) {
	sink := newThoughtSink()
	acc := newAccumulator(sink)
	ctx := context.Background()
	// Well beyond the Lark card's 1400-byte reasoning excerpt budget.
	long := strings.Repeat("推理", 5000)
	if err := acc.consume(ctx, artifactEvent("art-1", false, thoughtPart(long))); err != nil {
		t.Fatal(err)
	}
	res, err := acc.finish(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Thoughts != long || sink.thoughtText() != long {
		t.Fatalf("thought stream truncated: result=%d sink=%d want=%d", len(res.Thoughts), len(sink.thoughtText()), len(long))
	}
}
