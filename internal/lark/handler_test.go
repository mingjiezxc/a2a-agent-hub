package lark

import (
	"context"
	"errors"
	"fmt"
	"net/http"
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
			AgentIDsJSON:   `["ag_1","ag_2"]`,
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

func TestHandlerRunsPostMessage(t *testing.T) {
	f := newHandlerFixture(t, nil)
	ctx := context.Background()

	msg := parseTestEvent(t, `{
	  "schema": "2.0",
	  "header": {"event_id": "ev_handler_post", "event_type": "im.message.receive_v1", "app_id": "cli_1"},
	  "event": {
	    "sender": {"sender_id": {"open_id": "ou_user_1"}, "sender_type": "user"},
	    "message": {
	      "message_id": "om_handler_post",
	      "chat_id": "oc_p2p_1",
	      "chat_type": "p2p",
	      "message_type": "post",
	      "content": "{\"title\":\"\",\"content\":[[{\"tag\":\"text\",\"text\":\"根据 集群现状， 更新 与 精简  deploy | \"},{\"tag\":\"a\",\"href\":\"https://example.com/secrets\",\"text\":\"secrets\"},{\"tag\":\"text\",\"text\":\" 的 README.md\"}]]}"
	    }
	  }
	}`)
	if err := f.h.HandleMessage(ctx, f.rt, msg); err != nil {
		t.Fatalf("post message: %v", err)
	}
	calls := f.runner.calls()
	if len(calls) != 1 {
		t.Fatalf("runner calls = %d, want 1", len(calls))
	}
	want := "根据 集群现状， 更新 与 精简 deploy | secrets 的 README.md"
	if calls[0].Text != want || calls[0].Source != turn.SourceLark {
		t.Errorf("turn input = %+v", calls[0])
	}
	waitFor(t, time.Second, func() bool { return len(f.card.snapshot()) > 0 })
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
		assertCardReply(t, f, "help", "可用命令", "**A2A Agent Hub 助手**")
		if raw := lastCardMarkdown(t, f); !strings.Contains(raw, `"streaming_mode":false`) {
			t.Errorf("command card must not stream: %s", raw)
		}
	})

	t.Run("whoami", func(t *testing.T) {
		profiles := &fakeProfiles{name: "张三"}
		f := newHandlerFixture(t, func(o *HandlerOptions) { o.Profiles = profiles })
		msg := p2pMessage("/whoami")
		msg.SenderUnionID = "on_user_1"
		msg.SenderUserID = "uid_1"
		if err := f.h.HandleMessage(ctx, f.rt, msg); err != nil {
			t.Fatal(err)
		}
		assertCardReply(t, f, "whoami",
			"姓名：张三", "角色：成员", "Union ID：on_user_1", "User ID：uid_1",
			"Hub 用户 ID：u_ou_user_1")
		if raw := lastCardMarkdown(t, f); strings.Contains(raw, "Open ID") {
			t.Errorf("whoami must not show the open id as identity: %s", raw)
		}
	})

	t.Run("agents", func(t *testing.T) {
		f := newHandlerFixture(t, nil)
		if err := f.h.HandleMessage(ctx, f.rt, p2pMessage("/agents")); err != nil {
			t.Fatal(err)
		}
		assertCardReply(t, f, "agents", "Research Agent", "Writer Bot", "当前使用：Research Agent")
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
		assertCardReply(t, f, "switch", "已切换")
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
		assertCardReply(t, f, "not found", "未找到")
	})

	t.Run("agent without argument", func(t *testing.T) {
		f := newHandlerFixture(t, nil)
		if err := f.h.HandleMessage(ctx, f.rt, p2pMessage("/agent")); err != nil {
			t.Fatal(err)
		}
		assertCardReply(t, f, "usage", "用法")
	})

	t.Run("new archives all active conversations", func(t *testing.T) {
		f := newHandlerFixture(t, nil)
		f.convs.convs = []domain.Conversation{
			{ID: "cv_old_1", AgentID: "ag_1", LarkAppID: "la_1", LarkChatID: "oc_p2p_1", State: "active"},
			{ID: "cv_old_2", AgentID: "ag_2", LarkAppID: "la_1", LarkChatID: "oc_p2p_1", State: "active"},
			{ID: "cv_other_chat", AgentID: "ag_1", LarkAppID: "la_1", LarkChatID: "oc_other", State: "active"},
			{ID: "cv_archived", AgentID: "ag_1", LarkAppID: "la_1", LarkChatID: "oc_p2p_1", State: "archived"},
		}
		if err := f.h.HandleMessage(ctx, f.rt, p2pMessage("/new")); err != nil {
			t.Fatal(err)
		}
		got := strings.Join(f.convs.archived, ",")
		if got != "cv_old_1,cv_old_2" {
			t.Fatalf("archived = %q, want both active sessions of this chat only", got)
		}
		assertCardReply(t, f, "new", "已开始新对话")
	})

	t.Run("new with no conversation", func(t *testing.T) {
		f := newHandlerFixture(t, nil)
		if err := f.h.HandleMessage(ctx, f.rt, p2pMessage("/new")); err != nil {
			t.Fatal(err)
		}
		assertCardReply(t, f, "new (no conversation)", "已经是新对话")
	})

	t.Run("cancel without running turn", func(t *testing.T) {
		f := newHandlerFixture(t, nil)
		if err := f.h.HandleMessage(ctx, f.rt, p2pMessage("/cancel")); err != nil {
			t.Fatal(err)
		}
		assertCardReply(t, f, "cancel", "没有正在进行")
	})

	t.Run("unknown command", func(t *testing.T) {
		f := newHandlerFixture(t, nil)
		if err := f.h.HandleMessage(ctx, f.rt, p2pMessage("/wat")); err != nil {
			t.Fatal(err)
		}
		assertCardReply(t, f, "unknown", "未知命令")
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
	found := false
	for _, c := range f.card.callsOf("create") {
		if strings.Contains(c.Content, "已取消正在进行的回复") {
			found = true
		}
	}
	if !found {
		t.Errorf("cancel confirmation card missing: %+v", f.card.snapshot())
	}
	waitFor(t, time.Second, func() bool { return f.h.Running() == 0 })
}

// TestHandlerQueuesConsecutiveMessagesWithoutSupersede ensures a second message
// in the same chat starts its own turn instead of canceling the first: both
// turns run concurrently from the handler's perspective (the chat service
// serializes them), and /cancel cancels every active/queued turn.
func TestHandlerQueuesConsecutiveMessagesWithoutSupersede(t *testing.T) {
	f := newHandlerFixture(t, nil)
	gate := make(chan struct{})
	f.runner.mu.Lock()
	f.runner.gate = gate
	f.runner.mu.Unlock()

	ctx := context.Background()
	done1 := make(chan error, 1)
	done2 := make(chan error, 1)
	go func() { done1 <- f.h.HandleMessage(ctx, f.rt, f.msg("第一条")) }()
	waitFor(t, 2*time.Second, func() bool { return f.h.Running() == 1 })
	go func() { done2 <- f.h.HandleMessage(ctx, f.rt, f.msg("第二条")) }()
	waitFor(t, 2*time.Second, func() bool { return f.h.Running() == 2 })

	if len(f.runner.calls()) != 2 {
		t.Fatalf("both messages must enter the runner: %+v", f.runner.calls())
	}
	// Release the gate: both turns complete normally (neither was canceled).
	close(gate)
	for i, ch := range []chan error{done1, done2} {
		select {
		case err := <-ch:
			if err != nil {
				t.Fatalf("message %d failed: %v", i+1, err)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("message %d did not finish", i+1)
		}
	}
	if got := len(f.card.callsOf("create")); got < 2 {
		t.Fatalf("each message must get its own card, got %d create calls", got)
	}
}

func TestHandlerCancelStopsAllQueuedTurns(t *testing.T) {
	f := newHandlerFixture(t, nil)
	gate := make(chan struct{})
	f.runner.mu.Lock()
	f.runner.gate = gate
	f.runner.mu.Unlock()
	ctx := context.Background()
	done := make(chan error, 2)
	go func() { done <- f.h.HandleMessage(ctx, f.rt, f.msg("第一条")) }()
	waitFor(t, 2*time.Second, func() bool { return f.h.Running() == 1 })
	go func() { done <- f.h.HandleMessage(ctx, f.rt, f.msg("第二条")) }()
	waitFor(t, 2*time.Second, func() bool { return f.h.Running() == 2 })
	if err := f.h.HandleMessage(ctx, f.rt, f.msg("/cancel")); err != nil {
		t.Fatalf("/cancel: %v", err)
	}
	// Closing the gate must not resurrect canceled turns: runner saw ctx.Done.
	close(gate)
	for i := 0; i < 2; i++ {
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatalf("turn %d did not finish after /cancel", i+1)
		}
	}
	waitFor(t, 2*time.Second, func() bool { return f.h.Running() == 0 })
}

func TestHandlerNoAvailableAgentsConfigured(t *testing.T) {
	f := newHandlerFixture(t, func(o *HandlerOptions) {
		o.Agents = &fakeAgents{}
	})
	ctx := context.Background()
	if err := f.h.HandleMessage(ctx, f.rt, p2pMessage("你好")); err != nil {
		if !errors.Is(err, ErrNoAgentAccess) {
			t.Fatalf("err = %v, want ErrNoAgentAccess", err)
		}
	}
	if len(f.runner.calls()) != 0 {
		t.Error("no turn may start without an agent")
	}
	assertCardReply(t, f, "no agent", "你没有权限使用该飞书应用绑定的 Agent")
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
	assertCardReply(t, f, "user failure", "无法识别")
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
	assertCardReply(t, f, "conversation failure", "创建会话失败")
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

// TestHandlerDoesNotFallBackToGlobalDefaultAgent reverses the old behavior:
// an app default that no longer exists must not silently fall back to the hub
// default agent outside the app's bound set.
func TestHandlerDoesNotFallBackToGlobalDefaultAgent(t *testing.T) {
	f := newHandlerFixture(t, nil)
	f.rt.App.DefaultAgentID = "ag_missing"
	f.rt.App.AgentIDsJSON = `["ag_2"]`
	if err := f.h.HandleMessage(context.Background(), f.rt, p2pMessage("你好")); err != nil {
		t.Fatal(err)
	}
	calls := f.runner.calls()
	if len(calls) != 1 || calls[0].AgentID != "ag_2" {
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

// assertCardReply checks that exactly one interactive card was sent and that
// its JSON carries the expected Markdown.
func assertCardReply(t *testing.T, f *handlerFixture, label string, wants ...string) {
	t.Helper()
	if sends := f.card.callsOf("send_card"); len(sends) != 1 {
		t.Fatalf("%s: send_card calls = %+v", label, sends)
	}
	raw := lastCardMarkdown(t, f)
	for _, want := range wants {
		if !strings.Contains(raw, want) {
			t.Errorf("%s: card missing %q: %s", label, want, raw)
		}
	}
}

func lastCardMarkdown(t *testing.T, f *handlerFixture) string {
	t.Helper()
	creates := f.card.callsOf("create")
	if len(creates) == 0 {
		t.Fatal("no card was created")
	}
	return creates[len(creates)-1].Content
}

func TestHandlerCommandCardFallsBackToText(t *testing.T) {
	f := newHandlerFixture(t, nil)
	f.card.createErr = errors.New("code=230099 permission denied: cardkit:card:write")
	if err := f.h.HandleMessage(context.Background(), f.rt, p2pMessage("/help")); err != nil {
		t.Fatalf("HandleMessage: %v", err)
	}
	texts := f.card.callsOf("send_text")
	if len(texts) != 1 || !strings.Contains(texts[0].Text, "可用命令") {
		t.Fatalf("fallback text = %+v", texts)
	}
	if len(f.audit.actions(audit.ActionLarkCardError)) != 1 {
		t.Errorf("card errors = %d, want 1", len(f.audit.actions(audit.ActionLarkCardError)))
	}
}

func TestHandlerTurnRendersThoughtsInActivityPanel(t *testing.T) {
	f := newHandlerFixture(t, nil)
	f.runner.emit = func(ctx context.Context, sink turn.Sink) {
		if thoughtSink, ok := sink.(turn.ThoughtSink); ok {
			_ = thoughtSink.Thought(ctx, "内部推理：先取服务列表")
		}
		_ = sink.Status(ctx, turn.StateWorking, "正在查询")
		_ = sink.Tool(ctx, turn.ToolCall{Name: "list_services", Status: "ok", DurationMS: 30})
		_ = sink.Delta(ctx, "最终回复")
	}
	f.runner.result = turn.Result{Text: "最终回复", State: turn.StateCompleted}
	if err := f.h.HandleMessage(context.Background(), f.rt, p2pMessage("查一下服务")); err != nil {
		t.Fatalf("HandleMessage: %v", err)
	}
	var panels []cardCall
	for _, call := range f.card.callsOf("update_card_element") {
		if call.ElementID == CardElementActivity {
			panels = append(panels, call)
		}
	}
	if len(panels) != 1 {
		t.Fatalf("panel updates = %+v", panels)
	}
	for _, want := range []string{"内部推理：先取服务列表", "正在查询", "list_services", "工具 1 次"} {
		if !strings.Contains(panels[0].Content, want) {
			t.Errorf("activity panel missing %q: %s", want, panels[0].Content)
		}
	}
	var answer string
	for _, update := range f.card.callsOf("update_element") {
		if update.ElementID == CardElementAnswer {
			answer = update.Content
		}
	}
	if answer != "最终回复" {
		t.Errorf("answer = %q, want the final reply only", answer)
	}
	if strings.Contains(answer, "内部推理") {
		t.Error("reasoning leaked into the answer")
	}
}

// fakeAccess denies the listed agent ids (or whole users); everything else is
// allowed. It counts batched and per-agent checks so tests can assert the
// routing path stays batched.
type fakeAccess struct {
	mu        sync.Mutex
	deny      map[string]bool
	denyUs    map[string]bool
	err       error
	filterErr error
	checks    []string
	filters   int
	cans      int
}

func (f *fakeAccess) CanUseAgent(_ context.Context, userID, agentID string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cans++
	f.checks = append(f.checks, userID+":"+agentID)
	if f.err != nil {
		return false, f.err
	}
	if f.deny[agentID] || f.denyUs[userID] {
		return false, nil
	}
	return true, nil
}

func (f *fakeAccess) FilterAllowed(_ context.Context, userID string, agents []domain.Agent) ([]domain.Agent, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.filters++
	f.checks = append(f.checks, userID+":filter")
	if f.filterErr != nil {
		return nil, f.filterErr
	}
	if f.err != nil {
		return nil, f.err
	}
	out := make([]domain.Agent, 0, len(agents))
	for _, agent := range agents {
		if f.deny[agent.ID] || f.denyUs[userID] {
			continue
		}
		out = append(out, agent)
	}
	return out, nil
}

func (f *fakeAccess) calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.checks...)
}

func (f *fakeAccess) filterCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.filters
}

func (f *fakeAccess) canCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.cans
}

