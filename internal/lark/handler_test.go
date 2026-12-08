package lark

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mingjiezxc/a2a-agent-hub/internal/audit"
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
	"github.com/mingjiezxc/a2a-agent-hub/internal/turn"
)

type fakeAudit struct {
	mu     sync.Mutex
	events []audit.Event
}

func (f *fakeAudit) Record(_ context.Context, e audit.Event) error {
	f.mu.Lock()
	f.events = append(f.events, e)
	f.mu.Unlock()
	return nil
}

func (f *fakeAudit) actions(action string) []audit.Event {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []audit.Event
	for _, e := range f.events {
		if e.Action == action {
			out = append(out, e)
		}
	}
	return out
}

type handlerFixture struct {
	seq    int
	h      *Handler
	users  *fakeUsers
	agents *fakeAgents
	convs  *fakeConversations
	events *fakeEvents
	runner *fakeRunner
	card   *fakeCard
	audit  *fakeAudit
	rt     *AppRuntime
}

func testAgent(id, name string) domain.Agent {
	return domain.Agent{ID: id, Name: name, Status: domain.AgentStatusOnline, AuthType: domain.AuthTypeNone}
}

func newHandlerFixture(t *testing.T, tweak func(*HandlerOptions)) *handlerFixture {
	t.Helper()
	f := &handlerFixture{
		users:  &fakeUsers{},
		agents: &fakeAgents{agents: []domain.Agent{testAgent("ag_1", "Research Agent"), testAgent("ag_2", "Writer Bot")}, def: "ag_1"},
		convs:  &fakeConversations{},
		events: &fakeEvents{},
		runner: &fakeRunner{},
		card:   &fakeCard{},
		audit:  &fakeAudit{},
	}
	opts := HandlerOptions{
		Users:         f.users,
		Agents:        f.agents,
		Conversations: f.convs,
		Events:        f.events,
		Runner:        f.runner,
		Audit:         f.audit,
		Logger:        testLogger(),
		BaseURL:       "https://hub.example.com",
		TurnTimeout:   2 * time.Second,
		Throttle:      NoopThrottle,
	}
	if tweak != nil {
		tweak(&opts)
	}
	h, err := NewHandler(opts)
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	f.h = h
	f.rt = &AppRuntime{
		App: domain.LarkApp{
			ID:             "la_1",
			AppID:          "cli_1",
			Name:           "A2A Bot",
			BotOpenID:      "ou_bot",
			BotName:        "A2A",
			DefaultAgentID: "ag_1",
			Mode:           domain.LarkAppModeWS,
			Enabled:        true,
		},
		Cards: f.card,
	}
	return f
}

// msg mints a p2p message with unique event/message ids so consecutive test
// messages are not de-duplicated.
func (f *handlerFixture) msg(text string) InboundMessage {
	f.seq++
	m := p2pMessage(text)
	m.EventID = fmt.Sprintf("ev_%d", f.seq)
	m.MessageID = fmt.Sprintf("om_%d", f.seq)
	return m
}

func p2pMessage(text string) InboundMessage {
	return InboundMessage{
		AppID:        "cli_1",
		EventID:      "ev_p2p",
		EventType:    MessageEventType,
		MessageID:    "om_p2p",
		ChatID:       "oc_p2p_1",
		ChatType:     ChatTypeP2P,
		SenderOpenID: "ou_user_1",
		SenderType:   SenderTypeUser,
		MessageType:  MessageTypeText,
		Text:         text,
	}
}

func groupMessage(text string, mentioned bool) InboundMessage {
	msg := p2pMessage(text)
	msg.EventID = "ev_group"
	msg.MessageID = "om_group"
	msg.ChatID = "oc_group_1"
	msg.ChatType = ChatTypeGroup
	if mentioned {
		msg.Mentions = []Mention{{Key: "@_user_1", OpenID: "ou_bot", MentionedType: "bot", Name: "A2A"}}
	}
	return msg
}

func waitFor(t *testing.T, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("condition not satisfied in time")
}

