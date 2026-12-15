package a2ainbound

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	sdka2a "github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aclient"

	"github.com/mingjiezxc/a2a-agent-hub/internal/agents"
	"github.com/mingjiezxc/a2a-agent-hub/internal/apperr"
	"github.com/mingjiezxc/a2a-agent-hub/internal/auth"
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
	"github.com/mingjiezxc/a2a-agent-hub/internal/testutil"
	"github.com/mingjiezxc/a2a-agent-hub/internal/turn"
)

const (
	userToken     = "tok-user"
	otherTok      = "tok-other"
	readToken     = "tok-read"
	wrongScopeTok = "tok-wrong"
	restrictedTok = "tok-restricted"
	badTok        = "tok-bad"
)

type stubAgents struct {
	byID   map[string]domain.Agent
	denied map[string]bool
}

func (s *stubAgents) Get(_ context.Context, id string) (*domain.Agent, error) {
	a, ok := s.byID[id]
	if !ok {
		return nil, agents.ErrNotFound
	}
	return &a, nil
}

func (s *stubAgents) CanUseAgent(_ context.Context, userID, agentID string) (bool, error) {
	if s.denied[userID+"|"+agentID] {
		return false, nil
	}
	return true, nil
}

type stubCredentials struct {
	principals map[string]auth.Principal
}

func (s *stubCredentials) Verify(_ context.Context, token string) (auth.Principal, error) {
	p, ok := s.principals[token]
	if !ok {
		return auth.Principal{}, errors.New("bad token")
	}
	return p, nil
}

type stubChat struct {
	db *sql.DB

	mu        sync.Mutex
	inputs    []turn.Input
	active    map[string]context.CancelFunc
	nextTurn  int
	slowStart chan struct{}
	slowOnce  sync.Once
}

func newStubChat(t *testing.T, sqlDB *sql.DB) *stubChat {
	t.Helper()
	return &stubChat{db: sqlDB, active: map[string]context.CancelFunc{}, slowStart: make(chan struct{})}
}

func (c *stubChat) ResolveA2AContext(ctx context.Context, userID, agentID, contextID string) (string, error) {
	if contextID == "" {
		id := domain.NewID("cv")
		now := domain.Now()
		_, err := c.db.ExecContext(ctx, `INSERT INTO conversations
			(id, user_id, agent_id, source, created_at, updated_at)
			VALUES (?,?,?,'a2a',?,?)`, id, userID, agentID, domain.MS(now), domain.MS(now))
		if err != nil {
			return "", err
		}
		return id, nil
	}
	var user, agent string
	err := c.db.QueryRowContext(ctx, `SELECT user_id, agent_id FROM conversations WHERE id = ?`, contextID).Scan(&user, &agent)
	if errors.Is(err, sql.ErrNoRows) || user != userID || agent != agentID {
		return "", apperr.NotFound("会话不存在")
	}
	if err != nil {
		return "", err
	}
	return contextID, nil
}

func (c *stubChat) Run(ctx context.Context, in turn.Input, sink turn.Sink) (turn.Result, error) {
	c.mu.Lock()
	c.inputs = append(c.inputs, in)
	c.nextTurn++
	turnID := fmt.Sprintf("tr_stub_%d", c.nextTurn)
	runCtx, cancel := context.WithCancel(ctx)
	c.active[turnID] = cancel
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.active, turnID)
		c.mu.Unlock()
		cancel()
	}()

	if started, ok := turn.ResolveTurnStartSink(sink); ok {
		started.TurnStarted(turnID, in.ConversationID)
	}

	result := func(state turn.State, text, taskID string) (turn.Result, error) {
		return turn.Result{
			ConversationID: in.ConversationID,
			ContextID:      "up_ctx",
			TaskID:         taskID,
			State:          state,
			Text:           text,
		}, nil
	}

	switch {
	case in.TaskID == "up_input" && strings.TrimSpace(in.Text) == "Beijing":
		_ = sink.Delta(runCtx, "Beijing weather is sunny")
		return result(turn.StateCompleted, "Beijing weather is sunny", "up_input")
	case strings.Contains(in.Text, "input"):
		_ = sink.Delta(runCtx, "need city")
		return result(turn.StateInputRequired, "need city", "up_input")
	case strings.Contains(in.Text, "fail"):
		res, _ := result(turn.StateFailed, "", "up_fail")
		return res, errors.New("upstream failed")
	case strings.Contains(in.Text, "slow"):
		_ = sink.Delta(runCtx, "working")
		c.slowOnce.Do(func() { close(c.slowStart) })
		<-runCtx.Done()
		return result(turn.StateCanceled, "working", "up_slow")
	case strings.Contains(in.Text, "echo"):
		_ = sink.Delta(runCtx, "hel")
		_ = sink.Delta(runCtx, "lo")
		return result(turn.StateCompleted, "hello", "up_echo")
	default:
		_ = sink.Delta(runCtx, "default answer")
		return result(turn.StateCompleted, "default answer", "up_default")
	}
}

