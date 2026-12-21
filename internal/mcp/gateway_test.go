package mcp

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	agentsvc "github.com/mingjiezxc/a2a-agent-hub/internal/agents"
	"github.com/mingjiezxc/a2a-agent-hub/internal/audit"
	"github.com/mingjiezxc/a2a-agent-hub/internal/credentials"
	"github.com/mingjiezxc/a2a-agent-hub/internal/db"
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
	"github.com/mingjiezxc/a2a-agent-hub/internal/testutil"
	"github.com/mingjiezxc/a2a-agent-hub/internal/turn"
	"github.com/mingjiezxc/a2a-agent-hub/internal/usage"
)

type fakeUsers struct {
	mu sync.Mutex
	m  map[string]domain.User
}

func (f *fakeUsers) GetUser(_ context.Context, id string) (domain.User, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	u, ok := f.m[id]
	if !ok {
		return domain.User{}, sql.ErrNoRows
	}
	return u, nil
}

type fakeAgents struct {
	mu     sync.Mutex
	agents []domain.Agent
}

func (f *fakeAgents) List(context.Context) ([]domain.Agent, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]domain.Agent, len(f.agents))
	copy(out, f.agents)
	return out, nil
}

func (f *fakeAgents) Get(_ context.Context, id string) (*domain.Agent, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.agents {
		if f.agents[i].ID == id {
			out := f.agents[i]
			return &out, nil
		}
	}
	return nil, sql.ErrNoRows
}

type fakeRunner struct {
	mu     sync.Mutex
	calls  []turn.Input
	result turn.Result
	err    error
}

func (f *fakeRunner) Run(_ context.Context, in turn.Input, _ turn.Sink) (turn.Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, in)
	if f.err != nil {
		return turn.Result{}, f.err
	}
	res := f.result
	if res.Text == "" {
		res.Text = "reply to: " + in.Text
	}
	if res.State == "" {
		res.State = turn.StateCompleted
	}
	return res, nil
}

func (f *fakeRunner) lastInput() (turn.Input, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.calls) == 0 {
		return turn.Input{}, false
	}
	return f.calls[len(f.calls)-1], true
}

type recordingAudit struct {
	mu     sync.Mutex
	events []audit.Event
}

func (r *recordingAudit) Record(_ context.Context, e audit.Event) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, e)
	return nil
}

func (r *recordingAudit) all() []audit.Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]audit.Event, len(r.events))
	copy(out, r.events)
	return out
}

type recordingUsage struct {
	mu    sync.Mutex
	tools []domain.ToolCall
	turns []usage.TurnUsage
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

func (r *recordingUsage) toolCalls() []domain.ToolCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]domain.ToolCall, len(r.tools))
	copy(out, r.tools)
	return out
}

type bearerTransport struct{ token string }

func (b bearerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	r := req.Clone(req.Context())
	if b.token != "" {
		r.Header.Set("Authorization", "Bearer "+b.token)
	}
	return http.DefaultTransport.RoundTrip(r)
}