func TestHandlerIgnoresBotsAndNonText(t *testing.T) {
	f := newHandlerFixture(t, nil)
	ctx := context.Background()

	bot := p2pMessage("我是另一个机器人")
	bot.SenderType = SenderTypeBot
	if err := f.h.HandleMessage(ctx, f.rt, bot); err != nil {
		t.Fatalf("bot message: %v", err)
	}
	image := p2pMessage("")
	image.MessageType = "image"
	if err := f.h.HandleMessage(ctx, f.rt, image); err != nil {
		t.Fatalf("image message: %v", err)
	}
	if got := len(f.runner.calls()); got != 0 {
		t.Fatalf("runner calls = %d, want 0", got)
	}
	if got := len(f.card.snapshot()); got != 0 {
		t.Fatalf("card calls = %d, want 0", got)
	}
}

func TestHandlerGroupRequiresMention(t *testing.T) {
	f := newHandlerFixture(t, nil)
	ctx := context.Background()

	if err := f.h.HandleMessage(ctx, f.rt, groupMessage("大家好", false)); err != nil {
		t.Fatal(err)
	}
	if got := len(f.runner.calls()); got != 0 {
		t.Fatalf("unmentioned group message started %d turns", got)
	}

	msg := groupMessage("<at user_id=\"ou_bot\">A2A</at> 帮我看下日志", true)
	if err := f.h.HandleMessage(ctx, f.rt, msg); err != nil {
		t.Fatal(err)
	}
	calls := f.runner.calls()
	if len(calls) != 1 {
		t.Fatalf("runner calls = %d, want 1", len(calls))
	}
	if strings.Contains(calls[0].Text, "<at") || !strings.Contains(calls[0].Text, "帮我看下日志") {
		t.Errorf("mentions were not stripped: %q", calls[0].Text)
	}
}

func TestHandlerDeduplicatesRedelivery(t *testing.T) {
	f := newHandlerFixture(t, nil)
	ctx := context.Background()
	msg := p2pMessage("你好")
	for i := 0; i < 3; i++ {
		if err := f.h.HandleMessage(ctx, f.rt, msg); err != nil {
			t.Fatalf("attempt %d: %v", i, err)
		}
	}
	if got := len(f.runner.calls()); got != 1 {
		t.Fatalf("runner calls = %d, want 1 after redelivery", got)
	}
}

