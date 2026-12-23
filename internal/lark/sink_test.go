package lark

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/mingjiezxc/a2a-agent-hub/internal/turn"
)

func newTestSink(api CardAPI, opts ...func(*SinkOptions)) *Sink {
	o := SinkOptions{
		API:      api,
		Throttle: NoopThrottle(),
		Title:    "Research Agent",
		ChatID:   "oc_chat_1",
		ReplyTo:  "om_question_1",
		WebURL:   "https://hub.example.com/?c=cv_1",
		TraceID:  "trace-initial",
		Logger:   testLogger(),
	}
	for _, fn := range opts {
		fn(&o)
	}
	return NewSink(o)
}

func TestSinkStreamsCardAndFinalizes(t *testing.T) {
	card := &fakeCard{cardID: "card_42"}
	sink := newTestSink(card)
	ctx := context.Background()

	if err := sink.Open(ctx); err != nil {
		t.Fatalf("Open: %v", err)
	}
	creates := card.callsOf("create")
	if len(creates) != 1 {
		t.Fatalf("create calls = %d", len(creates))
	}
	if !strings.Contains(creates[0].Content, `"streaming_mode":true`) {
		t.Errorf("initial card must enable streaming: %s", creates[0].Content)
	}
	for _, want := range []string{"停止", "在网页中查看", CardActionCancelTurn} {
		if !strings.Contains(creates[0].Content, want) {
			t.Errorf("initial card missing top action %q: %s", want, creates[0].Content)
		}
	}
	sends := card.callsOf("send_card")
	if len(sends) != 1 || sends[0].ChatID != "oc_chat_1" || sends[0].ReplyTo != "om_question_1" || sends[0].CardID != "card_42" {
		t.Fatalf("send_card calls = %+v", sends)
	}

	for _, part := range []string{"你好", "，这是", "流式回答。"} {
		if err := sink.Delta(ctx, part); err != nil {
			t.Fatalf("Delta(%q): %v", part, err)
		}
	}
	if err := sink.Usage(ctx, turn.Usage{InputTokens: 10, OutputTokens: 20, TotalTokens: 30, Source: "reported"}); err != nil {
		t.Fatal(err)
	}
	if err := sink.Tool(ctx, turn.ToolCall{Name: "web_search", Status: "ok"}); err != nil {
		t.Fatal(err)
	}
	if err := sink.Status(ctx, turn.StateCompleted, ""); err != nil {
		t.Fatal(err)
	}
	res := turn.Result{
		Text:       "你好，这是流式回答。",
		State:      turn.StateCompleted,
		TraceID:    "trace-final",
		StartedAt:  time.Now().Add(-2500 * time.Millisecond),
		FinishedAt: time.Now(),
	}
	if err := sink.Finish(ctx, res); err != nil {
		t.Fatalf("Finish: %v", err)
	}

	if sink.Degraded() {
		t.Fatal("sink must not degrade when every call succeeds")
	}
	updates := card.callsOf("update_element")
	if len(updates) < 4 {
		t.Fatalf("update_element calls = %d, want >= 4", len(updates))
	}
	last := updates[len(updates)-1]
	if last.ElementID != CardElementStatus {
		t.Fatalf("last update element = %q, want %q", last.ElementID, CardElementStatus)
	}
	if !strings.Contains(last.Content, "**已完成**") ||
		!strings.Contains(last.Content, "Tokens 10 / 20 / 30") ||
		!strings.Contains(last.Content, "trace-final") {
		t.Errorf("status footer = %q", last.Content)
	}
	for _, unwanted := range []string{"工具 1 次", "https://hub.example.com/?c=cv_1", "在网页中查看"} {
		if strings.Contains(last.Content, unwanted) {
			t.Errorf("status footer repeats %q: %q", unwanted, last.Content)
		}
	}

	finalAnswer := ""
	for _, u := range updates {
		if u.ElementID == CardElementAnswer {
			finalAnswer = u.Content
		}
	}
	if finalAnswer != "你好，这是流式回答。" {
		t.Errorf("final answer = %q", finalAnswer)
	}

	var panels []cardCall
	for _, call := range card.callsOf("update_card_element") {
		if call.ElementID == CardElementActivity {
			panels = append(panels, call)
		}
	}
	if len(panels) != 1 {
		t.Fatalf("activity panel updates = %+v", panels)
	}
	if !strings.Contains(panels[0].Content, "工具 1 次") || !strings.Contains(panels[0].Content, "web_search") {
		t.Errorf("activity panel = %q", panels[0].Content)
	}
	batches := card.callsOf("batch_update")
	if len(batches) != 1 ||
		!strings.Contains(batches[0].Content, `"delete_elements"`) ||
		!strings.Contains(batches[0].Content, `"stop"`) {
		t.Fatalf("stop button was not removed after completion: %+v", batches)
	}
	if strings.Contains(batches[0].Content, `"web"`) {
		t.Errorf("web link must stay on the completed card: %s", batches[0].Content)
	}

	settings := card.callsOf("update_settings")
	if len(settings) != 1 {
		t.Fatalf("settings calls = %d", len(settings))
	}
	if !strings.Contains(settings[0].Settings, `"streaming_mode":false`) {
		t.Errorf("settings = %q, want streaming_mode=false", settings[0].Settings)
	}

	// Sequences must strictly increase across every card operation.
	prev := 0
	for _, c := range card.snapshot() {
		if c.Op != "update_element" && c.Op != "update_card_element" && c.Op != "update_settings" {
			continue
		}
		if c.Seq <= prev {
			t.Fatalf("sequence %d after %d is not monotonic", c.Seq, prev)
		}
		prev = c.Seq
	}
}