// countingAgents counts provider lookups while delegating to fakeAgents.
type countingAgents struct {
	*fakeAgents
	mu        sync.Mutex
	listCalls int
	getCalls  int
}

func (c *countingAgents) List(ctx context.Context) ([]domain.Agent, error) {
	c.mu.Lock()
	c.listCalls++
	c.mu.Unlock()
	return c.fakeAgents.List(ctx)
}

func (c *countingAgents) Get(ctx context.Context, id string) (domain.Agent, error) {
	c.mu.Lock()
	c.getCalls++
	c.mu.Unlock()
	return c.fakeAgents.Get(ctx, id)
}

func (c *countingAgents) counts() (list, get int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.listCalls, c.getCalls
}

func TestHandlerListsOnlyBoundAndAllowedAgents(t *testing.T) {
	threeAgents := func() *fakeAgents {
		return &fakeAgents{
			agents: []domain.Agent{
				testAgent("ag_1", "Research Agent"),
				testAgent("ag_2", "Writer Bot"),
				testAgent("ag_3", "Third Agent"),
			},
			def: "ag_1",
		}
	}
	ctx := context.Background()

	t.Run("bound set only", func(t *testing.T) {
		f := newHandlerFixture(t, func(o *HandlerOptions) { o.Agents = threeAgents() })
		if err := f.h.HandleMessage(ctx, f.rt, p2pMessage("/agents")); err != nil {
			t.Fatal(err)
		}
		raw := lastCardMarkdown(t, f)
		for _, want := range []string{"Research Agent", "Writer Bot", "当前使用：Research Agent"} {
			if !strings.Contains(raw, want) {
				t.Errorf("card missing %q: %s", want, raw)
			}
		}
		if strings.Contains(raw, "Third Agent") {
			t.Errorf("unbound agent must not be listed: %s", raw)
		}
	})

	t.Run("acl filtered", func(t *testing.T) {
		f := newHandlerFixture(t, func(o *HandlerOptions) {
			o.Agents = threeAgents()
			o.Access = &fakeAccess{deny: map[string]bool{"ag_2": true}}
		})
		if err := f.h.HandleMessage(ctx, f.rt, p2pMessage("/agents")); err != nil {
			t.Fatal(err)
		}
		raw := lastCardMarkdown(t, f)
		if !strings.Contains(raw, "Research Agent") {
			t.Errorf("allowed agent missing: %s", raw)
		}
		if strings.Contains(raw, "Writer Bot") {
			t.Errorf("denied agent must not be listed: %s", raw)
		}
		if !strings.Contains(raw, "当前使用：Research Agent") {
			t.Errorf("default allowed agent must be marked current: %s", raw)
		}
	})
}

