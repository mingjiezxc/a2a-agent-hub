package lark

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
)

func TestBuildSessionPicker(t *testing.T) {
	raw, err := BuildSessionPicker(SessionPickerSpec{
		Conversations: []domain.Conversation{
			{ID: "cv_current", Title: "当前会话", State: "active", UpdatedAt: domain.Now()},
			{ID: "cv_old", Title: "旧会话", State: "archived"},
			{ID: "cv_other", Title: "另一个会话", State: "active"},
		},
		CurrentID: "cv_current",
		AgentName: "Research Agent",
	})
	if err != nil {
		t.Fatalf("BuildSessionPicker: %v", err)
	}
	var doc struct {
		Schema string `json:"schema"`
		Header struct {
			Title struct {
				Content string `json:"content"`
			} `json:"title"`
			Subtitle struct {
				Content string `json:"content"`
			} `json:"subtitle"`
		} `json:"header"`
		Body struct {
			Elements []map[string]any `json:"elements"`
		} `json:"body"`
	}
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatalf("decode card: %v\n%s", err, raw)
	}
	if doc.Schema != "2.0" || doc.Header.Title.Content != "切换 Session" ||
		doc.Header.Subtitle.Content != "当前 Agent：Research Agent" {
		t.Fatalf("card header = %+v", doc)
	}

	var containers []map[string]any
	for _, element := range doc.Body.Elements {
		if element["tag"] == "interactive_container" {
			containers = append(containers, element)
		}
	}
	if len(containers) != 3 {
		t.Fatalf("session container count = %d; card=%s", len(containers), raw)
	}

	first := containers[0]
	if first["border_color"] != "blue" {
		t.Errorf("current session container style = %+v", first)
	}
	firstValue := firstBehaviorValue(t, first)
	if firstValue["action"] != CardActionSwitchSession || firstValue["session_id"] != "cv_current" {
		t.Errorf("current container callback value = %+v", firstValue)
	}
	firstButtons := collectCardElements([]any{first}, "button")
	if len(firstButtons) != 1 || firstButtons[0]["type"] != "primary" {
		t.Fatalf("current button = %+v", firstButtons)
	}
	firstText, _ := firstButtons[0]["text"].(map[string]any)
	if firstText["content"] != "✓ 当前" {
		t.Errorf("current button text = %v", firstText["content"])
	}
	firstMarkdown := joinCardMarkdown(collectCardElements([]any{first}, "markdown"))
	for _, want := range []string{"**当前会话**", "当前", "活跃中"} {
		if !strings.Contains(firstMarkdown, want) {
			t.Errorf("current session markdown missing %q: %s", want, firstMarkdown)
		}
	}

	second := containers[1]
	if second["border_color"] != "grey" {
		t.Errorf("other session container style = %+v", second)
	}
	secondValue := firstBehaviorValue(t, second)
	if secondValue["action"] != CardActionSwitchSession || secondValue["session_id"] != "cv_old" {
		t.Errorf("other container callback value = %+v", secondValue)
	}
	secondMarkdown := joinCardMarkdown(collectCardElements([]any{second}, "markdown"))
	if !strings.Contains(secondMarkdown, "已归档") {
		t.Errorf("archived session must show state: %s", secondMarkdown)
	}
}

