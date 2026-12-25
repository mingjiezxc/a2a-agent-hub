package chat_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mingjiezxc/a2a-agent-hub/internal/turn"
)

type syncedAnswer struct {
	rec      *turn.InputRecord
	decision turn.InputDecision
	turnID   string
}

type syncedCancel struct {
	rec *turn.InputRecord
}

type fakeInputCardSync struct {
	answered chan syncedAnswer
	canceled chan syncedCancel
}

func newFakeInputCardSync() *fakeInputCardSync {
	return &fakeInputCardSync{
		answered: make(chan syncedAnswer, 1),
		canceled: make(chan syncedCancel, 1),
	}
}

func (f *fakeInputCardSync) SyncInputAnswered(_ context.Context, rec *turn.InputRecord, decision turn.InputDecision, turnID string) {
	select {
	case f.answered <- syncedAnswer{rec: rec, decision: decision, turnID: turnID}:
	default:
	}
}

func (f *fakeInputCardSync) SyncInputCanceled(_ context.Context, rec *turn.InputRecord) {
	select {
	case f.canceled <- syncedCancel{rec: rec}:
	default:
	}
}

func markInputRequestLark(t *testing.T, env *testEnv, recordID string) {
	t.Helper()
	if _, err := env.db.Exec(`UPDATE turn_input_requests SET
		lark_app_id = 'la_test', lark_chat_id = 'oc_chat_1', lark_thread_id = '',
		lark_message_id = 'om_card_1', lark_card_id = 'card_1', lark_card_seq = 5
		WHERE id = ?`, recordID); err != nil {
		t.Fatalf("mark input request lark: %v", err)
	}
}

func pendingRecordID(t *testing.T, body string) string {
	t.Helper()
	events := parseSSE(t, body)
	last := events[len(events)-1]
	pending, _ := last.Data["pending_input"].(map[string]any)
	id, _ := pending["id"].(string)
	if id == "" {
		t.Fatalf("pending input missing: %+v", last.Data["pending_input"])
	}
	return id
}