func TestHandlerRunsTurnWithLarkMetadata(t *testing.T) {
	f := newHandlerFixture(t, nil)
	f.runner.result = turn.Result{
		ConversationID: "",
		MessageID:      "msg_assistant",
		ContextID:      "ctx_1",
		TaskID:         "task_1",
		State:          turn.StateCompleted,
		Text:           "回答内容",
		Usage:          turn.Usage{InputTokens: 5, OutputTokens: 7, TotalTokens: 12, Source: "reported"},
		TraceID:        "4bf92f3577b34da6a3ce929d0e0e4736",
	}
	f.runner.emit = func(_ context.Context, sink turn.Sink) {
		_ = sink.Delta(context.Background(), "回答内容")
		_ = sink.Usage(context.Background(), turn.Usage{InputTokens: 5, OutputTokens: 7, TotalTokens: 12, Source: "reported"})
	}
	ctx := context.Background()
	if err := f.h.HandleMessage(ctx, f.rt, p2pMessage("请总结一下")); err != nil {
		t.Fatalf("HandleMessage: %v", err)
	}

	calls := f.runner.calls()
	if len(calls) != 1 {
		t.Fatalf("runner calls = %d", len(calls))
	}
	in := calls[0]
	if in.Source != turn.SourceLark {
		t.Errorf("source = %q", in.Source)
	}
	if in.UserID != "u_ou_user_1" || in.AgentID != "ag_1" {
		t.Errorf("user/agent = %q/%q", in.UserID, in.AgentID)
	}
	if in.LarkAppID != "la_1" || in.LarkChatID != "oc_p2p_1" || in.LarkMessageID != "om_p2p" {
		t.Errorf("lark metadata = %+v", in)
	}
	if in.ConversationID == "" {
		t.Error("conversation must be created before the turn")
	}
	if len(f.convs.created) != 1 {
		t.Fatalf("created conversations = %d", len(f.convs.created))
	}
	conv := f.convs.created[0]
	if conv.Source != domain.SourceLark || conv.LarkAppID != "la_1" || conv.LarkChatID != "oc_p2p_1" || conv.UserID != "u_ou_user_1" {
		t.Errorf("conversation = %+v", conv)
	}
	if !strings.Contains(conv.Title, "请总结一下") {
		t.Errorf("conversation title = %q", conv.Title)
	}
	if len(f.convs.updated) != 1 || f.convs.updated[0] != conv.ID {
		t.Errorf("A2A state update = %+v", f.convs.updated)
	}

	sends := f.card.callsOf("send_card")
	if len(sends) != 1 || sends[0].ChatID != "oc_p2p_1" || sends[0].ReplyTo != "" {
		t.Errorf("p2p send = %+v", sends)
	}
	updates := f.card.callsOf("update_element")
	if len(updates) == 0 || !strings.Contains(updates[len(updates)-1].Content, "已完成") {
		t.Errorf("card was not finalized: %+v", updates)
	}
	if settings := f.card.callsOf("update_settings"); len(settings) != 1 {
		t.Errorf("settings calls = %d", len(settings))
	}

	audits := f.audit.actions(audit.ActionLarkBotMessage)
	if len(audits) != 1 {
		t.Fatalf("lark bot message audits = %d", len(audits))
	}
	if audits[0].Outcome != domain.AuditOutcomeSuccess || audits[0].TargetID != "la_1" || audits[0].ActorUserID != "u_ou_user_1" {
		t.Errorf("audit = %+v", audits[0])
	}
	if audits[0].TraceID != "4bf92f3577b34da6a3ce929d0e0e4736" {
		t.Errorf("audit trace = %q", audits[0].TraceID)
	}
}

func TestHandlerRepliesInGroup(t *testing.T) {
	f := newHandlerFixture(t, nil)
	ctx := context.Background()
	msg := groupMessage("<at user_id=\"ou_bot\">A2A</at> 群里问一句", true)
	if err := f.h.HandleMessage(ctx, f.rt, msg); err != nil {
		t.Fatal(err)
	}
	sends := f.card.callsOf("send_card")
	if len(sends) != 1 || sends[0].ReplyTo != "om_group" {
		t.Fatalf("group send = %+v, want a reply to the question", sends)
	}
}

func TestHandlerReusesActiveConversation(t *testing.T) {
	f := newHandlerFixture(t, nil)
	f.convs.convs = []domain.Conversation{{
		ID: "cv_existing", UserID: "u_ou_user_1", AgentID: "ag_1", Source: domain.SourceLark,
		LarkAppID: "la_1", LarkChatID: "oc_p2p_1", ContextID: "ctx_old", State: "active",
	}}
	ctx := context.Background()
	if err := f.h.HandleMessage(ctx, f.rt, p2pMessage("继续聊")); err != nil {
		t.Fatal(err)
	}
	if len(f.convs.created) != 0 {
		t.Fatalf("unexpected conversation creation: %+v", f.convs.created)
	}
	calls := f.runner.calls()
	if len(calls) != 1 {
		t.Fatalf("runner calls = %d", len(calls))
	}
	if calls[0].ConversationID != "cv_existing" {
		t.Errorf("conversation = %q", calls[0].ConversationID)
	}
	if calls[0].ContextID != "ctx_old" {
		t.Errorf("context = %q, want ctx_old", calls[0].ContextID)
	}
}