func TestBuildSessionPickerShowsLiveTurnStates(t *testing.T) {
	raw, err := BuildSessionPicker(SessionPickerSpec{
		Conversations: []domain.Conversation{
			{ID: "cv_running", Title: "运行中的旧会话", State: "archived", RunningTurn: true},
			{ID: "cv_queued", Title: "排队中的旧会话", State: "archived", QueuedTurnCount: 2},
			{ID: "cv_archived", Title: "已归档会话", State: "archived"},
			{ID: "cv_active", Title: "当前空闲会话", State: "active"},
		},
		CurrentID: "cv_active",
	})
	if err != nil {
		t.Fatalf("BuildSessionPicker: %v", err)
	}
	var doc struct {
		Body struct {
			Elements []map[string]any `json:"elements"`
		} `json:"body"`
	}
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatalf("decode card: %v\n%s", err, raw)
	}
	markdownByID := make(map[string]string)
	for _, element := range doc.Body.Elements {
		if element["tag"] != "interactive_container" {
			continue
		}
		value := firstBehaviorValue(t, element)
		id, _ := value["session_id"].(string)
		markdownByID[id] = joinCardMarkdown(collectCardElements([]any{element}, "markdown"))
	}
	cases := []struct {
		id      string
		want    string
		notWant []string
	}{
		{id: "cv_running", want: "生成中", notWant: []string{"已归档", "活跃中"}},
		{id: "cv_queued", want: "排队中", notWant: []string{"已归档"}},
		{id: "cv_archived", want: "已归档"},
		{id: "cv_active", want: "活跃中", notWant: []string{"已归档"}},
	}
	for _, tc := range cases {
		markdown, ok := markdownByID[tc.id]
		if !ok {
			t.Fatalf("session card %s missing from card: %s", tc.id, raw)
		}
		if !strings.Contains(markdown, tc.want) {
			t.Errorf("session %s status missing %q: %s", tc.id, tc.want, markdown)
		}
		for _, bad := range tc.notWant {
			if strings.Contains(markdown, bad) {
				t.Errorf("session %s must not show %q: %s", tc.id, bad, markdown)
			}
		}
	}
}

func TestBuildSessionPickerLimitsToTen(t *testing.T) {
	convs := make([]domain.Conversation, 12)
	for i := range convs {
		convs[i] = domain.Conversation{ID: "cv_" + string(rune('a'+i)), Title: "会话", State: "active"}
	}
	raw, err := BuildSessionPicker(SessionPickerSpec{
		Conversations: convs,
		CurrentID:     convs[11].ID,
		AgentName:     "Research Agent",
	})
	if err != nil {
		t.Fatalf("BuildSessionPicker: %v", err)
	}
	var doc struct {
		Body struct {
			Elements []map[string]any `json:"elements"`
		} `json:"body"`
	}
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatal(err)
	}
	containers := 0
	for _, element := range doc.Body.Elements {
		if element["tag"] == "interactive_container" {
			containers++
		}
	}
	if containers != maxPickerSessions {
		t.Fatalf("containers = %d, want %d", containers, maxPickerSessions)
	}
	markdown := joinCardMarkdown(collectCardElements(toAnySlice(doc.Body.Elements), "markdown"))
	if !strings.Contains(markdown, "另有 2 条会话未显示") {
		t.Errorf("omitted hint missing: %s", markdown)
	}
	// The current session must survive the cap.
	if !strings.Contains(raw, convs[11].ID) {
		t.Errorf("current session dropped from capped card: %s", raw)
	}
}

func TestBuildSessionPickerEscapesTitle(t *testing.T) {
	raw, err := BuildSessionPicker(SessionPickerSpec{
		Conversations: []domain.Conversation{{
			ID: "cv_1", Title: "<at id=all></at> *标题* [点击](https://evil.example)", State: "active",
		}},
		CurrentID: "cv_1",
	})
	if err != nil {
		t.Fatalf("BuildSessionPicker: %v", err)
	}
	var doc struct {
		Body struct {
			Elements []map[string]any `json:"elements"`
		} `json:"body"`
	}
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatal(err)
	}
	markdown := joinCardMarkdown(collectCardElements(toAnySlice(doc.Body.Elements), "markdown"))
	for _, rawMarkup := range []string{"<at", "](https://evil.example)", "*标题*"} {
		if strings.Contains(markdown, rawMarkup) {
			t.Fatalf("session title markup %q leaked into card: %s", rawMarkup, markdown)
		}
	}
	if !strings.Contains(markdown, "&#60;at id=all&#62;") || !strings.Contains(markdown, "&#42;标题&#42;") {
		t.Errorf("escaped title missing: %s", markdown)
	}
}

