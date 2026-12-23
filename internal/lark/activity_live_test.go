package lark

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/mingjiezxc/a2a-agent-hub/internal/turn"
)

func TestActivityLiveSummaryIncludesRunningCounts(t *testing.T) {
	notes := []ActivityNote{{State: turn.StateWorking, Detail: "检查网关日志"}}
	tools := []turn.ToolCall{{ID: "call-1", Name: "gitlab_search", Status: "running"}}
	got := ActivityLiveSummary(0, "想一想", notes, tools)
	for _, want := range []string{"进行中.", "思考 3 字", "进度 1 条", "工具 1 次"} {
		if !strings.Contains(got, want) {
			t.Errorf("live summary missing %q: %s", want, got)
		}
	}
	if toolIdx, runningIdx := strings.Index(got, "工具 1 次"), strings.Index(got, "进行中."); toolIdx == -1 || runningIdx == -1 || toolIdx > runningIdx {
		t.Errorf("live summary order = %q, want counts before 进行中.", got)
	}
	if empty := ActivityLiveSummary(1, "", nil, nil); empty != activityRunningSummaryAt(1) {
		t.Errorf("empty live summary = %q, want %q", empty, activityRunningSummaryAt(1))
	}
}

func TestActivityLiveBodyKeepsPlaceholderAndOmitsToolPayloads(t *testing.T) {
	if got := activityLiveBody("", nil, nil); got != activityPlaceholder {
		t.Errorf("empty live body = %q, want %q", got, activityPlaceholder)
	}
	body := activityLiveBody(
		"先分析 MCP 配置",
		nil,
		[]turn.ToolCall{{
			ID:     "call-1",
			Name:   "gitlab_search",
			Status: "ok",
			Args:   json.RawMessage(`{"token":"secret-arg"}`),
			Result: json.RawMessage(`{"out":"secret-result"}`),
		}},
	)
	for _, want := range []string{"先分析 MCP 配置", "`gitlab_search` · 成功"} {
		if !strings.Contains(body, want) {
			t.Errorf("live body missing %q:\n%s", want, body)
		}
	}
	for _, secret := range []string{"secret-arg", "secret-result"} {
		if strings.Contains(body, secret) {
			t.Errorf("live body leaked tool payload %q:\n%s", secret, body)
		}
	}
}

func TestBuildActivityPanelBodyHasStableElementID(t *testing.T) {
	raw, err := BuildActivityPanel("想", nil, []turn.ToolCall{{Name: "ls", Status: "ok"}})
	if err != nil {
		t.Fatalf("BuildActivityPanel: %v", err)
	}
	var panel struct {
		Elements []struct {
			ElementID string `json:"element_id"`
			Tag       string `json:"tag"`
		} `json:"elements"`
	}
	if err := json.Unmarshal([]byte(raw), &panel); err != nil {
		t.Fatalf("unmarshal panel: %v (%s)", err, raw)
	}
	if len(panel.Elements) != 1 || panel.Elements[0].Tag != "markdown" ||
		panel.Elements[0].ElementID != CardElementActivityBody {
		t.Fatalf("panel body element = %+v, want markdown %q", panel.Elements, CardElementActivityBody)
	}
}