func TestSinkThrottlesIntermediateFrames(t *testing.T) {
	card := &fakeCard{}
	th, clock := newTestThrottle(300*time.Millisecond, 10)
	sink := newTestSink(card, func(o *SinkOptions) { o.Throttle = th })
	ctx := context.Background()
	if err := sink.Open(ctx); err != nil {
		t.Fatal(err)
	}

	for i := 0; i < 5; i++ {
		if err := sink.Delta(ctx, "字"); err != nil {
			t.Fatal(err)
		}
	}
	if got := len(card.callsOf("update_element")); got != 1 {
		t.Fatalf("updates within 300ms = %d, want 1", got)
	}

	clock.now = clock.now.Add(300 * time.Millisecond)
	if err := sink.Delta(ctx, "节流后"); err != nil {
		t.Fatal(err)
	}
	updates := card.callsOf("update_element")
	if len(updates) != 2 {
		t.Fatalf("updates after interval = %d, want 2", len(updates))
	}
	if updates[1].Content != "字字字字字节流后" {
		t.Errorf("cumulative content = %q", updates[1].Content)
	}

	// Finish always flushes the complete text even inside the throttle window.
	if err := sink.Finish(ctx, turn.Result{Text: "字字字字字节流后（完整）"}); err != nil {
		t.Fatalf("Finish: %v", err)
	}
	updates = card.callsOf("update_element")
	answer := ""
	for _, u := range updates {
		if u.ElementID == CardElementAnswer {
			answer = u.Content
		}
	}
	if answer != "字字字字字节流后（完整）" {
		t.Errorf("final answer = %q", answer)
	}
}

func TestSinkFallsBackWhenCardCreateFails(t *testing.T) {
	card := &fakeCard{createErr: errors.New("lark cardkit.create: code=230099 permission denied")}
	sink := newTestSink(card)
	ctx := context.Background()

	err := sink.Open(ctx)
	if err == nil {
		t.Fatal("Open must surface the create failure for logging")
	}
	if !sink.Degraded() {
		t.Fatal("sink must degrade after a card create failure")
	}
	_ = sink.Delta(ctx, "纯文本回答")
	if err := sink.Finish(ctx, turn.Result{Text: "纯文本回答", State: turn.StateCompleted}); err != nil {
		t.Fatalf("Finish: %v", err)
	}
	if len(card.callsOf("update_element")) != 0 || len(card.callsOf("update_settings")) != 0 {
		t.Error("degraded sink must not touch the card API")
	}
	texts := card.callsOf("send_text")
	if len(texts) != 1 {
		t.Fatalf("send_text calls = %d", len(texts))
	}
	if !strings.Contains(texts[0].Text, "纯文本回答") || !strings.Contains(texts[0].Text, "状态：已完成") {
		t.Errorf("fallback text = %q", texts[0].Text)
	}
	if texts[0].ReplyTo != "om_question_1" {
		t.Errorf("fallback must reply to the question, got %q", texts[0].ReplyTo)
	}
}

