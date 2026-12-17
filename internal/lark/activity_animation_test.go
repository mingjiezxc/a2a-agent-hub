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

func TestActivityRunningSummaryAnimatesDots(t *testing.T) {
	want := []string{
		"**思考与工具** · 进行中.",
		"**思考与工具** · 进行中..",
		"**思考与工具** · 进行中...",
	}
	for i, expected := range want {
		if got := activityRunningSummaryAt(i); got != expected {
			t.Errorf("frame %d = %q, want %q", i, got, expected)
		}
		if got := activityRunningSummaryAt(i + len(want)); got != expected {
			t.Errorf("wrapped frame %d = %q, want %q", i, got, expected)
		}
	}
}

func TestActivityAnimationActionPatchesHeaderOnly(t *testing.T) {
	summary := activityRunningSummaryAt(2)
	raw, err := json.Marshal(activityAnimationAction(summary))
	if err != nil {
		t.Fatalf("marshal action: %v", err)
	}
	var decoded struct {
		Action string `json:"action"`
		Params struct {
			ElementID      string         `json:"element_id"`
			PartialElement map[string]any `json:"partial_element"`
		} `json:"params"`
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal action: %v (%s)", err, raw)
	}
	if decoded.Action != "partial_update_element" {
		t.Errorf("action = %q, want partial_update_element", decoded.Action)
	}
	if decoded.Params.ElementID != CardElementActivity {
		t.Errorf("element_id = %q, want %q", decoded.Params.ElementID, CardElementActivity)
	}
	for _, key := range []string{"expanded", "elements", "border"} {
		if _, ok := decoded.Params.PartialElement[key]; ok {
			t.Errorf("partial_element must not carry %q: %s", key, raw)
		}
	}
	header, ok := decoded.Params.PartialElement["header"].(map[string]any)
	if !ok {
		t.Fatalf("partial_element.header = %+v", decoded.Params.PartialElement["header"])
	}
	title, ok := header["title"].(map[string]any)
	if !ok {
		t.Fatalf("header.title = %+v", header["title"])
	}
	if title["tag"] != "markdown" || title["content"] != summary {
		t.Errorf("header.title = %+v, want markdown %q", title, summary)
	}
	if header["icon"] == nil || header["icon_position"] != "right" {
		t.Errorf("partial header must keep the panel icon: %+v", header)
	}
}

func TestSinkAnimatesRunningActivityHeader(t *testing.T) {
	card := &fakeCard{}
	sink := newTestSink(card, func(o *SinkOptions) {
		o.ActivityAnimationInterval = 5 * time.Millisecond
	})
	ctx := context.Background()
	if err := sink.Open(ctx); err != nil {
		t.Fatalf("Open: %v", err)
	}
	creates := card.callsOf("create")
	if len(creates) != 1 || !strings.Contains(creates[0].Content, activityRunningSummaryAt(0)) {
		t.Fatalf("initial card must carry the running header: %+v", creates)
	}
	waitFor(t, 2*time.Second, func() bool {
		for _, call := range card.callsOf("batch_update") {
			if strings.Contains(call.Content, `"partial_update_element"`) &&
				strings.Contains(call.Content, "进行中") {
				return true
			}
		}
		return false
	})
	if err := sink.Finish(ctx, turn.Result{Text: "完成", State: turn.StateCompleted}); err != nil {
		t.Fatalf("Finish: %v", err)
	}
	animationCalls := func() int {
		n := 0
		for _, call := range card.callsOf("batch_update") {
			if strings.Contains(call.Content, `"partial_update_element"`) {
				n++
			}
		}
		return n
	}
	before := animationCalls()
	time.Sleep(25 * time.Millisecond)
	if after := animationCalls(); after != before {
		t.Fatalf("animation kept writing after Finish: %d -> %d", before, after)
	}
	panels := card.callsOf("update_card_element")
	if len(panels) == 0 {
		t.Fatal("final activity panel was not pushed")
	}
	last := panels[len(panels)-1]
	if strings.Contains(last.Content, "进行中") || !strings.Contains(last.Content, "无过程记录") {
		t.Errorf("final panel = %q, want final status instead of running dots", last.Content)
	}
	if sink.Degraded() {
		t.Fatal("animation must not degrade the card")
	}
	prev := 0
	for _, call := range card.snapshot() {
		switch call.Op {
		case "update_element", "update_card_element", "update_settings", "batch_update":
			if call.Seq <= prev {
				t.Fatalf("sequence %d after %d is not monotonic: %+v", call.Seq, prev, call)
			}
			prev = call.Seq
		}
	}
}

