package chat_test

import (
	"context"
	"errors"
	"iter"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	sdka2a "github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv"

	"github.com/mingjiezxc/a2a-agent-hub/internal/chat"
	"github.com/mingjiezxc/a2a-agent-hub/internal/turn"
)

const testHITLURI = "https://kagent.dev/extensions/hitl/v1"

type hitlFixture struct {
	t   *testing.T
	srv *httptest.Server
	url string

	mu       sync.Mutex
	messages []sdka2a.Message
	headers  []http.Header
}

func newHITLFixture(t *testing.T) *hitlFixture {
	t.Helper()
	f := &hitlFixture{t: t}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	f.url = "http://" + listener.Addr().String()
	card := &sdka2a.AgentCard{
		Name: "HITL Fixture",
		SupportedInterfaces: []*sdka2a.AgentInterface{{
			URL:             f.url + "/a2a",
			ProtocolBinding: sdka2a.TransportProtocolJSONRPC,
			ProtocolVersion: sdka2a.Version,
		}},
		Capabilities: sdka2a.AgentCapabilities{
			Streaming:  true,
			Extensions: []sdka2a.AgentExtension{{URI: testHITLURI, Description: "Human approval and user input"}},
		},
		DefaultInputModes:  []string{"text/plain"},
		DefaultOutputModes: []string{"text/plain"},
		Skills:             []sdka2a.AgentSkill{{ID: "hitl", Name: "HITL", Tags: []string{"hitl"}}},
	}
	executor := a2asrv.AgentExecutorFunc(func(ctx context.Context, ec *a2asrv.ExecutorContext) iter.Seq2[sdka2a.Event, error] {
		f.remember(ec.Message)
		return func(yield func(sdka2a.Event, error) bool) {
			if ec.StoredTask != nil {
				reply := "已收到你的决定：" + hitlResponseType(ec.Message)
				msg := sdka2a.NewMessageForTask(sdka2a.MessageRoleAgent, ec, sdka2a.NewTextPart(reply))
				yield(sdka2a.NewStatusUpdateEvent(ec, sdka2a.TaskStateCompleted, msg), nil)
				return
			}
			text := textOf(ec.Message)
			if !yield(sdka2a.NewSubmittedTask(ec, ec.Message), nil) {
				return
			}
			if strings.Contains(text, "hitl_slow") {
				if !yield(sdka2a.NewStatusUpdateEvent(ec, sdka2a.TaskStateWorking, nil), nil) {
					return
				}
				select {
				case <-time.After(400 * time.Millisecond):
				case <-ctx.Done():
					return
				}
			}
			var payload map[string]any
			switch {
			case strings.Contains(text, "hitl_approval"):
				payload = map[string]any{
					"type": "tool_approval_request",
					"hint": "需要批准集群变更",
					"tools": []any{map[string]any{
						"id": "tool-1", "call_id": "call-1", "name": "kubectl_apply",
						"args": map[string]any{"namespace": "mystore", "image": "example:v2"},
					}},
				}
			case strings.Contains(text, "hitl_ask"):
				payload = map[string]any{
					"type": "ask_user_request",
					"id":   "question-1",
					"questions": []any{
						map[string]any{"question": "Which region?", "choices": []any{"us-east-1", "eu-west-1"}},
						map[string]any{"question": "Anything else?"},
					},
				}
			default:
				msg := sdka2a.NewMessageForTask(sdka2a.MessageRoleAgent, ec, sdka2a.NewTextPart("echo"))
				yield(sdka2a.NewStatusUpdateEvent(ec, sdka2a.TaskStateCompleted, msg), nil)
				return
			}
			msg := sdka2a.NewMessageForTask(sdka2a.MessageRoleAgent, ec, sdka2a.NewTextPart("需要人工确认"))
			msg.Extensions = []string{testHITLURI}
			msg.Metadata = map[string]any{testHITLURI: payload}
			if !yield(sdka2a.NewStatusUpdateEvent(ec, sdka2a.TaskStateInputRequired, msg), nil) {
				return
			}
		}
	})
	handler := a2asrv.NewHandler(executor)
	mux := http.NewServeMux()
	mux.Handle("/a2a", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.headers = append(f.headers, r.Header.Clone())
		f.mu.Unlock()
		a2asrv.NewJSONRPCHandler(handler).ServeHTTP(w, r)
	}))
	mux.Handle(a2asrv.WellKnownAgentCardPath, a2asrv.NewStaticAgentCardHandler(card))
	f.srv = &httptest.Server{Listener: listener, Config: &http.Server{Handler: mux}}
	f.srv.Start()
	t.Cleanup(f.srv.Close)
	return f
}

