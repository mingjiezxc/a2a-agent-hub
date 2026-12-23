package lark

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mingjiezxc/a2a-agent-hub/internal/turn"
)

func decodeCardDoc(t *testing.T, raw string) map[string]any {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatalf("decode card: %v\n%s", err, raw)
	}
	return doc
}

func cardBodyElements(t *testing.T, doc map[string]any) []map[string]any {
	t.Helper()
	body, _ := doc["body"].(map[string]any)
	raw, _ := body["elements"].([]any)
	out := make([]map[string]any, 0, len(raw))
	for _, entry := range raw {
		if element, ok := entry.(map[string]any); ok {
			out = append(out, element)
		}
	}
	return out
}

func findTopElement(elements []map[string]any, tag string) map[string]any {
	for _, element := range elements {
		if element["tag"] == tag {
			return element
		}
	}
	return nil
}

func formElements(form map[string]any) []map[string]any {
	raw, _ := form["elements"].([]any)
	out := make([]map[string]any, 0, len(raw))
	for _, entry := range raw {
		if element, ok := entry.(map[string]any); ok {
			out = append(out, element)
		}
	}
	return out
}

func TestBuildInputRequestCardToolApproval(t *testing.T) {
	raw, err := BuildInputRequestCard(InputCardSpec{
		Request: &turn.InputRequest{
			Kind:   turn.InputRequestToolApproval,
			Hint:   "需要批准集群变更",
			TaskID: "task-1",
			Tools: []turn.ToolApprovalRequest{{
				ID: "tool-1", CallID: "call-1", Name: "kubectl_apply",
				Args: json.RawMessage(`{"namespace":"mystore","image":"example:v2"}`),
			}},
		},
		AgentName: "sre-dev-agent",
		WebURL:    "https://hub.example.com/?c=cv_1",
	})
	if err != nil {
		t.Fatalf("BuildInputRequestCard: %v", err)
	}
	if len(raw) > MaxCardJSONBytes {
		t.Fatalf("card too large: %d", len(raw))
	}
	doc := decodeCardDoc(t, raw)
	elements := cardBodyElements(t, doc)
	form := findTopElement(elements, "form")
	if form == nil {
		t.Fatalf("form missing: %s", raw)
	}
	fields := formElements(form)
	note := findFieldByName(fields, "note")
	if note == nil || note["tag"] != "input" || note["input_type"] != "multiline_text" {
		t.Fatalf("note field missing: %+v", fields)
	}
	selectField := findTopElement(fields, "select_static")
	if selectField == nil || selectField["name"] != "t0" || selectField["required"] != true {
		t.Fatalf("tool select = %+v", selectField)
	}
	options, _ := selectField["options"].([]any)
	if len(options) != 2 {
		t.Fatalf("options = %+v", options)
	}
	submit := findTopElement(fields, "button")
	if submit == nil || submit["form_action_type"] != "submit" || submit["name"] != hitlCardActionSubmit {
		t.Fatalf("submit = %+v", submit)
	}
	if strings.Contains(raw, `"behaviors"`) && strings.Contains(raw, hitlCardActionSubmit) {
		// The submit button must use form_action_type, not callback behavior.
		for _, field := range fields {
			if field["name"] == hitlCardActionSubmit {
				if _, has := field["behaviors"]; has {
					t.Fatalf("form submit button has behaviors: %+v", field)
				}
			}
		}
	}
	if !strings.Contains(raw, "namespace") || !strings.Contains(raw, "mystore") {
		t.Fatalf("tool args missing from card: %s", raw)
	}
	if strings.Contains(raw, "需要批准集群变更") {
		t.Fatalf("card must not repeat the agent hint: %s", raw)
	}
	if form["element_id"] != hitlFormElementID {
		t.Fatalf("form element_id = %v, want %s", form["element_id"], hitlFormElementID)
	}
}

func TestBuildInputRequestCardAskUser(t *testing.T) {
	raw, err := BuildInputRequestCard(InputCardSpec{
		Request: &turn.InputRequest{
			Kind: turn.InputRequestAskUser,
			ID:   "q-1",
			Questions: []turn.AskUserQuestion{
				{Question: "Region?", Choices: []string{"us-east-1", "eu-west-1"}},
				{Question: "Tags?", Choices: []string{"a", "b", "c"}, Multiple: true},
				{Question: "Anything else?"},
			},
		},
		AgentName: "Agent",
	})
	if err != nil {
		t.Fatalf("BuildInputRequestCard: %v", err)
	}
	doc := decodeCardDoc(t, raw)
	form := findTopElement(cardBodyElements(t, doc), "form")
	if form == nil {
		t.Fatal("form missing")
	}
	fields := formElements(form)
	var selects, multi, inputs int
	for _, field := range fields {
		switch field["tag"] {
		case "select_static":
			selects++
		case "multi_select_static":
			multi++
		case "input":
			inputs++
		}
	}
	if selects != 1 || multi != 1 || inputs != 2 {
		t.Fatalf("component counts select/multi/input = %d/%d/%d", selects, multi, inputs)
	}
	note := findFieldByName(fields, "note")
	if note == nil || note["input_type"] != "multiline_text" || note["max_length"] != float64(hitlInputMaxLength) {
		t.Fatalf("note field = %+v", note)
	}
	// CardKit rejects max_length above 1000 with code 11310, which fails the
	// whole confirmation card (not just the field).
	for _, field := range fields {
		if field["tag"] != "input" {
			continue
		}
		if maxLength, ok := field["max_length"].(float64); !ok || maxLength > hitlInputMaxLength {
			t.Fatalf("input %v max_length = %v, want <= %d", field["name"], field["max_length"], hitlInputMaxLength)
		}
	}
}

func findFieldByName(fields []map[string]any, name string) map[string]any {
	for _, field := range fields {
		if field["name"] == name {
			return field
		}
	}
	return nil
}