func sessionFixture(t *testing.T) *handlerFixture {
	t.Helper()
	f := newHandlerFixture(t, nil)
	f.convs.convs = []domain.Conversation{
		{ID: "cv_current", UserID: "u_ou_user_1", AgentID: "ag_1", Title: "当前会话", Source: domain.SourceLark,
			LarkAppID: "la_1", LarkChatID: "oc_p2p_1", ContextID: "ctx_new", State: "active", UpdatedAt: domain.Now()},
		{ID: "cv_old", UserID: "u_ou_user_1", AgentID: "ag_1", Title: "写诗对话", Source: domain.SourceLark,
			LarkAppID: "la_1", LarkChatID: "oc_p2p_1", ContextID: "ctx_old", State: "archived"},
		{ID: "cv_other_agent", UserID: "u_ou_user_1", AgentID: "ag_2", Title: "另一个 Agent", Source: domain.SourceLark,
			LarkAppID: "la_1", LarkChatID: "oc_p2p_1", State: "active"},
		{ID: "cv_other_chat", UserID: "u_ou_user_1", AgentID: "ag_1", Title: "别的群", Source: domain.SourceLark,
			LarkAppID: "la_1", LarkChatID: "oc_other", State: "active"},
	}
	return f
}

func TestHandlerSessionsCommand(t *testing.T) {
	ctx := context.Background()
	f := sessionFixture(t)
	if err := f.h.HandleMessage(ctx, f.rt, p2pMessage("/sessions")); err != nil {
		t.Fatal(err)
	}
	if len(f.runner.calls()) != 0 {
		t.Fatal("/sessions must not start a turn")
	}
	raw := lastCardMarkdown(t, f)
	for _, want := range []string{"当前会话", "写诗对话", "切换 Session"} {
		if !strings.Contains(raw, want) {
			t.Errorf("sessions card missing %q: %s", want, raw)
		}
	}
	for _, unwanted := range []string{"别的群", "另一个 Agent"} {
		if strings.Contains(raw, unwanted) {
			t.Errorf("sessions card must not list %q (other chat/agent): %s", unwanted, raw)
		}
	}
}

func TestHandlerSessionsCommandFallsBackToText(t *testing.T) {
	f := sessionFixture(t)
	f.card.createErr = errors.New("card create failed")
	if err := f.h.HandleMessage(context.Background(), f.rt, p2pMessage("/sessions")); err != nil {
		t.Fatalf("HandleMessage: %v", err)
	}
	texts := f.card.callsOf("send_text")
	if len(texts) != 1 || !strings.Contains(texts[0].Text, "写诗对话") {
		t.Fatalf("fallback text = %+v", texts)
	}
}

func TestHandlerSessionCommand(t *testing.T) {
	ctx := context.Background()

	t.Run("switch by id reuses old context", func(t *testing.T) {
		f := sessionFixture(t)
		if err := f.h.HandleMessage(ctx, f.rt, p2pMessage("/session cv_old")); err != nil {
			t.Fatal(err)
		}
		assertCardReply(t, f, "switch session", "已切换到 Session")
		if len(f.convs.switches) != 1 || f.convs.switches[0] != "cv_old" {
			t.Fatalf("switches = %+v", f.convs.switches)
		}
		if err := f.h.HandleMessage(ctx, f.rt, f.msg("继续写诗")); err != nil {
			t.Fatal(err)
		}
		calls := f.runner.calls()
		if len(calls) != 1 {
			t.Fatalf("runner calls = %d", len(calls))
		}
		if calls[0].ConversationID != "cv_old" || calls[0].ContextID != "ctx_old" {
			t.Errorf("turn = %+v, want cv_old/ctx_old", calls[0])
		}
		if len(f.convs.created) != 0 {
			t.Errorf("switch must reuse the old session, not create a new one: %+v", f.convs.created)
		}
	})

	t.Run("switch by title prefix", func(t *testing.T) {
		f := sessionFixture(t)
		if err := f.h.HandleMessage(ctx, f.rt, p2pMessage("/session 写诗")); err != nil {
			t.Fatal(err)
		}
		assertCardReply(t, f, "switch by title", "已切换到 Session")
		if len(f.convs.switches) != 1 || f.convs.switches[0] != "cv_old" {
			t.Fatalf("switches = %+v", f.convs.switches)
		}
	})

	t.Run("without argument", func(t *testing.T) {
		f := sessionFixture(t)
		if err := f.h.HandleMessage(ctx, f.rt, p2pMessage("/session")); err != nil {
			t.Fatal(err)
		}
		assertCardReply(t, f, "usage", "用法")
	})

	t.Run("not found", func(t *testing.T) {
		f := sessionFixture(t)
		if err := f.h.HandleMessage(ctx, f.rt, p2pMessage("/session cv_missing")); err != nil {
			t.Fatal(err)
		}
		assertCardReply(t, f, "not found", "未找到")
		if len(f.convs.switches) != 0 {
			t.Fatalf("switches = %+v, want none", f.convs.switches)
		}
	})

	t.Run("other chat is not switchable", func(t *testing.T) {
		f := sessionFixture(t)
		if err := f.h.HandleMessage(ctx, f.rt, p2pMessage("/session cv_other_chat")); err != nil {
			t.Fatal(err)
		}
		assertCardReply(t, f, "other chat", "未找到")
		if len(f.convs.switches) != 0 {
			t.Fatalf("switches = %+v, want none", f.convs.switches)
		}
	})
}