func TestSSEHITLAnswerNotifiesCardSyncAndPersistsHistory(t *testing.T) {
	agentSrv := newHITLFixture(t)
	env := newTestEnv(t, agentSrv.url)
	conv := env.createConversation()
	rec := env.doJSON(env.user, "POST", "/api/conversations/"+conv.ID+"/turns", map[string]any{"text": "please hitl_approval"})
	if rec.Code != 200 {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	recordID := pendingRecordID(t, rec.Body.String())
	markInputRequestLark(t, env, recordID)
	syncHook := newFakeInputCardSync()
	env.svc.SetInputCardSync(syncHook)

	rec = env.doJSON(env.user, "POST", "/api/input-requests/"+recordID+"/answer", map[string]any{
		"kind":      "tool_approval",
		"approvals": []map[string]any{{"id": "tool-1", "approved": true}},
		"note":      "先灰度",
	})
	if rec.Code != 200 {
		t.Fatalf("answer status = %d body=%s", rec.Code, rec.Body.String())
	}
	events := parseSSE(t, rec.Body.String())
	if last := events[len(events)-1]; last.Event != "done" || last.Data["state"] != "completed" {
		t.Fatalf("answer last = %q %+v", last.Event, last.Data)
	}

	var answered syncedAnswer
	select {
	case answered = <-syncHook.answered:
	case <-time.After(3 * time.Second):
		t.Fatal("card sync was not notified of the web answer")
	}
	if answered.rec.ID != recordID || answered.turnID == "" {
		t.Fatalf("synced answer = %+v", answered)
	}
	if answered.rec.LarkAppID != "la_test" || answered.rec.LarkChatID != "oc_chat_1" ||
		answered.rec.LarkCardID != "card_1" || answered.rec.LarkCardSeq != 5 {
		t.Fatalf("synced record lark fields = %+v", answered.rec)
	}
	if len(answered.decision.Approvals) != 1 || !answered.decision.Approvals[0].Approved || answered.decision.Note != "先灰度" {
		t.Fatalf("synced decision = %+v", answered.decision)
	}

	// The persisted decision message keeps a hitl part with the question and
	// selected result so the Web transcript can render it later.
	_, messages, err := env.svc.GetConversation(context.Background(), env.user.ID, conv.ID)
	if err != nil {
		t.Fatalf("get conversation: %v", err)
	}
	var found bool
	for _, message := range messages {
		if message.Role != "user" {
			continue
		}
		for _, raw := range message.Parts {
			part, ok := raw.(map[string]any)
			if !ok || part["type"] != "hitl" {
				continue
			}
			found = true
			if part["status"] != turn.InputStatusAnswered {
				t.Errorf("hitl part status = %v", part["status"])
			}
			request, _ := part["request"].(map[string]any)
			if request["kind"] != "tool_approval" || request["hint"] != "需要批准集群变更" {
				t.Errorf("hitl request = %+v", request)
			}
			tools, _ := request["tools"].([]any)
			if len(tools) != 1 {
				t.Errorf("hitl tools = %+v", request["tools"])
			}
			decision, _ := part["decision"].(map[string]any)
			approvals, _ := decision["approvals"].([]any)
			if len(approvals) != 1 {
				t.Errorf("hitl decision = %+v", decision)
			}
			if decision["note"] != "先灰度" {
				t.Errorf("hitl note = %v", decision["note"])
			}
		}
	}
	if !found {
		t.Fatalf("decision user message has no hitl part: %+v", messages)
	}
}

func TestSSEAskUserDecisionPersistsNoteInHistory(t *testing.T) {
	agentSrv := newHITLFixture(t)
	env := newTestEnv(t, agentSrv.url)
	conv := env.createConversation()
	rec := env.doJSON(env.user, "POST", "/api/conversations/"+conv.ID+"/turns", map[string]any{"text": "please hitl_ask"})
	if rec.Code != 200 {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	recordID := pendingRecordID(t, rec.Body.String())

	rec = env.doJSON(env.user, "POST", "/api/input-requests/"+recordID+"/answer", map[string]any{
		"kind":    "ask_user",
		"answers": [][]string{{"us-east-1"}, {"因为需要"}},
		"note":    "请先灰度",
	})
	if rec.Code != 200 {
		t.Fatalf("answer status = %d body=%s", rec.Code, rec.Body.String())
	}
	events := parseSSE(t, rec.Body.String())
	if last := events[len(events)-1]; last.Event != "done" || last.Data["state"] != "completed" {
		t.Fatalf("answer last = %q %+v", last.Event, last.Data)
	}

	_, messages, err := env.svc.GetConversation(context.Background(), env.user.ID, conv.ID)
	if err != nil {
		t.Fatalf("get conversation: %v", err)
	}
	var found bool
	for _, message := range messages {
		if message.Role != "user" {
			continue
		}
		for _, raw := range message.Parts {
			part, ok := raw.(map[string]any)
			if !ok || part["type"] != "hitl" {
				continue
			}
			found = true
			decision, _ := part["decision"].(map[string]any)
			if decision["note"] != "请先灰度" {
				t.Errorf("hitl ask_user note = %v, want 请先灰度", decision["note"])
			}
			answers, _ := decision["answers"].([]any)
			if len(answers) != 2 {
				t.Errorf("hitl ask_user answers = %+v", decision["answers"])
			}
		}
	}
	if !found {
		t.Fatalf("decision user message has no hitl part: %+v", messages)
	}
}

func TestSSEHITLCancelNotifiesCardSync(t *testing.T) {
	agentSrv := newHITLFixture(t)
	env := newTestEnv(t, agentSrv.url)
	conv := env.createConversation()
	rec := env.doJSON(env.user, "POST", "/api/conversations/"+conv.ID+"/turns", map[string]any{"text": "please hitl_approval"})
	if rec.Code != 200 {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	recordID := pendingRecordID(t, rec.Body.String())
	markInputRequestLark(t, env, recordID)
	syncHook := newFakeInputCardSync()
	env.svc.SetInputCardSync(syncHook)

	rec = env.doJSON(env.user, "POST", "/api/input-requests/"+recordID+"/cancel", nil)
	if rec.Code != 200 {
		t.Fatalf("cancel status = %d body=%s", rec.Code, rec.Body.String())
	}
	var canceled syncedCancel
	select {
	case canceled = <-syncHook.canceled:
	case <-time.After(3 * time.Second):
		t.Fatal("card sync was not notified of the web cancel")
	}
	if canceled.rec.ID != recordID || canceled.rec.LarkCardID != "card_1" {
		t.Fatalf("synced cancel = %+v", canceled.rec)
	}
}

type errorSink struct{}

func (errorSink) Status(context.Context, turn.State, string) error { return errors.New("sink failure") }
func (errorSink) Delta(context.Context, string) error              { return errors.New("sink failure") }
func (errorSink) Artifact(context.Context, turn.Artifact) error    { return errors.New("sink failure") }
func (errorSink) Tool(context.Context, turn.ToolCall) error        { return errors.New("sink failure") }
func (errorSink) Usage(context.Context, turn.Usage) error          { return errors.New("sink failure") }

func followRunningTurn(t *testing.T, env *testEnv, srv *httptest.Server, convID, text string, sink turn.Sink) (turn.Result, error) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		payload := `{"text":"` + text + `"}`
		resp, err := http.Post(srv.URL+"/api/conversations/"+convID+"/turns", "application/json", strings.NewReader(payload))
		if err == nil {
			_, _ = io.ReadAll(resp.Body)
			_ = resp.Body.Close()
		}
	}()
	turnID := ""
	deadline := time.Now().Add(3 * time.Second)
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
	res, err := env.svc.FollowTurn(context.Background(), turnID, sink)
	<-done
	return res, err
}

func TestFollowTurnReplaysAndDoesNotCancelOnSinkError(t *testing.T) {
	agentSrv := newFakeAgentServer(t, true)
	env := newTestEnv(t, agentSrv.url)
	conv := env.createConversation()
	srv := httptest.NewServer(env.withPrincipal(env.mux, env.user))
	defer srv.Close()

	sink := &collectSink{}
	res, err := followRunningTurn(t, env, srv, conv.ID, "delayed", sink)
	if err != nil {
		t.Fatalf("follow turn: %v", err)
	}
	if res.State != turn.StateCompleted || !strings.Contains(res.Text, "delayed answer") {
		t.Fatalf("follow result = %+v", res)
	}
	if !strings.Contains(sink.textValue(), "delayed answer") {
		t.Fatalf("follow sink text = %q", sink.textValue())
	}

	// A failing observer sink is logged and must not cancel the turn.
	res, err = followRunningTurn(t, env, srv, conv.ID, "delayed", errorSink{})
	if err != nil {
		t.Fatalf("follow with failing sink: %v", err)
	}
	if res.State != turn.StateCompleted || !strings.Contains(res.Text, "delayed answer") {
		t.Fatalf("failing observer sink canceled the turn: %+v", res)
	}
}