func TestHandlerAgentSwitchOnlyWithinAvailableSet(t *testing.T) {
	ctx := context.Background()
	f := newHandlerFixture(t, func(o *HandlerOptions) {
		o.Agents = &fakeAgents{
			agents: []domain.Agent{
				testAgent("ag_1", "Research Agent"),
				testAgent("ag_2", "Writer Bot"),
				testAgent("ag_3", "Third Agent"),
			},
			def: "ag_1",
		}
	})

	// ag_3 exists but is not bound to this app.
	if err := f.h.HandleMessage(ctx, f.rt, p2pMessage("/agent Third Agent")); err != nil {
		t.Fatal(err)
	}
	assertCardReply(t, f, "unbound switch", "未找到 Agent")
	if _, err := f.convs.GetBinding(ctx, "la_1", "oc_p2p_1"); err == nil {
		t.Fatal("switching to an unbound agent must not store a binding")
	}

	// A denied agent is treated as unavailable even when bound.
	f2 := newHandlerFixture(t, func(o *HandlerOptions) {
		o.Access = &fakeAccess{deny: map[string]bool{"ag_2": true}}
	})
	if err := f2.h.HandleMessage(ctx, f2.rt, p2pMessage("/agent writer bot")); err != nil {
		t.Fatal(err)
	}
	assertCardReply(t, f2, "denied switch", "未找到 Agent")
	if _, err := f2.convs.GetBinding(ctx, "la_1", "oc_p2p_1"); err == nil {
		t.Fatal("switching to a denied agent must not store a binding")
	}

	// A bound and allowed agent switches normally.
	f3 := newHandlerFixture(t, nil)
	if err := f3.h.HandleMessage(ctx, f3.rt, p2pMessage("/agent writer bot")); err != nil {
		t.Fatal(err)
	}
	binding, err := f3.convs.GetBinding(ctx, "la_1", "oc_p2p_1")
	if err != nil || binding.AgentID != "ag_2" {
		t.Fatalf("binding = %+v err=%v", binding, err)
	}
	assertCardReply(t, f3, "allowed switch", "已切换")
}

