package chat_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mingjiezxc/a2a-agent-hub/internal/a2a"
	"github.com/mingjiezxc/a2a-agent-hub/internal/apperr"
	"github.com/mingjiezxc/a2a-agent-hub/internal/chat"
	"github.com/mingjiezxc/a2a-agent-hub/internal/db"
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
	"github.com/mingjiezxc/a2a-agent-hub/internal/testutil"
	"github.com/mingjiezxc/a2a-agent-hub/internal/turn"
)

func TestRunPersistsTurnAndUsage(t *testing.T) {
	agentSrv := newFakeAgentServer(t, true)
	env := newTestEnv(t, agentSrv.url)
	conv := env.createConversation()

	sink := &collectSink{}
	result, err := env.svc.Run(context.Background(), turn.Input{
		UserID:         env.user.ID,
		AgentID:        env.agentID,
		ConversationID: conv.ID,
		Text:           "你好",
		Source:         turn.SourceWeb,
	}, sink)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if result.ConversationID != conv.ID {
		t.Fatalf("result conversation = %q", result.ConversationID)
	}
	if result.State != turn.StateCompleted {
		t.Fatalf("state = %q", result.State)
	}
	if result.Text != "Hello, 你好" {
		t.Fatalf("text = %q", result.Text)
	}
	if result.TaskID == "" || result.ContextID == "" {
		t.Fatalf("task/context missing: %+v", result)
	}
	if result.Usage.TotalTokens != 192 || result.Usage.Source != "reported" {
		t.Fatalf("usage = %+v", result.Usage)
	}
	if len(result.Tools) != 1 || result.Tools[0].Name != "web_search" {
		t.Fatalf("tools = %+v", result.Tools)
	}
	if !sink.has("delta") || !sink.has("status:completed") {
		t.Fatalf("sink events = %+v", sink.events)
	}

	// Messages: user then assistant.
	_, messages, err := env.svc.GetConversation(context.Background(), env.user.ID, conv.ID)
	if err != nil {
		t.Fatalf("get conversation: %v", err)
	}
	if len(messages) != 2 {
		t.Fatalf("messages = %d (%+v)", len(messages), messages)
	}
	if messages[0].Role != "user" || messages[0].Content != "你好" {
		t.Fatalf("user message = %+v", messages[0])
	}
	if messages[1].Role != "assistant" || messages[1].Content != "Hello, 你好" {
		t.Fatalf("assistant message = %+v", messages[1])
	}
	if messages[1].Usage.TotalTokens != 192 || messages[1].Usage.Source != "reported" {
		t.Fatalf("assistant usage = %+v", messages[1].Usage)
	}
	if len(messages[1].Tools) != 1 || messages[1].Tools[0].Name != "web_search" {
		t.Fatalf("assistant tools = %+v", messages[1].Tools)
	}
	if messages[1].TraceID == "" {
		t.Fatal("assistant message trace id missing")
	}

	// Conversation fields updated.
	dto, _, err := env.svc.GetConversation(context.Background(), env.user.ID, conv.ID)
	if err != nil {
		t.Fatalf("get conversation: %v", err)
	}
	if dto.ContextID == nil || *dto.ContextID == "" {
		t.Fatalf("conversation context id = %+v", dto.ContextID)
	}
	if dto.Title != "你好" {
		t.Fatalf("title = %q", dto.Title)
	}
	if dto.LastMessage != "Hello, 你好" {
		t.Fatalf("last message = %q", dto.LastMessage)
	}

	// Turn row finished as completed.
	var state, taskID string
	if err := env.db.QueryRow(`SELECT state, task_id FROM turns WHERE conversation_id = ?`, conv.ID).Scan(&state, &taskID); err != nil {
		t.Fatalf("turn row: %v", err)
	}
	if state != domain.TurnCompleted || taskID == "" {
		t.Fatalf("turn state=%q task=%q", state, taskID)
	}

	// Usage recorded once for the turn and once per tool.
	turns, tools := env.usage.snapshot()
	if len(turns) != 1 || turns[0].TotalTokens != 192 || turns[0].UsageSource != "reported" {
		t.Fatalf("usage turns = %+v", turns)
	}
	if turns[0].Source != "web" || turns[0].ConversationID != conv.ID || turns[0].TurnID == "" {
		t.Fatalf("usage turn fields = %+v", turns[0])
	}
	if len(tools) != 1 || tools[0].ToolName != "web_search" || tools[0].Source != "agent" {
		t.Fatalf("usage tools = %+v", tools)
	}
}