func (f *hitlFixture) remember(msg *sdka2a.Message) {
	if msg == nil {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.messages = append(f.messages, *msg)
}

func (f *hitlFixture) lastMessage() *sdka2a.Message {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.messages) == 0 {
		return nil
	}
	msg := f.messages[len(f.messages)-1]
	return &msg
}

func (f *hitlFixture) texts() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, 0, len(f.messages))
	for i := range f.messages {
		out = append(out, textOf(&f.messages[i]))
	}
	return out
}

func (f *hitlFixture) hitlHeaders() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, h := range f.headers {
		if v := h.Get(sdka2a.SvcParamExtensions); v != "" {
			out = append(out, v)
		}
	}
	return out
}

func hitlResponseType(msg *sdka2a.Message) string {
	if msg == nil {
		return ""
	}
	payload, _ := msg.Metadata[testHITLURI].(map[string]any)
	if payload == nil {
		return ""
	}
	value, _ := payload["type"].(string)
	return strings.TrimSpace(value)
}

func TestHITLApprovalFlowAndTextBlock(t *testing.T) {
	agent := newHITLFixture(t)
	env := newTestEnv(t, agent.url)
	conv := env.createConversation()
	ctx := context.Background()

	res, err := env.svc.Run(ctx, turn.Input{
		UserID: env.user.ID, AgentID: env.agentID, ConversationID: conv.ID,
		Text: "please hitl_approval", Source: turn.SourceWeb,
	}, &collectSink{})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if res.State != turn.StateInputRequired || res.Pending == nil {
		t.Fatalf("result = %+v", res)
	}
	if res.Pending.Kind != turn.InputRequestToolApproval || res.Pending.RecordID == "" {
		t.Fatalf("pending = %+v", res.Pending)
	}
	recordID := res.Pending.RecordID

	// The debug fixture must have received the HITL activation header for a
	// Web turn; that header is what lets kagent attach the payload.
	headers := agent.hitlHeaders()
	if len(headers) == 0 || !strings.Contains(headers[0], testHITLURI) {
		t.Fatalf("A2A-Extensions headers = %v", headers)
	}

	dto, _, err := env.svc.GetConversation(ctx, env.user.ID, conv.ID)
	if err != nil {
		t.Fatalf("get conversation: %v", err)
	}
	if dto.PendingInput == nil || dto.PendingInput.ID != recordID || !dto.WaitingForInput {
		t.Fatalf("conversation pending = %+v waiting=%v", dto.PendingInput, dto.WaitingForInput)
	}
	if len(dto.PendingInput.Tools) != 1 || dto.PendingInput.Tools[0].Name != "kubectl_apply" {
		t.Fatalf("pending tools = %+v", dto.PendingInput.Tools)
	}

	// Plain text is rejected while a structured request is open for Web/Lark.
	_, err = env.svc.Run(ctx, turn.Input{
		UserID: env.user.ID, AgentID: env.agentID, ConversationID: conv.ID,
		Text: "确认", Source: turn.SourceWeb,
	}, &collectSink{})
	if err == nil || !strings.Contains(err.Error(), "等待") {
		t.Fatalf("plain text error = %v", err)
	}

	// Another user cannot claim the request.
	decision := turn.InputDecision{
		Kind:      turn.InputRequestToolApproval,
		Approvals: []turn.ToolApprovalDecision{{ID: "tool-1", Approved: true}},
	}
	if _, err := env.svc.ClaimInputRequest(ctx, env.other.ID, turn.SourceWeb, recordID, decision); !errors.Is(err, chat.ErrInputNotFound) {
		t.Fatalf("other user claim err = %v", err)
	}
	// An incomplete decision is rejected without claiming the record.
	if _, err := env.svc.ClaimInputRequest(ctx, env.user.ID, turn.SourceWeb, recordID, turn.InputDecision{Kind: turn.InputRequestToolApproval}); err == nil {
		t.Fatal("incomplete decision accepted")
	}

	in, err := env.svc.ClaimInputRequest(ctx, env.user.ID, turn.SourceWeb, recordID, decision)
	if err != nil {
		t.Fatalf("claim: %v", err)
	}
	if in.TaskID != res.TaskID || in.ContextID != res.ContextID || in.Decision == nil {
		t.Fatalf("claimed input = %+v", in)
	}
	if _, err := env.svc.ClaimInputRequest(ctx, env.user.ID, turn.SourceWeb, recordID, decision); !errors.Is(err, chat.ErrInputNotOpen) {
		t.Fatalf("duplicate claim err = %v", err)
	}
	final, err := env.svc.Run(ctx, in, &collectSink{})
	if err != nil {
		t.Fatalf("resume run: %v", err)
	}
	if final.State != turn.StateCompleted {
		t.Fatalf("final state = %q", final.State)
	}
	if !strings.Contains(final.Text, "tool_approval_response") {
		t.Fatalf("final text = %q", final.Text)
	}
	msg := agent.lastMessage()
	if msg == nil || !contains(msg.Extensions, testHITLURI) {
		t.Fatalf("continuation extensions = %v", msg)
	}
	payload, _ := msg.Metadata[testHITLURI].(map[string]any)
	if payload == nil || payload["type"] != "tool_approval_response" {
		t.Fatalf("continuation payload = %#v", payload)
	}
	if payload["approvals"] == nil {
		t.Fatalf("continuation approvals missing: %#v", payload)
	}

	dto, messages, err := env.svc.GetConversation(ctx, env.user.ID, conv.ID)
	if err != nil {
		t.Fatalf("get conversation after: %v", err)
	}
	if dto.PendingInput != nil || dto.WaitingForInput {
		t.Fatalf("pending after answer = %+v waiting=%v", dto.PendingInput, dto.WaitingForInput)
	}
	if len(messages) < 4 || !strings.Contains(messages[len(messages)-2].Content, "已批准工具：kubectl_apply") {
		t.Fatalf("messages = %+v", messages)
	}
	var status, answeredTurn string
	if err := env.db.QueryRow(`SELECT status, answered_turn_id FROM turn_input_requests WHERE id = ?`, recordID).Scan(&status, &answeredTurn); err != nil {
		t.Fatalf("request row: %v", err)
	}
	if status != turn.InputStatusAnswered || answeredTurn == "" {
		t.Fatalf("request status=%q answered_turn=%q", status, answeredTurn)
	}
}