func TestHandlerUnboundAppDoesNotRun(t *testing.T) {
	f := newHandlerFixture(t, nil)
	f.rt.App.AgentIDsJSON = "[]"
	f.rt.App.DefaultAgentID = ""

	err := f.h.HandleMessage(context.Background(), f.rt, p2pMessage("你好"))
	if !errors.Is(err, ErrNoBoundAgent) {
		t.Fatalf("err = %v, want ErrNoBoundAgent", err)
	}
	if len(f.runner.calls()) != 0 {
		t.Error("an unbound app must not start a turn")
	}
	assertCardReply(t, f, "unbound", "该飞书应用尚未绑定 Agent")
}

func TestHandlerAccessDeniedDoesNotRun(t *testing.T) {
	access := &fakeAccess{deny: map[string]bool{"ag_1": true, "ag_2": true}}
	f := newHandlerFixture(t, func(o *HandlerOptions) { o.Access = access })
	ctx := context.Background()

	err := f.h.HandleMessage(ctx, f.rt, p2pMessage("你好"))
	if !errors.Is(err, ErrNoAgentAccess) {
		t.Fatalf("err = %v, want ErrNoAgentAccess", err)
	}
	if len(f.runner.calls()) != 0 {
		t.Error("a denied user must not start a turn")
	}
	// The ACL is evaluated for the just-in-time provisioned hub user.
	for _, check := range access.calls() {
		if !strings.HasPrefix(check, "u_ou_user_1:") {
			t.Errorf("ACL check used the wrong user: %s", check)
		}
	}
	if len(access.calls()) == 0 {
		t.Error("ACL was not consulted")
	}
	assertCardReply(t, f, "denied", "你没有权限使用该飞书应用绑定的 Agent")

	// /agents explains the denial instead of leaking an empty list.
	if err := f.h.HandleMessage(ctx, f.rt, f.msg("/agents")); err != nil {
		t.Fatal(err)
	}
	if raw := lastCardMarkdown(t, f); !strings.Contains(raw, "你没有权限使用该飞书应用绑定的 Agent") {
		t.Errorf("agents card = %s", raw)
	}
}