func TestHandleCardActionSwitchesSession(t *testing.T) {
	ctx := context.Background()
	f := sessionFixture(t)
	resp, err := f.h.HandleCardAction(ctx, f.rt, CardAction{
		OpenID:    "ou_user_1",
		ChatID:    "oc_p2p_1",
		Action:    CardActionSwitchSession,
		SessionID: "cv_old",
	})
	if err != nil {
		t.Fatalf("HandleCardAction: %v", err)
	}
	if resp == nil || resp.ToastType != "success" || !strings.Contains(resp.Toast, "写诗对话") {
		t.Fatalf("response = %+v", resp)
	}
	if len(f.convs.switches) != 1 || f.convs.switches[0] != "cv_old" {
		t.Fatalf("switches = %+v", f.convs.switches)
	}
	if !strings.Contains(resp.CardJSON, "✓ 当前") || !strings.Contains(resp.CardJSON, "cv_old") {
		t.Fatalf("updated card does not mark the new session: %s", resp.CardJSON)
	}

	// The next message continues the switched session's context.
	if err := f.h.HandleMessage(ctx, f.rt, f.msg("接着写")); err != nil {
		t.Fatal(err)
	}
	calls := f.runner.calls()
	if len(calls) != 1 || calls[0].ConversationID != "cv_old" || calls[0].ContextID != "ctx_old" {
		t.Fatalf("turn = %+v", calls)
	}
}

func TestHandleCardActionRefreshSessions(t *testing.T) {
	ctx := context.Background()
	f := sessionFixture(t)
	resp, err := f.h.HandleCardAction(ctx, f.rt, CardAction{
		OpenID: "ou_user_1",
		ChatID: "oc_p2p_1",
		Action: CardActionRefreshSessions,
	})
	if err != nil {
		t.Fatalf("HandleCardAction: %v", err)
	}
	if resp == nil || resp.ToastType != "success" || !strings.Contains(resp.Toast, "已刷新") {
		t.Fatalf("response = %+v", resp)
	}
	if !strings.Contains(resp.CardJSON, "当前会话") {
		t.Fatalf("refreshed card lost sessions: %s", resp.CardJSON)
	}
	if len(f.convs.switches) != 0 {
		t.Fatalf("refresh must not switch sessions: %+v", f.convs.switches)
	}
}