func TestSinkActivityAnimationFailureIsNonFatal(t *testing.T) {
	card := &fakeCard{batchErr: errors.New("lark cardkit.batch_update: code=300317 sequence")}
	sink := newTestSink(card, func(o *SinkOptions) {
		o.ActivityAnimationInterval = 5 * time.Millisecond
	})
	ctx := context.Background()
	if err := sink.Open(ctx); err != nil {
		t.Fatalf("Open: %v", err)
	}
	waitFor(t, 2*time.Second, func() bool {
		for _, call := range card.callsOf("batch_update") {
			if strings.Contains(call.Content, `"partial_update_element"`) {
				return true
			}
		}
		return false
	})
	if err := sink.Finish(ctx, turn.Result{Text: "答案", State: turn.StateCompleted}); err != nil {
		t.Fatalf("Finish: %v", err)
	}
	if sink.Degraded() {
		t.Fatal("an animation failure must not degrade the whole card")
	}
	if texts := card.callsOf("send_text"); len(texts) != 0 {
		t.Fatalf("animation failure must not send a plain text fallback: %+v", texts)
	}
	updates := card.callsOf("update_element")
	if len(updates) == 0 || updates[len(updates)-1].ElementID != CardElementStatus {
		t.Errorf("status footer must still update: %+v", updates)
	}
	if len(card.callsOf("update_settings")) != 1 {
		t.Error("streaming mode must still be closed after an animation failure")
	}
}

func TestSinkStopsActivityAnimationOnFail(t *testing.T) {
	card := &fakeCard{}
	sink := newTestSink(card, func(o *SinkOptions) {
		o.ActivityAnimationInterval = 5 * time.Millisecond
	})
	ctx := context.Background()
	if err := sink.Open(ctx); err != nil {
		t.Fatalf("Open: %v", err)
	}
	waitFor(t, 2*time.Second, func() bool {
		for _, call := range card.callsOf("batch_update") {
			if strings.Contains(call.Content, `"partial_update_element"`) {
				return true
			}
		}
		return false
	})
	if err := sink.Fail(ctx, errors.New("上游失败")); err != nil {
		t.Fatalf("Fail: %v", err)
	}
	animationCalls := func() int {
		n := 0
		for _, call := range card.callsOf("batch_update") {
			if strings.Contains(call.Content, `"partial_update_element"`) {
				n++
			}
		}
		return n
	}
	before := animationCalls()
	time.Sleep(25 * time.Millisecond)
	if after := animationCalls(); after != before {
		t.Fatalf("animation kept writing after Fail: %d -> %d", before, after)
	}
	updates := card.callsOf("update_element")
	if len(updates) == 0 || !strings.Contains(updates[len(updates)-1].Content, "**失败**") {
		t.Errorf("failed footer was not pushed: %+v", updates)
	}
}

func TestSinkActivityAnimationRespectsThrottle(t *testing.T) {
	card := &fakeCard{}
	th, _ := newTestThrottle(300*time.Millisecond, 10)
	if !th.Allow() {
		t.Fatal("first throttle slot must be available")
	}
	sink := newTestSink(card, func(o *SinkOptions) {
		o.Throttle = th
		o.ActivityAnimationInterval = 5 * time.Millisecond
	})
	ctx := context.Background()
	if err := sink.Open(ctx); err != nil {
		t.Fatalf("Open: %v", err)
	}
	time.Sleep(25 * time.Millisecond)
	for _, call := range card.callsOf("batch_update") {
		if strings.Contains(call.Content, `"partial_update_element"`) {
			t.Fatalf("throttled animation must skip its frame: %s", call.Content)
		}
	}
	if err := sink.Finish(ctx, turn.Result{Text: "完成", State: turn.StateCompleted}); err != nil {
		t.Fatalf("Finish: %v", err)
	}
}