func TestSinkFallsBackWhenUpdateDenied(t *testing.T) {
	card := &fakeCard{failUpdateOn: 2}
	sink := newTestSink(card)
	ctx := context.Background()
	if err := sink.Open(ctx); err != nil {
		t.Fatal(err)
	}
	_ = sink.Delta(ctx, "第一段")
	_ = sink.Delta(ctx, "第二段")
	if !sink.Degraded() {
		t.Fatal("sink must degrade when a content update is denied")
	}
	if err := sink.Finish(ctx, turn.Result{Text: "第一段第二段"}); err != nil {
		t.Fatalf("Finish: %v", err)
	}
	texts := card.callsOf("send_text")
	if len(texts) != 1 || !strings.Contains(texts[0].Text, "第一段第二段") {
		t.Fatalf("expected a plain text fallback, got %+v", texts)
	}
}

func TestSinkFailRendersFailedState(t *testing.T) {
	card := &fakeCard{}
	sink := newTestSink(card)
	ctx := context.Background()
	if err := sink.Open(ctx); err != nil {
		t.Fatal(err)
	}
	_ = sink.Delta(ctx, "部分回答")
	if err := sink.Fail(ctx, errors.New("上游服务超时")); err != nil {
		t.Fatalf("Fail: %v", err)
	}
	updates := card.callsOf("update_element")
	status := updates[len(updates)-1]
	if status.ElementID != CardElementStatus {
		t.Fatalf("last element = %q", status.ElementID)
	}
	if !strings.Contains(status.Content, "**失败**") || !strings.Contains(status.Content, "上游服务超时") {
		t.Errorf("failed footer = %q", status.Content)
	}
	settings := card.callsOf("update_settings")
	if len(settings) != 1 || !strings.Contains(settings[0].Settings, `"streaming_mode":false`) {
		t.Errorf("settings = %+v", settings)
	}

	// A second Finish/Fail must be a no-op.
	before := len(card.snapshot())
	_ = sink.Finish(ctx, turn.Result{Text: "x"})
	_ = sink.Fail(ctx, errors.New("y"))
	if after := len(card.snapshot()); after != before {
		t.Errorf("finalize twice changed calls: %d -> %d", before, after)
	}
}

func TestSinkTruncatesLongAnswer(t *testing.T) {
	card := &fakeCard{}
	sink := newTestSink(card)
	ctx := context.Background()
	if err := sink.Open(ctx); err != nil {
		t.Fatal(err)
	}
	huge := strings.Repeat("内容", MaxAnswerBytes)
	_ = sink.Delta(ctx, huge)
	_ = sink.Finish(ctx, turn.Result{Text: huge})
	for _, u := range card.callsOf("update_element") {
		if len(u.Content) > MaxAnswerBytes {
			t.Fatalf("element content is %d bytes, want <= %d", len(u.Content), MaxAnswerBytes)
		}
	}
	if got := len(sink.Text()); got > MaxAnswerBytes+len(truncationNotice) {
		t.Errorf("buffered text is %d bytes, want <= %d", got, MaxAnswerBytes+len(truncationNotice))
	}
}

func TestSinkSkipsTextArtifactsAndRendersURLs(t *testing.T) {
	card := &fakeCard{}
	sink := newTestSink(card)
	ctx := context.Background()
	if err := sink.Open(ctx); err != nil {
		t.Fatal(err)
	}
	_ = sink.Artifact(ctx, turn.Artifact{Name: "报告", Text: "内联文本"})
	_ = sink.Artifact(ctx, turn.Artifact{Name: "报告", URL: "https://example.com/report.pdf"})
	_ = sink.Finish(ctx, turn.Result{Text: "答案"})
	if got := sink.Text(); strings.Contains(got, "内联文本") {
		t.Errorf("text artifacts must be skipped, got %q", got)
	}
	if got := sink.Text(); !strings.Contains(got, "[报告](https://example.com/report.pdf)") {
		t.Errorf("URL artifact missing, got %q", got)
	}
}