func TestHandlerDefaultAgentDeniedUsesAllowedAgent(t *testing.T) {
	f := newHandlerFixture(t, func(o *HandlerOptions) {
		// The app default (ag_1) is denied; ag_2 is still allowed.
		o.Access = &fakeAccess{deny: map[string]bool{"ag_1": true}}
	})
	if err := f.h.HandleMessage(context.Background(), f.rt, p2pMessage("你好")); err != nil {
		t.Fatal(err)
	}
	calls := f.runner.calls()
	if len(calls) != 1 || calls[0].AgentID != "ag_2" {
		t.Fatalf("runner inputs = %+v", calls)
	}
}

func TestHandlerPerChatBindingFallsBack(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name  string
		setup func(f *handlerFixture)
	}{
		{
			name: "agent removed",
			setup: func(f *handlerFixture) {
				f.agents.mu.Lock()
				kept := f.agents.agents[:0]
				for _, a := range f.agents.agents {
					if a.ID != "ag_2" {
						kept = append(kept, a)
					}
				}
				f.agents.agents = kept
				f.agents.mu.Unlock()
			},
		},
		{
			name: "agent no longer bound",
			setup: func(f *handlerFixture) {
				f.rt.App.AgentIDsJSON = `["ag_1"]`
			},
		},
		{
			name: "agent denied",
			setup: func(f *handlerFixture) {
				f.h.opts.Access = &fakeAccess{deny: map[string]bool{"ag_2": true}}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newHandlerFixture(t, nil)
			if err := f.convs.SetBindingAgent(ctx, "la_1", "oc_p2p_1", "u_ou_user_1", "ag_2"); err != nil {
				t.Fatal(err)
			}
			tc.setup(f)
			if err := f.h.HandleMessage(ctx, f.rt, p2pMessage("你好")); err != nil {
				t.Fatal(err)
			}
			calls := f.runner.calls()
			if len(calls) != 1 || calls[0].AgentID != "ag_1" {
				t.Fatalf("runner inputs = %+v", calls)
			}
		})
	}
}

func TestHandlerBatchesAgentAccessChecks(t *testing.T) {
	ctx := context.Background()
	agents := &countingAgents{fakeAgents: &fakeAgents{
		agents: []domain.Agent{
			testAgent("ag_1", "Research Agent"),
			testAgent("ag_2", "Writer Bot"),
			testAgent("ag_3", "Third Agent"),
		},
		def: "ag_1",
	}}
	access := &fakeAccess{deny: map[string]bool{"ag_2": true}}
	f := newHandlerFixture(t, func(o *HandlerOptions) {
		o.Agents = agents
		o.Access = access
	})

	if err := f.h.HandleMessage(ctx, f.rt, f.msg("你好")); err != nil {
		t.Fatal(err)
	}
	if list, get := agents.counts(); list != 1 || get != 0 {
		t.Errorf("agent lookups = list %d get %d, want 1/0 (batched)", list, get)
	}
	if got := access.filterCalls(); got != 1 {
		t.Errorf("FilterAllowed calls = %d, want 1", got)
	}
	if got := access.canCalls(); got != 0 {
		t.Errorf("CanUseAgent calls = %d, want 0 (batched)", got)
	}
	calls := f.runner.calls()
	if len(calls) != 1 || calls[0].AgentID != "ag_1" {
		t.Fatalf("runner inputs = %+v", calls)
	}

	// The /agents command takes the same batched path.
	if err := f.h.HandleMessage(ctx, f.rt, f.msg("/agents")); err != nil {
		t.Fatal(err)
	}
	if list, get := agents.counts(); list != 2 || get != 0 {
		t.Errorf("agent lookups after /agents = list %d get %d, want 2/0", list, get)
	}
	if got := access.filterCalls(); got != 2 {
		t.Errorf("FilterAllowed calls after /agents = %d, want 2", got)
	}
	if got := access.canCalls(); got != 0 {
		t.Errorf("CanUseAgent calls after /agents = %d, want 0", got)
	}
}