func TestHandlerCommands(t *testing.T) {
	ctx := context.Background()

	t.Run("help", func(t *testing.T) {
		f := newHandlerFixture(t, nil)
		if err := f.h.HandleMessage(ctx, f.rt, p2pMessage("/help")); err != nil {
			t.Fatal(err)
		}
		if len(f.runner.calls()) != 0 {
			t.Error("/help must not start a turn")
		}
		texts := f.card.callsOf("send_text")
		if len(texts) != 1 || !strings.Contains(texts[0].Text, "可用命令") {
			t.Fatalf("help reply = %+v", texts)
		}
	})

	t.Run("whoami", func(t *testing.T) {
		f := newHandlerFixture(t, nil)
		if err := f.h.HandleMessage(ctx, f.rt, p2pMessage("/whoami")); err != nil {
			t.Fatal(err)
		}
		texts := f.card.callsOf("send_text")
		if len(texts) != 1 || !strings.Contains(texts[0].Text, "ou_user_1") || !strings.Contains(texts[0].Text, "Open ID") {
			t.Fatalf("whoami reply = %+v", texts)
		}
	})

	t.Run("agents", func(t *testing.T) {
		f := newHandlerFixture(t, nil)
		if err := f.h.HandleMessage(ctx, f.rt, p2pMessage("/agents")); err != nil {
			t.Fatal(err)
		}
		texts := f.card.callsOf("send_text")
		if len(texts) != 1 {
			t.Fatalf("agents reply = %+v", texts)
		}
		for _, want := range []string{"Research Agent", "Writer Bot", "← 当前"} {
			if !strings.Contains(texts[0].Text, want) {
				t.Errorf("agents reply missing %q: %s", want, texts[0].Text)
			}
		}
	})

	t.Run("agent switch by name", func(t *testing.T) {
		f := newHandlerFixture(t, nil)
		if err := f.h.HandleMessage(ctx, f.rt, p2pMessage("/agent writer bot")); err != nil {
			t.Fatal(err)
		}
		binding, err := f.convs.GetBinding(ctx, "la_1", "oc_p2p_1")
		if err != nil || binding.AgentID != "ag_2" {
			t.Fatalf("binding = %+v err=%v", binding, err)
		}
		texts := f.card.callsOf("send_text")
		if len(texts) != 1 || !strings.Contains(texts[0].Text, "已切换") {
			t.Fatalf("switch reply = %+v", texts)
		}
		if err := f.h.HandleMessage(ctx, f.rt, f.msg("写首诗")); err != nil {
			t.Fatal(err)
		}
		calls := f.runner.calls()
		if len(calls) != 1 || calls[0].AgentID != "ag_2" {
			t.Fatalf("runner agent = %+v", calls)
		}
	})

	t.Run("agent switch by id", func(t *testing.T) {
		f := newHandlerFixture(t, nil)
		if err := f.h.HandleMessage(ctx, f.rt, p2pMessage("/agent ag_2")); err != nil {
			t.Fatal(err)
		}
		binding, err := f.convs.GetBinding(ctx, "la_1", "oc_p2p_1")
		if err != nil || binding.AgentID != "ag_2" {
			t.Fatalf("binding = %+v err=%v", binding, err)
		}
	})

	t.Run("agent not found", func(t *testing.T) {
		f := newHandlerFixture(t, nil)
		if err := f.h.HandleMessage(ctx, f.rt, p2pMessage("/agent 不存在的")); err != nil {
			t.Fatal(err)
		}
		texts := f.card.callsOf("send_text")
		if len(texts) != 1 || !strings.Contains(texts[0].Text, "未找到") {
			t.Fatalf("not found reply = %+v", texts)
		}
	})

	t.Run("agent without argument", func(t *testing.T) {
		f := newHandlerFixture(t, nil)
		if err := f.h.HandleMessage(ctx, f.rt, p2pMessage("/agent")); err != nil {
			t.Fatal(err)
		}
		texts := f.card.callsOf("send_text")
		if len(texts) != 1 || !strings.Contains(texts[0].Text, "用法") {
			t.Fatalf("usage reply = %+v", texts)
		}
	})

	t.Run("new archives conversation", func(t *testing.T) {
		f := newHandlerFixture(t, nil)
		f.convs.convs = []domain.Conversation{{
			ID: "cv_old", AgentID: "ag_1", LarkAppID: "la_1", LarkChatID: "oc_p2p_1", State: "active",
		}}
		if err := f.h.HandleMessage(ctx, f.rt, p2pMessage("/new")); err != nil {
			t.Fatal(err)
		}
		if len(f.convs.archived) != 1 || f.convs.archived[0] != "cv_old" {
			t.Fatalf("archived = %+v", f.convs.archived)
		}
		texts := f.card.callsOf("send_text")
		if len(texts) != 1 || !strings.Contains(texts[0].Text, "已开始新对话") {
			t.Fatalf("new reply = %+v", texts)
		}
	})

	t.Run("new with no conversation", func(t *testing.T) {
		f := newHandlerFixture(t, nil)
		if err := f.h.HandleMessage(ctx, f.rt, p2pMessage("/new")); err != nil {
			t.Fatal(err)
		}
		texts := f.card.callsOf("send_text")
		if len(texts) != 1 || !strings.Contains(texts[0].Text, "已经是新对话") {
			t.Fatalf("new reply = %+v", texts)
		}
	})

	t.Run("cancel without running turn", func(t *testing.T) {
		f := newHandlerFixture(t, nil)
		if err := f.h.HandleMessage(ctx, f.rt, p2pMessage("/cancel")); err != nil {
			t.Fatal(err)
		}
		texts := f.card.callsOf("send_text")
		if len(texts) != 1 || !strings.Contains(texts[0].Text, "没有正在进行") {
			t.Fatalf("cancel reply = %+v", texts)
		}
	})

	t.Run("unknown command", func(t *testing.T) {
		f := newHandlerFixture(t, nil)
		if err := f.h.HandleMessage(ctx, f.rt, p2pMessage("/wat")); err != nil {
			t.Fatal(err)
		}
		texts := f.card.callsOf("send_text")
		if len(texts) != 1 || !strings.Contains(texts[0].Text, "未知命令") {
			t.Fatalf("unknown reply = %+v", texts)
		}
	})
}

