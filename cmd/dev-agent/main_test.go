package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aclient"
	"github.com/a2aproject/a2a-go/v2/a2aext"
	"github.com/a2aproject/a2a-go/v2/a2asrv"
)

// newTestAgent starts the dev-agent handlers on an ephemeral port and returns
// the card that advertises that URL. This exercises the same code paths the hub
// uses (a2asrv server + a2aclient), including protocol-version negotiation.
func newTestAgent(t *testing.T) (*httptest.Server, *a2a.AgentCard) {
	t.Helper()

	executor := &streamingExecutor{}
	jsonrpcHandler := a2asrv.NewJSONRPCHandler(a2asrv.NewHandler(executor))

	var card *a2a.AgentCard
	mux := http.NewServeMux()
	mux.Handle(a2asrv.WellKnownAgentCardPath, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(card)
	}))
	mux.Handle("/", jsonrpcHandler)

	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	card = newAgentCard(ts.URL)
	return ts, card
}

type hubMeta struct {
	A2AHub struct {
		Usage struct {
			InputTokens  int `json:"input_tokens"`
			OutputTokens int `json:"output_tokens"`
			TotalTokens  int `json:"total_tokens"`
		} `json:"usage"`
		Tools []struct {
			Name       string `json:"name"`
			Status     string `json:"status"`
			DurationMS int    `json:"duration_ms"`
		} `json:"tools"`
	} `json:"a2a_hub"`
}

func decodeHubMeta(t *testing.T, metadata map[string]any) hubMeta {
	t.Helper()
	if metadata == nil {
		t.Fatal("event metadata is nil; the fixture must report a2a_hub usage")
	}
	raw, err := json.Marshal(metadata)
	if err != nil {
		t.Fatalf("marshal metadata: %v", err)
	}
	var meta hubMeta
	if err := json.Unmarshal(raw, &meta); err != nil {
		t.Fatalf("decode metadata: %v", err)
	}
	return meta
}

func TestA2AClientStreamsEchoAndUsage(t *testing.T) {
	_, card := newTestAgent(t)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	client, err := a2aclient.NewFromCard(ctx, card)
	if err != nil {
		t.Fatalf("a2aclient.NewFromCard: %v", err)
	}

	req := &a2a.SendMessageRequest{
		Message: a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart("smoke")),
	}

	var (
		text      strings.Builder
		states    []a2a.TaskState
		lastChunk *a2a.TaskArtifactUpdateEvent
	)
	for event, err := range client.SendStreamingMessage(ctx, req) {
		if err != nil {
			t.Fatalf("stream error: %v", err)
		}
		switch e := event.(type) {
		case *a2a.Task:
			states = append(states, e.Status.State)
		case *a2a.TaskStatusUpdateEvent:
			states = append(states, e.Status.State)
		case *a2a.TaskArtifactUpdateEvent:
			for _, part := range e.Artifact.Parts {
				text.WriteString(part.Text())
			}
			if e.LastChunk {
				lastChunk = e
			}
		default:
			t.Fatalf("unexpected event type %T", event)
		}
	}

	if got, want := text.String(), "dev-agent echo: smoke"; got != want {
		t.Fatalf("streamed text = %q, want %q", got, want)
	}
	if len(states) == 0 || states[len(states)-1] != a2a.TaskStateCompleted {
		t.Fatalf("terminal state = %v, want %s", states, a2a.TaskStateCompleted)
	}
	if lastChunk == nil {
		t.Fatal("no LastChunk artifact update was streamed")
	}
	meta := decodeHubMeta(t, lastChunk.Metadata)
	if meta.A2AHub.Usage.InputTokens != fixtureInputTokens ||
		meta.A2AHub.Usage.OutputTokens != fixtureOutputTokens ||
		meta.A2AHub.Usage.TotalTokens != fixtureTotalTokens {
		t.Fatalf("usage = %+v, want %d/%d/%d", meta.A2AHub.Usage,
			fixtureInputTokens, fixtureOutputTokens, fixtureTotalTokens)
	}
	if len(meta.A2AHub.Tools) != 1 || meta.A2AHub.Tools[0].Name != "web_search" ||
		meta.A2AHub.Tools[0].Status != "ok" || meta.A2AHub.Tools[0].DurationMS != 120 {
		t.Fatalf("tools = %+v, want one web_search/ok/120ms entry", meta.A2AHub.Tools)
	}
}