func TestSinkWithoutAPIStillCompletes(t *testing.T) {
	sink := newTestSink(nil)
	ctx := context.Background()
	if err := sink.Open(ctx); err != nil {
		t.Fatalf("Open with no API must not fail the turn: %v", err)
	}
	_ = sink.Delta(ctx, "答案")
	if err := sink.Finish(ctx, turn.Result{Text: "答案"}); err != nil {
		t.Fatalf("Finish: %v", err)
	}
	if !sink.Degraded() {
		t.Fatal("sink without an API must degrade")
	}
}

func TestSinkActivityPanelContainsThoughtsProgressAndTools(t *testing.T) {
	card := &fakeCard{}
	sink := newTestSink(card)
	ctx := context.Background()
	if err := sink.Open(ctx); err != nil {
		t.Fatal(err)
	}
	if err := sink.Thought(ctx, "先确认口径，再查服务列表。"); err != nil {
		t.Fatal(err)
	}
	_ = sink.Status(ctx, turn.StateSubmitted, "")
	_ = sink.Status(ctx, turn.StateWorking, "正在查询 SigNoz 服务列表")
	_ = sink.Tool(ctx, turn.ToolCall{Name: "list_services", Status: "ok", Source: "agent", DurationMS: 120})
	if err := sink.Delta(ctx, "最终答案"); err != nil {
		t.Fatal(err)
	}
	if err := sink.Finish(ctx, turn.Result{Text: "最终答案", State: turn.StateCompleted}); err != nil {
		t.Fatal(err)
	}

	var panels []cardCall
	for _, call := range card.callsOf("update_card_element") {
		if call.ElementID == CardElementActivity {
			panels = append(panels, call)
		}
	}
	if len(panels) != 1 {
		t.Fatalf("panel updates = %+v", panels)
	}
	panel := panels[0].Content
	for _, want := range []string{
		"思考", "进度 2 条", "工具 1 次",
		"先确认口径", "正在查询 SigNoz 服务列表", "list_services", "120ms",
	} {
		if !strings.Contains(panel, want) {
			t.Errorf("activity panel missing %q:\n%s", want, panel)
		}
	}

	// The reasoning must not leak into the streamed answer.
	answer := ""
	for _, update := range card.callsOf("update_element") {
		if update.ElementID == CardElementAnswer {
			answer = update.Content
		}
	}
	if answer != "最终答案" {
		t.Errorf("answer = %q, want the final answer only", answer)
	}
	if strings.Contains(answer, "先确认口径") {
		t.Error("reasoning leaked into the answer")
	}
}

func TestSinkActivityPanelFailureIsNonFatal(t *testing.T) {
	card := &fakeCard{elementErr: errors.New("lark cardkit.element.update: code=230099 permission denied")}
	sink := newTestSink(card)
	ctx := context.Background()
	if err := sink.Open(ctx); err != nil {
		t.Fatal(err)
	}
	_ = sink.Delta(ctx, "答案")
	if err := sink.Finish(ctx, turn.Result{Text: "答案", State: turn.StateCompleted}); err != nil {
		t.Fatalf("Finish: %v", err)
	}
	if sink.Degraded() {
		t.Fatal("a panel update failure must not degrade the whole card")
	}
	if len(card.callsOf("send_text")) != 0 {
		t.Error("a panel update failure must not send a plain text fallback")
	}
	updates := card.callsOf("update_element")
	if len(updates) == 0 || updates[len(updates)-1].ElementID != CardElementStatus {
		t.Errorf("status footer must still update: %+v", updates)
	}
	if len(card.callsOf("update_settings")) != 1 {
		t.Error("streaming mode must still be closed")
	}
}

