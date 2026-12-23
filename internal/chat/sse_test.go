package chat_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/mingjiezxc/a2a-agent-hub/internal/chat"
	"github.com/mingjiezxc/a2a-agent-hub/internal/turn"
)

type sseEvent struct {
	Event string
	Data  map[string]any
	Raw   string
}

// parseSSE splits an SSE body into events, ignoring heartbeat comments.
func parseSSE(t *testing.T, body string) []sseEvent {
	t.Helper()
	var out []sseEvent
	for _, block := range strings.Split(body, "\n\n") {
		block = strings.TrimSpace(block)
		if block == "" {
			continue
		}
		var ev sseEvent
		var dataLines []string
		for _, line := range strings.Split(block, "\n") {
			switch {
			case strings.HasPrefix(line, "event: "):
				ev.Event = strings.TrimSpace(strings.TrimPrefix(line, "event: "))
			case strings.HasPrefix(line, "data: "):
				dataLines = append(dataLines, strings.TrimPrefix(line, "data: "))
			case strings.HasPrefix(line, ":"):
				// heartbeat comment
			}
		}
		ev.Raw = strings.Join(dataLines, "\n")
		if ev.Raw != "" {
			if err := json.Unmarshal([]byte(ev.Raw), &ev.Data); err != nil {
				t.Fatalf("decode sse data %q: %v", ev.Raw, err)
			}
		}
		if ev.Event != "" {
			out = append(out, ev)
		}
	}
	return out
}

func eventNames(events []sseEvent) []string {
	names := make([]string, len(events))
	for i, e := range events {
		names[i] = e.Event
	}
	return names
}

func TestSSETurnSequence(t *testing.T) {
	agentSrv := newFakeAgentServer(t, true)
	env := newTestEnv(t, agentSrv.url)
	conv := env.createConversation()

	rec := env.doJSON(env.user, "POST", "/api/conversations/"+conv.ID+"/turns", map[string]any{"text": "你好"})
	if rec.Code != 200 {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Fatalf("content-type = %q", ct)
	}
	events := parseSSE(t, rec.Body.String())
	if len(events) < 4 {
		t.Fatalf("too few events: %v", eventNames(events))
	}
	if events[0].Event != "turn.start" {
		t.Fatalf("first event = %q", events[0].Event)
	}
	if events[0].Data["turn_id"] == "" || events[0].Data["conversation_id"] != conv.ID {
		t.Fatalf("turn.start payload = %+v", events[0].Data)
	}

	// The stream must end with done.
	last := events[len(events)-1]
	if last.Event != "done" {
		t.Fatalf("last event = %q (%v)", last.Event, eventNames(events))
	}
	if last.Data["state"] != "completed" {
		t.Fatalf("done state = %v", last.Data["state"])
	}
	if last.Data["conversation_id"] != conv.ID {
		t.Fatalf("done conversation = %v", last.Data["conversation_id"])
	}
	if last.Data["task_id"] == "" || last.Data["context_id"] == "" {
		t.Fatalf("done task/context = %+v", last.Data)
	}
	usage, ok := last.Data["usage"].(map[string]any)
	if !ok || usage["total_tokens"] != float64(192) || usage["source"] != "reported" {
		t.Fatalf("done usage = %+v", last.Data["usage"])
	}
	if tools, ok := last.Data["tools"].([]any); !ok || len(tools) != 1 {
		t.Fatalf("done tools = %+v", last.Data["tools"])
	}

	// Deltas concatenate to the full answer.
	var text strings.Builder
	sawStatusWorking, sawStatusCompleted := false, false
	for _, ev := range events {
		switch ev.Event {
		case "delta":
			text.WriteString(ev.Data["text"].(string))
		case "status":
			switch ev.Data["state"] {
			case "working":
				sawStatusWorking = true
			case "completed":
				sawStatusCompleted = true
			}
		}
	}
	if text.String() != "Hello, 你好" {
		t.Fatalf("streamed text = %q", text.String())
	}
	if !sawStatusWorking || !sawStatusCompleted {
		t.Fatalf("missing status events: %v", eventNames(events))
	}

	// A usage event is also streamed before done.
	sawUsage := false
	for _, ev := range events {
		if ev.Event == "usage" {
			sawUsage = true
		}
	}
	if !sawUsage {
		t.Fatalf("missing usage event: %v", eventNames(events))
	}
}