func (c *stubChat) CancelTurn(_ context.Context, _ string, turnID string) (bool, error) {
	c.mu.Lock()
	cancel := c.active[turnID]
	c.mu.Unlock()
	if cancel == nil {
		return false, nil
	}
	cancel()
	return true, nil
}

func (c *stubChat) CancelA2APendingTask(ctx context.Context, _ string, _ string, conversationID, taskID string) error {
	_, err := c.db.ExecContext(ctx, `UPDATE conversations SET task_id = '' WHERE id = ? AND task_id = ?`, conversationID, taskID)
	return err
}

func (c *stubChat) recorded() []turn.Input {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]turn.Input(nil), c.inputs...)
}

type testEnv struct {
	t      *testing.T
	db     *sql.DB
	user   domain.User
	other  domain.User
	agent  domain.Agent
	otherA domain.Agent
	agents *stubAgents
	chat   *stubChat
	svc    *Service
	srv    *httptest.Server
	base   string
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	sqlDB := testutil.NewDB(t)
	user := testutil.SeedUser(t, sqlDB, domain.RoleMember)
	other := testutil.SeedUser(t, sqlDB, domain.RoleMember)
	agent := testutil.SeedAgent(t, sqlDB, "Stub Agent")
	otherAgent := testutil.SeedAgent(t, sqlDB, "Other Agent")
	for _, a := range []*domain.Agent{&agent, &otherAgent} {
		if _, err := sqlDB.Exec(`UPDATE agents SET a2a_cli_enabled = TRUE, description = ?, card_json = ? WHERE id = ?`,
			"stub description", stubCardJSON(a.Name), a.ID); err != nil {
			t.Fatal(err)
		}
		a.A2ACLIEnabled = true
		a.Description = "stub description"
		a.CardJSON = stubCardJSON(a.Name)
	}
	chat := newStubChat(t, sqlDB)
	env := &testEnv{
		t: t, db: sqlDB, user: user, other: other, agent: agent, otherA: otherAgent,
		agents: &stubAgents{
			byID:   map[string]domain.Agent{agent.ID: agent, otherAgent.ID: otherAgent},
			denied: map[string]bool{},
		},
		chat: chat,
	}
	env.startService()
	return env
}

func stubCardJSON(name string) string {
	return fmt.Sprintf(`{
		"name": %q,
		"description": "upstream description",
		"supportedInterfaces": [{"url":"https://upstream.example.com/rpc","protocolBinding":"JSONRPC","protocolVersion":"1.0"}],
		"capabilities": {"streaming": true},
		"defaultInputModes": ["text/plain"],
		"defaultOutputModes": ["text/plain"],
		"skills": [{"id":"echo","name":"Echo","description":"echoes","tags":["echo"]}]
	}`, name)
}

