package chat_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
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

	"github.com/mingjiezxc/a2a-agent-hub/internal/a2a"
	"github.com/mingjiezxc/a2a-agent-hub/internal/agents"
	"github.com/mingjiezxc/a2a-agent-hub/internal/chat"
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
	"github.com/mingjiezxc/a2a-agent-hub/internal/secrets"
	"github.com/mingjiezxc/a2a-agent-hub/internal/telemetry"
	"github.com/mingjiezxc/a2a-agent-hub/internal/testutil"
	"github.com/mingjiezxc/a2a-agent-hub/internal/turn"
	"github.com/mingjiezxc/a2a-agent-hub/internal/usage"
	"go.opentelemetry.io/otel/trace"
)

// thoughtTextPart marks a text part as model reasoning, following the kagent
// convention the hub understands.
func thoughtTextPart(text string) *sdka2a.Part {
	part := sdka2a.NewTextPart(text)
	part.SetMeta("kagent.dev/a2a/thought", true)
	return part
}

// fakeAgentServer is an httptest A2A agent with behaviour selected by message text.
type fakeAgentServer struct {
	t   *testing.T
	srv *httptest.Server
	url string

	mu       sync.Mutex
	messages []sdka2a.Message
	headers  []http.Header
	methods  []string
}

func newFakeAgentServer(t *testing.T, streaming bool) *fakeAgentServer {
	t.Helper()
	fa := &fakeAgentServer{t: t}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	fa.url = "http://" + listener.Addr().String()
	card := &sdka2a.AgentCard{
		Name: "Fixture Agent",
		SupportedInterfaces: []*sdka2a.AgentInterface{{
			URL:             fa.url + "/a2a",
			ProtocolBinding: sdka2a.TransportProtocolJSONRPC,
			ProtocolVersion: sdka2a.Version,
		}},
		Capabilities:       sdka2a.AgentCapabilities{Streaming: streaming},
		DefaultInputModes:  []string{"text/plain"},
		DefaultOutputModes: []string{"text/plain"},
		Skills:             []sdka2a.AgentSkill{{ID: "echo", Name: "Echo", Tags: []string{"echo"}}},
	}
	executor := a2asrv.AgentExecutorFunc(func(ctx context.Context, ec *a2asrv.ExecutorContext) iter.Seq2[sdka2a.Event, error] {
		fa.remember(ec.Message)
		return func(yield func(sdka2a.Event, error) bool) {
			text := textOf(ec.Message)
			switch {
			case strings.Contains(text, "input_required"):
				if !yield(sdka2a.NewSubmittedTask(ec, ec.Message), nil) {
					return
				}
				prompt := sdka2a.NewMessageForTask(sdka2a.MessageRoleAgent, ec, sdka2a.NewTextPart("请补充城市信息"))
				yield(sdka2a.NewStatusUpdateEvent(ec, sdka2a.TaskStateInputRequired, prompt), nil)
				return
			case strings.Contains(text, "fail"):
				if !yield(sdka2a.NewSubmittedTask(ec, ec.Message), nil) {
					return
				}
				msg := sdka2a.NewMessageForTask(sdka2a.MessageRoleAgent, ec, sdka2a.NewTextPart("boom"))
				yield(sdka2a.NewStatusUpdateEvent(ec, sdka2a.TaskStateFailed, msg), nil)
				return
			case strings.Contains(text, "slow"):
				if !yield(sdka2a.NewSubmittedTask(ec, ec.Message), nil) {
					return
				}
				if !yield(sdka2a.NewStatusUpdateEvent(ec, sdka2a.TaskStateWorking, nil), nil) {
					return
				}
				chunk := sdka2a.NewArtifactEvent(ec, sdka2a.NewTextPart("partial "))
				chunk.Artifact.ID = "artifact-slow"
				if !yield(chunk, nil) {
					return
				}
				<-ctx.Done()
				return
			case strings.Contains(text, "delayed"):
				if !yield(sdka2a.NewSubmittedTask(ec, ec.Message), nil) {
					return
				}
				if !yield(sdka2a.NewStatusUpdateEvent(ec, sdka2a.TaskStateWorking, nil), nil) {
					return
				}
				select {
				case <-time.After(250 * time.Millisecond):
				case <-ctx.Done():
					return
				}
				final := sdka2a.NewStatusUpdateEvent(ec, sdka2a.TaskStateCompleted,
					sdka2a.NewMessageForTask(sdka2a.MessageRoleAgent, ec, sdka2a.NewTextPart("delayed answer")))
				yield(final, nil)
				return
			case strings.Contains(text, "thought"):
				if !yield(sdka2a.NewSubmittedTask(ec, ec.Message), nil) {
					return
				}
				if !yield(sdka2a.NewStatusUpdateEvent(ec, sdka2a.TaskStateWorking, nil), nil) {
					return
				}
				reasoning := sdka2a.NewArtifactEvent(ec, thoughtTextPart("内部推理：先取服务列表"))
				reasoning.Artifact.ID = "artifact-thought"
				if !yield(reasoning, nil) {
					return
				}
				answer := sdka2a.NewArtifactEvent(ec, sdka2a.NewTextPart("最终答案"))
				answer.Artifact.ID = "artifact-answer"
				answer.LastChunk = true
				if !yield(answer, nil) {
					return
				}
				yield(sdka2a.NewStatusUpdateEvent(ec, sdka2a.TaskStateCompleted, nil), nil)
				return
			}
			if !yield(sdka2a.NewSubmittedTask(ec, ec.Message), nil) {
				return
			}
			if !yield(sdka2a.NewStatusUpdateEvent(ec, sdka2a.TaskStateWorking, nil), nil) {
				return
			}
			first := sdka2a.NewArtifactEvent(ec, sdka2a.NewTextPart("Hello, "))
			first.Artifact.ID = "artifact-1"
			if !yield(first, nil) {
				return
			}
			second := sdka2a.NewArtifactEvent(ec, sdka2a.NewTextPart(text))
			second.Artifact.ID = "artifact-1"
			second.Append = true
			second.LastChunk = true
			if !yield(second, nil) {
				return
			}
			final := sdka2a.NewStatusUpdateEvent(ec, sdka2a.TaskStateCompleted,
				sdka2a.NewMessageForTask(sdka2a.MessageRoleAgent, ec, sdka2a.NewTextPart("完成")))
			final.Metadata = map[string]any{
				"a2a_hub": map[string]any{
					"usage": map[string]any{"input_tokens": 128, "output_tokens": 64, "total_tokens": 192},
					"tools": []any{map[string]any{"name": "web_search", "status": "ok", "duration_ms": 120}},
				},
			}
			yield(final, nil)
		}
	})

	handler := a2asrv.NewHandler(executor)
	mux := http.NewServeMux()
	mux.Handle("/a2a", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fa.mu.Lock()
		fa.headers = append(fa.headers, r.Header.Clone())
		fa.mu.Unlock()
		body, _ := io.ReadAll(r.Body)
		var rpc struct {
			Method string `json:"method"`
		}
		_ = json.Unmarshal(body, &rpc)
		if rpc.Method != "" {
			fa.mu.Lock()
			fa.methods = append(fa.methods, rpc.Method)
			fa.mu.Unlock()
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		a2asrv.NewJSONRPCHandler(handler).ServeHTTP(w, r)
	}))
	mux.Handle(a2asrv.WellKnownAgentCardPath, a2asrv.NewStaticAgentCardHandler(card))
	fa.srv = &httptest.Server{Listener: listener, Config: &http.Server{Handler: mux}}
	fa.srv.Start()
	t.Cleanup(fa.srv.Close)
	return fa
}