func TestHandlerFilterAllowedErrorFailsClosed(t *testing.T) {
	ctx := context.Background()
	access := &fakeAccess{filterErr: errors.New("acl db down")}
	f := newHandlerFixture(t, func(o *HandlerOptions) { o.Access = access })

	err := f.h.HandleMessage(ctx, f.rt, p2pMessage("你好"))
	if !errors.Is(err, ErrNoAgentAccess) {
		t.Fatalf("err = %v, want ErrNoAgentAccess", err)
	}
	if len(f.runner.calls()) != 0 {
		t.Error("a failed ACL lookup must not route the message")
	}
	assertCardReply(t, f, "acl error", "你没有权限使用该飞书应用绑定的 Agent")

	if err := f.h.HandleMessage(ctx, f.rt, f.msg("/agents")); err != nil {
		t.Fatal(err)
	}
	if raw := lastCardMarkdown(t, f); !strings.Contains(raw, "你没有权限使用该飞书应用绑定的 Agent") {
		t.Errorf("agents card = %s", raw)
	}
}

func TestHandlerPreservesBindingOrderAfterFilter(t *testing.T) {
	ctx := context.Background()
	inner := &fakeAgents{
		agents: []domain.Agent{
			testAgent("ag_1", "Research Agent"),
			testAgent("ag_2", "Writer Bot"),
		},
		def: "ag_1",
	}
	// Binding order differs from the agent table order; listing must follow
	// the binding order.
	f := newHandlerFixture(t, func(o *HandlerOptions) {
		o.Agents = inner
		o.Access = &fakeAccess{}
	})
	f.rt.App.AgentIDsJSON = `["ag_2","ag_1"]`
	if err := f.h.HandleMessage(ctx, f.rt, p2pMessage("/agents")); err != nil {
		t.Fatal(err)
	}
	raw := lastCardMarkdown(t, f)
	iWriter := strings.Index(raw, `"agent_id":"ag_2"`)
	iResearch := strings.Index(raw, `"agent_id":"ag_1"`)
	if iWriter < 0 || iResearch < 0 || iWriter > iResearch {
		t.Fatalf("agents must follow binding order: %s", raw)
	}
	if !strings.Contains(raw, "当前使用：Research Agent") {
		t.Errorf("default marker = %s", raw)
	}

	// Denying the default keeps the binding order of what remains and moves
	// the current marker to the first allowed agent.
	f2 := newHandlerFixture(t, func(o *HandlerOptions) {
		o.Agents = inner
		o.Access = &fakeAccess{deny: map[string]bool{"ag_1": true}}
	})
	f2.rt.App.AgentIDsJSON = `["ag_2","ag_1"]`
	if err := f2.h.HandleMessage(ctx, f2.rt, p2pMessage("/agents")); err != nil {
		t.Fatal(err)
	}
	raw = lastCardMarkdown(t, f2)
	if strings.Contains(raw, "Research Agent") {
		t.Errorf("denied default must not be listed: %s", raw)
	}
	if !strings.Contains(raw, "当前使用：Writer Bot") {
		t.Errorf("first allowed agent must be current: %s", raw)
	}
}

// fakeProfiles returns one configured name and records every resolution so
// tests can prove the per-identity attempt happens exactly once.
type fakeProfiles struct {
	mu    sync.Mutex
	name  string
	err   error
	calls []InboundMessage
}

func (f *fakeProfiles) Resolve(_ context.Context, _ *AppRuntime, msg InboundMessage) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, msg)
	if f.err != nil {
		return "", f.err
	}
	return f.name, nil
}

func (f *fakeProfiles) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

// set changes the configured outcome for later resolutions.
func (f *fakeProfiles) set(name string, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.name = name
	f.err = err
}

func (f *fakeProfiles) recorded() []InboundMessage {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]InboundMessage(nil), f.calls...)
}