func (e *testEnv) startService() {
	e.t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		e.t.Fatal(err)
	}
	e.base = "http://" + listener.Addr().String()
	scopes := []string{domain.ScopeAgentsRead, domain.ScopeChatWrite, domain.ScopeTasksRead}
	creds := &stubCredentials{principals: map[string]auth.Principal{
		userToken:     {User: e.user, TokenID: "tok_user", Scopes: scopes, Via: "token"},
		otherTok:      {User: e.other, TokenID: "tok_other", Scopes: scopes, Via: "token"},
		readToken:     {User: e.user, TokenID: "tok_read", Scopes: []string{domain.ScopeAgentsRead}, Via: "token"},
		wrongScopeTok: {User: e.user, TokenID: "tok_wrong", Scopes: []string{domain.ScopeChatWrite}, Via: "token"},
		restrictedTok: {User: e.user, TokenID: "tok_restricted", Scopes: scopes, AgentIDs: []string{e.otherA.ID}, Via: "token"},
	}}
	svc := New(Deps{
		DB: e.db, Agents: e.agents, Chat: e.chat, Credentials: creds,
		PublicBaseURL: e.base, Logger: testutil.NewLogger(),
	})
	e.svc = svc
	mux := http.NewServeMux()
	svc.Register(mux)
	e.srv = &httptest.Server{Listener: listener, Config: &http.Server{Handler: mux}}
	e.srv.Start()
	e.t.Cleanup(e.srv.Close)
}

func (e *testEnv) cardURL(agentID string) string {
	return e.base + "/a2a/agents/" + agentID + "/.well-known/agent-card.json"
}

func (e *testEnv) rpcURL(agentID string) string {
	return e.base + "/a2a/agents/" + agentID + "/rpc"
}

func (e *testEnv) client(agentID, token string) *a2aclient.Client {
	e.t.Helper()
	req, err := http.NewRequest(http.MethodGet, e.cardURL(agentID), nil)
	if err != nil {
		e.t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		e.t.Fatalf("card status = %d", resp.StatusCode)
	}
	var card sdka2a.AgentCard
	if err := json.NewDecoder(resp.Body).Decode(&card); err != nil {
		e.t.Fatal(err)
	}
	client, err := a2aclient.NewFromCard(context.Background(), &card,
		a2aclient.WithDefaultsDisabled(),
		a2aclient.WithJSONRPCTransport(http.DefaultClient))
	if err != nil {
		e.t.Fatal(err)
	}
	return client
}

func (e *testEnv) authCtx(token string) context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	e.t.Cleanup(cancel)
	return a2aclient.AttachServiceParams(ctx, a2aclient.ServiceParams{
		"Authorization": []string{"Bearer " + token},
	})
}

func (e *testEnv) send(token, text string, mutate ...func(*sdka2a.SendMessageRequest)) *sdka2a.Task {
	e.t.Helper()
	req := &sdka2a.SendMessageRequest{
		Message: sdka2a.NewMessage(sdka2a.MessageRoleUser, sdka2a.NewTextPart(text)),
	}
	for _, fn := range mutate {
		fn(req)
	}
	res, err := e.client(e.agent.ID, token).SendMessage(e.authCtx(token), req)
	if err != nil {
		e.t.Fatalf("SendMessage: %v", err)
	}
	task, ok := res.(*sdka2a.Task)
	if !ok {
		e.t.Fatalf("SendMessage result = %T, want *a2a.Task", res)
	}
	return task
}