func TestA2AClientResumesInputRequiredTask(t *testing.T) {
	_, card := newTestAgent(t)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	client, err := a2aclient.NewFromCard(ctx, card)
	if err != nil {
		t.Fatalf("a2aclient.NewFromCard: %v", err)
	}

	run := func(message *a2a.Message) (states []a2a.TaskState, text string, taskID a2a.TaskID, contextID string) {
		req := &a2a.SendMessageRequest{Message: message}
		var b strings.Builder
		for event, err := range client.SendStreamingMessage(ctx, req) {
			if err != nil {
				t.Fatalf("stream error: %v", err)
			}
			switch e := event.(type) {
			case *a2a.Task:
				states = append(states, e.Status.State)
				taskID, contextID = e.ID, e.ContextID
			case *a2a.TaskStatusUpdateEvent:
				states = append(states, e.Status.State)
				if e.TaskID != "" {
					taskID = e.TaskID
				}
				if e.ContextID != "" {
					contextID = e.ContextID
				}
			case *a2a.TaskArtifactUpdateEvent:
				for _, part := range e.Artifact.Parts {
					b.WriteString(part.Text())
				}
			}
		}
		return states, b.String(), taskID, contextID
	}

	pausedStates, _, taskID, contextID := run(a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart("ask me /input_required")))
	if len(pausedStates) == 0 || pausedStates[len(pausedStates)-1] != a2a.TaskStateInputRequired {
		t.Fatalf("first run states = %v, want terminal input_required", pausedStates)
	}
	if taskID == "" || contextID == "" {
		t.Fatalf("missing task/context id (task=%q context=%q)", taskID, contextID)
	}

	resume := a2a.NewMessageForTask(a2a.MessageRoleUser, &a2a.Task{ID: taskID, ContextID: contextID}, a2a.NewTextPart("blue"))
	resumedStates, text, resumedTaskID, _ := run(resume)
	if resumedTaskID != taskID {
		t.Fatalf("resumed task id = %q, want %q", resumedTaskID, taskID)
	}
	if len(resumedStates) == 0 || resumedStates[len(resumedStates)-1] != a2a.TaskStateCompleted {
		t.Fatalf("resumed states = %v, want terminal completed", resumedStates)
	}
	if text != "dev-agent received your input: blue" {
		t.Fatalf("resumed text = %q", text)
	}
}

func TestCardAdvertisesJSONRPC1_0(t *testing.T) {
	card := newAgentCard("http://127.0.0.1:9999")
	if card.Name != "Dev Echo Agent" {
		t.Fatalf("name = %q", card.Name)
	}
	if !card.Capabilities.Streaming {
		t.Fatal("streaming capability must be enabled")
	}
	if len(card.SupportedInterfaces) != 1 {
		t.Fatalf("interfaces = %d, want 1", len(card.SupportedInterfaces))
	}
	iface := card.SupportedInterfaces[0]
	if iface.ProtocolBinding != a2a.TransportProtocolJSONRPC {
		t.Fatalf("protocol binding = %q", iface.ProtocolBinding)
	}
	if iface.ProtocolVersion != a2a.Version {
		t.Fatalf("protocol version = %q, want %q", iface.ProtocolVersion, a2a.Version)
	}
	if iface.URL != "http://127.0.0.1:9999/invoke" {
		t.Fatalf("interface url = %q", iface.URL)
	}
}

