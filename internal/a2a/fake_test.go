package a2a

import (
	"context"
	"encoding/json"
	"iter"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2acompat/a2av0"
	"github.com/a2aproject/a2a-go/v2/a2asrv"
)

// fakeAgent is an httptest A2A server backed by a2asrv.
type fakeAgent struct {
	t       *testing.T
	server  *httptest.Server
	baseURL string
	cardURL string

	mu       sync.Mutex
	requests []http.Header
}

// newFakeAgent starts a v1.0 JSON-RPC A2A agent and returns its base URL.
func newFakeAgent(t *testing.T, executor a2asrv.AgentExecutor, streaming bool) *fakeAgent {
	return newFakeAgentWithExtensions(t, executor, streaming)
}

// newFakeAgentWithExtensions starts a v1.0 JSON-RPC A2A agent that advertises
// the given protocol extensions on its card.
func newFakeAgentWithExtensions(t *testing.T, executor a2asrv.AgentExecutor, streaming bool, extensions ...a2a.AgentExtension) *fakeAgent {
	t.Helper()
	fa := &fakeAgent{t: t}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	fa.baseURL = "http://" + listener.Addr().String()
	card := &a2a.AgentCard{
		Name:        "Fake Agent",
		Description: "fixture agent",
		SupportedInterfaces: []*a2a.AgentInterface{{
			URL:             fa.baseURL + "/a2a",
			ProtocolBinding: a2a.TransportProtocolJSONRPC,
			ProtocolVersion: a2a.Version,
		}},
		Capabilities:       a2a.AgentCapabilities{Streaming: streaming, Extensions: extensions},
		DefaultInputModes:  []string{"text/plain"},
		DefaultOutputModes: []string{"text/plain"},
		Skills: []a2a.AgentSkill{{
			ID:          "echo",
			Name:        "Echo",
			Description: "echoes text",
			Tags:        []string{"echo"},
		}},
	}

	handler := a2asrv.NewHandler(executor)
	mux := http.NewServeMux()
	mux.Handle("/a2a", fa.record(a2asrv.NewJSONRPCHandler(handler)))
	mux.Handle(a2asrv.WellKnownAgentCardPath, fa.record(a2asrv.NewStaticAgentCardHandler(card)))
	fa.server = &httptest.Server{Listener: listener, Config: &http.Server{Handler: mux}}
	fa.server.Start()
	t.Cleanup(fa.server.Close)
	fa.cardURL = fa.baseURL + a2asrv.WellKnownAgentCardPath
	return fa
}

// newLegacyFakeAgent starts a v0.3 (pre-1.0) JSON-RPC A2A agent.
func newLegacyFakeAgent(t *testing.T, executor a2asrv.AgentExecutor) *fakeAgent {
	t.Helper()
	fa := &fakeAgent{t: t}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	fa.baseURL = "http://" + listener.Addr().String()
	legacyCard := map[string]any{
		"protocolVersion":    "0.3",
		"name":               "Legacy Agent",
		"description":        "legacy fixture",
		"url":                fa.baseURL + "/legacy",
		"preferredTransport": "JSONRPC",
		"version":            "0.3.0",
		"capabilities":       map[string]any{"streaming": true},
		"defaultInputModes":  []string{"text/plain"},
		"defaultOutputModes": []string{"text/plain"},
		"skills": []map[string]any{{
			"id": "echo", "name": "Echo", "description": "echoes", "tags": []string{"echo"},
		}},
	}
	cardBody, err := json.Marshal(legacyCard)
	if err != nil {
		t.Fatalf("marshal legacy card: %v", err)
	}
	handler := a2asrv.NewHandler(executor)
	mux := http.NewServeMux()
	mux.Handle("/legacy", fa.record(legacyJSONRPCHandler(handler)))
	mux.Handle(a2asrv.WellKnownAgentCardPath, fa.record(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(cardBody)
	})))
	fa.server = &httptest.Server{Listener: listener, Config: &http.Server{Handler: mux}}
	fa.server.Start()
	t.Cleanup(fa.server.Close)
	fa.cardURL = fa.baseURL + a2asrv.WellKnownAgentCardPath
	return fa
}

func (f *fakeAgent) record(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.requests = append(f.requests, r.Header.Clone())
		f.mu.Unlock()
		next.ServeHTTP(w, r)
	})
}

func (f *fakeAgent) lastHeader(name string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.requests) == 0 {
		return ""
	}
	return f.requests[len(f.requests)-1].Get(name)
}

func (f *fakeAgent) allHeaderValues(name string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, h := range f.requests {
		if v := h.Get(name); v != "" {
			out = append(out, v)
		}
	}
	return out
}

// usageMetadata mirrors the convention in docs/api-contract.md.
func usageMetadata() map[string]any {
	return map[string]any{
		"a2a_hub": map[string]any{
			"usage": map[string]any{
				"input_tokens":  128,
				"output_tokens": 64,
				"total_tokens":  192,
			},
			"tools": []any{
				map[string]any{"name": "web_search", "status": "ok", "duration_ms": 120},
			},
		},
	}
}