func TestCardAndAuthMatrix(t *testing.T) {
	env := newTestEnv(t)
	cases := []struct {
		name   string
		path   string
		token  string
		status int
	}{
		{"missing token", env.cardURL(env.agent.ID), "", http.StatusUnauthorized},
		{"bad token", env.cardURL(env.agent.ID), badTok, http.StatusUnauthorized},
		{"wrong scope", env.cardURL(env.agent.ID), wrongScopeTok, http.StatusForbidden},
		{"token agent allowlist", env.cardURL(env.agent.ID), restrictedTok, http.StatusForbidden},
		{"agent missing", env.cardURL("ag_missing"), userToken, http.StatusNotFound},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req, _ := http.NewRequest(http.MethodGet, tc.path, nil)
			if tc.token != "" {
				req.Header.Set("Authorization", "Bearer "+tc.token)
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != tc.status {
				t.Fatalf("status = %d, want %d", resp.StatusCode, tc.status)
			}
			if tc.status == http.StatusUnauthorized && resp.Header.Get("WWW-Authenticate") == "" {
				t.Fatal("missing WWW-Authenticate challenge")
			}
		})
	}

	// Disabled agents are indistinguishable from missing ones.
	if _, err := env.db.Exec(`UPDATE agents SET a2a_cli_enabled = FALSE WHERE id = ?`, env.agent.ID); err != nil {
		t.Fatal(err)
	}
	disabled := env.agents.byID[env.agent.ID]
	disabled.A2ACLIEnabled = false
	env.agents.byID[env.agent.ID] = disabled
	req, _ := http.NewRequest(http.MethodGet, env.cardURL(env.agent.ID), nil)
	req.Header.Set("Authorization", "Bearer "+userToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("disabled agent status = %d, want 404", resp.StatusCode)
	}

	// ACL denial is a 403, not a 404, after the agent is visible through the
	// endpoint switch.
	disabled.A2ACLIEnabled = true
	env.agents.byID[env.agent.ID] = disabled
	env.agents.denied[env.user.ID+"|"+env.agent.ID] = true
	req, _ = http.NewRequest(http.MethodGet, env.cardURL(env.agent.ID), nil)
	req.Header.Set("Authorization", "Bearer "+userToken)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("denied ACL status = %d, want 403", resp.StatusCode)
	}
}

func TestCardExposesHubEndpoint(t *testing.T) {
	env := newTestEnv(t)
	req, _ := http.NewRequest(http.MethodGet, env.cardURL(env.agent.ID), nil)
	req.Header.Set("Authorization", "Bearer "+userToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("card status = %d", resp.StatusCode)
	}
	var card sdka2a.AgentCard
	if err := json.NewDecoder(resp.Body).Decode(&card); err != nil {
		t.Fatal(err)
	}
	if card.Name != env.agent.Name {
		t.Fatalf("card name = %q", card.Name)
	}
	if len(card.SupportedInterfaces) != 1 {
		t.Fatalf("interfaces = %d", len(card.SupportedInterfaces))
	}
	iface := card.SupportedInterfaces[0]
	if iface.URL != env.rpcURL(env.agent.ID) || iface.ProtocolBinding != sdka2a.TransportProtocolJSONRPC {
		t.Fatalf("interface = %+v", iface)
	}
	if iface.ProtocolVersion != sdka2a.Version {
		t.Fatalf("protocol = %q", iface.ProtocolVersion)
	}
	if !card.Capabilities.Streaming || card.Capabilities.PushNotifications || card.Capabilities.ExtendedAgentCard {
		t.Fatalf("capabilities = %+v", card.Capabilities)
	}
	if len(card.Skills) != 1 || card.Skills[0].ID != "echo" {
		t.Fatalf("skills = %+v", card.Skills)
	}
	if strings.Contains(fmt.Sprintf("%+v", card), "upstream.example.com") {
		t.Fatal("card leaked upstream endpoint")
	}
}