type fixture struct {
	t      *testing.T
	db     *sql.DB
	user   domain.User
	user2  domain.User
	agents *fakeAgents
	runner *fakeRunner
	audit  *recordingAudit
	usage  *recordingUsage
	access *agentsvc.Service
	creds  *credentials.Service
	gw     *Gateway
	srv    *httptest.Server
	exp    *tracetest.InMemoryExporter
	tp     *sdktrace.TracerProvider
	agentA domain.Agent
	agentB domain.Agent
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	sqlDB := testutil.NewDB(t)
	user := testutil.SeedUser(t, sqlDB, domain.RoleAdmin)
	user2 := testutil.SeedUser(t, sqlDB, domain.RoleMember)
	agentA := testutil.SeedAgent(t, sqlDB, "Research Agent")
	agentA.CardJSON = `{"name":"Research Agent","skills":[{"id":"web","name":"Web search"}],"capabilities":{"streaming":true}}`
	agentB := testutil.SeedAgent(t, sqlDB, "Other Agent")

	agents := &fakeAgents{agents: []domain.Agent{agentA, agentB}}
	users := &fakeUsers{m: map[string]domain.User{user.ID: user, user2.ID: user2}}
	rec := &recordingAudit{}
	usageRec := &recordingUsage{}
	creds := credentials.New(sqlDB, users, rec)
	cfg := testutil.NewConfig(t)

	exp := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(
		sdktrace.WithSyncer(exp),
		sdktrace.WithSampler(sdktrace.AlwaysSample()),
	)
	accessSvc := agentsvc.NewService(agentsvc.Deps{DB: sqlDB, Config: cfg, Audit: rec})
	runner := &fakeRunner{result: turn.Result{
		MessageID: "msg_1", TaskID: "task_1", ContextID: "ctx_1", State: turn.StateCompleted,
		Text: "agent reply", Usage: turn.Usage{InputTokens: 10, OutputTokens: 5, TotalTokens: 15, Source: "reported"},
		Tools:   []turn.ToolCall{{Name: "web_search", Status: "ok", Source: "agent", DurationMS: 12}},
		TraceID: "trace-1", StartedAt: time.Now(), FinishedAt: time.Now(),
	}}
	gw := NewGateway(Options{
		DB:             sqlDB,
		Credentials:    creds,
		Agents:         agents,
		Access:         accessSvc,
		Runner:         runner,
		Recorder:       usageRec,
		Audit:          rec,
		Cfg:            cfg,
		TracerProvider: tp,
		Logger:         testutil.NewLogger(),
		Version:        "test",
	})
	srv := httptest.NewServer(gw.Handler())
	t.Cleanup(srv.Close)

	return &fixture{
		t: t, db: sqlDB, user: user, user2: user2, access: accessSvc, agents: agents, runner: runner,
		audit: rec, usage: usageRec, creds: creds, gw: gw, srv: srv, exp: exp, tp: tp,
		agentA: agentA, agentB: agentB,
	}
}

func (f *fixture) token(scopes []string, agentIDs []string) string {
	return f.tokenFor(f.user.ID, scopes, agentIDs)
}

func (f *fixture) tokenFor(userID string, scopes []string, agentIDs []string) string {
	f.t.Helper()
	created, err := f.creds.Create(context.Background(), userID, credentials.CreateInput{
		Name: "test", Scopes: scopes, AgentIDs: agentIDs,
	})
	if err != nil {
		f.t.Fatalf("create token: %v", err)
	}
	return created.Token
}

// restrictAgent rewrites an agent ACL so tests can deny or allow specific users.
func (f *fixture) restrictAgent(t *testing.T, agentID string, allow, deny []domain.User) {
	t.Helper()
	entries := make([]domain.AgentAccessEntry, 0, len(allow)+len(deny))
	for _, u := range allow {
		entries = append(entries, domain.AgentAccessEntry{AgentID: agentID, UserID: u.ID, Effect: domain.AgentAccessAllow})
	}
	for _, u := range deny {
		entries = append(entries, domain.AgentAccessEntry{AgentID: agentID, UserID: u.ID, Effect: domain.AgentAccessDeny})
	}
	if err := db.ReplaceAgentAccess(context.Background(), f.db, agentID, domain.AgentAccessRestricted, entries, nil); err != nil {
		t.Fatalf("restrict agent: %v", err)
	}
}

func (f *fixture) connect(token string) *sdkmcp.ClientSession {
	f.t.Helper()
	client := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "test-client", Version: "1.0"}, nil)
	httpClient := &http.Client{Transport: bearerTransport{token: token}}
	transport := &sdkmcp.StreamableClientTransport{
		Endpoint:             f.srv.URL,
		HTTPClient:           httpClient,
		DisableStandaloneSSE: true,
		MaxRetries:           -1,
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	f.t.Cleanup(cancel)
	session, err := client.Connect(ctx, transport, nil)
	if err != nil {
		f.t.Fatalf("connect: %v", err)
	}
	f.t.Cleanup(func() { _ = session.Close() })
	return session
}

func (f *fixture) toolNames(session *sdkmcp.ClientSession) map[string]bool {
	f.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	res, err := session.ListTools(ctx, nil)
	if err != nil {
		f.t.Fatalf("list tools: %v", err)
	}
	names := make(map[string]bool, len(res.Tools))
	for _, tool := range res.Tools {
		names[tool.Name] = true
	}
	return names
}