func TestHandleCardActionRejectsInvalidSession(t *testing.T) {
	ctx := context.Background()

	t.Run("missing chat id", func(t *testing.T) {
		f := sessionFixture(t)
		resp, err := f.h.HandleCardAction(ctx, f.rt, CardAction{
			OpenID: "ou_user_1", Action: CardActionSwitchSession, SessionID: "cv_old",
		})
		if err != nil {
			t.Fatal(err)
		}
		if resp == nil || resp.ToastType != "error" {
			t.Fatalf("response = %+v", resp)
		}
	})

	t.Run("missing session id", func(t *testing.T) {
		f := sessionFixture(t)
		resp, err := f.h.HandleCardAction(ctx, f.rt, CardAction{
			OpenID: "ou_user_1", ChatID: "oc_p2p_1", Action: CardActionSwitchSession,
		})
		if err != nil {
			t.Fatal(err)
		}
		if resp == nil || resp.ToastType != "error" {
			t.Fatalf("response = %+v", resp)
		}
	})

	t.Run("unknown session id", func(t *testing.T) {
		f := sessionFixture(t)
		resp, err := f.h.HandleCardAction(ctx, f.rt, CardAction{
			OpenID: "ou_user_1", ChatID: "oc_p2p_1", Action: CardActionSwitchSession, SessionID: "cv_missing",
		})
		if err != nil {
			t.Fatal(err)
		}
		if resp == nil || resp.ToastType != "error" {
			t.Fatalf("response = %+v", resp)
		}
		if len(f.convs.switches) != 0 {
			t.Fatalf("switches = %+v, want none", f.convs.switches)
		}
	})
}

func TestHandlerSessionCommandReachesOlderThanTop10(t *testing.T) {
	ctx := context.Background()
	f := newHandlerFixture(t, nil)
	convs := make([]domain.Conversation, 12)
	for i := range convs {
		convs[i] = domain.Conversation{
			ID: "cv_" + string(rune('a'+i)), UserID: "u_ou_user_1", AgentID: "ag_1",
			Title: "会话" + string(rune('a'+i)), Source: domain.SourceLark,
			LarkAppID: "la_1", LarkChatID: "oc_p2p_1", State: "active",
		}
	}
	convs[11].State = "archived"
	f.convs.convs = convs

	if err := f.h.HandleMessage(ctx, f.rt, p2pMessage("/session cv_a")); err != nil {
		t.Fatal(err)
	}
	if len(f.convs.switches) != 1 || f.convs.switches[0] != "cv_a" {
		t.Fatalf("switches = %+v, want the 12th (oldest) session", f.convs.switches)
	}
	assertCardReply(t, f, "switch old session", "已切换到 Session")
}

func TestHandlerSessionCommandAmbiguousPrefix(t *testing.T) {
	ctx := context.Background()
	f := newHandlerFixture(t, nil)
	f.convs.convs = []domain.Conversation{
		{ID: "cv_1", AgentID: "ag_1", Title: "写诗 A", LarkAppID: "la_1", LarkChatID: "oc_p2p_1", State: "active"},
		{ID: "cv_2", AgentID: "ag_1", Title: "写诗 B", LarkAppID: "la_1", LarkChatID: "oc_p2p_1", State: "archived"},
	}
	if err := f.h.HandleMessage(ctx, f.rt, p2pMessage("/session 写诗")); err != nil {
		t.Fatal(err)
	}
	assertCardReply(t, f, "ambiguous", "匹配到多条", "请使用完整 ID")
	if len(f.convs.switches) != 0 {
		t.Fatalf("switches = %+v, want none", f.convs.switches)
	}
}

func TestHandlerSessionCommandEscapesArg(t *testing.T) {
	ctx := context.Background()
	f := sessionFixture(t)
	if err := f.h.HandleMessage(ctx, f.rt, p2pMessage("/session <at id=all></at>")); err != nil {
		t.Fatal(err)
	}
	raw := lastCardMarkdown(t, f)
	if strings.Contains(raw, "<at id=all>") {
		t.Fatalf("unescaped @all mention in reply: %s", raw)
	}
}

