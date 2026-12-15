package a2ainbound

import (
	"context"
	"encoding/json"
	"iter"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	sdka2a "github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aclient"
	"github.com/a2aproject/a2a-go/v2/a2asrv"

	"github.com/mingjiezxc/a2a-agent-hub/internal/a2a"
	"github.com/mingjiezxc/a2a-agent-hub/internal/agents"
	"github.com/mingjiezxc/a2a-agent-hub/internal/auth"
	"github.com/mingjiezxc/a2a-agent-hub/internal/chat"
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
	"github.com/mingjiezxc/a2a-agent-hub/internal/secrets"
	"github.com/mingjiezxc/a2a-agent-hub/internal/testutil"
)

func TestInboundThroughRealChatService(t *testing.T) {
	sqlDB := testutil.NewDB(t)
	cfg := testutil.NewConfig(t)
	box, err := secrets.New(cfg.EncryptionKey)
	if err != nil {
		t.Fatal(err)
	}
	factory := a2a.NewFactory(a2a.Config{AllowPrivate: true, CardTimeout: 5 * time.Second})
	admin := testutil.SeedUser(t, sqlDB, domain.RoleAdmin)
	actor := agents.Actor{User: admin, ActorType: "user"}

	upstream := newRealChatUpstream(t)
	agentSvc := agents.NewService(agents.Deps{DB: sqlDB, Box: box, A2A: factory, Config: cfg})
	agent, err := agentSvc.Create(context.Background(), actor, agents.CreateInput{URL: upstream})
	if err != nil {
		t.Fatalf("create agent: %v", err)
	}
	if _, err := agentSvc.SetA2ACLIEnabled(context.Background(), actor, agent.ID, true); err != nil {
		t.Fatalf("enable a2a cli: %v", err)
	}
	chatSvc := chat.NewService(chat.Deps{
		DB: sqlDB, Agents: agentSvc, Access: agentSvc, A2A: factory,
	})

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	base := "http://" + listener.Addr().String()
	creds := &stubCredentials{principals: map[string]auth.Principal{
		userToken: {
			User: admin, TokenID: "tok_real", Via: "token",
			Scopes: []string{domain.ScopeAgentsRead, domain.ScopeChatWrite, domain.ScopeTasksRead},
		},
	}}
	svc := New(Deps{
		DB: sqlDB, Agents: agentSvc, Chat: chatSvc, Credentials: creds,
		PublicBaseURL: base, Logger: testutil.NewLogger(),
	})
	mux := http.NewServeMux()
	svc.Register(mux)
	srv := &httptest.Server{Listener: listener, Config: &http.Server{Handler: mux}}
	srv.Start()
	t.Cleanup(srv.Close)

	cardURL := base + "/a2a/agents/" + agent.ID + "/.well-known/agent-card.json"
	req, err := http.NewRequest(http.MethodGet, cardURL, nil)
	if err != nil {
		t.Fatal(err)
	}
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
	client, err := a2aclient.NewFromCard(context.Background(), &card,
		a2aclient.WithDefaultsDisabled(), a2aclient.WithJSONRPCTransport(http.DefaultClient))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	ctx = a2aclient.AttachServiceParams(ctx, a2aclient.ServiceParams{
		"Authorization": []string{"Bearer " + userToken},
	})

	res, err := client.SendMessage(ctx, &sdka2a.SendMessageRequest{
		Message: sdka2a.NewMessage(sdka2a.MessageRoleUser, sdka2a.NewTextPart("hello")),
	})
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	task, ok := res.(*sdka2a.Task)
	if !ok || task.Status.State != sdka2a.TaskStateCompleted {
		t.Fatalf("send result = %+v", res)
	}
	if got := artifactsText(task); !strings.Contains(got, "upstream: hello") {
		t.Fatalf("artifact = %q", got)
	}
	var source, conversationAgent string
	if err := sqlDB.QueryRow(`SELECT source, agent_id FROM conversations WHERE id = ?`, task.ContextID).Scan(&source, &conversationAgent); err != nil {
		t.Fatal(err)
	}
	if source != domain.SourceA2A || conversationAgent != agent.ID {
		t.Fatalf("conversation source=%q agent=%q", source, conversationAgent)
	}

	waitingRes, err := client.SendMessage(ctx, &sdka2a.SendMessageRequest{
		Message: sdka2a.NewMessage(sdka2a.MessageRoleUser, sdka2a.NewTextPart("input_required")),
	})
	if err != nil {
		t.Fatalf("input send: %v", err)
	}
	waiting, ok := waitingRes.(*sdka2a.Task)
	if !ok || waiting.Status.State != sdka2a.TaskStateInputRequired {
		t.Fatalf("waiting task = %+v", waitingRes)
	}
	canceled, err := client.CancelTask(ctx, &sdka2a.CancelTaskRequest{ID: waiting.ID})
	if err != nil {
		t.Fatalf("cancel waiting task: %v", err)
	}
	if canceled.Status.State != sdka2a.TaskStateCanceled {
		t.Fatalf("canceled state = %s", canceled.Status.State)
	}
	var binding string
	if err := sqlDB.QueryRow(`SELECT task_id FROM conversations WHERE id = ?`, waiting.ContextID).Scan(&binding); err != nil {
		t.Fatal(err)
	}
	if binding != "" {
		t.Fatalf("conversation still bound to %q after cancel", binding)
	}
	followMsg := sdka2a.NewMessage(sdka2a.MessageRoleUser, sdka2a.NewTextPart("hello"))
	followMsg.ContextID = waiting.ContextID
	followRes, err := client.SendMessage(ctx, &sdka2a.SendMessageRequest{Message: followMsg})
	if err != nil {
		t.Fatalf("send after cancel: %v", err)
	}
	follow, ok := followRes.(*sdka2a.Task)
	if !ok || follow.Status.State != sdka2a.TaskStateCompleted || follow.ID == waiting.ID {
		t.Fatalf("follow-up task = %+v", followRes)
	}
	if got := artifactsText(follow); !strings.Contains(got, "upstream: hello") {
		t.Fatalf("follow-up artifact = %q", got)
	}

	waitingRes, err = client.SendMessage(ctx, &sdka2a.SendMessageRequest{
		Message: sdka2a.NewMessage(sdka2a.MessageRoleUser, sdka2a.NewTextPart("input_required")),
	})
	if err != nil {
		t.Fatalf("input send again: %v", err)
	}
	waiting, ok = waitingRes.(*sdka2a.Task)
	if !ok || waiting.Status.State != sdka2a.TaskStateInputRequired {
		t.Fatalf("waiting task again = %+v", waitingRes)
	}
	resumedRes, err := client.SendMessage(ctx, &sdka2a.SendMessageRequest{
		Message: sdka2a.NewMessageForTask(
			sdka2a.MessageRoleUser,
			sdka2a.TaskInfo{TaskID: waiting.ID, ContextID: waiting.ContextID},
			sdka2a.NewTextPart("Beijing"),
		),
	})
	if err != nil {
		t.Fatalf("resume: %v", err)
	}
	resumed, ok := resumedRes.(*sdka2a.Task)
	if !ok || resumed.ID != waiting.ID || resumed.Status.State != sdka2a.TaskStateCompleted {
		t.Fatalf("resumed = %+v", resumedRes)
	}
	if !strings.Contains(artifactsText(resumed), "sunny") {
		t.Fatalf("resume artifact = %q", artifactsText(resumed))
	}
}