func TestA2AClientHITLApprovalResumes(t *testing.T) {
	_, card := newTestAgent(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	client, err := a2aclient.NewFromCard(ctx, card,
		a2aclient.WithCallInterceptors(a2aext.NewActivator(hitlExtensionURI)))
	if err != nil {
		t.Fatalf("a2aclient.NewFromCard: %v", err)
	}

	run := func(msg *a2a.Message) (states []a2a.TaskState, text string, task *a2a.Task, pause *a2a.Message) {
		req := &a2a.SendMessageRequest{Message: msg}
		var b strings.Builder
		for event, err := range client.SendStreamingMessage(ctx, req) {
			if err != nil {
				t.Fatalf("stream error: %v", err)
			}
			switch e := event.(type) {
			case *a2a.Task:
				states = append(states, e.Status.State)
				task = e
			case *a2a.TaskStatusUpdateEvent:
				states = append(states, e.Status.State)
				if e.Status.Message != nil {
					pause = e.Status.Message
				}
				if task == nil {
					task = &a2a.Task{ID: e.TaskID, ContextID: e.ContextID}
				}
			case *a2a.TaskArtifactUpdateEvent:
				for _, part := range e.Artifact.Parts {
					b.WriteString(part.Text())
				}
			}
		}
		return states, b.String(), task, pause
	}

	states, _, task, pause := run(a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart("please /hitl")))
	if len(states) == 0 || states[len(states)-1] != a2a.TaskStateInputRequired {
		t.Fatalf("states = %v, want input_required", states)
	}
	if pause == nil {
		t.Fatal("pause status message missing")
	}
	if len(pause.Extensions) == 0 || pause.Extensions[0] != hitlExtensionURI {
		t.Fatalf("pause extensions = %v", pause.Extensions)
	}
	payload, _ := pause.Metadata[hitlExtensionURI].(map[string]any)
	if payload == nil || payload["type"] != "tool_approval_request" {
		t.Fatalf("pause metadata = %#v", pause.Metadata)
	}
	if task == nil || task.ID == "" || task.ContextID == "" {
		t.Fatalf("task = %+v", task)
	}

	response := a2a.NewMessageForTask(a2a.MessageRoleUser, &a2a.Task{ID: task.ID, ContextID: task.ContextID},
		a2a.NewTextPart("approved"))
	response.Extensions = []string{hitlExtensionURI}
	response.Metadata = map[string]any{hitlExtensionURI: map[string]any{
		"type":      "tool_approval_response",
		"approvals": []any{map[string]any{"id": "tool-1", "approved": true}},
	}}
	states, text, task2, _ := run(response)
	if len(states) == 0 || states[len(states)-1] != a2a.TaskStateCompleted {
		t.Fatalf("resume states = %v", states)
	}
	if task2 == nil || task2.ID != task.ID {
		t.Fatalf("resume task = %+v", task2)
	}
	if !strings.Contains(text, "tool_approval_response") {
		t.Fatalf("resume text = %q", text)
	}
}

func TestA2AClientShellProcessEmitsThoughtAndToolDetails(t *testing.T) {
	_, card := newTestAgent(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	client, err := a2aclient.NewFromCard(ctx, card)
	if err != nil {
		t.Fatalf("a2aclient.NewFromCard: %v", err)
	}
	req := &a2a.SendMessageRequest{Message: a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart("/shell: echo hello"))}
	var thought strings.Builder
	var callArgs, responseData map[string]any
	var answer string
	for event, err := range client.SendStreamingMessage(ctx, req) {
		if err != nil {
			t.Fatalf("stream error: %v", err)
		}
		e, ok := event.(*a2a.TaskArtifactUpdateEvent)
		if !ok {
			continue
		}
		for _, part := range e.Artifact.Parts {
			if part.Text() != "" {
				if part.Metadata[kagentThoughtKey] == true {
					thought.WriteString(part.Text())
				} else {
					answer += part.Text()
				}
				continue
			}
			data, _ := part.Data().(map[string]any)
			switch part.Metadata[kagentPartTypeKey] {
			case partTypeFunctionCall:
				callArgs, _ = data["args"].(map[string]any)
			case partTypeFunctionResponse:
				responseData, _ = data["response"].(map[string]any)
			}
		}
	}
	if thought.Len() < 1400 {
		t.Fatalf("thought stream too short: %d bytes", thought.Len())
	}
	if callArgs["command"] != "echo hello" {
		t.Fatalf("call args = %v", callArgs)
	}
	if responseData["stdout"] != "dev-agent-ok\n" {
		t.Fatalf("response = %v", responseData)
	}
	if !strings.Contains(answer, "dev-agent process") {
		t.Fatalf("answer = %q", answer)
	}
}