func TestSendTaskLifecycle(t *testing.T) {
	env := newTestEnv(t)
	client := env.client(env.agent.ID, userToken)
	ctx := env.authCtx(userToken)

	res, err := client.SendMessage(ctx, &sdka2a.SendMessageRequest{
		Message: sdka2a.NewMessage(sdka2a.MessageRoleUser, sdka2a.NewTextPart("echo")),
	})
	if err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	task, ok := res.(*sdka2a.Task)
	if !ok {
		t.Fatalf("result type = %T", res)
	}
	if task.Status.State != sdka2a.TaskStateCompleted {
		t.Fatalf("state = %s", task.Status.State)
	}
	if task.ContextID == "" || task.ID == "" {
		t.Fatal("task/context id missing")
	}
	if got := artifactsText(task); got != "hello" {
		t.Fatalf("artifact text = %q", got)
	}
	if len(env.chat.recorded()) != 1 {
		t.Fatalf("chat runs = %d", len(env.chat.recorded()))
	}
	in := env.chat.recorded()[0]
	if in.Source != turn.SourceA2A || in.AgentID != env.agent.ID || in.UserID != env.user.ID {
		t.Fatalf("input = %+v", in)
	}
	if in.ConversationID != task.ContextID {
		t.Fatalf("conversation = %q, task context = %q", in.ConversationID, task.ContextID)
	}

	got, err := client.GetTask(ctx, &sdka2a.GetTaskRequest{ID: task.ID})
	if err != nil {
		t.Fatalf("GetTask: %v", err)
	}
	if got.ID != task.ID || got.Status.State != sdka2a.TaskStateCompleted {
		t.Fatalf("get task = %+v", got)
	}
	list, err := client.ListTasks(ctx, &sdka2a.ListTasksRequest{})
	if err != nil {
		t.Fatalf("ListTasks: %v", err)
	}
	if list.TotalSize != 1 || len(list.Tasks) != 1 || list.Tasks[0].ID != task.ID {
		t.Fatalf("list = %+v", list)
	}
	if list.Tasks[0].Artifacts != nil {
		t.Fatalf("list without artifacts included %d artifacts", len(list.Tasks[0].Artifacts))
	}

	// Restarting the service must not lose the task.
	env.startService()
	restarted := env.client(env.agent.ID, userToken)
	got, err = restarted.GetTask(env.authCtx(userToken), &sdka2a.GetTaskRequest{ID: task.ID})
	if err != nil {
		t.Fatalf("GetTask after restart: %v", err)
	}
	if got.ID != task.ID {
		t.Fatalf("task after restart = %+v", got)
	}
	if _, err := env.db.Exec(`DELETE FROM conversations WHERE id = ?`, task.ContextID); err != nil {
		t.Fatal(err)
	}
	if _, err := restarted.GetTask(env.authCtx(userToken), &sdka2a.GetTaskRequest{ID: task.ID}); err == nil {
		t.Fatal("task survived conversation deletion")
	}
}

func TestInputRequiredContinuesExactUpstreamTask(t *testing.T) {
	env := newTestEnv(t)
	first := env.send(userToken, "input")
	if first.Status.State != sdka2a.TaskStateInputRequired {
		t.Fatalf("first state = %s", first.Status.State)
	}
	if first.Status.Message == nil || !strings.Contains(messageTextOf(first.Status.Message), "need city") {
		t.Fatalf("status message = %+v", first.Status.Message)
	}

	res, err := env.client(env.agent.ID, userToken).SendMessage(env.authCtx(userToken), &sdka2a.SendMessageRequest{
		Message: sdka2a.NewMessageForTask(
			sdka2a.MessageRoleUser,
			sdka2a.TaskInfo{TaskID: first.ID, ContextID: first.ContextID},
			sdka2a.NewTextPart("Beijing"),
		),
	})
	if err != nil {
		t.Fatalf("resume: %v", err)
	}
	resumed, ok := res.(*sdka2a.Task)
	if !ok {
		t.Fatalf("resume result = %T", res)
	}
	if resumed.ID != first.ID || resumed.Status.State != sdka2a.TaskStateCompleted {
		t.Fatalf("resumed = %+v", resumed)
	}
	inputs := env.chat.recorded()
	if len(inputs) != 2 {
		t.Fatalf("chat runs = %d", len(inputs))
	}
	if inputs[1].TaskID != "up_input" {
		t.Fatalf("resume task id = %q, want up_input", inputs[1].TaskID)
	}
	if inputs[1].ContextID != "up_ctx" {
		t.Fatalf("resume upstream context = %q, want up_ctx", inputs[1].ContextID)
	}

	// A fresh A2A task in the same context must not auto-resume the old one.
	fresh := env.send(userToken, "echo", func(req *sdka2a.SendMessageRequest) {
		req.Message.ContextID = first.ContextID
	})
	if fresh.ID == first.ID || fresh.Status.State != sdka2a.TaskStateCompleted {
		t.Fatalf("fresh = %+v", fresh)
	}
	inputs = env.chat.recorded()
	last := inputs[len(inputs)-1]
	if !last.ForceNewTask || last.TaskID != "" {
		t.Fatalf("fresh input = %+v", last)
	}
}