func TestSessionsTextFallbackEscapesTitle(t *testing.T) {
	f := newHandlerFixture(t, nil)
	f.convs.convs = []domain.Conversation{{
		ID: "cv_1", UserID: "u_ou_user_1", AgentID: "ag_1", Title: `<at user_id="all">所有人</at> https://evil.example`,
		LarkAppID: "la_1", LarkChatID: "oc_p2p_1", State: "active",
	}}
	f.card.createErr = errors.New("card create failed")
	if err := f.h.HandleMessage(context.Background(), f.rt, p2pMessage("/sessions")); err != nil {
		t.Fatalf("HandleMessage: %v", err)
	}
	texts := f.card.callsOf("send_text")
	if len(texts) != 1 {
		t.Fatalf("fallback texts = %+v", texts)
	}
	text := texts[0].Text
	for _, bad := range []string{"<at", "https://evil.example"} {
		if strings.Contains(text, bad) {
			t.Fatalf("text fallback leaked %q: %s", bad, text)
		}
	}
	if !strings.Contains(text, "hxxps://evil.") {
		t.Errorf("text fallback must neutralize the URL: %s", text)
	}
}

func TestHandleCardActionSwitchCardShowsPostSwitchState(t *testing.T) {
	ctx := context.Background()
	f := sessionFixture(t)
	resp, err := f.h.HandleCardAction(ctx, f.rt, CardAction{
		OpenID: "ou_user_1", ChatID: "oc_p2p_1",
		Action: CardActionSwitchSession, SessionID: "cv_old",
	})
	if err != nil {
		t.Fatalf("HandleCardAction: %v", err)
	}
	var doc struct {
		Body struct {
			Elements []map[string]any `json:"elements"`
		} `json:"body"`
	}
	if err := json.Unmarshal([]byte(resp.CardJSON), &doc); err != nil {
		t.Fatal(err)
	}
	for _, element := range doc.Body.Elements {
		if element["tag"] != "interactive_container" {
			continue
		}
		value := firstBehaviorValue(t, element)
		if value["session_id"] == "cv_old" {
			markdown := joinCardMarkdown(collectCardElements([]any{element}, "markdown"))
			if strings.Contains(markdown, "已归档") || !strings.Contains(markdown, "活跃中") {
				t.Fatalf("switched session must render as active/当前: %s", markdown)
			}
			return
		}
	}
	t.Fatal("switched session container not found in replacement card")
}

func TestHandleCardActionRunningSessionsStayGeneratingAcrossSwitch(t *testing.T) {
	ctx := context.Background()
	f := sessionFixture(t)
	for i := range f.convs.convs {
		switch f.convs.convs[i].ID {
		case "cv_current", "cv_old":
			f.convs.convs[i].RunningTurn = true
		}
	}

	// The picker must reflect live turn state, not just the chat binding's
	// active/archived flag: an archived session with a running turn is 生成中.
	if err := f.h.HandleMessage(ctx, f.rt, p2pMessage("/sessions")); err != nil {
		t.Fatal(err)
	}
	raw := lastCardMarkdown(t, f)
	if !strings.Contains(raw, "生成中") || strings.Contains(raw, "已归档") {
		t.Fatalf("sessions card must show running sessions as 生成中: %s", raw)
	}

	// Switching away from a running session must not relabel it as 已归档 in
	// the replacement card either.
	resp, err := f.h.HandleCardAction(ctx, f.rt, CardAction{
		OpenID: "ou_user_1", ChatID: "oc_p2p_1",
		Action: CardActionSwitchSession, SessionID: "cv_old",
	})
	if err != nil {
		t.Fatalf("HandleCardAction: %v", err)
	}
	var doc struct {
		Body struct {
			Elements []map[string]any `json:"elements"`
		} `json:"body"`
	}
	if err := json.Unmarshal([]byte(resp.CardJSON), &doc); err != nil {
		t.Fatal(err)
	}
	markdown := joinCardMarkdown(collectCardElements(toAnySlice(doc.Body.Elements), "markdown"))
	if !strings.Contains(markdown, "生成中") || strings.Contains(markdown, "已归档") {
		t.Fatalf("post-switch card must keep running sessions as 生成中: %s", markdown)
	}
}
