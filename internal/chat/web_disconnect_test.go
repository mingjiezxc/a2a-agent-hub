package chat_test

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// cancelOnFlushWriter cancels the request context as soon as the handler flushes
// SSE headers, simulating a browser that switches sessions right after sending.
type cancelOnFlushWriter struct {
	header http.Header
	body   bytes.Buffer
	status int
	once   sync.Once
	cancel context.CancelFunc
}

func (w *cancelOnFlushWriter) Header() http.Header {
	if w.header == nil {
		w.header = make(http.Header)
	}
	return w.header
}

func (w *cancelOnFlushWriter) WriteHeader(status int) { w.status = status }

func (w *cancelOnFlushWriter) Write(p []byte) (int, error) { return w.body.Write(p) }

func (w *cancelOnFlushWriter) Flush() { w.once.Do(w.cancel) }

func (e *testEnv) postCanceledOnFlush(t *testing.T, path, body string) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body)).WithContext(ctx)
	req.Header.Set("Content-Type", "application/json")
	w := &cancelOnFlushWriter{cancel: cancel}
	done := make(chan struct{})
	go func() {
		e.withPrincipal(e.mux, e.user).ServeHTTP(w, req)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("handler did not return after client disconnect")
	}
}

func waitLatestTurnState(t *testing.T, env *testEnv, conversationID, want string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	var state string
	var count int
	for {
		if err := env.db.QueryRow(`SELECT count(*) FROM turns WHERE conversation_id = ?`, conversationID).Scan(&count); err != nil {
			t.Fatalf("count turns: %v", err)
		}
		if count > 0 {
			if err := env.db.QueryRow(`SELECT state FROM turns WHERE conversation_id = ? ORDER BY started_at DESC, id DESC LIMIT 1`, conversationID).Scan(&state); err != nil {
				t.Fatalf("latest turn state: %v", err)
			}
			if state == want {
				return
			}
			if state == "failed" || state == "canceled" {
				t.Fatalf("latest turn state = %q, want %q", state, want)
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("latest turn state = %q (turns=%d), want %q", state, count, want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestWebTurnSurvivesDisconnectWhileEnqueuing verifies that a message accepted
// from the browser is still enqueued and runs when the client disconnects right
// after the SSE headers flush (for example when switching sessions at once).
func TestWebTurnSurvivesDisconnectWhileEnqueuing(t *testing.T) {
	agentSrv := newFakeAgentServer(t, true)
	env := newTestEnv(t, agentSrv.url)
	conv := env.createConversation()

	env.postCanceledOnFlush(t, "/api/conversations/"+conv.ID+"/turns", `{"text":"switch away"}`)
	waitLatestTurnState(t, env, conv.ID, "completed")

	var messages int
	if err := env.db.QueryRow(`SELECT count(*) FROM messages WHERE conversation_id = ?`, conv.ID).Scan(&messages); err != nil {
		t.Fatalf("count messages: %v", err)
	}
	if messages < 2 {
		t.Fatalf("persisted messages = %d, want user + assistant", messages)
	}
}

// TestWebDecisionSurvivesDisconnectWhileClaiming verifies that submitting a
// HITL decision is not lost when the browser disconnects during the claim.
func TestWebDecisionSurvivesDisconnectWhileClaiming(t *testing.T) {
	agentSrv := newHITLFixture(t)
	env := newTestEnv(t, agentSrv.url)
	conv := env.createConversation()

	rec := env.doJSON(env.user, "POST", "/api/conversations/"+conv.ID+"/turns", map[string]any{"text": "please hitl_approval"})
	if rec.Code != 200 {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	events := parseSSE(t, rec.Body.String())
	last := events[len(events)-1]
	pending, ok := last.Data["pending_input"].(map[string]any)
	if last.Event != "done" || !ok || pending["id"] == "" {
		t.Fatalf("last = %q %+v", last.Event, last.Data)
	}
	recordID := pending["id"].(string)

	env.postCanceledOnFlush(t, "/api/input-requests/"+recordID+"/answer",
		`{"kind":"tool_approval","approvals":[{"id":"tool-1","approved":true}]}`)

	// The decision is accepted, and the resumed decision turn runs to completion.
	var status string
	deadline := time.Now().Add(5 * time.Second)
	for {
		if err := env.db.QueryRow(`SELECT status FROM turn_input_requests WHERE id = ?`, recordID).Scan(&status); err != nil {
			t.Fatalf("input request status: %v", err)
		}
		if status == "answered" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("input request status = %q, want answered", status)
		}
		time.Sleep(10 * time.Millisecond)
	}
	waitLatestTurnState(t, env, conv.ID, "completed")
	var turns int
	if err := env.db.QueryRow(`SELECT count(*) FROM turns WHERE conversation_id = ?`, conv.ID).Scan(&turns); err != nil {
		t.Fatalf("count turns: %v", err)
	}
	if turns < 2 {
		t.Fatalf("turns = %d, want the resumed decision turn persisted", turns)
	}
}