func TestTaskOwnershipIsolation(t *testing.T) {
	env := newTestEnv(t)
	task := env.send(userToken, "echo")

	otherClient := env.client(env.agent.ID, otherTok)
	if _, err := otherClient.GetTask(env.authCtx(otherTok), &sdka2a.GetTaskRequest{ID: task.ID}); err == nil {
		t.Fatal("other user could read the task")
	}
	list, err := otherClient.ListTasks(env.authCtx(otherTok), &sdka2a.ListTasksRequest{})
	if err != nil {
		t.Fatalf("other ListTasks: %v", err)
	}
	if list.TotalSize != 0 || len(list.Tasks) != 0 {
		t.Fatalf("other user saw tasks: %+v", list)
	}

	// The same token through a different agent endpoint cannot read it either.
	otherAgentClient := env.client(env.otherA.ID, userToken)
	if _, err := otherAgentClient.GetTask(env.authCtx(userToken), &sdka2a.GetTaskRequest{ID: task.ID}); err == nil {
		t.Fatal("task was readable through another agent endpoint")
	}
}

func TestTaskListPaginationAndFilters(t *testing.T) {
	env := newTestEnv(t)
	for i := 0; i < 3; i++ {
		env.send(userToken, "echo")
	}
	client := env.client(env.agent.ID, userToken)
	ctx := env.authCtx(userToken)

	first, err := client.ListTasks(ctx, &sdka2a.ListTasksRequest{PageSize: 2, IncludeArtifacts: true})
	if err != nil {
		t.Fatalf("first page: %v", err)
	}
	if first.TotalSize != 3 || len(first.Tasks) != 2 || first.NextPageToken == "" {
		t.Fatalf("first page = %+v", first)
	}
	if len(first.Tasks[0].Artifacts) == 0 {
		t.Fatal("includeArtifacts did not include artifacts")
	}
	second, err := client.ListTasks(ctx, &sdka2a.ListTasksRequest{
		PageSize: 2, PageToken: first.NextPageToken,
	})
	if err != nil {
		t.Fatalf("second page: %v", err)
	}
	if len(second.Tasks) != 1 || second.NextPageToken != "" {
		t.Fatalf("second page = %+v", second)
	}
	if first.Tasks[0].ID == second.Tasks[0].ID {
		t.Fatal("pages overlap")
	}
	failed, err := client.ListTasks(ctx, &sdka2a.ListTasksRequest{Status: sdka2a.TaskStateFailed})
	if err != nil {
		t.Fatalf("filtered list: %v", err)
	}
	if failed.TotalSize != 0 || len(failed.Tasks) != 0 {
		t.Fatalf("failed filter = %+v", failed)
	}
}