func TestSinkFinalCardStaysUnderPlatformLimit(t *testing.T) {
	card := &fakeCard{}
	sink := newTestSink(card)
	ctx := context.Background()
	if err := sink.Open(ctx); err != nil {
		t.Fatal(err)
	}
	_ = sink.Delta(ctx, strings.Repeat("答", MaxAnswerBytes))
	_ = sink.Thought(ctx, strings.Repeat("思", 2000))
	_ = sink.Status(ctx, turn.StateSubmitted, "")
	for i := 0; i < 40; i++ {
		_ = sink.Status(ctx, turn.StateWorking, fmt.Sprintf("进度 %d %s", i, strings.Repeat("细", 80)))
	}
	for i := 0; i < 40; i++ {
		_ = sink.Tool(ctx, turn.ToolCall{Name: fmt.Sprintf("tool_%d", i), Status: "ok", DurationMS: i})
	}
	if err := sink.Finish(ctx, turn.Result{Text: strings.Repeat("答", MaxAnswerBytes), State: turn.StateCompleted}); err != nil {
		t.Fatal(err)
	}
	var answer, panel, status string
	for _, call := range card.snapshot() {
		switch call.Op {
		case "update_element":
			switch call.ElementID {
			case CardElementAnswer:
				answer = call.Content
			case CardElementStatus:
				status = call.Content
			}
		case "update_card_element":
			if call.ElementID == CardElementActivity {
				panel = call.Content
			}
		}
	}
	if answer == "" || panel == "" || status == "" {
		t.Fatalf("missing final content: answer=%d panel=%d status=%d", len(answer), len(panel), len(status))
	}
	// The platform counts the whole card; leave room for keys and headers.
	if total := len(answer) + len(panel) + len(status) + 1024; total > 30*1024 {
		t.Errorf("assembled card is %d bytes, want <= %d", total, 30*1024)
	}
}

func TestSinkDegradedKeepsThoughtsInPlainText(t *testing.T) {
	card := &fakeCard{createErr: errors.New("lark cardkit.create: code=230099 permission denied")}
	sink := newTestSink(card)
	ctx := context.Background()
	_ = sink.Open(ctx) // the create failure degrades the sink by design
	if err := sink.Thought(ctx, "内部推理：先取服务列表"); err != nil {
		t.Fatal(err)
	}
	_ = sink.Delta(ctx, "最终答案")
	if err := sink.Finish(ctx, turn.Result{Text: "最终答案", State: turn.StateCompleted}); err != nil {
		t.Fatalf("Finish: %v", err)
	}
	texts := card.callsOf("send_text")
	if len(texts) != 1 {
		t.Fatalf("send_text calls = %d", len(texts))
	}
	for _, want := range []string{"最终答案", "思考过程", "内部推理：先取服务列表"} {
		if !strings.Contains(texts[0].Text, want) {
			t.Errorf("fallback text missing %q: %q", want, texts[0].Text)
		}
	}
}

func TestSinkShowsQueuedStatusInFooter(t *testing.T) {
	card := &fakeCard{cardID: "card_q"}
	sink := newTestSink(card)
	ctx := context.Background()
	if err := sink.Open(ctx); err != nil {
		t.Fatalf("Open: %v", err)
	}
	if err := sink.Status(ctx, turn.StateQueued, "排队中，等待当前回合完成后自动开始"); err != nil {
		t.Fatalf("Status queued: %v", err)
	}
	updates := card.callsOf("update_element")
	if len(updates) != 1 || updates[0].ElementID != CardElementStatus {
		t.Fatalf("queued update = %+v", updates)
	}
	if !strings.Contains(updates[0].Content, "排队中") {
		t.Fatalf("queued footer = %q", updates[0].Content)
	}
	// Leaving queued refreshes the footer once so a long running turn is not
	// mislabeled as queued until Finish.
	if err := sink.Status(ctx, turn.StateWorking, "已开始处理"); err != nil {
		t.Fatalf("Status working: %v", err)
	}
	updates = card.callsOf("update_element")
	if len(updates) != 2 || !strings.Contains(updates[1].Content, "处理中") {
		t.Fatalf("working transition update = %+v", updates)
	}
	// Further intermediate statuses stay cheap: no extra card update.
	if err := sink.Status(ctx, turn.StateWorking, "继续处理"); err != nil {
		t.Fatalf("Status working 2: %v", err)
	}
	if got := len(card.callsOf("update_element")); got != 2 {
		t.Fatalf("working status pushed %d updates", got)
	}
}