func (f *fixture) call(session *sdkmcp.ClientSession, name string, args any) *sdkmcp.CallToolResult {
	f.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	res, err := session.CallTool(ctx, &sdkmcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		f.t.Fatalf("call %s: %v", name, err)
	}
	return res
}

func resText(t *testing.T, res *sdkmcp.CallToolResult) string {
	t.Helper()
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*sdkmcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String()
}

func TestMCPRequiresBearerToken(t *testing.T) {
	f := newFixture(t)
	body := strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`)
	req, err := http.NewRequest(http.MethodPost, f.srv.URL, body)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("no token status = %d, want 401", resp.StatusCode)
	}

	req, _ = http.NewRequest(http.MethodPost, f.srv.URL, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Authorization", "Bearer ahub_deadbeef_"+strings.Repeat("a", 43))
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("bad token status = %d, want 401", resp.StatusCode)
	}

	var authSuccess bool
	for _, e := range f.audit.all() {
		if e.Action == audit.ActionMCPAuthSuccess {
			authSuccess = true
		}
	}
	if authSuccess {
		t.Fatal("unexpected auth success audit for bad token")
	}
}

func TestMCPCoreTools(t *testing.T) {
	f := newFixture(t)
	token := f.token([]string{domain.ScopeAgentsRead, domain.ScopeChatWrite, domain.ScopeTasksRead, domain.ScopeMCPTools}, nil)
	session := f.connect(token)

	names := f.toolNames(session)
	for _, want := range []string{"list_agents", "get_agent_card", "send_message", "get_task", "cancel_task"} {
		if !names[want] {
			t.Fatalf("missing tool %q (have %v)", want, names)
		}
	}

	res := f.call(session, "list_agents", map[string]any{})
	if res.IsError {
		t.Fatalf("list_agents error: %s", resText(t, res))
	}
	var list struct {
		Agents []map[string]any `json:"agents"`
	}
	if err := json.Unmarshal([]byte(resText(t, res)), &list); err != nil {
		t.Fatalf("decode list_agents: %v", err)
	}
	if len(list.Agents) != 2 {
		t.Fatalf("agents = %#v", list.Agents)
	}

	res = f.call(session, "get_agent_card", map[string]any{"agent": "Research Agent"})
	if res.IsError {
		t.Fatalf("get_agent_card error: %s", resText(t, res))
	}
	var card struct {
		AgentID string         `json:"agent_id"`
		Card    map[string]any `json:"card"`
	}
	if err := json.Unmarshal([]byte(resText(t, res)), &card); err != nil {
		t.Fatalf("decode card: %v", err)
	}
	if card.AgentID != f.agentA.ID || card.Card["name"] != "Research Agent" {
		t.Fatalf("card = %+v", card)
	}

	res = f.call(session, "send_message", map[string]any{
		"agent": "Research Agent", "message": "hi there", "conversation_id": "cv_1",
	})
	if res.IsError {
		t.Fatalf("send_message error: %s", resText(t, res))
	}
	var sent map[string]any
	if err := json.Unmarshal([]byte(resText(t, res)), &sent); err != nil {
		t.Fatalf("decode send_message: %v", err)
	}
	if sent["message"] != "agent reply" || sent["state"] != "completed" || sent["task_id"] != "task_1" {
		t.Fatalf("send_message = %#v", sent)
	}
	if sent["conversation_id"] != "cv_1" {
		t.Fatalf("conversation_id fallback = %v, want cv_1", sent["conversation_id"])
	}
	usage := sent["usage"].(map[string]any)
	if usage["total_tokens"].(float64) != 15 || usage["source"] != "reported" {
		t.Fatalf("usage = %#v", usage)
	}
	in, ok := f.runner.lastInput()
	if !ok {
		t.Fatal("runner was not called")
	}
	if in.UserID != f.user.ID || in.AgentID != f.agentA.ID || in.Source != turn.SourceMCP ||
		in.Text != "hi there" || in.ConversationID != "cv_1" {
		t.Fatalf("runner input = %+v", in)
	}

	res = f.call(session, "get_task", map[string]any{"agent": f.agentA.ID, "task_id": "task_1"})
	if res.IsError {
		t.Fatalf("get_task error: %s", resText(t, res))
	}
	var task map[string]any
	if err := json.Unmarshal([]byte(resText(t, res)), &task); err != nil {
		t.Fatalf("decode task: %v", err)
	}
	if task["state"] != "completed" || task["task_id"] != "task_1" {
		t.Fatalf("task = %#v", task)
	}
	res = f.call(session, "get_task", map[string]any{"agent": f.agentA.ID, "task_id": "missing"})
	if !res.IsError {
		t.Fatal("get_task for unknown task should be an error result")
	}
	res = f.call(session, "cancel_task", map[string]any{"agent": f.agentA.ID, "task_id": "task_1"})
	if !res.IsError {
		t.Fatal("cancel_task for finished task should be an error result")
	}

	var sawToolCall, sawAuthSuccess bool
	for _, e := range f.audit.all() {
		switch e.Action {
		case audit.ActionMCPToolCall:
			sawToolCall = sawToolCall || e.TargetID == "send_message"
		case audit.ActionMCPAuthSuccess:
			sawAuthSuccess = sawAuthSuccess || e.ActorUserID == f.user.ID
		}
	}
	if !sawToolCall || !sawAuthSuccess {
		t.Fatalf("missing audits: %+v", f.audit.all())
	}
	if calls := f.usage.toolCalls(); len(calls) == 0 || calls[0].Source != domain.SourceMCP {
		t.Fatalf("usage tool calls = %+v", calls)
	}
}

func TestMCPSendMessageUsesRunnerConversation(t *testing.T) {
	f := newFixture(t)
	f.runner.result.ConversationID = "cv_created"
	token := f.token([]string{domain.ScopeChatWrite, domain.ScopeAgentsRead, domain.ScopeTasksRead}, nil)
	session := f.connect(token)

	res := f.call(session, "send_message", map[string]any{"agent": f.agentA.ID, "message": "hi"})
	if res.IsError {
		t.Fatalf("send_message error: %s", resText(t, res))
	}
	var sent map[string]any
	if err := json.Unmarshal([]byte(resText(t, res)), &sent); err != nil {
		t.Fatal(err)
	}
	if sent["conversation_id"] != "cv_created" {
		t.Fatalf("conversation_id = %v, want cv_created", sent["conversation_id"])
	}
	res = f.call(session, "get_task", map[string]any{"agent": f.agentA.ID, "task_id": "task_1"})
	if res.IsError {
		t.Fatalf("get_task error: %s", resText(t, res))
	}
	var task map[string]any
	if err := json.Unmarshal([]byte(resText(t, res)), &task); err != nil {
		t.Fatal(err)
	}
	if task["conversation_id"] != "cv_created" {
		t.Fatalf("task conversation_id = %v, want cv_created", task["conversation_id"])
	}
}

func TestMemoryTaskCancel(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.gw.mem.remember(f.user.ID, f.agentA.ID, turn.Result{
		TaskID: "task_working", State: turn.StateWorking, Text: "in progress",
	})
	if _, err := f.gw.getTask(ctx, f.user.ID, f.agentA.ID, "task_working"); err != nil {
		t.Fatalf("getTask: %v", err)
	}
	view, err := f.gw.cancelTask(ctx, f.user.ID, f.agentA.ID, "task_working")
	if err != nil {
		t.Fatalf("cancelTask: %v", err)
	}
	if view.(map[string]any)["state"] != string(turn.StateCanceled) {
		t.Fatalf("canceled view = %#v", view)
	}
	f.gw.mem.remember(f.user.ID, f.agentA.ID, turn.Result{TaskID: "task_done", State: turn.StateCompleted})
	if _, err := f.gw.cancelTask(ctx, f.user.ID, f.agentA.ID, "task_done"); err == nil {
		t.Fatal("canceling a completed task must fail")
	}
	if _, err := f.gw.getTask(ctx, f.user2.ID, f.agentA.ID, "task_done"); err == nil {
		t.Fatal("another user must not see the task")
	}
}

func TestMCPScopeAndAgentAllowlist(t *testing.T) {
	f := newFixture(t)

	reader := f.connect(f.token([]string{domain.ScopeAgentsRead}, nil))
	res := f.call(reader, "send_message", map[string]any{"agent": f.agentA.ID, "message": "x"})
	if !res.IsError || !strings.Contains(resText(t, res), domain.ScopeChatWrite) {
		t.Fatalf("send_message without chat:write = %v %q", res.IsError, resText(t, res))
	}
	if _, ran := f.runner.lastInput(); ran {
		t.Fatal("runner must not run without chat:write")
	}

	limited := f.connect(f.token([]string{domain.ScopeAgentsRead, domain.ScopeChatWrite}, []string{f.agentA.ID}))
	res = f.call(limited, "list_agents", map[string]any{})
	if res.IsError {
		t.Fatalf("list_agents error: %s", resText(t, res))
	}
	var list struct {
		Agents []map[string]any `json:"agents"`
	}
	_ = json.Unmarshal([]byte(resText(t, res)), &list)
	if len(list.Agents) != 1 || list.Agents[0]["id"] != f.agentA.ID {
		t.Fatalf("allowlisted agents = %#v", list.Agents)
	}
	res = f.call(limited, "get_agent_card", map[string]any{"agent": f.agentB.ID})
	if !res.IsError {
		t.Fatal("agent outside the allowlist must be rejected")
	}
}

func TestMCPUpstreamProxyAndSpans(t *testing.T) {
	f := newFixture(t)
	upstreamTools := newFakeUpstream(t)
	defer upstreamTools.Close()

	now := domain.Now()
	if err := db.InsertMCPServer(context.Background(), f.db, domain.MCPServer{
		ID:        domain.NewID("mcps"),
		AgentID:   f.agentA.ID,
		Name:      "fake",
		URL:       upstreamTools.URL,
		Enabled:   true,
		ToolsJSON: "[]",
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("insert mcp server: %v", err)
	}

	token := f.token([]string{domain.ScopeAgentsRead, domain.ScopeChatWrite, domain.ScopeTasksRead, domain.ScopeMCPTools}, nil)
	session := f.connect(token)

	names := f.toolNames(session)
	exposed := "mcp__research_agent__fake__echo"
	if !names[exposed] {
		t.Fatalf("missing upstream tool %q (have %v)", exposed, names)
	}

	res := f.call(session, exposed, map[string]any{"text": "hi"})
	if res.IsError {
		t.Fatalf("upstream call error: %s", resText(t, res))
	}
	if got := resText(t, res); got != "echo: hi" {
		t.Fatalf("upstream result = %q", got)
	}

	var calls []domain.ToolCall
	for _, c := range f.usage.toolCalls() {
		if c.ToolName == exposed {
			calls = append(calls, c)
		}
	}
	if len(calls) != 1 || calls[0].AgentID != f.agentA.ID || calls[0].Source != domain.SourceMCP || calls[0].Status != "ok" {
		t.Fatalf("recorded upstream tool calls = %+v", calls)
	}
	var audited bool
	for _, e := range f.audit.all() {
		if e.Action == audit.ActionMCPToolCall && e.TargetID == exposed && e.Outcome == domain.AuditOutcomeSuccess {
			audited = true
		}
	}
	if !audited {
		t.Fatalf("missing mcp.tool.call audit for upstream tool: %+v", f.audit.all())
	}

	var spanAttrs map[string]string
	for _, s := range f.exp.GetSpans() {
		if s.Name != "mcp.tool.call" {
			continue
		}
		attrs := map[string]string{}
		for _, a := range s.Attributes {
			attrs[string(a.Key)] = a.Value.Emit()
		}
		if attrs["tool.name"] == exposed {
			spanAttrs = attrs
		}
	}
	if spanAttrs == nil {
		t.Fatal("missing mcp.tool.call span for the upstream tool")
	}
	want := map[string]string{
		"user_id":     f.user.ID,
		"agent_id":    f.agentA.ID,
		"tool.name":   exposed,
		"tool.source": "mcp",
		"tool.status": "ok",
	}
	for k, v := range want {
		if spanAttrs[k] != v {
			t.Fatalf("span attr %s = %q, want %q (all=%v)", k, spanAttrs[k], v, spanAttrs)
		}
	}
}

func TestMCPUpstreamScopeRequired(t *testing.T) {
	f := newFixture(t)
	upstreamTools := newFakeUpstream(t)
	defer upstreamTools.Close()
	now := domain.Now()
	if err := db.InsertMCPServer(context.Background(), f.db, domain.MCPServer{
		ID: domain.NewID("mcps"), AgentID: f.agentA.ID, Name: "fake", URL: upstreamTools.URL,
		Enabled: true, ToolsJSON: "[]", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	// Without mcp:tools the upstream tool catalogue must not be exposed.
	session := f.connect(f.token([]string{domain.ScopeAgentsRead}, nil))
	if names := f.toolNames(session); names["mcp__research_agent__fake__echo"] {
		t.Fatal("upstream tools exposed without mcp:tools scope")
	}
}

func TestMCPDisabledUpstreamServerHidden(t *testing.T) {
	f := newFixture(t)
	upstreamTools := newFakeUpstream(t)
	defer upstreamTools.Close()
	now := domain.Now()
	if err := db.InsertMCPServer(context.Background(), f.db, domain.MCPServer{
		ID: domain.NewID("mcps"), AgentID: f.agentA.ID, Name: "fake", URL: upstreamTools.URL,
		Enabled: false, ToolsJSON: "[]", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	session := f.connect(f.token([]string{domain.ScopeMCPTools, domain.ScopeAgentsRead}, nil))
	if names := f.toolNames(session); names["mcp__research_agent__fake__echo"] {
		t.Fatal("disabled upstream server must not expose tools")
	}
}

func newFakeUpstream(t *testing.T) *httptest.Server {
	t.Helper()
	s := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "fake-upstream", Version: "1.0"}, nil)
	s.AddTool(&sdkmcp.Tool{
		Name:        "echo",
		Description: "Echo back text",
		InputSchema: objectSchema(map[string]any{"text": stringProperty()}, "text"),
	}, func(_ context.Context, req *sdkmcp.CallToolRequest) (*sdkmcp.CallToolResult, error) {
		var in struct {
			Text string `json:"text"`
		}
		if req != nil && req.Params != nil {
			_ = json.Unmarshal(req.Params.Arguments, &in)
		}
		return &sdkmcp.CallToolResult{
			Content: []sdkmcp.Content{&sdkmcp.TextContent{Text: "echo: " + in.Text}},
		}, nil
	})
	h := sdkmcp.NewStreamableHTTPHandler(
		func(*http.Request) *sdkmcp.Server { return s },
		&sdkmcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true},
	)
	return httptest.NewServer(h)
}

func TestMCPEnforcesUserACL(t *testing.T) {
	f := newFixture(t)
	// agentA is restricted to nobody: the member cannot use it, the admin can.
	f.restrictAgent(t, f.agentA.ID, nil, nil)

	scopes := []string{domain.ScopeAgentsRead, domain.ScopeChatWrite, domain.ScopeTasksRead, domain.ScopeMCPTools}

	// Token allowlist ∩ user ACL: the token names agentA but the ACL denies it.
	limited := f.connect(f.tokenFor(f.user2.ID, scopes, []string{f.agentA.ID}))
	res := f.call(limited, "list_agents", map[string]any{})
	if res.IsError {
		t.Fatalf("list_agents error: %s", resText(t, res))
	}
	var intersection struct {
		Agents []map[string]any `json:"agents"`
	}
	if err := json.Unmarshal([]byte(resText(t, res)), &intersection); err != nil {
		t.Fatalf("decode list_agents: %v", err)
	}
	if len(intersection.Agents) != 0 {
		t.Fatalf("token allowlist ∩ user ACL = %#v, want empty", intersection.Agents)
	}

	// Without the token allowlist the member only sees the open agentB.
	member := f.connect(f.tokenFor(f.user2.ID, scopes, nil))
	res = f.call(member, "list_agents", map[string]any{})
	if res.IsError {
		t.Fatalf("list_agents error: %s", resText(t, res))
	}
	var visible struct {
		Agents []map[string]any `json:"agents"`
	}
	if err := json.Unmarshal([]byte(resText(t, res)), &visible); err != nil {
		t.Fatalf("decode list_agents: %v", err)
	}
	if len(visible.Agents) != 1 || visible.Agents[0]["id"] != f.agentB.ID {
		t.Fatalf("member agents = %#v, want only agentB", visible.Agents)
	}

	// All four agent-scoped tools reject the restricted agent.
	deniedMessage := "无权访问该 Agent（用户未被授权）"
	if res := f.call(member, "get_agent_card", map[string]any{"agent": f.agentA.ID}); !res.IsError || !strings.Contains(resText(t, res), deniedMessage) {
		t.Fatalf("get_agent_card denied = %v %q", res.IsError, resText(t, res))
	}
	if res := f.call(member, "send_message", map[string]any{"agent": f.agentA.ID, "message": "x"}); !res.IsError || !strings.Contains(resText(t, res), deniedMessage) {
		t.Fatalf("send_message denied = %v %q", res.IsError, resText(t, res))
	}
	if _, ran := f.runner.lastInput(); ran {
		t.Fatal("runner must not run for a denied agent")
	}
	if res := f.call(member, "get_task", map[string]any{"agent": f.agentA.ID, "task_id": "task_1"}); !res.IsError || !strings.Contains(resText(t, res), deniedMessage) {
		t.Fatalf("get_task denied = %v %q", res.IsError, resText(t, res))
	}
	if res := f.call(member, "cancel_task", map[string]any{"agent": f.agentA.ID, "task_id": "task_1"}); !res.IsError || !strings.Contains(resText(t, res), deniedMessage) {
		t.Fatalf("cancel_task denied = %v %q", res.IsError, resText(t, res))
	}

	// The open agent stays usable for the same member.
	if res := f.call(member, "get_agent_card", map[string]any{"agent": f.agentB.ID}); res.IsError {
		t.Fatalf("open agent rejected: %s", resText(t, res))
	}
	if res := f.call(member, "send_message", map[string]any{"agent": f.agentB.ID, "message": "hi"}); res.IsError {
		t.Fatalf("open agent send_message rejected: %s", resText(t, res))
	}

	// Admins bypass the user ACL.
	admin := f.connect(f.token(scopes, nil))
	if res := f.call(admin, "get_agent_card", map[string]any{"agent": f.agentA.ID}); res.IsError {
		t.Fatalf("admin get_agent_card rejected: %s", resText(t, res))
	}
}

func TestMCPUpstreamToolsRespectUserACL(t *testing.T) {
	f := newFixture(t)
	upstreamTools := newFakeUpstream(t)
	defer upstreamTools.Close()
	now := domain.Now()
	if err := db.InsertMCPServer(context.Background(), f.db, domain.MCPServer{
		ID: domain.NewID("mcps"), AgentID: f.agentA.ID, Name: "fake", URL: upstreamTools.URL,
		Enabled: true, ToolsJSON: "[]", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("insert mcp server: %v", err)
	}
	f.restrictAgent(t, f.agentA.ID, nil, nil)

	scopes := []string{domain.ScopeAgentsRead, domain.ScopeChatWrite, domain.ScopeTasksRead, domain.ScopeMCPTools}
	exposed := "mcp__research_agent__fake__echo"

	member := f.connect(f.tokenFor(f.user2.ID, scopes, nil))
	if f.toolNames(member)[exposed] {
		t.Fatal("upstream tools of an ACL-denied agent must stay hidden")
	}

	admin := f.connect(f.token(scopes, nil))
	if !f.toolNames(admin)[exposed] {
		t.Fatal("admin must still see upstream tools of the restricted agent")
	}
}

func TestMCPRejectsVirtualTokenPrefix(t *testing.T) {
	f := newFixture(t)
	token := "ahubvt_deadbeef_" + strings.Repeat("a", 43)
	req, err := http.NewRequest(http.MethodPost, f.srv.URL, strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := f.srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("MCP virtual token status = %d, want 401", resp.StatusCode)
	}
}