func TestStreamAsyncAndCancel(t *testing.T) {
	env := newTestEnv(t)
	client := env.client(env.agent.ID, userToken)
	ctx := env.authCtx(userToken)

	var (
		seenArtifact bool
		final        sdka2a.TaskState
	)
	for ev, err := range client.SendStreamingMessage(ctx, &sdka2a.SendMessageRequest{
		Message: sdka2a.NewMessage(sdka2a.MessageRoleUser, sdka2a.NewTextPart("echo")),
	}) {
		if err != nil {
			t.Fatalf("stream: %v", err)
		}
		switch e := ev.(type) {
		case *sdka2a.TaskArtifactUpdateEvent:
			seenArtifact = true
		case *sdka2a.TaskStatusUpdateEvent:
			if e.Status.State.Terminal() {
				final = e.Status.State
			}
		case *sdka2a.Task:
			final = e.Status.State
		}
	}
	if !seenArtifact || final != sdka2a.TaskStateCompleted {
		t.Fatalf("stream artifact=%v final=%s", seenArtifact, final)
	}

	res, err := client.SendMessage(ctx, &sdka2a.SendMessageRequest{
		Config:  &sdka2a.SendMessageConfig{ReturnImmediately: true},
		Message: sdka2a.NewMessage(sdka2a.MessageRoleUser, sdka2a.NewTextPart("slow")),
	})
	if err != nil {
		t.Fatalf("async send: %v", err)
	}
	task, ok := res.(*sdka2a.Task)
	if !ok {
		t.Fatalf("async result = %T", res)
	}
	select {
	case <-env.chat.slowStart:
	case <-time.After(5 * time.Second):
		t.Fatal("slow turn did not start")
	}
	expectSubscribeDenied(t, env.client(env.agent.ID, otherTok), otherTok, task.ID)
	expectSubscribeDenied(t, env.client(env.otherA.ID, userToken), userToken, task.ID)
	if _, err := env.client(env.agent.ID, otherTok).CancelTask(
		env.authCtx(otherTok), &sdka2a.CancelTaskRequest{ID: task.ID},
	); err == nil {
		t.Fatal("another user canceled the task")
	}
	if _, err := env.client(env.otherA.ID, userToken).CancelTask(
		env.authCtx(userToken), &sdka2a.CancelTaskRequest{ID: task.ID},
	); err == nil {
		t.Fatal("task was canceled through another agent endpoint")
	}
	canceled, err := client.CancelTask(ctx, &sdka2a.CancelTaskRequest{ID: task.ID})
	if err != nil {
		t.Fatalf("CancelTask: %v", err)
	}
	if canceled.Status.State != sdka2a.TaskStateCanceled {
		t.Fatalf("canceled state = %s", canceled.Status.State)
	}
}

func expectSubscribeDenied(t *testing.T, client *a2aclient.Client, token string, taskID sdka2a.TaskID) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	ctx = a2aclient.AttachServiceParams(ctx, a2aclient.ServiceParams{
		"Authorization": []string{"Bearer " + token},
	})
	var (
		yielded bool
		gotErr  error
	)
	for ev, err := range client.SubscribeToTask(ctx, &sdka2a.SubscribeToTaskRequest{ID: taskID}) {
		if ev != nil {
			yielded = true
		}
		if err != nil {
			gotErr = err
			break
		}
	}
	if yielded || gotErr == nil || errors.Is(gotErr, context.DeadlineExceeded) {
		t.Fatalf("unauthorized SubscribeToTask yielded=%v err=%v", yielded, gotErr)
	}
}