func TestBuildInputRequestCardFallsBackWhenOversize(t *testing.T) {
	big := strings.Repeat("x", MaxCardJSONBytes)
	raw, err := BuildInputRequestCard(InputCardSpec{
		Request: &turn.InputRequest{
			Kind:   turn.InputRequestToolApproval,
			Hint:   "需要确认",
			TaskID: "t",
			Tools: []turn.ToolApprovalRequest{{
				ID: "tool-1", Name: "kubectl_apply", Args: json.RawMessage(`{"data":"` + big + `"}`),
			}},
		},
		AgentName: "Agent",
		WebURL:    "https://hub.example.com/?c=cv_1",
	})
	if err != nil {
		t.Fatalf("BuildInputRequestCard: %v", err)
	}
	if len(raw) > MaxCardJSONBytes {
		t.Fatalf("fallback card too large: %d", len(raw))
	}
	if strings.Contains(raw, hitlCardActionSubmit) || strings.Contains(raw, `"form"`) {
		t.Fatalf("fallback card must not offer approval controls: %s", raw)
	}
	if !strings.Contains(raw, "hub.example.com") || !strings.Contains(raw, "内容较长") {
		t.Fatalf("fallback card missing web link/warning: %s", raw)
	}
}

func TestBuildInputRequestCardPreservesQuestionNewlines(t *testing.T) {
	raw, err := BuildInputRequestCard(InputCardSpec{
		Request: &turn.InputRequest{
			Kind: turn.InputRequestAskUser,
			ID:   "q-1",
			Questions: []turn.AskUserQuestion{{
				Question: "第一行\n第二行 *强调*",
			}},
		},
		AgentName: "Agent",
	})
	if err != nil {
		t.Fatalf("BuildInputRequestCard: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatalf("decode card: %v", err)
	}
	var markdowns []string
	var walk func(any)
	walk = func(v any) {
		switch typed := v.(type) {
		case map[string]any:
			if typed["tag"] == "markdown" {
				if content, ok := typed["content"].(string); ok {
					markdowns = append(markdowns, content)
				}
			}
			for _, child := range typed {
				walk(child)
			}
		case []any:
			for _, child := range typed {
				walk(child)
			}
		}
	}
	walk(doc)
	joined := strings.Join(markdowns, "\n---\n")
	if !strings.Contains(joined, "第一行\n第二行") {
		t.Fatalf("question newlines were collapsed: %s", joined)
	}
	if strings.Contains(joined, "*强调*") {
		t.Fatalf("question markdown was not escaped: %s", joined)
	}
}

func TestSinkShowInputFormInsertsIntoOriginalCard(t *testing.T) {
	card := &fakeCard{cardID: "card_orig"}
	sink := newTestSink(card)
	ctx := context.Background()
	if err := sink.Open(ctx); err != nil {
		t.Fatal(err)
	}
	if err := sink.Delta(ctx, "需要确认"); err != nil {
		t.Fatal(err)
	}
	req := &turn.InputRequest{
		RecordID: "ir_1",
		Kind:     turn.InputRequestToolApproval,
		Hint:     "不应重复的长提示",
		Tools:    []turn.ToolApprovalRequest{{ID: "tool-1", Name: "kubectl_apply"}},
	}
	if err := sink.Finish(ctx, turn.Result{Text: "需要确认", State: turn.StateInputRequired, Pending: req}); err != nil {
		t.Fatal(err)
	}
	if err := sink.ShowInputForm(ctx, req); err != nil {
		t.Fatalf("ShowInputForm: %v", err)
	}
	batches := card.callsOf("batch_update")
	if len(batches) != 1 {
		t.Fatalf("batch updates = %+v", batches)
	}
	call := batches[0]
	if call.CardID != "card_orig" {
		t.Fatalf("batch card = %q", call.CardID)
	}
	for _, want := range []string{`"action":"add_elements"`, `"insert_before"`, `"target_element_id":"status"`, `"hitl_form"`, `"hitl_submit"`} {
		if !strings.Contains(call.Content, want) {
			t.Errorf("batch actions missing %q: %s", want, call.Content)
		}
	}
	if strings.Contains(call.Content, "不应重复的长提示") {
		t.Errorf("embedded form repeated the hint: %s", call.Content)
	}
	if sink.Seq() <= 0 {
		t.Fatal("sequence not advanced")
	}
}

func TestSinkShowInputFormSkipsQuestionAlreadyInCardBody(t *testing.T) {
	const question = "是否执行这个很长的确认？"
	card := &fakeCard{cardID: "card_orig"}
	sink := newTestSink(card)
	ctx := context.Background()
	if err := sink.Open(ctx); err != nil {
		t.Fatal(err)
	}
	if err := sink.Delta(ctx, question); err != nil {
		t.Fatal(err)
	}
	req := &turn.InputRequest{
		RecordID: "ir_1",
		Kind:     turn.InputRequestAskUser,
		Text:     question,
		Questions: []turn.AskUserQuestion{{
			Question: question,
			Choices:  []string{"确认", "取消"},
		}},
	}
	if err := sink.Finish(ctx, turn.Result{Text: question, State: turn.StateInputRequired, Pending: req}); err != nil {
		t.Fatal(err)
	}
	if err := sink.ShowInputForm(ctx, req); err != nil {
		t.Fatalf("ShowInputForm: %v", err)
	}
	batches := card.callsOf("batch_update")
	if len(batches) != 1 {
		t.Fatalf("batch updates = %+v", batches)
	}
	content := batches[0].Content
	for _, want := range []string{`"action":"add_elements"`, `"hitl_form"`, `"确认"`, `"取消"`} {
		if !strings.Contains(content, want) {
			t.Errorf("batch update missing %q: %s", want, content)
		}
	}
	if strings.Contains(content, question) {
		t.Fatalf("form repeated the question already shown in the card body: %s", content)
	}
	if strings.Contains(content, `"element_id":"answer"`) {
		t.Fatalf("form embed must keep the rendered card body: %s", content)
	}
}

func TestDecisionFromCardForm(t *testing.T) {
	toolReq := &turn.InputRequest{
		Kind:  turn.InputRequestToolApproval,
		Tools: []turn.ToolApprovalRequest{{ID: "a", Name: "apply"}, {ID: "b", Name: "delete"}},
	}
	decision, err := DecisionFromCardForm(toolReq, map[string]any{
		"t0": "approve", "t0_reason": "",
		"t1": "reject", "t1_reason": "out of scope",
	})
	if err != nil {
		t.Fatalf("tool decision: %v", err)
	}
	if len(decision.Approvals) != 2 || !decision.Approvals[0].Approved ||
		decision.Approvals[1].Approved || decision.Approvals[1].RejectionReason != "out of scope" {
		t.Fatalf("decision = %+v", decision)
	}
	if _, err := DecisionFromCardForm(toolReq, map[string]any{"t0": "approve"}); err == nil {
		t.Fatal("missing tool decision accepted")
	}

	askReq := &turn.InputRequest{
		Kind: turn.InputRequestAskUser,
		ID:   "q-1",
		Questions: []turn.AskUserQuestion{
			{Question: "Region?", Choices: []string{"us-east-1", "eu-west-1"}},
			{Question: "Tags?", Choices: []string{"a", "b", "c"}, Multiple: true},
			{Question: "Anything else?"},
		},
	}
	decision, err = DecisionFromCardForm(askReq, map[string]any{
		"q0": "1",
		"q1": []any{"0", "2"},
		"q2": "hello",
	})
	if err != nil {
		t.Fatalf("ask decision: %v", err)
	}
	if len(decision.Answers) != 3 || decision.Answers[0][0] != "eu-west-1" ||
		len(decision.Answers[1]) != 2 || decision.Answers[1][0] != "a" ||
		decision.Answers[1][1] != "c" || decision.Answers[2][0] != "hello" {
		t.Fatalf("answers = %+v", decision.Answers)
	}
	if decision.RequestID != "q-1" {
		t.Fatalf("request id = %q", decision.RequestID)
	}
	if _, err := DecisionFromCardForm(askReq, map[string]any{"q0": "9", "q1": []any{"0"}, "q2": "x"}); err == nil {
		t.Fatal("invalid choice accepted")
	}
}

// fakeInputs is an in-memory InputService for handler tests.
type fakeInputs struct {
	mu       sync.Mutex
	record   *turn.InputRecord
	claims   []turn.InputDecision
	attached []string
	canceled []string
	claimErr error
}

func (f *fakeInputs) PendingInputByLarkMessage(_ context.Context, appID, chatID, messageID string) (*turn.InputRecord, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.record == nil || f.record.LarkAppID != appID || f.record.LarkChatID != chatID || f.record.LarkMessageID != messageID {
		return nil, nil
	}
	rec := *f.record
	return &rec, nil
}

func (f *fakeInputs) ClaimInputRequest(_ context.Context, userID string, source turn.Source, recordID string, decision turn.InputDecision) (turn.Input, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.claimErr != nil {
		return turn.Input{}, f.claimErr
	}
	f.claims = append(f.claims, decision)
	if f.record == nil || f.record.ID != recordID {
		return turn.Input{}, errors.New("not found")
	}
	f.record.Status = turn.InputStatusAnswered
	rec := *f.record
	return turn.Input{
		UserID:         userID,
		AgentID:        rec.AgentID,
		ConversationID: rec.ConversationID,
		Text:           turn.DecisionSummary(&rec.Request, &decision),
		Source:         source,
		ContextID:      rec.ContextID,
		TaskID:         rec.TaskID,
		Decision:       &decision,
		InputRequestID: rec.ID,
		LarkAppID:      rec.LarkAppID,
		LarkChatID:     rec.LarkChatID,
		LarkThreadID:   rec.LarkThreadID,
	}, nil
}

func (f *fakeInputs) AttachLarkCard(_ context.Context, recordID, appID, chatID, threadID, messageID, cardID string, seq int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.attached = append(f.attached, recordID+"|"+appID+"|"+chatID+"|"+threadID+"|"+messageID+"|"+cardID+"|"+strconv.FormatInt(seq, 10))
	return nil
}

func (f *fakeInputs) CancelInputRequest(_ context.Context, userID, recordID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.canceled = append(f.canceled, recordID)
	if f.record != nil && f.record.ID == recordID {
		f.record.Status = turn.InputStatusCanceled
	}
	return nil
}

func (f *fakeInputs) OpenInputForConversation(_ context.Context, conversationID string) (*turn.InputRecord, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.record == nil || f.record.ConversationID != conversationID || f.record.Status != turn.InputStatusOpen {
		return nil, nil
	}
	rec := *f.record
	return &rec, nil
}

func TestDecisionFromCardFormNote(t *testing.T) {
	toolReq := &turn.InputRequest{
		Kind:  turn.InputRequestToolApproval,
		Tools: []turn.ToolApprovalRequest{{ID: "tool-1", Name: "kubectl_apply"}},
	}
	decision, err := DecisionFromCardForm(toolReq, map[string]any{
		"t0": "reject", "t0_reason": "风险太高", "note": "  请先在测试环境验证  ",
	})
	if err != nil {
		t.Fatalf("DecisionFromCardForm: %v", err)
	}
	if decision.Note != "请先在测试环境验证" {
		t.Fatalf("note = %q", decision.Note)
	}
	if decision.Approvals[0].RejectionReason != "风险太高" {
		t.Fatalf("reason changed: %+v", decision.Approvals[0])
	}
	askReq := &turn.InputRequest{
		Kind:      turn.InputRequestAskUser,
		ID:        "q-1",
		Questions: []turn.AskUserQuestion{{Question: "Region?"}},
	}
	decision, err = DecisionFromCardForm(askReq, map[string]any{"q0": "cn", "note": "备注内容"})
	if err != nil {
		t.Fatalf("DecisionFromCardForm ask: %v", err)
	}
	if decision.Note != "备注内容" {
		t.Fatalf("note = %q", decision.Note)
	}
	if _, err := DecisionFromCardForm(toolReq, map[string]any{
		"t0": "approve", "note": strings.Repeat("长", 2001),
	}); err == nil {
		t.Fatal("oversize note must be rejected")
	}
}

func TestHandlerHitlCardActionClaimsAndContinues(t *testing.T) {
	inputs := &fakeInputs{}
	f := newHandlerFixture(t, func(opts *HandlerOptions) { opts.Inputs = inputs })
	ctx := context.Background()
	// The fake user id is derived from the Lark open id.
	userID := "u_ou_user_1"
	inputs.record = &turn.InputRecord{
		ID:             "ir_1",
		ConversationID: "cv_1",
		UserID:         userID,
		AgentID:        "ag_1",
		TaskID:         "task-1",
		ContextID:      "ctx-1",
		Status:         turn.InputStatusOpen,
		LarkAppID:      "la_1",
		LarkChatID:     "oc_p2p_1",
		LarkThreadID:   "",
		LarkMessageID:  "om_req_1",
		Request: turn.InputRequest{
			Kind:   turn.InputRequestToolApproval,
			TaskID: "task-1", ContextID: "ctx-1",
			Tools: []turn.ToolApprovalRequest{{ID: "tool-1", Name: "kubectl_apply"}},
		},
	}
	done := make(chan struct{})
	f.runner.emit = func(context.Context, turn.Sink) {
		select {
		case <-done:
		default:
			close(done)
		}
	}
	resp, err := f.h.HandleCardAction(ctx, f.rt, CardAction{
		OpenID:    "ou_user_1",
		ChatID:    "oc_p2p_1",
		MessageID: "om_req_1",
		Name:      hitlCardActionSubmit,
		FormValue: map[string]any{
			"t0": "approve", "t0_reason": "",
		},
	})
	if err != nil {
		t.Fatalf("HandleCardAction: %v", err)
	}
	if resp == nil || resp.ToastType != "success" || resp.CardJSON == "" {
		t.Fatalf("response = %+v", resp)
	}
	if !strings.Contains(resp.CardJSON, "已提交你的决定") {
		t.Fatalf("processed card = %s", resp.CardJSON)
	}
	inputs.mu.Lock()
	claims := append([]turn.InputDecision(nil), inputs.claims...)
	inputs.mu.Unlock()
	if len(claims) != 1 || len(claims[0].Approvals) != 1 || !claims[0].Approvals[0].Approved {
		t.Fatalf("claims = %+v", claims)
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("continuation turn did not run")
	}
	// Give the goroutine time to finish finalizing its card and state update.
	deadline := time.Now().Add(2 * time.Second)
	for {
		calls := f.runner.calls()
		if len(calls) == 1 {
			if calls[0].Decision == nil || calls[0].Decision.Approvals[0].Approved != true {
				t.Fatalf("runner input = %+v", calls[0])
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("runner calls = %+v", calls)
		}
		time.Sleep(10 * time.Millisecond)
	}
	labels := f.card.snapshot()
	var created int
	for _, call := range labels {
		if call.Op == "create" {
			created++
		}
	}
	if created < 1 {
		t.Fatalf("cards created = %d, want the continuation card", created)
	}
}

func TestHandlerHitlEmbeddedSubmitUpdatesCardInPlace(t *testing.T) {
	inputs := &fakeInputs{}
	f := newHandlerFixture(t, func(opts *HandlerOptions) { opts.Inputs = inputs })
	ctx := context.Background()
	inputs.record = &turn.InputRecord{
		ID: "ir_1", ConversationID: "cv_1", UserID: "u_ou_user_1", AgentID: "ag_1",
		TaskID: "task-1", ContextID: "ctx-1", Status: turn.InputStatusOpen,
		LarkAppID: "la_1", LarkChatID: "oc_p2p_1", LarkMessageID: "om_req_1",
		LarkCardID: "card_orig", LarkCardSeq: 7,
		Request: turn.InputRequest{Kind: turn.InputRequestToolApproval, TaskID: "task-1", ContextID: "ctx-1",
			Hint:  "需要批准集群变更",
			Tools: []turn.ToolApprovalRequest{{ID: "tool-1", Name: "kubectl_apply", Args: json.RawMessage(`{"namespace":"mystore"}`)}}},
	}
	done := make(chan struct{})
	f.runner.result = turn.Result{State: turn.StateCompleted, Text: "恢复后的结果"}
	f.runner.emit = func(ctx context.Context, sink turn.Sink) {
		_ = sink.Delta(ctx, "恢复后的结果")
		select {
		case <-done:
		default:
			close(done)
		}
	}
	resp, err := f.h.HandleCardAction(ctx, f.rt, CardAction{
		OpenID: "ou_user_1", ChatID: "oc_p2p_1", MessageID: "om_req_1",
		Name: hitlCardActionSubmit, FormValue: map[string]any{"t0": "approve"},
	})
	if err != nil {
		t.Fatalf("HandleCardAction: %v", err)
	}
	if resp == nil || resp.ToastType != "success" {
		t.Fatalf("response = %+v", resp)
	}
	if resp.CardJSON != "" {
		t.Fatalf("embedded submit must not replace the whole card: %s", resp.CardJSON)
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("continuation did not start")
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		settings := f.card.callsOf("update_settings")
		if len(settings) >= 2 && strings.Contains(settings[len(settings)-1].Settings, `"streaming_mode":false`) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("card did not finalize on card_orig: settings=%+v calls=%+v", settings, f.card.snapshot())
		}
		time.Sleep(10 * time.Millisecond)
	}
	if created := f.card.callsOf("create"); len(created) != 0 {
		t.Fatalf("embedded submit created a new card: %+v", created)
	}
	if sent := f.card.callsOf("send_card"); len(sent) != 0 {
		t.Fatalf("embedded submit sent a new card: %+v", sent)
	}
	var historyBatch *cardCall
	for _, call := range f.card.callsOf("batch_update") {
		if strings.Contains(call.Content, "hitl_a17189454f45943") {
			copy := call
			historyBatch = &copy
			break
		}
	}
	if historyBatch == nil {
		t.Fatalf("no history batch on original card: %+v", f.card.callsOf("batch_update"))
	}
	if historyBatch.CardID != "card_orig" {
		t.Fatalf("history batch card = %q", historyBatch.CardID)
	}
	for _, want := range []string{"确认记录", "需要批准集群变更", "kubectl", "已批准", "delete_elements", "hitl_form", `"element_id":"answer"`} {
		if !strings.Contains(historyBatch.Content, want) {
			t.Errorf("history batch missing %q: %s", want, historyBatch.Content)
		}
	}
	var sawAnswer bool
	for _, call := range f.card.callsOf("update_element") {
		if call.CardID == "card_orig" && call.ElementID == CardElementAnswer && strings.Contains(call.Content, "恢复后的结果") {
			sawAnswer = true
		}
	}
	if !sawAnswer {
		t.Fatalf("resumed answer was not streamed into card_orig: %+v", f.card.callsOf("update_element"))
	}
}

func TestHandlerCancelTurnEmbeddedCard(t *testing.T) {
	inputs := &fakeInputs{}
	f := newHandlerFixture(t, func(opts *HandlerOptions) { opts.Inputs = inputs })
	ctx := context.Background()
	inputs.record = &turn.InputRecord{
		ID: "ir_1", ConversationID: "cv_1", UserID: "u_ou_user_1", AgentID: "ag_1",
		TaskID: "task-1", Status: turn.InputStatusOpen,
		LarkAppID: "la_1", LarkChatID: "oc_p2p_1", LarkMessageID: "om_req_1",
		LarkCardID: "card_orig", LarkCardSeq: 3,
		Request: turn.InputRequest{Kind: turn.InputRequestToolApproval, TaskID: "task-1"},
	}
	resp, err := f.h.HandleCardAction(ctx, f.rt, CardAction{
		OpenID: "ou_user_1", ChatID: "oc_p2p_1", MessageID: "om_req_1",
		Action: CardActionCancelTurn,
	})
	if err != nil {
		t.Fatalf("HandleCardAction: %v", err)
	}
	if resp == nil || resp.ToastType != "success" || resp.CardJSON != "" {
		t.Fatalf("response = %+v", resp)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		batches := f.card.callsOf("batch_update")
		if len(batches) == 1 {
			if batches[0].CardID != "card_orig" || batches[0].Seq != 4 ||
				!strings.Contains(batches[0].Content, "已取消等待") {
				t.Fatalf("batch = %+v", batches[0])
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("embedded cancel did not update the card: %+v", batches)
		}
		time.Sleep(10 * time.Millisecond)
	}
	inputs.mu.Lock()
	canceled := append([]string(nil), inputs.canceled...)
	inputs.mu.Unlock()
	if len(canceled) != 1 {
		t.Fatalf("canceled = %+v", canceled)
	}
}

func TestHandlerCancelTurnStopsRunningTurn(t *testing.T) {
	f := newHandlerFixture(t, nil)
	canceled := make(chan struct{})
	f.h.mu.Lock()
	f.h.running["la_1:oc_p2p_1"] = map[uint64]runningTurn{
		1: {cancel: func() { close(canceled) }, token: 1},
	}
	f.h.mu.Unlock()
	resp, err := f.h.HandleCardAction(context.Background(), f.rt, CardAction{
		OpenID: "ou_user_1", ChatID: "oc_p2p_1", Action: CardActionCancelTurn,
	})
	if err != nil {
		t.Fatalf("HandleCardAction: %v", err)
	}
	if resp == nil || resp.ToastType != "success" {
		t.Fatalf("response = %+v", resp)
	}
	select {
	case <-canceled:
	case <-time.After(time.Second):
		t.Fatal("running turn was not canceled")
	}
}

func TestHandlerPausedTurnSendsInteractiveCard(t *testing.T) {
	inputs := &fakeInputs{}
	f := newHandlerFixture(t, func(opts *HandlerOptions) { opts.Inputs = inputs })
	ctx := context.Background()
	msg := f.msg("apply")
	user, err := f.users.UpsertBotUser(ctx, msg.SenderOpenID, "", "", "")
	if err != nil {
		t.Fatalf("user: %v", err)
	}
	agent := testAgent("ag_1", "Research Agent")
	f.runner.result = turn.Result{
		State:     turn.StateInputRequired,
		TaskID:    "task-1",
		ContextID: "ctx-1",
		Pending: &turn.InputRequest{
			RecordID:  "ir_1",
			Kind:      turn.InputRequestToolApproval,
			TaskID:    "task-1",
			ContextID: "ctx-1",
			Tools:     []turn.ToolApprovalRequest{{ID: "tool-1", Name: "kubectl_apply"}},
		},
	}
	if err := f.h.runInputTurn(ctx, f.rt, targetFromMessage(msg), user, agent, turn.Input{
		UserID: user.ID, AgentID: agent.ID, ConversationID: "cv_1", Text: "apply",
		Source: turn.SourceLark, LarkAppID: "la_1", LarkChatID: msg.ChatID,
	}, "https://hub.example.com/?c=cv_1"); err != nil {
		t.Fatalf("runInputTurn: %v", err)
	}
	inputs.mu.Lock()
	attached := append([]string(nil), inputs.attached...)
	inputs.mu.Unlock()
	if len(attached) != 1 || !strings.Contains(attached[0], "ir_1|la_1|") ||
		!strings.Contains(attached[0], "|card_1|") {
		t.Fatalf("attached = %+v", attached)
	}
	var sawForm bool
	for _, call := range f.card.snapshot() {
		if call.Op == "batch_update" && strings.Contains(call.Content, `"tag":"form"`) && strings.Contains(call.Content, hitlCardActionSubmit) {
			sawForm = true
		}
	}
	if !sawForm {
		t.Fatal("paused turn did not embed the form into the original card")
	}
}

func TestHandlerHitlCardActionRejectsNonOwnerAndStale(t *testing.T) {
	inputs := &fakeInputs{}
	f := newHandlerFixture(t, func(opts *HandlerOptions) { opts.Inputs = inputs })
	ctx := context.Background()
	inputs.record = &turn.InputRecord{
		ID: "ir_1", ConversationID: "cv_1", UserID: "u_ou_user_1", AgentID: "ag_1",
		TaskID: "task-1", Status: turn.InputStatusOpen,
		LarkAppID: "la_1", LarkChatID: "oc_p2p_1", LarkMessageID: "om_req_1",
		Request: turn.InputRequest{Kind: turn.InputRequestToolApproval, TaskID: "task-1",
			Tools: []turn.ToolApprovalRequest{{ID: "tool-1", Name: "apply"}}},
	}
	resp, err := f.h.HandleCardAction(ctx, f.rt, CardAction{
		OpenID: "ou_other", ChatID: "oc_p2p_1", MessageID: "om_req_1",
		Name: hitlCardActionSubmit, FormValue: map[string]any{"t0": "approve"},
	})
	if err != nil {
		t.Fatalf("non-owner action: %v", err)
	}
	if resp == nil || resp.ToastType != "error" || !strings.Contains(resp.Toast, "仅发起") {
		t.Fatalf("non-owner response = %+v", resp)
	}
	inputs.record.Status = turn.InputStatusAnswered
	resp, err = f.h.HandleCardAction(ctx, f.rt, CardAction{
		OpenID: "ou_user_1", ChatID: "oc_p2p_1", MessageID: "om_req_1",
		Name: hitlCardActionSubmit, FormValue: map[string]any{"t0": "approve"},
	})
	if err != nil {
		t.Fatalf("stale action: %v", err)
	}
	if resp == nil || resp.ToastType != "info" || !strings.Contains(resp.Toast, "已处理") {
		t.Fatalf("stale response = %+v", resp)
	}
	if len(inputs.claims) != 0 {
		t.Fatalf("claims = %+v", inputs.claims)
	}
}

func TestHandlerHitlCancelAction(t *testing.T) {
	inputs := &fakeInputs{}
	f := newHandlerFixture(t, func(opts *HandlerOptions) { opts.Inputs = inputs })
	ctx := context.Background()
	inputs.record = &turn.InputRecord{
		ID: "ir_1", ConversationID: "cv_1", UserID: "u_ou_user_1", AgentID: "ag_1",
		TaskID: "task-1", Status: turn.InputStatusOpen,
		LarkAppID: "la_1", LarkChatID: "oc_p2p_1", LarkMessageID: "om_req_1",
		Request: turn.InputRequest{Kind: turn.InputRequestToolApproval, TaskID: "task-1"},
	}
	resp, err := f.h.HandleCardAction(ctx, f.rt, CardAction{
		OpenID: "ou_user_1", ChatID: "oc_p2p_1", MessageID: "om_req_1",
		Action: hitlCardActionCancel,
	})
	if err != nil {
		t.Fatalf("cancel action: %v", err)
	}
	if resp == nil || resp.ToastType != "success" || !strings.Contains(resp.CardJSON, "已取消") {
		t.Fatalf("cancel response = %+v", resp)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		inputs.mu.Lock()
		n := len(inputs.canceled)
		inputs.mu.Unlock()
		if n == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("cancel was not recorded")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

type fakeTurnFollower struct {
	mu      sync.Mutex
	turnIDs []string
	emit    func(context.Context, turn.Sink)
	result  turn.Result
	err     error
}

func (f *fakeTurnFollower) FollowTurn(ctx context.Context, turnID string, sink turn.Sink) (turn.Result, error) {
	f.mu.Lock()
	f.turnIDs = append(f.turnIDs, turnID)
	emit := f.emit
	res := f.result
	err := f.err
	f.mu.Unlock()
	if emit != nil {
		emit(ctx, sink)
	}
	return res, err
}

func TestSinkResumeContinuesOriginalCardWithHistory(t *testing.T) {
	card := &fakeCard{}
	sink := NewSink(SinkOptions{
		API:      card,
		Throttle: NoopThrottle(),
		Title:    "Agent",
		ChatID:   "oc_1",
		Logger:   testLogger(),
		Now:      time.Now,
		Resume: &CardResume{
			CardID:           "card_orig",
			MessageID:        "om_orig",
			Seq:              7,
			HistoryMarkdown:  "**确认记录**\n问题与选择",
			HistoryElementID: "hitl_a17189454f45943",
		},
	})
	ctx := context.Background()
	if err := sink.Open(ctx); err != nil {
		t.Fatalf("resume open: %v", err)
	}
	if created := card.callsOf("create"); len(created) != 0 {
		t.Fatalf("resume must not create a card: %+v", created)
	}
	if sent := card.callsOf("send_card"); len(sent) != 0 {
		t.Fatalf("resume must not send a card: %+v", sent)
	}
	settings := card.callsOf("update_settings")
	if len(settings) != 1 || settings[0].CardID != "card_orig" || settings[0].Seq != 8 ||
		!strings.Contains(settings[0].Settings, `"streaming_mode":true`) {
		t.Fatalf("resume settings = %+v", settings)
	}
	batches := card.callsOf("batch_update")
	if len(batches) != 1 || batches[0].CardID != "card_orig" || batches[0].Seq != 9 {
		t.Fatalf("resume batch = %+v", batches)
	}
	for _, want := range []string{"hitl_a17189454f45943", "问题与选择", "delete_elements", "hitl_form", `"element_id":"answer"`, `"element_id":"activity"`} {
		if !strings.Contains(batches[0].Content, want) {
			t.Errorf("resume batch missing %q: %s", want, batches[0].Content)
		}
	}
	if err := sink.Delta(ctx, "新的回答"); err != nil {
		t.Fatal(err)
	}
	if err := sink.Finish(ctx, turn.Result{State: turn.StateCompleted, Text: "新的回答"}); err != nil {
		t.Fatal(err)
	}
	var sawAnswer bool
	for _, call := range card.callsOf("update_element") {
		if call.CardID == "card_orig" && call.ElementID == CardElementAnswer && call.Content == "新的回答" {
			sawAnswer = true
		}
	}
	if !sawAnswer {
		t.Fatalf("resumed answer not written to original card: %+v", card.callsOf("update_element"))
	}
	if sink.CardID() != "card_orig" || sink.MessageID() != "om_orig" {
		t.Fatalf("identity = %s/%s", sink.CardID(), sink.MessageID())
	}
}

func TestHandlerSyncInputAnsweredFollowsTurnOnOriginalCard(t *testing.T) {
	inputs := &fakeInputs{}
	follower := &fakeTurnFollower{
		result: turn.Result{State: turn.StateCompleted, Text: "网页确认后的结果"},
	}
	f := newHandlerFixture(t, func(opts *HandlerOptions) {
		opts.Inputs = inputs
		opts.Turns = follower
	})
	rec := &turn.InputRecord{
		ID: "ir_1", ConversationID: "cv_1", UserID: "u_ou_user_1", AgentID: "ag_1",
		LarkAppID: "la_1", LarkChatID: "oc_p2p_1", LarkMessageID: "om_req_1",
		LarkCardID: "card_orig", LarkCardSeq: 7,
		Request: turn.InputRequest{
			Kind:  turn.InputRequestToolApproval,
			Hint:  "需要批准集群变更",
			Tools: []turn.ToolApprovalRequest{{ID: "tool-1", Name: "kubectl_apply", Args: json.RawMessage(`{"namespace":"mystore"}`)}},
		},
	}
	decision := turn.InputDecision{
		Kind:      turn.InputRequestToolApproval,
		Approvals: []turn.ToolApprovalDecision{{ID: "tool-1", Approved: false, RejectionReason: "范围太大"}},
	}
	f.h.SyncInputAnswered(context.Background(), f.rt, rec, decision, "tr_web_2")
	if created := f.card.callsOf("create"); len(created) != 0 {
		t.Fatalf("web sync created a new card: %+v", created)
	}
	if sent := f.card.callsOf("send_card"); len(sent) != 0 {
		t.Fatalf("web sync sent a new card: %+v", sent)
	}
	follower.mu.Lock()
	turnIDs := append([]string(nil), follower.turnIDs...)
	follower.mu.Unlock()
	if len(turnIDs) != 1 || turnIDs[0] != "tr_web_2" {
		t.Fatalf("followed turns = %v", turnIDs)
	}
	var history string
	for _, call := range f.card.callsOf("batch_update") {
		if strings.Contains(call.Content, "hitl_a17189454f45943") {
			history = call.Content
		}
	}
	for _, want := range []string{"确认记录", "需要批准集群变更", "kubectl", "已拒绝", "范围太大", "hitl_form"} {
		if !strings.Contains(history, want) {
			t.Errorf("history missing %q: %s", want, history)
		}
	}
	var sawAnswer bool
	for _, call := range f.card.callsOf("update_element") {
		if call.CardID == "card_orig" && call.ElementID == CardElementAnswer && strings.Contains(call.Content, "网页确认后的结果") {
			sawAnswer = true
		}
	}
	if !sawAnswer {
		t.Fatalf("web-synced answer missing on card_orig: %+v", f.card.callsOf("update_element"))
	}
	settings := f.card.callsOf("update_settings")
	if len(settings) < 2 || !strings.Contains(settings[len(settings)-1].Settings, `"streaming_mode":false`) {
		t.Fatalf("web-synced card did not finalize: %+v", settings)
	}
}

func TestHandlerSyncInputAnsweredEmbedsNextPauseOnSameCard(t *testing.T) {
	inputs := &fakeInputs{}
	follower := &fakeTurnFollower{
		result: turn.Result{
			State: turn.StateInputRequired,
			Text:  "请选择区域",
			Pending: &turn.InputRequest{
				RecordID: "ir_2",
				Kind:     turn.InputRequestAskUser,
				Text:     "请选择区域",
				Questions: []turn.AskUserQuestion{{
					Question: "Which region?", Choices: []string{"us-east-1", "eu-west-1"},
				}},
			},
		},
	}
	f := newHandlerFixture(t, func(opts *HandlerOptions) {
		opts.Inputs = inputs
		opts.Turns = follower
	})
	rec := &turn.InputRecord{
		ID: "ir_1", ConversationID: "cv_1", UserID: "u_ou_user_1", AgentID: "ag_1",
		LarkAppID: "la_1", LarkChatID: "oc_p2p_1", LarkMessageID: "om_req_1",
		LarkCardID: "card_orig", LarkCardSeq: 7,
		Request: turn.InputRequest{Kind: turn.InputRequestToolApproval,
			Tools: []turn.ToolApprovalRequest{{ID: "tool-1", Name: "apply"}}},
	}
	decision := turn.InputDecision{Kind: turn.InputRequestToolApproval,
		Approvals: []turn.ToolApprovalDecision{{ID: "tool-1", Approved: true}}}
	f.h.SyncInputAnswered(context.Background(), f.rt, rec, decision, "tr_web_2")
	var sawForm bool
	for _, call := range f.card.callsOf("batch_update") {
		if call.CardID == "card_orig" && strings.Contains(call.Content, `"tag":"form"`) && strings.Contains(call.Content, "hitl_submit") {
			sawForm = true
		}
	}
	if !sawForm {
		t.Fatalf("next pause did not embed a form on card_orig: %+v", f.card.callsOf("batch_update"))
	}
	inputs.mu.Lock()
	attached := append([]string(nil), inputs.attached...)
	inputs.mu.Unlock()
	if len(attached) != 1 || !strings.HasPrefix(attached[0], "ir_2|la_1|oc_p2p_1||om_req_1|card_orig|") {
		t.Fatalf("attached = %+v", attached)
	}
	if created := f.card.callsOf("create"); len(created) != 0 {
		t.Fatalf("second pause created a new card: %+v", created)
	}
}

func TestHandlerSyncInputCanceledUpdatesOriginalCard(t *testing.T) {
	f := newHandlerFixture(t, nil)
	rec := &turn.InputRecord{
		ID: "ir_1", ConversationID: "cv_1", UserID: "u_ou_user_1", AgentID: "ag_1",
		LarkAppID: "la_1", LarkChatID: "oc_p2p_1", LarkMessageID: "om_req_1",
		LarkCardID: "card_orig", LarkCardSeq: 3,
	}
	f.h.SyncInputCanceled(context.Background(), f.rt, rec)
	batches := f.card.callsOf("batch_update")
	if len(batches) != 1 || batches[0].CardID != "card_orig" || batches[0].Seq != 4 ||
		!strings.Contains(batches[0].Content, "已取消等待") {
		t.Fatalf("cancel sync batch = %+v", batches)
	}
	if created := f.card.callsOf("create"); len(created) != 0 {
		t.Fatalf("cancel sync created a card: %+v", created)
	}
}

func TestHandlerPausedTurnFallsBackToTextWithoutSecondCard(t *testing.T) {
	inputs := &fakeInputs{}
	f := newHandlerFixture(t, func(opts *HandlerOptions) { opts.Inputs = inputs })
	f.card.batchErr = errors.New("lark cardkit.batch_update: code=500 msg=boom")
	ctx := context.Background()
	msg := f.msg("apply")
	user, err := f.users.UpsertBotUser(ctx, msg.SenderOpenID, "", "", "")
	if err != nil {
		t.Fatalf("user: %v", err)
	}
	agent := testAgent("ag_1", "Research Agent")
	f.runner.result = turn.Result{
		State:  turn.StateInputRequired,
		TaskID: "task-1",
		Pending: &turn.InputRequest{
			RecordID: "ir_1", Kind: turn.InputRequestToolApproval,
			Tools: []turn.ToolApprovalRequest{{ID: "tool-1", Name: "kubectl_apply"}},
		},
	}
	if err := f.h.runInputTurn(ctx, f.rt, targetFromMessage(msg), user, agent, turn.Input{
		UserID: user.ID, AgentID: agent.ID, ConversationID: "cv_1", Text: "apply",
		Source: turn.SourceLark, LarkAppID: "la_1", LarkChatID: msg.ChatID,
	}, "https://hub.example.com/?c=cv_1"); err != nil {
		t.Fatalf("runInputTurn: %v", err)
	}
	if created := f.card.callsOf("create"); len(created) != 1 {
		t.Fatalf("cards created = %d, want only the turn card", len(created))
	}
	texts := f.card.callsOf("send_text")
	if len(texts) != 1 || !strings.Contains(texts[0].Text, "当前卡片暂时不可用") ||
		!strings.Contains(texts[0].Text, "https://hub.example.com/?c=cv_1") {
		t.Fatalf("fallback texts = %+v", texts)
	}
}

type fakeCanceler struct {
	mu    sync.Mutex
	calls []string
}

func (f *fakeCanceler) CancelTurn(_ context.Context, userID, turnID string) (bool, error) {
	f.mu.Lock()
	f.calls = append(f.calls, userID+":"+turnID)
	f.mu.Unlock()
	return true, nil
}

type blockingFollower struct {
	started chan struct{}
	release chan struct{}
}

func (f *blockingFollower) FollowTurn(_ context.Context, _ string, _ turn.Sink) (turn.Result, error) {
	close(f.started)
	<-f.release
	return turn.Result{State: turn.StateCanceled}, nil
}

func TestHandlerSyncInputAnsweredStopButtonCancelsWebTurn(t *testing.T) {
	inputs := &fakeInputs{}
	follower := &blockingFollower{started: make(chan struct{}), release: make(chan struct{})}
	canceler := &fakeCanceler{}
	f := newHandlerFixture(t, func(opts *HandlerOptions) {
		opts.Inputs = inputs
		opts.Turns = follower
		opts.Canceler = canceler
	})
	rec := &turn.InputRecord{
		ID: "ir_1", ConversationID: "cv_1", UserID: "u_ou_user_1", AgentID: "ag_1",
		LarkAppID: "la_1", LarkChatID: "oc_p2p_1", LarkMessageID: "om_req_1",
		LarkCardID: "card_orig", LarkCardSeq: 7,
		Request: turn.InputRequest{Kind: turn.InputRequestToolApproval},
	}
	decision := turn.InputDecision{Kind: turn.InputRequestToolApproval}
	done := make(chan struct{})
	go func() {
		defer close(done)
		f.h.SyncInputAnswered(context.Background(), f.rt, rec, decision, "tr_web_2")
	}()
	select {
	case <-follower.started:
	case <-time.After(2 * time.Second):
		t.Fatal("web-synced follower did not start")
	}
	resp, err := f.h.HandleCardAction(context.Background(), f.rt, CardAction{
		OpenID: "ou_user_1", ChatID: "oc_p2p_1", MessageID: "om_req_1",
		Action: CardActionCancelTurn,
	})
	if err != nil {
		t.Fatalf("cancel callback: %v", err)
	}
	if resp == nil || resp.ToastType != "success" {
		t.Fatalf("cancel response = %+v", resp)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		canceler.mu.Lock()
		calls := append([]string(nil), canceler.calls...)
		canceler.mu.Unlock()
		if len(calls) == 1 {
			if calls[0] != "u_ou_user_1:tr_web_2" {
				t.Fatalf("cancel calls = %v", calls)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("web turn was not canceled through the card stop button: %v", calls)
		}
		time.Sleep(10 * time.Millisecond)
	}
	close(follower.release)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("sync did not finish after cancel")
	}
}

func TestBuildInputHistoryMarkdownAskUserPreservesQuestionAndChoice(t *testing.T) {
	req := &turn.InputRequest{
		Kind: turn.InputRequestAskUser,
		Text: "需要人工确认",
		Questions: []turn.AskUserQuestion{
			{Question: "Which region?", Choices: []string{"us-east-1", "eu-west-1"}},
			{Question: "Anything else?"},
		},
	}
	decision := &turn.InputDecision{
		Kind:    turn.InputRequestAskUser,
		Answers: [][]string{{"eu-west-1"}, {"pep"}},
		Note:    "注意窗口",
	}
	got := BuildInputHistoryMarkdown(req, decision, false)
	for _, want := range []string{"确认记录", "需要人工确认", "Which region?", "eu-west-1", "Anything else?", "pep", "注意窗口"} {
		if !strings.Contains(got, want) {
			t.Errorf("history missing %q: %s", want, got)
		}
	}
	canceled := BuildInputHistoryMarkdown(req, nil, true)
	for _, want := range []string{"Which region?", "已取消", "已取消等待"} {
		if !strings.Contains(canceled, want) {
			t.Errorf("canceled history missing %q: %s", want, canceled)
		}
	}
}

func TestHistoryElementIDFitsCardKitLimit(t *testing.T) {
	for _, recordID := range []string{"", "ir_1", "ir_01a2a124c2927a8fa0deebf5caa8ee03"} {
		got := historyElementID(recordID)
		if len(got) == 0 || len(got) > 20 {
			t.Fatalf("history element id %q has invalid length %d", got, len(got))
		}
		for i, r := range got {
			valid := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_'
			if i == 0 {
				valid = (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
			}
			if !valid {
				t.Fatalf("history element id %q contains invalid char %q", got, r)
			}
		}
	}
}