// kagentUsageExecutor terminates a task with the camelCase usage payload a
// kagent runtime attaches to the final status update.
func kagentUsageExecutor(t *testing.T) a2asrv.AgentExecutor {
	t.Helper()
	return a2asrv.AgentExecutorFunc(func(ctx context.Context, ec *a2asrv.ExecutorContext) iter.Seq2[a2a.Event, error] {
		return func(yield func(a2a.Event, error) bool) {
			if !yield(a2a.NewSubmittedTask(ec, ec.Message), nil) {
				return
			}
			artifact := a2a.NewArtifactEvent(ec, a2a.NewTextPart("done"))
			artifact.Artifact.ID = "artifact-1"
			if !yield(artifact, nil) {
				return
			}
			final := a2a.NewStatusUpdateEvent(ec, a2a.TaskStateCompleted, nil)
			final.Metadata = map[string]any{
				kagentUsageExtensionKey: map[string]any{
					"inputTokens":       float64(1300),
					"outputTokens":      float64(210),
					"reasoningTokens":   float64(40),
					"cachedInputTokens": float64(800),
					"totalTokens":       float64(1550),
				},
			}
			yield(final, nil)
		}
	})
}

func messageText(msg *a2a.Message) string {
	if msg == nil {
		return ""
	}
	var b strings.Builder
	for _, part := range msg.Parts {
		if part != nil {
			b.WriteString(part.Text())
		}
	}
	return b.String()
}

// echoExecutor implements the fixture behaviors selected by keywords in the
// incoming text: input_required, fail, slow, anything else echoes.
func echoExecutor(t *testing.T) a2asrv.AgentExecutor {
	t.Helper()
	return a2asrv.AgentExecutorFunc(func(ctx context.Context, ec *a2asrv.ExecutorContext) iter.Seq2[a2a.Event, error] {
		return func(yield func(a2a.Event, error) bool) {
			text := messageText(ec.Message)
			switch {
			case strings.Contains(text, "input_required"):
				if !yield(a2a.NewSubmittedTask(ec, ec.Message), nil) {
					return
				}
				prompt := a2a.NewMessageForTask(a2a.MessageRoleAgent, ec, a2a.NewTextPart("请补充城市信息"))
				yield(a2a.NewStatusUpdateEvent(ec, a2a.TaskStateInputRequired, prompt), nil)
				return
			case strings.Contains(text, "fail"):
				if !yield(a2a.NewSubmittedTask(ec, ec.Message), nil) {
					return
				}
				msg := a2a.NewMessageForTask(a2a.MessageRoleAgent, ec, a2a.NewTextPart("模拟失败"))
				yield(a2a.NewStatusUpdateEvent(ec, a2a.TaskStateFailed, msg), nil)
				return
			case strings.Contains(text, "slow"):
				if !yield(a2a.NewSubmittedTask(ec, ec.Message), nil) {
					return
				}
				if !yield(a2a.NewStatusUpdateEvent(ec, a2a.TaskStateWorking, nil), nil) {
					return
				}
				<-ctx.Done()
				return
			}
			if !yield(a2a.NewSubmittedTask(ec, ec.Message), nil) {
				return
			}
			if !yield(a2a.NewStatusUpdateEvent(ec, a2a.TaskStateWorking, nil), nil) {
				return
			}
			first := a2a.NewArtifactEvent(ec, a2a.NewTextPart("Hello, "))
			first.Artifact.ID = "artifact-1"
			if !yield(first, nil) {
				return
			}
			second := a2a.NewArtifactEvent(ec, a2a.NewTextPart(text))
			second.Artifact.ID = "artifact-1"
			second.Append = true
			second.LastChunk = true
			if !yield(second, nil) {
				return
			}
			final := a2a.NewStatusUpdateEvent(ec, a2a.TaskStateCompleted,
				a2a.NewMessageForTask(a2a.MessageRoleAgent, ec, a2a.NewTextPart("完成")))
			final.Metadata = usageMetadata()
			yield(final, nil)
		}
	})
}

// cancelableExecutor streams one chunk and then waits, so a cancel request
// exercises the upstream CancelTask path.
func cancelableExecutor(t *testing.T) a2asrv.AgentExecutor {
	t.Helper()
	return &cancelableExec{}
}

type cancelableExec struct{}

func (e *cancelableExec) Execute(ctx context.Context, ec *a2asrv.ExecutorContext) iter.Seq2[a2a.Event, error] {
	return func(yield func(a2a.Event, error) bool) {
		if !yield(a2a.NewSubmittedTask(ec, ec.Message), nil) {
			return
		}
		if !yield(a2a.NewStatusUpdateEvent(ec, a2a.TaskStateWorking, nil), nil) {
			return
		}
		chunk := a2a.NewArtifactEvent(ec, a2a.NewTextPart("partial "))
		chunk.Artifact.ID = "artifact-slow"
		if !yield(chunk, nil) {
			return
		}
		<-ctx.Done()
	}
}

func (e *cancelableExec) Cancel(ctx context.Context, ec *a2asrv.ExecutorContext) iter.Seq2[a2a.Event, error] {
	return func(yield func(a2a.Event, error) bool) {
		yield(a2a.NewStatusUpdateEvent(ec, a2a.TaskStateCanceled, nil), nil)
	}
}

func newFactory(t *testing.T, allowPrivate bool) *Factory {
	t.Helper()
	return NewFactory(Config{AllowPrivate: allowPrivate, CardTimeout: 5 * time.Second, TurnTimeout: 20 * time.Second})
}

func targetFor(f *fakeAgent, auth Auth) Target {
	return Target{AgentID: "ag_test", URL: f.baseURL, Auth: auth}
}

func mustCaller(t *testing.T, factory *Factory, target Target) *Caller {
	t.Helper()
	caller, err := factory.Acquire(context.Background(), target)
	if err != nil {
		t.Fatalf("acquire caller: %v", err)
	}
	t.Cleanup(func() { _ = caller.Close() })
	return caller
}

// legacyJSONRPCHandler serves the v0.3 JSON-RPC binding for the same executor.
func legacyJSONRPCHandler(h a2asrv.RequestHandler) http.Handler {
	return a2av0.NewJSONRPCHandler(h)
}