func TestHandlerPassesLarkIdentitiesAndResolvesNameOnce(t *testing.T) {
	ctx := context.Background()
	profiles := &fakeProfiles{name: "张三"}
	f := newHandlerFixture(t, func(o *HandlerOptions) { o.Profiles = profiles })

	first := p2pMessage("你好")
	first.SenderUnionID = "on_user_1"
	first.SenderUserID = "uid_1"
	if err := f.h.HandleMessage(ctx, f.rt, first); err != nil {
		t.Fatal(err)
	}

	upserts := f.users.upserts()
	if len(upserts) < 2 {
		t.Fatalf("upserts = %+v, want a fallback upsert then a name upsert", upserts)
	}
	if upserts[0].OpenID != "ou_user_1" || upserts[0].UnionID != "on_user_1" || upserts[0].UserID != "uid_1" {
		t.Errorf("first upsert identities = %+v", upserts[0])
	}
	if upserts[1].Name != "张三" {
		t.Errorf("name upsert = %+v", upserts[1])
	}
	if upserts[1].OpenID != "ou_user_1" || upserts[1].UnionID != "on_user_1" || upserts[1].UserID != "uid_1" {
		t.Errorf("name upsert must repeat the identities: %+v", upserts[1])
	}
	recorded := profiles.recorded()
	if len(recorded) != 1 || recorded[0].SenderUnionID != "on_user_1" || recorded[0].SenderUserID != "uid_1" {
		t.Errorf("profile calls = %+v", recorded)
	}
	if stored, ok := f.users.stored("on_user_1"); !ok || stored.Name != "张三" {
		t.Errorf("stored user = %+v ok=%v", stored, ok)
	}

	// A second message from the same identity does not resolve again.
	second := f.msg("再问一句")
	second.SenderUnionID = "on_user_1"
	second.SenderUserID = "uid_1"
	if err := f.h.HandleMessage(ctx, f.rt, second); err != nil {
		t.Fatal(err)
	}
	if got := profiles.count(); got != 1 {
		t.Errorf("profile resolutions = %d, want 1 per identity and process", got)
	}
	named := 0
	for _, u := range f.users.upserts() {
		if u.Name == "张三" {
			named++
		}
	}
	if named != 1 {
		t.Errorf("named upserts = %d, want 1 (the resolved name is reused)", named)
	}
}

func TestHandlerProfileResolutionFailureDoesNotBlock(t *testing.T) {
	ctx := context.Background()
	profiles := &fakeProfiles{err: errors.New("contact api unavailable")}
	f := newHandlerFixture(t, func(o *HandlerOptions) { o.Profiles = profiles })

	if err := f.h.HandleMessage(ctx, f.rt, p2pMessage("你好")); err != nil {
		t.Fatalf("profile failure must not break the message: %v", err)
	}
	if got := len(f.runner.calls()); got != 1 {
		t.Fatalf("runner calls = %d, want 1", got)
	}
	if got := profiles.count(); got != 1 {
		t.Errorf("profile resolutions = %d, want 1", got)
	}

	// The failed identity is not retried on the next message.
	if err := f.h.HandleMessage(ctx, f.rt, f.msg("再试一次")); err != nil {
		t.Fatal(err)
	}
	if got := profiles.count(); got != 1 {
		t.Errorf("profile resolutions after retry = %d, want 1", got)
	}
}

func TestHandlerSkipsProfileForNamedUser(t *testing.T) {
	profiles := &fakeProfiles{name: "不应调用"}
	f := newHandlerFixture(t, func(o *HandlerOptions) { o.Profiles = profiles })
	f.users.users = map[string]domain.User{
		"ou_user_1": {
			ID: "u_named", LarkOpenID: "ou_user_1", Name: "已有姓名",
			Role: domain.RoleMember, Source: domain.SourceLark, Status: "active",
		},
	}
	if err := f.h.HandleMessage(context.Background(), f.rt, p2pMessage("你好")); err != nil {
		t.Fatal(err)
	}
	if got := profiles.count(); got != 0 {
		t.Errorf("profile resolutions = %d, want 0 for a named user", got)
	}
}

func TestDefaultProfileResolver(t *testing.T) {
	ctx := context.Background()
	t.Run("prefers union id", func(t *testing.T) {
		srv := newContactFakeServer(t, func(w http.ResponseWriter, r *http.Request) {
			writeJSONBody(w, map[string]any{"code": 0, "msg": "ok", "data": map[string]any{"user": map[string]any{
				"name": "张三", "union_id": "on_1",
			}}})
		})
		client, err := newSDKClient("cli_test", "test-secret", srv.URL, 0)
		if err != nil {
			t.Fatal(err)
		}
		rt := &AppRuntime{Client: client}
		name, err := defaultProfileResolver{}.Resolve(ctx, rt, InboundMessage{
			SenderOpenID: "ou_1", SenderUnionID: "on_1",
		})
		if err != nil || name != "张三" {
			t.Fatalf("name = %q err = %v", name, err)
		}
		calls := srv.recorded()
		if len(calls) != 1 || calls[0].userIDTyp != "union_id" || !strings.Contains(calls[0].path, "on_1") {
			t.Errorf("calls = %+v", calls)
		}
	})

	t.Run("falls back to open id", func(t *testing.T) {
		srv := newContactFakeServer(t, func(w http.ResponseWriter, r *http.Request) {
			if strings.Contains(r.URL.Path, "on_1") {
				writeJSONBody(w, map[string]any{"code": 41050, "msg": "no user authority"})
				return
			}
			writeJSONBody(w, map[string]any{"code": 0, "msg": "ok", "data": map[string]any{"user": map[string]any{
				"name": "李四", "open_id": "ou_1",
			}}})
		})
		client, err := newSDKClient("cli_test", "test-secret", srv.URL, 0)
		if err != nil {
			t.Fatal(err)
		}
		rt := &AppRuntime{Client: client}
		name, err := defaultProfileResolver{}.Resolve(ctx, rt, InboundMessage{
			SenderOpenID: "ou_1", SenderUnionID: "on_1",
		})
		if err != nil || name != "李四" {
			t.Fatalf("name = %q err = %v", name, err)
		}
		calls := srv.recorded()
		if len(calls) != 2 || calls[0].userIDTyp != "union_id" || calls[1].userIDTyp != "open_id" {
			t.Errorf("calls = %+v, want union then open", calls)
		}
	})

	t.Run("no client", func(t *testing.T) {
		if _, err := (defaultProfileResolver{}).Resolve(ctx, &AppRuntime{}, p2pMessage("你好")); err == nil {
			t.Fatal("a nil client must return an error")
		}
	})
}