func TestHITLAskUserFlow(t *testing.T) {
	agent := newHITLFixture(t)
	env := newTestEnv(t, agent.url)
	conv := env.createConversation()
	ctx := context.Background()

	res, err := env.svc.Run(ctx, turn.Input{
		UserID: env.user.ID, AgentID: env.agentID, ConversationID: conv.ID,
		Text: "please hitl_ask", Source: turn.SourceWeb,
	}, &collectSink{})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if res.Pending == nil || res.Pending.Kind != turn.InputRequestAskUser {
		t.Fatalf("pending = %+v", res.Pending)
	}
	if res.Pending.ID != "question-1" || len(res.Pending.Questions) != 2 {
		t.Fatalf("request = %+v", res.Pending)
	}
	bad := turn.InputDecision{Kind: turn.InputRequestAskUser, RequestID: "question-1", Answers: [][]string{{"us-east-1"}}}
	if _, err := env.svc.ClaimInputRequest(ctx, env.user.ID, turn.SourceWeb, res.Pending.RecordID, bad); err == nil {
		t.Fatal("partial answer accepted")
	}
	good := turn.InputDecision{
		Kind:      turn.InputRequestAskUser,
		RequestID: "question-1",
		Answers:   [][]string{{"us-east-1"}, {"pep"}},
	}
	in, err := env.svc.ClaimInputRequest(ctx, env.user.ID, turn.SourceWeb, res.Pending.RecordID, good)
	if err != nil {
		t.Fatalf("claim ask: %v", err)
	}
	final, err := env.svc.Run(ctx, in, &collectSink{})
	if err != nil || final.State != turn.StateCompleted {
		t.Fatalf("resume: final=%+v err=%v", final, err)
	}
	msg := agent.lastMessage()
	if msg == nil {
		t.Fatal("no continuation message")
	}
	payload, _ := msg.Metadata[testHITLURI].(map[string]any)
	if payload == nil || payload["type"] != "ask_user_response" || payload["id"] != "question-1" {
		t.Fatalf("ask payload = %#v", payload)
	}
}