func TestRunUnknownUsageIsNeverEstimated(t *testing.T) {
	agentSrv := newFakeAgentServer(t, true)
	env := newTestEnv(t, agentSrv.url)
	conv := env.createConversation()

	result, err := env.svc.Run(context.Background(), turn.Input{
		UserID:         env.user.ID,
		AgentID:        env.agentID,
		ConversationID: conv.ID,
		Text:           "input_required",
		Source:         turn.SourceWeb,
	}, turn.NoopSink{})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if result.State != turn.StateInputRequired {
		t.Fatalf("state = %q", result.State)
	}
	if result.Usage.Source != "unknown" || result.Usage.TotalTokens != 0 {
		t.Fatalf("usage = %+v", result.Usage)
	}

	var state string
	if err := env.db.QueryRow(`SELECT state FROM turns WHERE conversation_id = ?`, conv.ID).Scan(&state); err != nil {
		t.Fatalf("turn row: %v", err)
	}
	if state != domain.TurnInputRequired {
		t.Fatalf("turn state = %q", state)
	}
}

func TestRunContinuesInputRequiredTask(t *testing.T) {
	agentSrv := newFakeAgentServer(t, true)
	env := newTestEnv(t, agentSrv.url)
	conv := env.createConversation()

	first, err := env.svc.Run(context.Background(), turn.Input{
		UserID:         env.user.ID,
		AgentID:        env.agentID,
		ConversationID: conv.ID,
		Text:           "input_required",
		Source:         turn.SourceWeb,
	}, turn.NoopSink{})
	if err != nil {
		t.Fatalf("first run: %v", err)
	}
	if first.TaskID == "" {
		t.Fatal("expected a paused task id")
	}

	if _, err := env.svc.Run(context.Background(), turn.Input{
		UserID:         env.user.ID,
		AgentID:        env.agentID,
		ConversationID: conv.ID,
		Text:           "北京",
		Source:         turn.SourceWeb,
	}, turn.NoopSink{}); err != nil {
		t.Fatalf("continuation run: %v", err)
	}
	sent, ok := agentSrv.lastMessage()
	if !ok {
		t.Fatal("agent did not receive the continuation")
	}
	if string(sent.TaskID) != first.TaskID {
		t.Fatalf("continuation task id = %q, want %q", sent.TaskID, first.TaskID)
	}
	if sent.ContextID != first.ContextID {
		t.Fatalf("continuation context id = %q, want %q", sent.ContextID, first.ContextID)
	}
}

func TestRunFailureMarksTurnFailed(t *testing.T) {
	agentSrv := newFakeAgentServer(t, true)
	env := newTestEnv(t, agentSrv.url)
	conv := env.createConversation()

	result, err := env.svc.Run(context.Background(), turn.Input{
		UserID:         env.user.ID,
		AgentID:        env.agentID,
		ConversationID: conv.ID,
		Text:           "fail",
		Source:         turn.SourceWeb,
	}, turn.NoopSink{})
	if err == nil {
		t.Fatal("expected an upstream error")
	}
	var ae *apperr.Error
	if !errors.As(err, &ae) || ae.Code != apperr.CodeUpstream {
		t.Fatalf("error = %v", err)
	}
	if result.State != turn.StateFailed {
		t.Fatalf("state = %q", result.State)
	}
	var state string
	if err := env.db.QueryRow(`SELECT state FROM turns WHERE conversation_id = ?`, conv.ID).Scan(&state); err != nil {
		t.Fatalf("turn row: %v", err)
	}
	if state != domain.TurnFailed {
		t.Fatalf("turn state = %q", state)
	}
	_, messages, err := env.svc.GetConversation(context.Background(), env.user.ID, conv.ID)
	if err != nil {
		t.Fatalf("get conversation: %v", err)
	}
	if len(messages) != 2 || messages[1].ErrorCode == "" {
		t.Fatalf("assistant message should carry an error code: %+v", messages)
	}
	if messages[1].ErrorCode != "1006" {
		t.Fatalf("assistant error_code = %q, want 1006", messages[1].ErrorCode)
	}
	if !strings.Contains(messages[1].ErrorMessage, "boom") {
		t.Fatalf("assistant error_message = %q, want the upstream detail", messages[1].ErrorMessage)
	}
}