// failingNameWriter delegates to the shared fake users but can fail the
// name-persisting upsert for a number of calls, modelling a transient DB error.
type failingNameWriter struct {
	*fakeUsers
	mu        sync.Mutex
	failNames int
	attempts  []userUpsert
}

func (f *failingNameWriter) UpsertBotUser(ctx context.Context, openID, unionID, userID, name string) (domain.User, error) {
	f.mu.Lock()
	f.attempts = append(f.attempts, userUpsert{OpenID: openID, UnionID: unionID, UserID: userID, Name: name})
	fail := name != "" && f.failNames > 0
	if fail {
		f.failNames--
	}
	f.mu.Unlock()
	if fail {
		return domain.User{}, errors.New("db write failed")
	}
	return f.fakeUsers.UpsertBotUser(ctx, openID, unionID, userID, name)
}

func (f *failingNameWriter) recorded() []userUpsert {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]userUpsert(nil), f.attempts...)
}

func TestHandlerResolvesProfilePerApp(t *testing.T) {
	ctx := context.Background()
	// App A has no contact permission; the failure must not stop app B from
	// resolving the same sender later.
	profiles := &fakeProfiles{err: errors.New("no contact scope")}
	f := newHandlerFixture(t, func(o *HandlerOptions) { o.Profiles = profiles })

	if err := f.h.HandleMessage(ctx, f.rt, p2pMessage("你好")); err != nil {
		t.Fatal(err)
	}
	if got := profiles.count(); got != 1 {
		t.Fatalf("profile calls after app A = %d, want 1", got)
	}

	rtB := &AppRuntime{App: f.rt.App, Cards: f.rt.Cards}
	rtB.App.ID = "la_2"
	rtB.App.AppID = "cli_2"
	profiles.set("张三", nil)
	if err := f.h.HandleMessage(ctx, rtB, f.msg("你好")); err != nil {
		t.Fatal(err)
	}
	if got := profiles.count(); got != 2 {
		t.Fatalf("profile calls = %d, want one attempt per app", got)
	}
	recorded := profiles.recorded()
	if recorded[1].SenderOpenID != "ou_user_1" {
		t.Errorf("second resolution sender = %+v", recorded[1])
	}
	if stored, ok := f.users.stored("ou_user_1"); !ok || stored.Name != "张三" {
		t.Errorf("stored user = %+v ok=%v", stored, ok)
	}
}

func TestHandlerRetriesNamePersistAfterFailure(t *testing.T) {
	ctx := context.Background()
	profiles := &fakeProfiles{name: "张三"}
	writers := &failingNameWriter{fakeUsers: &fakeUsers{}, failNames: 1}
	f := newHandlerFixture(t, func(o *HandlerOptions) {
		o.Profiles = profiles
		o.Users = writers
	})

	if err := f.h.HandleMessage(ctx, f.rt, p2pMessage("你好")); err != nil {
		t.Fatalf("a failed name write must not break the message: %v", err)
	}
	if got := profiles.count(); got != 1 {
		t.Fatalf("profile calls = %d, want 1", got)
	}
	if got := len(f.runner.calls()); got != 1 {
		t.Fatalf("runner calls = %d, want 1", got)
	}
	if stored, ok := writers.stored("ou_user_1"); ok && stored.Name == "张三" {
		t.Fatalf("the failed write must not persist the name: %+v", stored)
	}

	// The next message retries the persistence, without re-resolving is not
	// required: the identity attempt was rolled back so it resolves again.
	if err := f.h.HandleMessage(ctx, f.rt, f.msg("再试一次")); err != nil {
		t.Fatal(err)
	}
	if got := profiles.count(); got != 2 {
		t.Errorf("profile calls after retry = %d, want 2", got)
	}
	if stored, ok := writers.stored("ou_user_1"); !ok || stored.Name != "张三" {
		t.Errorf("stored user after retry = %+v ok=%v", stored, ok)
	}
}