func TestSinkStreamsLiveActivityProgress(t *testing.T) {
	card := &fakeCard{}
	sink := newTestSink(card, func(o *SinkOptions) {
		o.ActivityAnimationInterval = 5 * time.Millisecond
	})
	ctx := context.Background()
	if err := sink.Open(ctx); err != nil {
		t.Fatalf("Open: %v", err)
	}
	if err := sink.Status(ctx, turn.StateWorking, "检查网关日志"); err != nil {
		t.Fatal(err)
	}
	if err := sink.Thought(ctx, "先分析 MCP 配置。"); err != nil {
		t.Fatal(err)
	}
	if err := sink.ToolStarted(ctx, turn.ToolCall{
		ID:     "call-1",
		Name:   "gitlab_search",
		Status: "running",
		Args:   json.RawMessage(`{"token":"secret-arg"}`),
	}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 2*time.Second, func() bool {
		for _, call := range card.snapshot() {
			if call.Op == "update_element" && call.ElementID == CardElementActivityBody &&
				strings.Contains(call.Content, "gitlab_search") &&
				strings.Contains(call.Content, "运行中") &&
				strings.Contains(call.Content, "先分析 MCP 配置") {
				return true
			}
		}
		return false
	})
	waitFor(t, 2*time.Second, func() bool {
		for _, call := range card.callsOf("batch_update") {
			if strings.Contains(call.Content, `"partial_update_element"`) &&
				strings.Contains(call.Content, "工具 1 次") &&
				strings.Contains(call.Content, "思考 11 字") {
				return true
			}
		}
		return false
	})
	if err := sink.Tool(ctx, turn.ToolCall{
		ID:         "call-1",
		Name:       "gitlab_search",
		Status:     "ok",
		DurationMS: 120,
		Result:     json.RawMessage(`{"out":"secret-result"}`),
	}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 2*time.Second, func() bool {
		for _, call := range card.callsOf("update_element") {
			if call.ElementID == CardElementActivityBody && strings.Contains(call.Content, "`gitlab_search` · 成功 · 120ms") {
				return true
			}
		}
		return false
	})
	for _, call := range card.callsOf("update_element") {
		if call.ElementID == CardElementActivityBody {
			for _, secret := range []string{"secret-arg", "secret-result"} {
				if strings.Contains(call.Content, secret) {
					t.Fatalf("live body leaked tool payload %q: %s", secret, call.Content)
				}
			}
		}
	}
	for _, call := range card.callsOf("batch_update") {
		if !strings.Contains(call.Content, `"partial_update_element"`) {
			continue
		}
		for _, forbidden := range []string{`"expanded"`, `"elements"`, `"border"`} {
			if strings.Contains(call.Content, forbidden) {
				t.Fatalf("animation update must not carry %s: %s", forbidden, call.Content)
			}
		}
	}
	if err := sink.Finish(ctx, turn.Result{Text: "完成", State: turn.StateCompleted}); err != nil {
		t.Fatalf("Finish: %v", err)
	}
	panels := card.callsOf("update_card_element")
	if len(panels) == 0 {
		t.Fatal("final activity panel was not pushed")
	}
	final := panels[len(panels)-1].Content
	if !strings.Contains(final, "工具 1 次") || strings.Contains(final, "运行中") {
		t.Errorf("final panel = %q, want one completed tool and no running status", final)
	}
	if sink.Degraded() {
		t.Fatal("live activity updates must not degrade the card")
	}
}

func TestSinkActivityBodyFailureKeepsHeaderAnimating(t *testing.T) {
	card := &fakeCard{updateErrOnce: errors.New("lark cardkit.content: code=230001 rejected")}
	sink := newTestSink(card, func(o *SinkOptions) {
		o.ActivityAnimationInterval = 5 * time.Millisecond
	})
	ctx := context.Background()
	if err := sink.Open(ctx); err != nil {
		t.Fatalf("Open: %v", err)
	}
	if err := sink.Thought(ctx, "过程"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 2*time.Second, func() bool {
		for _, call := range card.callsOf("batch_update") {
			if strings.Contains(call.Content, `"partial_update_element"`) &&
				strings.Contains(call.Content, "思考 2 字") {
				return true
			}
		}
		return false
	})
	bodyCalls := 0
	for _, call := range card.callsOf("update_element") {
		if call.ElementID == CardElementActivityBody {
			bodyCalls++
		}
	}
	if bodyCalls != 1 {
		t.Errorf("body update attempts = %d, want a single failed attempt before disabling", bodyCalls)
	}
	if err := sink.Finish(ctx, turn.Result{Text: "完成", State: turn.StateCompleted}); err != nil {
		t.Fatalf("Finish: %v", err)
	}
	if sink.Degraded() {
		t.Fatal("a rejected live body update must not degrade the card")
	}
}

func TestSinkActivityBodyReopensExpiredStreamingWindow(t *testing.T) {
	card := &fakeCard{
		updateErrOnce: errors.New("lark cardkit.content: code=200850 msg=ErrMsg: Card streaming timeout;"),
	}
	sink := newTestSink(card, func(o *SinkOptions) {
		o.ActivityAnimationInterval = 5 * time.Millisecond
	})
	ctx := context.Background()
	if err := sink.Open(ctx); err != nil {
		t.Fatalf("Open: %v", err)
	}
	if err := sink.Thought(ctx, "过程"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 2*time.Second, func() bool {
		n := 0
		for _, call := range card.callsOf("update_element") {
			if call.ElementID == CardElementActivityBody && strings.Contains(call.Content, "过程") {
				n++
			}
		}
		return n >= 2
	})
	var reopened bool
	for _, call := range card.callsOf("update_settings") {
		if strings.Contains(call.Settings, `"streaming_mode":true`) {
			reopened = true
		}
	}
	if !reopened {
		t.Fatal("an expired streaming window must be reopened for the live activity body")
	}
	if sink.Degraded() {
		t.Fatal("reopening streaming mode for live activity must not degrade the card")
	}
	if err := sink.Finish(ctx, turn.Result{Text: "完成", State: turn.StateCompleted}); err != nil {
		t.Fatalf("Finish: %v", err)
	}
}