func TestContinuationRejectsInterruptedTask(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()
	convID, err := env.chat.ResolveA2AContext(ctx, env.user.ID, env.agent.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(sdka2a.Task{
		ID: "stale_task", ContextID: convID,
		Status: sdka2a.TaskStatus{State: sdka2a.TaskStateWorking},
	})
	if err != nil {
		t.Fatal(err)
	}
	now := domain.MS(domain.Now())
	if _, err := env.db.Exec(`INSERT INTO a2a_tasks
		(id, user_id, agent_id, conversation_id, state, version, task_json, created_at, updated_at)
		VALUES (?,?,?,?,?,?,?,?,?)`,
		"stale_task", env.user.ID, env.agent.ID, convID, string(sdka2a.TaskStateWorking), 1, string(raw), now, now); err != nil {
		t.Fatal(err)
	}
	before := len(env.chat.recorded())
	res, err := env.client(env.agent.ID, userToken).SendMessage(env.authCtx(userToken), &sdka2a.SendMessageRequest{
		Message: sdka2a.NewMessageForTask(sdka2a.MessageRoleUser,
			sdka2a.TaskInfo{TaskID: "stale_task", ContextID: convID},
			sdka2a.NewTextPart("continue")),
	})
	if err != nil {
		t.Fatalf("resume stale task: %v", err)
	}
	task, ok := res.(*sdka2a.Task)
	if !ok || task.Status.State != sdka2a.TaskStateFailed {
		t.Fatalf("stale task result = %+v", res)
	}
	if len(env.chat.recorded()) != before {
		t.Fatal("interrupted task invoked the chat service")
	}
}

func TestShutdownCancelsActiveTask(t *testing.T) {
	env := newTestEnv(t)
	client := env.client(env.agent.ID, userToken)
	res, err := client.SendMessage(env.authCtx(userToken), &sdka2a.SendMessageRequest{
		Config:  &sdka2a.SendMessageConfig{ReturnImmediately: true},
		Message: sdka2a.NewMessage(sdka2a.MessageRoleUser, sdka2a.NewTextPart("slow")),
	})
	if err != nil {
		t.Fatalf("async send: %v", err)
	}
	task, ok := res.(*sdka2a.Task)
	if !ok {
		t.Fatalf("async result = %T", res)
	}
	select {
	case <-env.chat.slowStart:
	case <-time.After(5 * time.Second):
		t.Fatal("slow turn did not start")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := env.svc.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	var state string
	if err := env.db.QueryRow(`SELECT state FROM a2a_tasks WHERE id = ?`, task.ID).Scan(&state); err != nil {
		t.Fatal(err)
	}
	if state != string(sdka2a.TaskStateCanceled) {
		t.Fatalf("task state after shutdown = %q", state)
	}
}

func TestRPCBodyLimit(t *testing.T) {
	env := newTestEnv(t)
	req, err := http.NewRequest(http.MethodPost, env.rpcURL(env.agent.ID),
		strings.NewReader(strings.Repeat(" ", maxRPCBodyBytes+1)))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+userToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want 413", resp.StatusCode)
	}
}

func TestSendValidationAndFailures(t *testing.T) {
	env := newTestEnv(t)
	client := env.client(env.agent.ID, userToken)
	ctx := env.authCtx(userToken)

	// Missing scope.
	readClient := env.client(env.agent.ID, readToken)
	_, err := readClient.SendMessage(env.authCtx(readToken), &sdka2a.SendMessageRequest{
		Message: sdka2a.NewMessage(sdka2a.MessageRoleUser, sdka2a.NewTextPart("echo")),
	})
	if err == nil || !strings.Contains(err.Error(), "scope") {
		t.Fatalf("missing scope error = %v", err)
	}

	// Non-text parts are rejected before a conversation is created.
	before := countConversations(t, env.db)
	part := sdka2a.NewDataPart(map[string]any{"x": 1})
	_, err = client.SendMessage(ctx, &sdka2a.SendMessageRequest{
		Message: sdka2a.NewMessage(sdka2a.MessageRoleUser, part),
	})
	if err == nil {
		t.Fatal("expected unsupported part error")
	}
	if countConversations(t, env.db) != before {
		t.Fatal("invalid message created a conversation")
	}

	failed := env.send(userToken, "fail")
	if failed.Status.State != sdka2a.TaskStateFailed {
		t.Fatalf("failed state = %s", failed.Status.State)
	}
	if failed.Status.Message == nil || messageTextOf(failed.Status.Message) == "" {
		t.Fatal("failed task has no status message")
	}
}

func countConversations(t *testing.T, db *sql.DB) int {
	t.Helper()
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM conversations`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func artifactsText(task *sdka2a.Task) string {
	var b strings.Builder
	for _, artifact := range task.Artifacts {
		if artifact == nil {
			continue
		}
		for _, part := range artifact.Parts {
			if part != nil {
				b.WriteString(part.Text())
			}
		}
	}
	return b.String()
}

func messageTextOf(msg *sdka2a.Message) string {
	var b strings.Builder
	for _, part := range msg.Parts {
		if part != nil {
			b.WriteString(part.Text())
		}
	}
	return b.String()
}