// newRealChatUpstream starts a minimal upstream A2A agent. It echoes text and
// pauses on "input_required" until a follow-up arrives on the same task.
func newRealChatUpstream(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	base := "http://" + listener.Addr().String()
	card := &sdka2a.AgentCard{
		Name: "Real Chat Upstream",
		SupportedInterfaces: []*sdka2a.AgentInterface{
			sdka2a.NewAgentInterface(base+"/rpc", sdka2a.TransportProtocolJSONRPC),
		},
		Capabilities:       sdka2a.AgentCapabilities{Streaming: true},
		DefaultInputModes:  []string{"text/plain"},
		DefaultOutputModes: []string{"text/plain"},
		Skills:             []sdka2a.AgentSkill{{ID: "echo", Name: "Echo", Tags: []string{"echo"}}},
	}
	exec := a2asrv.AgentExecutorFunc(func(_ context.Context, ec *a2asrv.ExecutorContext) iter.Seq2[sdka2a.Event, error] {
		return func(yield func(sdka2a.Event, error) bool) {
			text := fakeUpstreamText(ec.Message)
			if ec.StoredTask == nil {
				if !yield(sdka2a.NewSubmittedTask(ec, ec.Message), nil) {
					return
				}
			}
			if !yield(sdka2a.NewStatusUpdateEvent(ec, sdka2a.TaskStateWorking, nil), nil) {
				return
			}
			if strings.Contains(text, "input_required") {
				msg := sdka2a.NewMessageForTask(sdka2a.MessageRoleAgent, ec, sdka2a.NewTextPart("need city"))
				yield(sdka2a.NewStatusUpdateEvent(ec, sdka2a.TaskStateInputRequired, msg), nil)
				return
			}
			answer := "upstream: " + text
			if text == "Beijing" {
				answer = "sunny"
			}
			ev := sdka2a.NewArtifactEvent(ec, sdka2a.NewTextPart(answer))
			ev.Artifact.ID = "answer"
			if !yield(ev, nil) {
				return
			}
			yield(sdka2a.NewStatusUpdateEvent(ec, sdka2a.TaskStateCompleted, nil), nil)
		}
	})
	handler := a2asrv.NewHandler(exec)
	mux := http.NewServeMux()
	mux.Handle("/rpc", a2asrv.NewJSONRPCHandler(handler))
	mux.Handle(a2asrv.WellKnownAgentCardPath, a2asrv.NewStaticAgentCardHandler(card))
	srv := &httptest.Server{Listener: listener, Config: &http.Server{Handler: mux}}
	srv.Start()
	t.Cleanup(srv.Close)
	return base
}

func fakeUpstreamText(msg *sdka2a.Message) string {
	if msg == nil {
		return ""
	}
	var b strings.Builder
	for _, part := range msg.Parts {
		if part != nil {
			b.WriteString(part.Text())
		}
	}
	return strings.TrimSpace(b.String())
}