func (f *fakeAgentServer) remember(msg *sdka2a.Message) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if msg != nil {
		f.messages = append(f.messages, *msg)
	}
}

func (f *fakeAgentServer) lastHeader(name string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.headers) == 0 {
		return ""
	}
	return f.headers[len(f.headers)-1].Get(name)
}

func (f *fakeAgentServer) lastMessage() (sdka2a.Message, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.messages) == 0 {
		return sdka2a.Message{}, false
	}
	return f.messages[len(f.messages)-1], true
}

func (f *fakeAgentServer) receivedTexts() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, 0, len(f.messages))
	for _, msg := range f.messages {
		out = append(out, textOf(&msg))
	}
	return out
}

func (f *fakeAgentServer) hasMethod(method string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, m := range f.methods {
		if m == method {
			return true
		}
	}
	return false
}

func textOf(msg *sdka2a.Message) string {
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

// testEnv wires the real agents + chat services against a temp PostgreSQL schema.
type testEnv struct {
	t       *testing.T
	db      *sql.DB
	svc     *chat.Service
	agents  *agents.Service
	factory *a2a.Factory
	usage   *recordingUsage
	user    domain.User
	other   domain.User
	mux     *http.ServeMux
	agentID string
}

type recordingUsage struct {
	mu    sync.Mutex
	turns []usage.TurnUsage
	tools []domain.ToolCall
}

func (r *recordingUsage) RecordTurn(_ context.Context, u usage.TurnUsage) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.turns = append(r.turns, u)
	return nil
}

func (r *recordingUsage) RecordTool(_ context.Context, t domain.ToolCall) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.tools = append(r.tools, t)
	return nil
}

func (r *recordingUsage) snapshot() ([]usage.TurnUsage, []domain.ToolCall) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]usage.TurnUsage(nil), r.turns...), append([]domain.ToolCall(nil), r.tools...)
}

// envOptions carries optional observability dependencies for a test env.
type envOptions struct {
	tracerProvider trace.TracerProvider
	metrics        *telemetry.Metrics
	attachments    chat.AttachmentService
	inlineMax      int64
	inlineTotal    int64
}

func newTestEnv(t *testing.T, agentURL string) *testEnv {
	t.Helper()
	return newTestEnvWithOptions(t, agentURL, envOptions{})
}