func TestHITLCancelClosesRequest(t *testing.T) {
	agent := newHITLFixture(t)
	env := newTestEnv(t, agent.url)
	conv := env.createConversation()
	ctx := context.Background()

	res, err := env.svc.Run(ctx, turn.Input{
		UserID: env.user.ID, AgentID: env.agentID, ConversationID: conv.ID,
		Text: "please hitl_approval", Source: turn.SourceWeb,
	}, &collectSink{})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if err := env.svc.CancelInputRequest(ctx, env.other.ID, res.Pending.RecordID); !errors.Is(err, chat.ErrInputNotFound) {
		t.Fatalf("other cancel err = %v", err)
	}
	if err := env.svc.CancelInputRequest(ctx, env.user.ID, res.Pending.RecordID); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	if err := env.svc.CancelInputRequest(ctx, env.user.ID, res.Pending.RecordID); err != nil {
		t.Fatalf("cancel idempotent: %v", err)
	}
	dto, _, err := env.svc.GetConversation(ctx, env.user.ID, conv.ID)
	if err != nil {
		t.Fatalf("get conversation: %v", err)
	}
	if dto.PendingInput != nil || dto.WaitingForInput {
		t.Fatalf("canceled conversation pending = %+v waiting=%v", dto.PendingInput, dto.WaitingForInput)
	}
	var state string
	err = env.db.QueryRow(`SELECT state FROM conversations WHERE id = ?`, conv.ID).Scan(&state)
	if err != nil || state != "active" {
		t.Fatalf("conversation state=%q err=%v", state, err)
	}
}

func TestHITLNotActivatedForA2ACliSource(t *testing.T) {
	agent := newHITLFixture(t)
	env := newTestEnv(t, agent.url)
	ctx := context.Background()
	conv, err := env.svc.EnsureConversation(ctx, chat.ConversationParams{
		UserID: env.user.ID, AgentID: env.agentID, Source: turn.SourceA2A,
	})
	if err != nil {
		t.Fatalf("ensure a2a conversation: %v", err)
	}
	if _, err := env.svc.Run(ctx, turn.Input{
		UserID: env.user.ID, AgentID: env.agentID, ConversationID: conv.ID,
		Text: "hello", Source: turn.SourceA2A, ForceNewTask: true,
	}, &collectSink{}); err != nil {
		t.Fatalf("run a2a: %v", err)
	}
	for _, header := range agent.hitlHeaders() {
		if strings.Contains(header, testHITLURI) {
			t.Fatalf("A2A CLI turn requested HITL: %q", header)
		}
	}
}

func contains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}