func TestHandlerCancelStopsRunningTurn(t *testing.T) {
	f := newHandlerFixture(t, nil)
	f.runner.blocked = true
	ctx := context.Background()

	done := make(chan error, 1)
	go func() {
		done <- f.h.HandleMessage(ctx, f.rt, f.msg("很长的任务"))
	}()
	waitFor(t, 2*time.Second, func() bool { return f.h.Running() == 1 })

	if err := f.h.HandleMessage(ctx, f.rt, f.msg("/cancel")); err != nil {
		t.Fatalf("/cancel: %v", err)
	}
	select {
	case err := <-done:
		if err != nil && !errors.Is(err, context.Canceled) {
			t.Fatalf("blocked turn returned %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("blocked turn was not canceled")
	}
	texts := f.card.callsOf("send_text")
	found := false
	for _, c := range texts {
		if strings.Contains(c.Text, "已取消正在进行的回复") {
			found = true
		}
	}
	if !found {
		t.Errorf("cancel confirmation missing: %+v", texts)
	}
	waitFor(t, time.Second, func() bool { return f.h.Running() == 0 })
}

func TestHandlerNoAgentsConfigured(t *testing.T) {
	f := newHandlerFixture(t, func(o *HandlerOptions) {
		o.Agents = &fakeAgents{}
	})
	ctx := context.Background()
	if err := f.h.HandleMessage(ctx, f.rt, p2pMessage("你好")); err != nil {
		if !errors.Is(err, ErrNoAgent) {
			t.Fatalf("err = %v, want ErrNoAgent", err)
		}
	}
	if len(f.runner.calls()) != 0 {
		t.Error("no turn may start without an agent")
	}
	texts := f.card.callsOf("send_text")
	if len(texts) != 1 || !strings.Contains(texts[0].Text, "尚未配置") {
		t.Fatalf("no-agent reply = %+v", texts)
	}
}

func TestHandlerUserUpsertFailure(t *testing.T) {
	f := newHandlerFixture(t, func(o *HandlerOptions) {
		o.Users = &fakeUsers{err: errors.New("db down")}
	})
	ctx := context.Background()
	err := f.h.HandleMessage(ctx, f.rt, p2pMessage("你好"))
	if err == nil {
		t.Fatal("expected an error when the user cannot be created")
	}
	texts := f.card.callsOf("send_text")
	if len(texts) != 1 || !strings.Contains(texts[0].Text, "无法识别") {
		t.Fatalf("reply = %+v", texts)
	}
	if len(f.runner.calls()) != 0 {
		t.Error("no turn may start without a user")
	}
}

func TestHandlerConversationCreateFailure(t *testing.T) {
	f := newHandlerFixture(t, nil)
	f.convs.createErr = errors.New("db is locked")
	ctx := context.Background()
	if err := f.h.HandleMessage(ctx, f.rt, p2pMessage("你好")); err == nil {
		t.Fatal("expected an error when the conversation cannot be created")
	}
	texts := f.card.callsOf("send_text")
	if len(texts) != 1 || !strings.Contains(texts[0].Text, "创建会话失败") {
		t.Fatalf("reply = %+v", texts)
	}
}

func TestHandlerCardFailureFallsBackAndAudits(t *testing.T) {
	f := newHandlerFixture(t, nil)
	f.card.createErr = errors.New("code=230099 permission denied: cardkit:card:write")
	f.runner.result = turn.Result{Text: "纯文本答案", State: turn.StateCompleted}
	ctx := context.Background()
	if err := f.h.HandleMessage(ctx, f.rt, p2pMessage("你好")); err != nil {
		t.Fatalf("HandleMessage: %v", err)
	}
	texts := f.card.callsOf("send_text")
	if len(texts) != 1 || !strings.Contains(texts[0].Text, "纯文本答案") {
		t.Fatalf("fallback text = %+v", texts)
	}
	if len(f.audit.actions(audit.ActionLarkCardError)) != 1 {
		t.Errorf("card errors = %d, want 1", len(f.audit.actions(audit.ActionLarkCardError)))
	}
	if len(f.audit.actions(audit.ActionLarkBotMessage)) != 1 {
		t.Error("the turn must still be audited")
	}
}

func TestHandlerAgentBindingOverridesAppDefault(t *testing.T) {
	f := newHandlerFixture(t, nil)
	if err := f.convs.SetBindingAgent(context.Background(), "la_1", "oc_p2p_1", "u_ou_user_1", "ag_2"); err != nil {
		t.Fatal(err)
	}
	if err := f.h.HandleMessage(context.Background(), f.rt, p2pMessage("写点什么")); err != nil {
		t.Fatal(err)
	}
	calls := f.runner.calls()
	if len(calls) != 1 || calls[0].AgentID != "ag_2" {
		t.Fatalf("runner inputs = %+v", calls)
	}
}

func TestHandlerFallsBackToDefaultAgentWhenAppDefaultMissing(t *testing.T) {
	f := newHandlerFixture(t, nil)
	f.rt.App.DefaultAgentID = "ag_missing"
	if err := f.h.HandleMessage(context.Background(), f.rt, p2pMessage("你好")); err != nil {
		t.Fatal(err)
	}
	calls := f.runner.calls()
	if len(calls) != 1 || calls[0].AgentID != "ag_1" {
		t.Fatalf("runner inputs = %+v", calls)
	}
}

func TestNewHandlerRequiresDependencies(t *testing.T) {
	cases := []struct {
		name string
		opts HandlerOptions
	}{
		{"users", HandlerOptions{Agents: &fakeAgents{}, Runner: &fakeRunner{}}},
		{"agents", HandlerOptions{Users: &fakeUsers{}, Runner: &fakeRunner{}}},
		{"runner", HandlerOptions{Users: &fakeUsers{}, Agents: &fakeAgents{}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := NewHandler(tc.opts); err == nil {
				t.Fatalf("missing %s must fail", tc.name)
			}
		})
	}
}