func TestRunWaitsForUpstreamCompletion(t *testing.T) {
	agentSrv := newFakeAgentServer(t, true)
	env := newTestEnv(t, agentSrv.url)
	conv := env.createConversation()

	result, err := env.svc.Run(context.Background(), turn.Input{
		UserID:         env.user.ID,
		AgentID:        env.agentID,
		ConversationID: conv.ID,
		Text:           "delayed",
		Source:         turn.SourceWeb,
	}, &collectSink{})
	if err != nil {
		t.Fatalf("run should wait for the upstream agent: %v", err)
	}
	if result.State != turn.StateCompleted {
		t.Fatalf("state = %q", result.State)
	}
	if !strings.Contains(result.Text, "delayed answer") {
		t.Fatalf("text = %q", result.Text)
	}
}

func TestRunCancelViaRegistry(t *testing.T) {
	agentSrv := newFakeAgentServer(t, true)
	env := newTestEnv(t, agentSrv.url)
	conv := env.createConversation()

	type outcome struct {
		result turn.Result
		err    error
	}
	done := make(chan outcome, 1)
	sink := &collectSink{}
	go func() {
		res, err := env.svc.Run(context.Background(), turn.Input{
			UserID:         env.user.ID,
			AgentID:        env.agentID,
			ConversationID: conv.ID,
			Text:           "slow",
			Source:         turn.SourceWeb,
		}, sink)
		done <- outcome{res, err}
	}()

	// Wait until the agent has streamed at least one chunk, then cancel.
	var turnID string
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if sink.has("delta") {
			if ids := env.svc.RunningTurns(); len(ids) > 0 {
				turnID = ids[0]
			}
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if turnID == "" {
		t.Fatal("turn never registered as running")
	}
	if canceled, err := env.svc.CancelTurn(context.Background(), env.user.ID, turnID); err != nil || !canceled {
		t.Fatalf("cancel: canceled=%v err=%v", canceled, err)
	}

	select {
	case out := <-done:
		if out.err != nil {
			t.Fatalf("canceled run returned error: %v", out.err)
		}
		if out.result.State != turn.StateCanceled {
			t.Fatalf("state = %q", out.result.State)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("run did not stop after cancel")
	}

	var state string
	if err := env.db.QueryRow(`SELECT state FROM turns WHERE id = ?`, turnID).Scan(&state); err != nil {
		t.Fatalf("turn row: %v", err)
	}
	if state != domain.TurnCanceled {
		t.Fatalf("turn state = %q", state)
	}
	// The partial answer is preserved.
	_, messages, err := env.svc.GetConversation(context.Background(), env.user.ID, conv.ID)
	if err != nil {
		t.Fatalf("get conversation: %v", err)
	}
	if len(messages) != 2 || !strings.Contains(messages[1].Content, "partial") {
		t.Fatalf("partial assistant message missing: %+v", messages)
	}
	if !agentSrv.hasMethod("CancelTask") {
		t.Fatal("CancelTurn did not cancel the upstream task")
	}
}

type deadlineContext struct {
	context.Context
	done chan struct{}
	once sync.Once
}

func newDeadlineContext() *deadlineContext {
	return &deadlineContext{Context: context.Background(), done: make(chan struct{})}
}

func (c *deadlineContext) Deadline() (time.Time, bool) { return time.Time{}, false }
func (c *deadlineContext) Done() <-chan struct{}       { return c.done }
func (c *deadlineContext) Err() error {
	select {
	case <-c.done:
		return context.DeadlineExceeded
	default:
		return nil
	}
}
func (c *deadlineContext) expire() {
	c.once.Do(func() { close(c.done) })
}

func TestRunDeadlineCancelsUpstreamTask(t *testing.T) {
	agentSrv := newFakeAgentServer(t, true)
	env := newTestEnv(t, agentSrv.url)
	conv := env.createConversation()

	ctx := newDeadlineContext()
	sink := &collectSink{}
	done := make(chan error, 1)
	go func() {
		_, err := env.svc.Run(ctx, turn.Input{
			UserID:         env.user.ID,
			AgentID:        env.agentID,
			ConversationID: conv.ID,
			Text:           "slow",
			Source:         turn.SourceWeb,
		}, sink)
		done <- err
	}()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && !sink.has("delta") {
		time.Sleep(5 * time.Millisecond)
	}
	if !sink.has("delta") {
		t.Fatal("slow turn never streamed a chunk")
	}
	ctx.expire()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("expected a deadline error")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("turn did not finish after the deadline")
	}
	if !agentSrv.hasMethod("CancelTask") {
		t.Fatal("hub did not cancel the upstream task after a local deadline")
	}
}

func TestShutdownCancelsActiveTurnsAndRejectsNew(t *testing.T) {
	agentSrv := newFakeAgentServer(t, true)
	env := newTestEnv(t, agentSrv.url)
	conv := env.createConversation()

	sink := &collectSink{}
	done := make(chan turn.Result, 1)
	go func() {
		res, _ := env.svc.Run(context.Background(), turn.Input{
			UserID:         env.user.ID,
			AgentID:        env.agentID,
			ConversationID: conv.ID,
			Text:           "slow",
			Source:         turn.SourceWeb,
		}, sink)
		done <- res
	}()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if sink.has("delta") && len(env.svc.RunningTurns()) > 0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if len(env.svc.RunningTurns()) == 0 {
		t.Fatal("turn never registered as running")
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := env.svc.Shutdown(shutdownCtx); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	select {
	case res := <-done:
		if res.State != turn.StateCanceled {
			t.Fatalf("state = %q", res.State)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("turn did not stop after Shutdown")
	}
	if !agentSrv.hasMethod("CancelTask") {
		t.Fatal("Shutdown did not cancel the upstream task")
	}
	if _, err := env.svc.Run(context.Background(), turn.Input{
		UserID:         env.user.ID,
		AgentID:        env.agentID,
		ConversationID: conv.ID,
		Text:           "after shutdown",
		Source:         turn.SourceWeb,
	}, &collectSink{}); err == nil {
		t.Fatal("Shutdown must reject new turns")
	}
}

func TestLarkConversationReuse(t *testing.T) {
	agentSrv := newFakeAgentServer(t, true)
	env := newTestEnv(t, agentSrv.url)

	in := turn.Input{
		UserID:       env.user.ID,
		AgentID:      env.agentID,
		Text:         "你好",
		Source:       turn.SourceLark,
		LarkAppID:    "la_test",
		LarkChatID:   "oc_chat_1",
		LarkThreadID: "omt_thread_1",
	}
	first, err := env.svc.Run(context.Background(), in, turn.NoopSink{})
	if err != nil {
		t.Fatalf("first lark run: %v", err)
	}
	if first.ConversationID == "" {
		t.Fatal("lark turn must report its conversation id")
	}
	second, err := env.svc.Run(context.Background(), in, turn.NoopSink{})
	if err != nil {
		t.Fatalf("second lark run: %v", err)
	}
	if second.ConversationID != first.ConversationID {
		t.Fatalf("lark chat should reuse the conversation: %q != %q", second.ConversationID, first.ConversationID)
	}

	found, err := env.svc.FindLarkConversation(context.Background(), "la_test", "oc_chat_1")
	if err != nil {
		t.Fatalf("find lark conversation: %v", err)
	}
	if found.ID != first.ConversationID {
		t.Fatalf("found = %q, want %q", found.ID, first.ConversationID)
	}
	if found.Source != domain.SourceLark {
		t.Fatalf("source = %q", found.Source)
	}

	// A different chat gets its own conversation.
	other := in
	other.LarkChatID = "oc_chat_2"
	third, err := env.svc.Run(context.Background(), other, turn.NoopSink{})
	if err != nil {
		t.Fatalf("third lark run: %v", err)
	}
	if third.ConversationID == first.ConversationID {
		t.Fatal("different lark chats must not share a conversation")
	}
}

func TestLarkConversationFKBinding(t *testing.T) {
	agentSrv := newFakeAgentServer(t, true)
	env := newTestEnv(t, agentSrv.url)

	conv, err := env.svc.EnsureConversation(context.Background(), chat.ConversationParams{
		UserID:       env.user.ID,
		AgentID:      env.agentID,
		Source:       turn.SourceLark,
		LarkAppID:    "la_test",
		LarkChatID:   "oc_bind",
		LarkThreadID: "",
	})
	if err != nil {
		t.Fatalf("ensure conversation: %v", err)
	}
	again, err := env.svc.EnsureConversation(context.Background(), chat.ConversationParams{
		UserID:     env.user.ID,
		AgentID:    env.agentID,
		Source:     turn.SourceLark,
		LarkAppID:  "la_test",
		LarkChatID: "oc_bind",
	})
	if err != nil {
		t.Fatalf("ensure conversation again: %v", err)
	}
	if again.ID != conv.ID {
		t.Fatalf("conversation not reused: %q != %q", again.ID, conv.ID)
	}
	if _, err := env.svc.FindLarkConversation(context.Background(), "la_test", "oc_missing"); !errors.Is(err, chat.ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}

func TestMCPConversationReuse(t *testing.T) {
	agentSrv := newFakeAgentServer(t, true)
	env := newTestEnv(t, agentSrv.url)

	in := turn.Input{UserID: env.user.ID, AgentID: env.agentID, Text: "你好", Source: turn.SourceMCP}
	first, err := env.svc.Run(context.Background(), in, turn.NoopSink{})
	if err != nil {
		t.Fatalf("first mcp run: %v", err)
	}
	second, err := env.svc.Run(context.Background(), in, turn.NoopSink{})
	if err != nil {
		t.Fatalf("second mcp run: %v", err)
	}
	if first.ConversationID != second.ConversationID {
		t.Fatalf("mcp should reuse its conversation: %q != %q", first.ConversationID, second.ConversationID)
	}
	if first.ConversationID == "" {
		t.Fatal("conversation id missing")
	}
}

func TestConversationCRUDAndOwnership(t *testing.T) {
	agentSrv := newFakeAgentServer(t, true)
	env := newTestEnv(t, agentSrv.url)
	conv := env.createConversation()

	// List for the owner.
	var list []chat.ConversationDTO
	rec := env.doJSON(env.user, "GET", "/api/conversations", nil)
	if rec.Code != 200 {
		t.Fatalf("list status = %d", rec.Code)
	}
	decodeData(t, rec, &list)
	if len(list) != 1 || list[0].ID != conv.ID {
		t.Fatalf("list = %+v", list)
	}
	// Another user sees nothing.
	rec = env.doJSON(env.other, "GET", "/api/conversations", nil)
	decodeData(t, rec, &list)
	if len(list) != 0 {
		t.Fatalf("other user list = %+v", list)
	}

	// Get with messages.
	rec = env.doJSON(env.user, "GET", "/api/conversations/"+conv.ID, nil)
	if rec.Code != 200 {
		t.Fatalf("get status = %d body=%s", rec.Code, rec.Body.String())
	}
	var detail struct {
		Conversation chat.ConversationDTO `json:"conversation"`
		Messages     []chat.MessageDTO    `json:"messages"`
	}
	decodeData(t, rec, &detail)
	if detail.Conversation.ID != conv.ID || len(detail.Messages) != 0 {
		t.Fatalf("detail = %+v", detail)
	}

	// Foreign access is a 404.
	rec = env.doJSON(env.other, "GET", "/api/conversations/"+conv.ID, nil)
	if rec.Code != 404 {
		t.Fatalf("foreign get status = %d", rec.Code)
	}

	// Rename.
	rec = env.doJSON(env.user, "PATCH", "/api/conversations/"+conv.ID, map[string]any{"title": "改名了"})
	if rec.Code != 200 {
		t.Fatalf("patch status = %d body=%s", rec.Code, rec.Body.String())
	}
	var renamed chat.ConversationDTO
	decodeData(t, rec, &renamed)
	if renamed.Title != "改名了" {
		t.Fatalf("title = %q", renamed.Title)
	}

	// Delete then verify gone.
	rec = env.doJSON(env.user, "DELETE", "/api/conversations/"+conv.ID, nil)
	if rec.Code != 200 {
		t.Fatalf("delete status = %d", rec.Code)
	}
	rec = env.doJSON(env.user, "GET", "/api/conversations/"+conv.ID, nil)
	if rec.Code != 404 {
		t.Fatalf("get after delete status = %d", rec.Code)
	}
}

func TestCreateConversationValidates(t *testing.T) {
	agentSrv := newFakeAgentServer(t, true)
	env := newTestEnv(t, agentSrv.url)

	rec := env.doJSON(env.user, "POST", "/api/conversations", map[string]any{"agent_id": ""})
	if rec.Code != 400 {
		t.Fatalf("empty agent status = %d", rec.Code)
	}
	rec = env.doJSON(env.user, "POST", "/api/conversations", map[string]any{"agent_id": "ag_missing"})
	if rec.Code != 404 {
		t.Fatalf("missing agent status = %d", rec.Code)
	}
	rec = env.doJSON(env.user, "POST", "/api/conversations", map[string]any{"agent_id": env.agentID, "title": "自定义"})
	if rec.Code != 201 {
		t.Fatalf("create status = %d body=%s", rec.Code, rec.Body.String())
	}
	var dto chat.ConversationDTO
	decodeData(t, rec, &dto)
	if dto.Title != "自定义" || dto.AgentName == "" {
		t.Fatalf("dto = %+v", dto)
	}
}

func TestLarkGroupConversationSharedByMembers(t *testing.T) {
	agentSrv := newFakeAgentServer(t, true)
	env := newTestEnv(t, agentSrv.url)

	first, err := env.svc.Run(context.Background(), turn.Input{
		UserID: env.user.ID, AgentID: env.agentID, Text: "first", Source: turn.SourceLark,
		LarkAppID: "la_test", LarkChatID: "oc_group_shared",
	}, turn.NoopSink{})
	if err != nil {
		t.Fatalf("first sender: %v", err)
	}

	second, err := env.svc.Run(context.Background(), turn.Input{
		UserID: env.other.ID, AgentID: env.agentID, ConversationID: first.ConversationID,
		Text: "second", Source: turn.SourceLark,
		LarkAppID: "la_test", LarkChatID: "oc_group_shared",
	}, turn.NoopSink{})
	if err != nil {
		t.Fatalf("second sender in the same group: %v", err)
	}
	if second.ConversationID != first.ConversationID {
		t.Fatalf("group conversation = %q, want %q", second.ConversationID, first.ConversationID)
	}

	// The shared Lark exception must not apply to a different chat or the web.
	if _, err := env.svc.Run(context.Background(), turn.Input{
		UserID: env.other.ID, AgentID: env.agentID, ConversationID: first.ConversationID,
		Text: "hijack", Source: turn.SourceLark,
		LarkAppID: "la_test", LarkChatID: "oc_another_chat",
	}, turn.NoopSink{}); !errors.Is(err, chat.ErrNotFound) {
		t.Fatalf("different chat err = %v, want ErrNotFound", err)
	}
	if _, err := env.svc.Run(context.Background(), turn.Input{
		UserID: env.other.ID, AgentID: env.agentID, ConversationID: first.ConversationID,
		Text: "hijack-web", Source: turn.SourceWeb,
	}, turn.NoopSink{}); !errors.Is(err, chat.ErrNotFound) {
		t.Fatalf("web cross-user err = %v, want ErrNotFound", err)
	}
}

func TestAgentTaskOwnership(t *testing.T) {
	agentSrv := newFakeAgentServer(t, true)
	env := newTestEnv(t, agentSrv.url)
	res, err := env.svc.Run(context.Background(), turn.Input{
		UserID: env.user.ID, AgentID: env.agentID, Text: "task", Source: turn.SourceMCP,
	}, turn.NoopSink{})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if res.TaskID == "" {
		t.Fatal("task id missing")
	}
	if err := env.svc.TaskOwnedBy(context.Background(), env.user.ID, env.agentID, res.TaskID); err != nil {
		t.Fatalf("owner check: %v", err)
	}
	if err := env.svc.TaskOwnedBy(context.Background(), env.other.ID, env.agentID, res.TaskID); !errors.Is(err, chat.ErrNotFound) {
		t.Fatalf("other user check = %v, want ErrNotFound", err)
	}
	if _, err := env.svc.GetAgentTaskForUser(context.Background(), env.other.ID, env.agentID, res.TaskID); !errors.Is(err, chat.ErrNotFound) {
		t.Fatalf("other user get = %v, want ErrNotFound", err)
	}
}

func TestCompletedTurnClearsConversationTaskID(t *testing.T) {
	agentSrv := newFakeAgentServer(t, true)
	env := newTestEnv(t, agentSrv.url)
	conv := env.createConversation()

	if _, err := env.svc.Run(context.Background(), turn.Input{
		UserID: env.user.ID, AgentID: env.agentID, ConversationID: conv.ID,
		Text: "hello", Source: turn.SourceWeb,
	}, turn.NoopSink{}); err != nil {
		t.Fatal(err)
	}
	got, _, err := env.svc.GetConversation(context.Background(), env.user.ID, conv.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.TaskID != nil && *got.TaskID != "" {
		t.Fatalf("completed turn persisted task_id %q", *got.TaskID)
	}

	if _, err := env.svc.Run(context.Background(), turn.Input{
		UserID: env.user.ID, AgentID: env.agentID, ConversationID: conv.ID,
		Text: "input_required", Source: turn.SourceWeb,
	}, turn.NoopSink{}); err != nil {
		t.Fatal(err)
	}
	got, _, err = env.svc.GetConversation(context.Background(), env.user.ID, conv.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.TaskID == nil || *got.TaskID == "" {
		t.Fatal("input_required turn did not persist its resumable task id")
	}
}

// restrictFixtureAgent rewrites the fixture agent ACL for the ACL tests.
func restrictFixtureAgent(t *testing.T, env *testEnv, allow, deny []domain.User) {
	t.Helper()
	entries := make([]domain.AgentAccessEntry, 0, len(allow)+len(deny))
	for _, u := range allow {
		entries = append(entries, domain.AgentAccessEntry{AgentID: env.agentID, UserID: u.ID, Effect: domain.AgentAccessAllow})
	}
	for _, u := range deny {
		entries = append(entries, domain.AgentAccessEntry{AgentID: env.agentID, UserID: u.ID, Effect: domain.AgentAccessDeny})
	}
	if err := db.ReplaceAgentAccess(context.Background(), env.db, env.agentID, domain.AgentAccessRestricted, entries, nil); err != nil {
		t.Fatalf("restrict fixture agent: %v", err)
	}
}

func countRows(t *testing.T, env *testEnv, table string) int {
	t.Helper()
	var n int
	if err := env.db.QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(&n); err != nil {
		t.Fatalf("count %s: %v", table, err)
	}
	return n
}

func requireACLForbidden(t *testing.T, err error) {
	t.Helper()
	var ae *apperr.Error
	if !errors.As(err, &ae) || ae.Code != apperr.CodeForbidden {
		t.Fatalf("error = %v, want forbidden", err)
	}
	if msg := ae.Message; msg != "无权使用该 Agent，请联系管理员授权" {
		t.Fatalf("message = %q", msg)
	}
}

func TestRunDeniesAgentBeforeWritingMessages(t *testing.T) {
	agentSrv := newFakeAgentServer(t, true)
	env := newTestEnv(t, agentSrv.url)
	restrictFixtureAgent(t, env, nil, nil)

	_, err := env.svc.Run(context.Background(), turn.Input{
		UserID:  env.user.ID,
		AgentID: env.agentID,
		Text:    "你好",
		Source:  turn.SourceWeb,
	}, &collectSink{})
	requireACLForbidden(t, err)

	if n := countRows(t, env, "conversations"); n != 0 {
		t.Fatalf("conversations after denial = %d, want 0", n)
	}
	if n := countRows(t, env, "messages"); n != 0 {
		t.Fatalf("messages after denial = %d, want 0", n)
	}
	if n := countRows(t, env, "turns"); n != 0 {
		t.Fatalf("turns after denial = %d, want 0", n)
	}
	if _, sent := agentSrv.lastMessage(); sent {
		t.Fatal("agent must not be called for a denied user")
	}
}

func TestCreateConversationDeniesAgent(t *testing.T) {
	agentSrv := newFakeAgentServer(t, true)
	env := newTestEnv(t, agentSrv.url)
	restrictFixtureAgent(t, env, nil, nil)

	_, err := env.svc.CreateConversation(context.Background(), env.user.ID, chat.CreateConversationInput{AgentID: env.agentID})
	requireACLForbidden(t, err)
	if n := countRows(t, env, "conversations"); n != 0 {
		t.Fatalf("conversations after denial = %d, want 0", n)
	}

	// Whitelisting the user makes the same call succeed.
	restrictFixtureAgent(t, env, []domain.User{env.user}, nil)
	conv, err := env.svc.CreateConversation(context.Background(), env.user.ID, chat.CreateConversationInput{AgentID: env.agentID})
	if err != nil {
		t.Fatalf("create conversation for allowed user: %v", err)
	}
	if conv.AgentID != env.agentID {
		t.Fatalf("conversation agent = %q", conv.AgentID)
	}
}

func TestRunAllowsWhitelistedMemberAndAdmin(t *testing.T) {
	agentSrv := newFakeAgentServer(t, true)
	env := newTestEnv(t, agentSrv.url)
	admin := testutil.SeedUser(t, env.db, domain.RoleAdmin)
	restrictFixtureAgent(t, env, []domain.User{env.user}, nil)

	result, err := env.svc.Run(context.Background(), turn.Input{
		UserID: env.user.ID, AgentID: env.agentID, Text: "白名单用户", Source: turn.SourceWeb,
	}, &collectSink{})
	if err != nil {
		t.Fatalf("whitelisted run: %v", err)
	}
	if result.State != turn.StateCompleted {
		t.Fatalf("state = %q", result.State)
	}

	// Admins bypass the ACL even when not listed.
	result, err = env.svc.Run(context.Background(), turn.Input{
		UserID: admin.ID, AgentID: env.agentID, Text: "管理员", Source: turn.SourceWeb,
	}, &collectSink{})
	if err != nil {
		t.Fatalf("admin run: %v", err)
	}
	if result.State != turn.StateCompleted {
		t.Fatalf("admin state = %q", result.State)
	}
	if n := countRows(t, env, "messages"); n != 4 {
		t.Fatalf("messages = %d, want 4 (two turns)", n)
	}
}

func TestAccessNilKeepsOldBehavior(t *testing.T) {
	agentSrv := newFakeAgentServer(t, true)
	env := newTestEnv(t, agentSrv.url)
	restrictFixtureAgent(t, env, nil, nil)

	factory := a2a.NewFactory(a2a.Config{AllowPrivate: true, CardTimeout: 5 * time.Second})
	legacy := chat.NewService(chat.Deps{
		DB: env.db, Agents: env.agents, A2A: factory,
		Usage: &recordingUsage{},
	})
	conv, err := legacy.CreateConversation(context.Background(), env.user.ID, chat.CreateConversationInput{AgentID: env.agentID})
	if err != nil {
		t.Fatalf("CreateConversation without Access must keep old behavior: %v", err)
	}
	if _, err := legacy.Run(context.Background(), turn.Input{
		UserID: env.user.ID, AgentID: env.agentID, ConversationID: conv.ID,
		Text: "旧行为", Source: turn.SourceWeb,
	}, &collectSink{}); err != nil {
		t.Fatalf("Run without Access must keep old behavior: %v", err)
	}
}