func newTestEnvWithOptions(t *testing.T, agentURL string, opts envOptions) *testEnv {
	t.Helper()
	sqlDB := testutil.NewDB(t)
	cfg := testutil.NewConfig(t)
	box, err := secrets.New(cfg.EncryptionKey)
	if err != nil {
		t.Fatalf("box: %v", err)
	}
	factory := a2a.NewFactory(a2a.Config{
		AllowPrivate: true,
		CardTimeout:  5 * time.Second,
	})

	user := testutil.SeedUser(t, sqlDB, domain.RoleMember)
	other := testutil.SeedUser(t, sqlDB, domain.RoleMember)
	seedLarkApp(t, sqlDB, "la_test")

	agentsSvc := agents.NewService(agents.Deps{
		DB:     sqlDB,
		Box:    box,
		A2A:    factory,
		Config: cfg,
	})
	recorder := &recordingUsage{}
	chatSvc := chat.NewService(chat.Deps{
		DB:                         sqlDB,
		Agents:                     agentsSvc,
		Access:                     agentsSvc,
		Attachments:                opts.attachments,
		AttachmentInlineMaxBytes:   opts.inlineMax,
		AttachmentInlineTotalBytes: opts.inlineTotal,
		A2A:                        factory,
		Usage:                      recorder,
		TracerProvider:             opts.tracerProvider,
		Metrics:                    opts.metrics,
	})
	mux := http.NewServeMux()
	chatSvc.Register(mux)

	_ = cfg
	env := &testEnv{
		t:       t,
		db:      sqlDB,
		svc:     chatSvc,
		agents:  agentsSvc,
		factory: factory,
		usage:   recorder,
		user:    user,
		other:   other,
		mux:     mux,
	}
	if agentURL != "" {
		agent, err := agentsSvc.Create(context.Background(), agents.Actor{User: user, ActorType: "user"}, agents.CreateInput{URL: agentURL})
		if err != nil {
			t.Fatalf("create fixture agent: %v", err)
		}
		env.agentID = agent.ID
	}
	t.Cleanup(func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = chatSvc.Shutdown(shutdownCtx)
	})
	return env
}

func (e *testEnv) createConversation() *chat.ConversationDTO {
	e.t.Helper()
	conv, err := e.svc.CreateConversation(context.Background(), e.user.ID, chat.CreateConversationInput{AgentID: e.agentID})
	if err != nil {
		e.t.Fatalf("create conversation: %v", err)
	}
	return conv
}

func (e *testEnv) withPrincipal(h http.Handler, user domain.User) http.Handler {
	return testutil.WithPrincipal(h, testutil.Principal(user))
}

func (e *testEnv) doJSON(user domain.User, method, target string, body any) *httptest.ResponseRecorder {
	e.t.Helper()
	h := e.withPrincipal(e.mux, user)
	return testutil.DoJSON(e.t, h, method, target, body, nil)
}

func decodeData(t *testing.T, rec *httptest.ResponseRecorder, dst any) {
	t.Helper()
	env := testutil.ReadEnvelope(t, rec)
	raw, err := json.Marshal(env.Data)
	if err != nil {
		t.Fatalf("marshal data: %v", err)
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		t.Fatalf("decode data: %v body=%s", err, rec.Body.String())
	}
}

// collectSink records every sink event in order.
type collectSink struct {
	mu     sync.Mutex
	events []string
	deltas []string
	text   strings.Builder
}

func (c *collectSink) add(name string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.events = append(c.events, name)
}

func (c *collectSink) Status(_ context.Context, state turn.State, detail string) error {
	c.add("status:" + string(state))
	return nil
}

func (c *collectSink) Delta(_ context.Context, text string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.events = append(c.events, "delta")
	c.deltas = append(c.deltas, text)
	c.text.WriteString(text)
	return nil
}

func (c *collectSink) Artifact(context.Context, turn.Artifact) error {
	c.add("artifact")
	return nil
}

func (c *collectSink) Tool(context.Context, turn.ToolCall) error {
	c.add("tool")
	return nil
}

func (c *collectSink) Usage(context.Context, turn.Usage) error {
	c.add("usage")
	return nil
}

func (c *collectSink) textValue() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.text.String()
}

func (c *collectSink) has(kind string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, e := range c.events {
		if strings.HasPrefix(e, kind) {
			return true
		}
	}
	return false
}

var _ turn.Sink = (*collectSink)(nil)

func seedLarkApp(t *testing.T, db *sql.DB, id string) {
	t.Helper()
	now := domain.Now()
	_, err := db.ExecContext(context.Background(), `INSERT INTO lark_apps
		(id, name, app_id, app_secret_enc, mode, brand, use_for_login, status, enabled, created_at, updated_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?)`,
		id, "Test Bot", "cli_"+id, "v1:secret", "ws", "feishu", 0, "inactive", 1,
		domain.MS(now), domain.MS(now))
	if err != nil {
		t.Fatalf("seed lark app: %v", err)
	}
}

var _ = fmt.Sprintf