func TestSSEThoughtEventAndPersistedThoughts(t *testing.T) {
	agentSrv := newFakeAgentServer(t, true)
	env := newTestEnv(t, agentSrv.url)
	conv := env.createConversation()

	rec := env.doJSON(env.user, "POST", "/api/conversations/"+conv.ID+"/turns", map[string]any{"text": "thought please"})
	if rec.Code != 200 {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	events := parseSSE(t, rec.Body.String())
	var thought strings.Builder
	for _, ev := range events {
		if ev.Event == "thought" {
			text, _ := ev.Data["text"].(string)
			thought.WriteString(text)
		}
	}
	if thought.String() != "内部推理：先取服务列表" {
		t.Fatalf("thought stream = %q (%v)", thought.String(), eventNames(events))
	}
	last := events[len(events)-1]
	if last.Event != "done" {
		t.Fatalf("last event = %q", last.Event)
	}
	if last.Data["thoughts"] != "内部推理：先取服务列表" {
		t.Fatalf("done thoughts = %q", last.Data["thoughts"])
	}
	_, messages, err := env.svc.GetConversation(context.Background(), env.user.ID, conv.ID)
	if err != nil {
		t.Fatalf("get conversation: %v", err)
	}
	if len(messages) != 2 || messages[1].Thoughts != "内部推理：先取服务列表" {
		t.Fatalf("persisted messages = %+v", messages)
	}
}

func TestSSEErrorEvent(t *testing.T) {
	agentSrv := newFakeAgentServer(t, true)
	env := newTestEnv(t, agentSrv.url)
	conv := env.createConversation()

	rec := env.doJSON(env.user, "POST", "/api/conversations/"+conv.ID+"/turns", map[string]any{"text": "fail"})
	if rec.Code != 200 {
		t.Fatalf("status = %d", rec.Code)
	}
	events := parseSSE(t, rec.Body.String())
	last := events[len(events)-1]
	if last.Event != "error" {
		t.Fatalf("last event = %q (%v)", last.Event, eventNames(events))
	}
	if last.Data["code"] != float64(1006) {
		t.Fatalf("error code = %v", last.Data["code"])
	}
	if msg, _ := last.Data["message"].(string); !strings.Contains(msg, "boom") {
		t.Fatalf("error message = %q, want the upstream detail: %+v", msg, last.Data)
	}
}

func TestSSENotFoundAndValidation(t *testing.T) {
	agentSrv := newFakeAgentServer(t, true)
	env := newTestEnv(t, agentSrv.url)
	conv := env.createConversation()

	rec := env.doJSON(env.other, "POST", "/api/conversations/"+conv.ID+"/turns", map[string]any{"text": "x"})
	if rec.Code != 404 {
		t.Fatalf("foreign turn status = %d", rec.Code)
	}
	rec = env.doJSON(env.user, "POST", "/api/conversations/"+conv.ID+"/turns", map[string]any{"text": "   "})
	if rec.Code != 400 {
		t.Fatalf("empty text status = %d body=%s", rec.Code, rec.Body.String())
	}
	rec = env.doJSON(env.user, "POST", "/api/conversations/cv_missing/turns", map[string]any{"text": "x"})
	if rec.Code != 404 {
		t.Fatalf("missing conversation status = %d", rec.Code)
	}
}

func TestSSEAttachToRunningTurnReplaysAndFollows(t *testing.T) {
	agentSrv := newFakeAgentServer(t, true)
	env := newTestEnv(t, agentSrv.url)
	conv := env.createConversation()

	srv := httptest.NewServer(env.withPrincipal(env.mux, env.user))
	defer srv.Close()
	otherSrv := httptest.NewServer(env.withPrincipal(env.mux, env.other))
	defer otherSrv.Close()

	originalDone := make(chan error, 1)
	go func() {
		resp, err := http.Post(srv.URL+"/api/conversations/"+conv.ID+"/turns", "application/json", strings.NewReader(`{"text":"delayed"}`))
		if err != nil {
			originalDone <- err
			return
		}
		defer resp.Body.Close()
		_, err = io.ReadAll(resp.Body)
		originalDone <- err
	}()
	var turnID string
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if ids := env.svc.RunningTurns(); len(ids) > 0 {
			turnID = ids[0]
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if turnID == "" {
		t.Fatal("turn never started")
	}

	foreign, err := http.Get(otherSrv.URL + "/api/turns/" + turnID + "/stream")
	if err != nil {
		t.Fatalf("foreign attach: %v", err)
	}
	foreignBody, _ := io.ReadAll(foreign.Body)
	foreign.Body.Close()
	if foreign.StatusCode != 404 {
		t.Fatalf("foreign attach status = %d body=%s", foreign.StatusCode, foreignBody)
	}

	resp, err := http.Get(srv.URL + "/api/turns/" + turnID + "/stream")
	if err != nil {
		t.Fatalf("attach: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("attach status = %d body=%s", resp.StatusCode, body)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Fatalf("attach content-type = %q", ct)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read attach stream: %v", err)
	}
	events := parseSSE(t, string(body))
	if len(events) < 3 || events[0].Event != "turn.start" {
		t.Fatalf("attach events = %v", eventNames(events))
	}
	var text strings.Builder
	var sawDelta, sawDone bool
	for _, ev := range events {
		switch ev.Event {
		case "delta":
			sawDelta = true
			text.WriteString(ev.Data["text"].(string))
		case "done":
			sawDone = true
		}
	}
	if !sawDelta || !sawDone || !strings.Contains(text.String(), "delayed answer") {
		t.Fatalf("attach events = %v, text=%q", eventNames(events), text.String())
	}
	if err := <-originalDone; err != nil {
		t.Fatalf("original stream: %v", err)
	}
}

func TestCancelTurnEndpoint(t *testing.T) {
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
		t.Fatal("turn never started")
	}

	// Another user cannot cancel it.
	rec := env.doJSON(env.other, "POST", "/api/turns/"+turnID+"/cancel", nil)
	if rec.Code != 404 {
		t.Fatalf("foreign cancel status = %d body=%s", rec.Code, rec.Body.String())
	}

	rec = env.doJSON(env.user, "POST", "/api/turns/"+turnID+"/cancel", nil)
	if rec.Code != 200 {
		t.Fatalf("cancel status = %d body=%s", rec.Code, rec.Body.String())
	}
	var payload map[string]any
	decodeData(t, rec, &payload)
	if payload["canceled"] != true || payload["turn_id"] != turnID {
		t.Fatalf("cancel payload = %+v", payload)
	}

	select {
	case res := <-done:
		if res.State != turn.StateCanceled {
			t.Fatalf("state = %q", res.State)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("turn did not stop")
	}

	// Cancelling an already-finished turn is idempotent (canceled=false).
	rec = env.doJSON(env.user, "POST", "/api/turns/"+turnID+"/cancel", nil)
	if rec.Code != 200 {
		t.Fatalf("finished cancel status = %d body=%s", rec.Code, rec.Body.String())
	}
	var repeated map[string]any
	decodeData(t, rec, &repeated)
	if repeated["canceled"] != false {
		t.Fatalf("finished cancel payload = %+v", repeated)
	}
}

func TestCancelTaskViaA2AClient(t *testing.T) {
	agentSrv := newFakeAgentServer(t, true)
	env := newTestEnv(t, agentSrv.url)

	// Start a slow turn to obtain a real upstream task id.
	sink := &collectSink{}
	done := make(chan turn.Result, 1)
	go func() {
		res, _ := env.svc.Run(context.Background(), turn.Input{
			UserID:  env.user.ID,
			AgentID: env.agentID,
			Text:    "slow",
			Source:  turn.SourceWeb,
		}, sink)
		done <- res
	}()
	var running string
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if sink.has("delta") {
			if ids := env.svc.RunningTurns(); len(ids) > 0 {
				running = ids[0]
			}
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if running == "" {
		t.Fatal("turn never started")
	}
	if canceled, err := env.svc.CancelTurn(context.Background(), env.user.ID, running); err != nil || !canceled {
		t.Fatalf("cancel: canceled=%v err=%v", canceled, err)
	}
	select {
	case res := <-done:
		if res.TaskID == "" {
			t.Fatal("expected an upstream task id")
		}
		// The task is queryable and cancelable through the client helpers.
		task, err := env.svc.GetAgentTask(context.Background(), env.agentID, res.TaskID)
		if err != nil {
			t.Fatalf("get agent task: %v", err)
		}
		if string(task.ID) != res.TaskID {
			t.Fatalf("task id = %q", task.ID)
		}
		canceled, err := env.svc.CancelAgentTask(context.Background(), env.agentID, res.TaskID)
		if err != nil {
			t.Fatalf("cancel agent task: %v", err)
		}
		if canceled == nil || string(canceled.ID) != res.TaskID {
			t.Fatalf("canceled task = %+v", canceled)
		}
		// The bridge matches the MCP TaskProvider signature.
		bridge := chat.TaskBridge{Chat: env.svc}
		payload, err := bridge.GetTask(context.Background(), env.user.ID, env.agentID, res.TaskID)
		if err != nil {
			t.Fatalf("bridge get task: %v", err)
		}
		if payload == nil {
			t.Fatal("bridge returned no task")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("turn did not stop")
	}
}

var _ = a2a.TaskStateCanceled

func TestSSEInputRequired(t *testing.T) {
	agentSrv := newFakeAgentServer(t, true)
	env := newTestEnv(t, agentSrv.url)
	conv := env.createConversation()

	rec := env.doJSON(env.user, "POST", "/api/conversations/"+conv.ID+"/turns", map[string]any{"text": "input_required"})
	if rec.Code != 200 {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	events := parseSSE(t, rec.Body.String())
	last := events[len(events)-1]
	if last.Event != "done" {
		t.Fatalf("last event = %q (%v)", last.Event, eventNames(events))
	}
	if last.Data["state"] != "input_required" {
		t.Fatalf("done state = %v", last.Data["state"])
	}
	if last.Data["task_id"] == "" {
		t.Fatalf("paused turn must keep the task id: %+v", last.Data)
	}
	usage, _ := last.Data["usage"].(map[string]any)
	if usage == nil || usage["source"] != "unknown" || usage["total_tokens"] != float64(0) {
		t.Fatalf("usage should be unknown and zero: %+v", last.Data["usage"])
	}
	var text strings.Builder
	for _, ev := range events {
		if ev.Event == "delta" {
			text.WriteString(ev.Data["text"].(string))
		}
	}
	if !strings.Contains(text.String(), "请补充城市信息") {
		t.Fatalf("streamed prompt = %q", text.String())
	}
}

func TestSSEHITLPendingAndAnswer(t *testing.T) {
	agentSrv := newHITLFixture(t)
	env := newTestEnv(t, agentSrv.url)
	conv := env.createConversation()

	rec := env.doJSON(env.user, "POST", "/api/conversations/"+conv.ID+"/turns", map[string]any{"text": "please hitl_approval"})
	if rec.Code != 200 {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	events := parseSSE(t, rec.Body.String())
	last := events[len(events)-1]
	if last.Event != "done" || last.Data["state"] != "input_required" {
		t.Fatalf("last = %q %+v", last.Event, last.Data)
	}
	pending, ok := last.Data["pending_input"].(map[string]any)
	if !ok || pending["kind"] != "tool_approval" || pending["id"] == "" {
		t.Fatalf("pending_input = %+v", last.Data["pending_input"])
	}
	recordID := pending["id"].(string)

	// GET /api/conversations/{id} exposes the same pending request after reload.
	rec = env.doJSON(env.user, "GET", "/api/conversations/"+conv.ID, nil)
	if rec.Code != 200 {
		t.Fatalf("get conversation status = %d body=%s", rec.Code, rec.Body.String())
	}
	var detail struct {
		Conversation struct {
			PendingInput map[string]any `json:"pending_input"`
			Waiting      bool           `json:"waiting_for_input"`
		} `json:"conversation"`
	}
	decodeData(t, rec, &detail)
	if detail.Conversation.PendingInput["id"] != recordID || !detail.Conversation.Waiting {
		t.Fatalf("conversation pending = %+v waiting=%v", detail.Conversation.PendingInput, detail.Conversation.Waiting)
	}

	// Plain text while the structured request is open is an SSE error.
	rec = env.doJSON(env.user, "POST", "/api/conversations/"+conv.ID+"/turns", map[string]any{"text": "确认"})
	events = parseSSE(t, rec.Body.String())
	last = events[len(events)-1]
	if last.Event != "error" {
		t.Fatalf("plain text event = %q %+v", last.Event, last.Data)
	}

	rec = env.doJSON(env.user, "POST", "/api/input-requests/"+recordID+"/answer", map[string]any{
		"kind":      "tool_approval",
		"approvals": []map[string]any{{"id": "tool-1", "approved": true}},
	})
	if rec.Code != 200 {
		t.Fatalf("answer status = %d body=%s", rec.Code, rec.Body.String())
	}
	events = parseSSE(t, rec.Body.String())
	last = events[len(events)-1]
	if last.Event != "done" || last.Data["state"] != "completed" {
		t.Fatalf("answer last = %q %+v", last.Event, last.Data)
	}
	if last.Data["pending_input"] != nil {
		t.Fatalf("answer pending_input = %+v", last.Data["pending_input"])
	}

	// A second submission is a conflict reported as an SSE error.
	rec = env.doJSON(env.user, "POST", "/api/input-requests/"+recordID+"/answer", map[string]any{
		"kind":      "tool_approval",
		"approvals": []map[string]any{{"id": "tool-1", "approved": true}},
	})
	events = parseSSE(t, rec.Body.String())
	last = events[len(events)-1]
	if last.Event != "error" {
		t.Fatalf("duplicate answer last = %q %+v", last.Event, last.Data)
	}

	// Canceling an answered request conflicts with the JSON API.
	rec = env.doJSON(env.user, "POST", "/api/input-requests/"+recordID+"/cancel", nil)
	if rec.Code != 409 {
		t.Fatalf("cancel answered status = %d body=%s", rec.Code, rec.Body.String())
	}
}