func TestSinkReopensStreamingModeAfterTimeout(t *testing.T) {
	card := &fakeCard{}
	card.updateErrOnce = errors.New("lark cardkit.content: code=200850 msg=ErrMsg: Card streaming timeout;")
	sink := newTestSink(card)
	ctx := context.Background()
	if err := sink.Open(ctx); err != nil {
		t.Fatalf("Open: %v", err)
	}
	if err := sink.Delta(ctx, "答案"); err != nil {
		t.Fatalf("Delta: %v", err)
	}
	if sink.Degraded() {
		t.Fatal("a streaming timeout must reopen streaming mode instead of degrading")
	}
	settings := card.callsOf("update_settings")
	if len(settings) != 1 || !strings.Contains(settings[0].Settings, `"streaming_mode":true`) {
		t.Fatalf("reopen settings = %+v", settings)
	}
	if updates := card.callsOf("update_element"); len(updates) != 2 {
		t.Fatalf("answer updates = %d, want failed + retried", len(updates))
	} else if updates[0].Seq >= updates[1].Seq {
		t.Fatalf("retry sequence must advance: %d -> %d", updates[0].Seq, updates[1].Seq)
	}
	if err := sink.Finish(ctx, turn.Result{Text: "答案", State: turn.StateCompleted}); err != nil {
		t.Fatalf("Finish: %v", err)
	}
	if sink.Degraded() {
		t.Fatal("Finish must keep using the card after reopening streaming mode")
	}
	settings = card.callsOf("update_settings")
	if len(settings) != 2 || !strings.Contains(settings[1].Settings, `"streaming_mode":false`) {
		t.Fatalf("final settings = %+v", settings)
	}
	if texts := card.callsOf("send_text"); len(texts) != 0 {
		t.Fatalf("unexpected plain text fallback: %+v", texts)
	}
}

func TestSinkFinalStatusReopensClosedStreamingMode(t *testing.T) {
	card := &fakeCard{}
	sink := newTestSink(card)
	ctx := context.Background()
	if err := sink.Open(ctx); err != nil {
		t.Fatalf("Open: %v", err)
	}
	// The answer itself was already streamed before Feishu's ten-minute
	// streaming window closed; the footer update is the first call to fail.
	if err := sink.Delta(ctx, "答案"); err != nil {
		t.Fatalf("Delta: %v", err)
	}
	card.updateErrOnce = errors.New("lark cardkit.content: code=300309 msg=ErrMsg: streaming mode is closed;")
	if err := sink.Finish(ctx, turn.Result{Text: "答案", State: turn.StateCompleted}); err != nil {
		t.Fatalf("Finish: %v", err)
	}
	if sink.Degraded() {
		t.Fatal("a closed streaming window must be reopened for the final footer")
	}
	updates := card.callsOf("update_element")
	if len(updates) < 2 {
		t.Fatalf("updates = %+v", updates)
	}
	last := updates[len(updates)-1]
	if last.ElementID != CardElementStatus || !strings.Contains(last.Content, "已完成") {
		t.Fatalf("last update = %+v, want completed footer", last)
	}
	settings := card.callsOf("update_settings")
	var reopened, closed bool
	for _, call := range settings {
		if strings.Contains(call.Settings, `"streaming_mode":true`) {
			reopened = true
		}
		if strings.Contains(call.Settings, `"streaming_mode":false`) {
			closed = true
		}
	}
	if !reopened || !closed {
		t.Fatalf("settings = %+v, want reopen then close", settings)
	}
	if texts := card.callsOf("send_text"); len(texts) != 0 {
		t.Fatalf("unexpected plain text fallback: %+v", texts)
	}
}

func TestPlainStatusTextOmitsInputRequiredDetail(t *testing.T) {
	waiting := plainStatusText(turn.StateInputRequired, "很长的重复问题正文", turn.Usage{}, nil, "trace-1", "https://hub.example.com", time.Second)
	if strings.Contains(waiting, "说明：") {
		t.Fatalf("input_required footer repeated the body: %q", waiting)
	}
	failed := plainStatusText(turn.StateFailed, "上游超时", turn.Usage{}, nil, "trace-2", "https://hub.example.com", time.Second)
	if !strings.Contains(failed, "说明：上游超时") {
		t.Fatalf("failed footer must keep the failure reason: %q", failed)
	}
}
