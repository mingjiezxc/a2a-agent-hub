package a2a

import (
	"context"
	"encoding/json"
	"iter"
	"slices"
	"strings"
	"testing"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv"

	"github.com/mingjiezxc/a2a-agent-hub/internal/turn"
)

func hitlMessage(payload map[string]any) *a2a.Message {
	msg := a2a.NewMessageForTask(a2a.MessageRoleAgent, a2a.TaskInfo{TaskID: "task-1", ContextID: "ctx-1"},
		a2a.NewTextPart("请确认"))
	msg.Extensions = []string{kagentHITLExtensionKey}
	msg.Metadata = map[string]any{kagentHITLExtensionKey: payload}
	return msg
}

func TestParseHITLToolApproval(t *testing.T) {
	msg := hitlMessage(map[string]any{
		"type": "tool_approval_request",
		"hint": "Apply changes requires approval",
		"tools": []any{
			map[string]any{
				"id": "tool-1", "call_id": "call-1", "name": "kubectl_apply",
				"args": map[string]any{"namespace": "kagent", "image": "example:v2"},
			},
		},
	})
	req, found := ParseHITLRequest(msg)
	if !found {
		t.Fatal("found = false")
	}
	if req.Kind != turn.InputRequestToolApproval {
		t.Fatalf("kind = %q", req.Kind)
	}
	if req.Hint != "Apply changes requires approval" || req.Text != "请确认" {
		t.Fatalf("hint/text = %q/%q", req.Hint, req.Text)
	}
	if len(req.Tools) != 1 || req.Tools[0].ID != "tool-1" || req.Tools[0].CallID != "call-1" || req.Tools[0].Name != "kubectl_apply" {
		t.Fatalf("tools = %+v", req.Tools)
	}
	var args map[string]any
	if err := json.Unmarshal(req.Tools[0].Args, &args); err != nil || args["namespace"] != "kagent" {
		t.Fatalf("args = %s err=%v", req.Tools[0].Args, err)
	}
}

func TestParseHITLAskUserAndNested(t *testing.T) {
	msg := hitlMessage(map[string]any{
		"type": "ask_user_request",
		"id":   "q-1",
		"questions": []any{
			map[string]any{"question": "Which region?", "choices": []any{"us-east-1", "eu-west-1"}, "multiple": false},
			map[string]any{"question": "Anything else?"},
		},
	})
	req, found := ParseHITLRequest(msg)
	if !found || req.Kind != turn.InputRequestAskUser || req.ID != "q-1" {
		t.Fatalf("req = %+v found=%v", req, found)
	}
	if len(req.Questions) != 2 || len(req.Questions[0].Choices) != 2 || req.Questions[0].Multiple {
		t.Fatalf("questions = %+v", req.Questions)
	}
	if len(req.Questions[1].Choices) != 0 {
		t.Fatalf("free text question choices = %v", req.Questions[1].Choices)
	}

	nested := hitlMessage(map[string]any{
		"type": "tool_approval_request",
		"tools": []any{
			map[string]any{"id": "parent-1", "name": "invoke_agent"},
		},
		"nested": map[string]any{
			"subagent_name": "child-agent",
			"tools": []any{
				map[string]any{"id": "child-tool-1", "name": "delete_pod"},
			},
		},
	})
	req, found = ParseHITLRequest(nested)
	if !found || req.Kind != turn.InputRequestToolApproval || req.AskedBy != "child-agent" {
		t.Fatalf("nested req = %+v found=%v", req, found)
	}
	if len(req.Tools) != 1 || req.Tools[0].ID != "child-tool-1" {
		t.Fatalf("nested tools = %+v", req.Tools)
	}

	nestedAsk := hitlMessage(map[string]any{
		"type":      "ask_user_request",
		"questions": []any{map[string]any{"question": "Continue?"}},
		"nested": map[string]any{
			"subagent_name": "child-agent",
			"tools":         []any{map[string]any{"id": "child-q-1", "name": "ask_user"}},
		},
	})
	req, found = ParseHITLRequest(nestedAsk)
	if !found || req.Kind != turn.InputRequestAskUser || req.ID != "child-q-1" || req.AskedBy != "child-agent" {
		t.Fatalf("nested ask = %+v found=%v", req, found)
	}
}

func TestParseHITLRequiresDeclarationAndHandlesUnknown(t *testing.T) {
	msg := hitlMessage(map[string]any{"type": "tool_approval_request", "tools": []any{map[string]any{"id": "1", "name": "x"}}})
	msg.Extensions = nil
	if req, found := ParseHITLRequest(msg); found || req != nil {
		t.Fatalf("undeclared payload accepted: %+v", req)
	}
	legacy := a2a.NewMessageForTask(a2a.MessageRoleAgent, a2a.TaskInfo{TaskID: "t", ContextID: "c"}, a2a.NewTextPart("need input"))
	if req, found := ParseHITLRequest(legacy); found || req != nil {
		t.Fatalf("legacy message = %+v found=%v", req, found)
	}
	unknown := hitlMessage(map[string]any{"type": "future_request"})
	req, found := ParseHITLRequest(unknown)
	if !found || req.Kind != turn.InputRequestUnknown || req.UnknownType != "future_request" {
		t.Fatalf("unknown = %+v found=%v", req, found)
	}
	malformed := hitlMessage(map[string]any{"type": "ask_user_request", "id": "x", "questions": []any{}})
	req, found = ParseHITLRequest(malformed)
	if !found || req.Kind != turn.InputRequestUnknown {
		t.Fatalf("malformed = %+v found=%v", req, found)
	}
}

func TestHITLResponseMessage(t *testing.T) {
	req := &turn.InputRequest{
		Kind:      turn.InputRequestToolApproval,
		TaskID:    "task-1",
		ContextID: "ctx-1",
		Tools: []turn.ToolApprovalRequest{
			{ID: "a", Name: "apply"},
			{ID: "b", Name: "delete"},
		},
	}
	decision := &turn.InputDecision{
		Kind: turn.InputRequestToolApproval,
		Approvals: []turn.ToolApprovalDecision{
			{ID: "a", Approved: true},
			{ID: "b", Approved: false, RejectionReason: "out of scope"},
		},
	}
	msg, err := NewDecisionMessage("", req, decision, CallMeta{UserID: "u", AgentID: "a", TraceID: "t"})
	if err != nil {
		t.Fatalf("build message: %v", err)
	}
	if string(msg.TaskID) != "task-1" || msg.ContextID != "ctx-1" {
		t.Fatalf("task/context = %s/%s", msg.TaskID, msg.ContextID)
	}
	if !slices.Contains(msg.Extensions, kagentHITLExtensionKey) {
		t.Fatalf("extensions = %v", msg.Extensions)
	}
	if _, ok := msg.Metadata[hubMetadataKey]; !ok {
		t.Fatalf("hub metadata missing: %v", msg.Metadata)
	}
	payload, ok := msg.Metadata[kagentHITLExtensionKey].(map[string]any)
	if !ok || payload["type"] != "tool_approval_response" {
		t.Fatalf("payload = %#v", msg.Metadata[kagentHITLExtensionKey])
	}
	approvals, _ := payload["approvals"].([]map[string]any)
	if len(approvals) != 2 || approvals[1]["approved"] != false || approvals[1]["rejection_reason"] != "out of scope" {
		t.Fatalf("approvals = %#v", payload["approvals"])
	}
	if text := messageText(msg); !strings.Contains(text, "已批准工具：apply") || !strings.Contains(text, "已拒绝工具：delete") {
		t.Fatalf("text = %q", text)
	}

	askReq := &turn.InputRequest{
		Kind:      turn.InputRequestAskUser,
		ID:        "q-1",
		TaskID:    "task-2",
		Questions: []turn.AskUserQuestion{{Question: "Region?", Choices: []string{"a", "b"}}},
	}
	askMsg, err := NewDecisionMessage("", askReq, &turn.InputDecision{
		Kind: turn.InputRequestAskUser, RequestID: "q-1", Answers: [][]string{{"b"}},
	}, CallMeta{})
	if err != nil {
		t.Fatalf("ask message: %v", err)
	}
	askPayload := askMsg.Metadata[kagentHITLExtensionKey].(map[string]any)
	if askPayload["type"] != "ask_user_response" || askPayload["id"] != "q-1" {
		t.Fatalf("ask payload = %#v", askPayload)
	}
}

func TestHITLPayloadCarriesNoteCompatibly(t *testing.T) {
	toolReq := &turn.InputRequest{
		Kind:   turn.InputRequestToolApproval,
		TaskID: "task-1",
		Tools: []turn.ToolApprovalRequest{
			{ID: "a", Name: "apply"},
			{ID: "b", Name: "delete"},
		},
	}
	// Rejected with an existing reason: the note is appended after it.
	decision := &turn.InputDecision{
		Kind: turn.InputRequestToolApproval,
		Note: "先灰度\n再全量",
		Approvals: []turn.ToolApprovalDecision{
			{ID: "a", Approved: true},
			{ID: "b", Approved: false, RejectionReason: "out of scope"},
		},
	}
	payload, err := HITLPayload(toolReq, decision)
	if err != nil {
		t.Fatalf("payload: %v", err)
	}
	approvals := payload["approvals"].([]map[string]any)
	if approvals[1]["rejection_reason"] != "out of scope\n备注：先灰度\n再全量" {
		t.Fatalf("rejection_reason = %q", approvals[1]["rejection_reason"])
	}
	if _, has := payload["note"]; has {
		t.Fatal("note must not be sent as an unknown protocol field")
	}
	// Rejected without a reason: the note becomes the reason.
	decision2 := &turn.InputDecision{
		Kind:      turn.InputRequestToolApproval,
		Note:      "风险高",
		Approvals: []turn.ToolApprovalDecision{{ID: "a", Approved: true}, {ID: "b", Approved: false}},
	}
	payload2, err := HITLPayload(toolReq, decision2)
	if err != nil {
		t.Fatalf("payload2: %v", err)
	}
	if got := payload2["approvals"].([]map[string]any)[1]["rejection_reason"]; got != "备注：风险高" {
		t.Fatalf("rejection_reason = %#v", got)
	}
	// All approved: payload unchanged, the Hub sends the follow-up instead.
	allApproved := &turn.InputDecision{
		Kind:      turn.InputRequestToolApproval,
		Note:      "备注",
		Approvals: []turn.ToolApprovalDecision{{ID: "a", Approved: true}, {ID: "b", Approved: true}},
	}
	payload3, err := HITLPayload(toolReq, allApproved)
	if err != nil {
		t.Fatalf("payload3: %v", err)
	}
	if _, has := payload3["approvals"].([]map[string]any)[0]["rejection_reason"]; has {
		t.Fatalf("all-approved response gained a note field: %#v", payload3)
	}

	askReq := &turn.InputRequest{
		Kind:      turn.InputRequestAskUser,
		ID:        "q-1",
		TaskID:    "task-2",
		Questions: []turn.AskUserQuestion{{Question: "Region?", Choices: []string{"a", "b"}}, {Question: "Why?"}},
	}
	askPayload, err := HITLPayload(askReq, &turn.InputDecision{
		Kind: turn.InputRequestAskUser, RequestID: "q-1", Note: "多行\n备注",
		Answers: [][]string{{"b"}, {"because"}},
	})
	if err != nil {
		t.Fatalf("ask payload: %v", err)
	}
	answers := askPayload["answers"].([]map[string]any)
	first := answers[0]["answer"].([]string)
	if len(first) != 1 || first[0] != "b\n备注：多行\n备注" {
		t.Fatalf("first answer = %#v", first)
	}
	if second := answers[1]["answer"].([]string); second[0] != "because" {
		t.Fatalf("second answer = %#v", second)
	}
}

func TestValidateDecisionNoteLength(t *testing.T) {
	req := &turn.InputRequest{
		Kind:  turn.InputRequestToolApproval,
		Tools: []turn.ToolApprovalRequest{{ID: "a", Name: "apply"}},
	}
	base := turn.InputDecision{
		Kind:      turn.InputRequestToolApproval,
		Approvals: []turn.ToolApprovalDecision{{ID: "a", Approved: true}},
	}
	base.Note = strings.Repeat("长", 2000)
	if err := turn.ValidateInputDecision(req, &base); err != nil {
		t.Fatalf("2000-char note rejected: %v", err)
	}
	base.Note = strings.Repeat("长", 2001)
	if err := turn.ValidateInputDecision(req, &base); err == nil {
		t.Fatal("2001-char note accepted")
	}
}

func TestHITLValidationRejectsIncompleteDecisions(t *testing.T) {
	req := &turn.InputRequest{
		Kind: turn.InputRequestAskUser, ID: "q-1",
		Questions: []turn.AskUserQuestion{
			{Question: "one?", Choices: []string{"a", "b"}},
			{Question: "two?"},
		},
	}
	cases := []turn.InputDecision{
		{Kind: turn.InputRequestAskUser, RequestID: "q-1", Answers: [][]string{{"a"}}},
		{Kind: turn.InputRequestAskUser, RequestID: "wrong", Answers: [][]string{{"a"}, {"x"}}},
		{Kind: turn.InputRequestAskUser, RequestID: "q-1", Answers: [][]string{{"c"}, {"x"}}},
		{Kind: turn.InputRequestAskUser, RequestID: "q-1", Answers: [][]string{{"a", "b"}, {"x"}}},
	}
	for i, decision := range cases {
		if err := turn.ValidateInputDecision(req, &decision); err == nil {
			t.Errorf("case %d accepted: %+v", i, decision)
		}
	}
	toolReq := &turn.InputRequest{
		Kind:  turn.InputRequestToolApproval,
		Tools: []turn.ToolApprovalRequest{{ID: "a", Name: "x"}, {ID: "b", Name: "y"}},
	}
	bad := []turn.InputDecision{
		{Kind: turn.InputRequestToolApproval, Approvals: []turn.ToolApprovalDecision{{ID: "a", Approved: true}}},
		{Kind: turn.InputRequestToolApproval, Approvals: []turn.ToolApprovalDecision{{ID: "a", Approved: true}, {ID: "a", Approved: false}}},
		{Kind: turn.InputRequestToolApproval, Approvals: []turn.ToolApprovalDecision{{ID: "a", Approved: true}, {ID: "c", Approved: false}}},
	}
	for i, decision := range bad {
		if err := turn.ValidateInputDecision(toolReq, &decision); err == nil {
			t.Errorf("tool case %d accepted: %+v", i, decision)
		}
	}
}

func TestSendTurnActivatesHITLOnlyWhenRequestedAndAdvertised(t *testing.T) {
	for _, tc := range []struct {
		name       string
		advertised bool
		hitl       bool
		want       bool
	}{
		{"advertised and requested", true, true, true},
		{"not requested", true, false, false},
		{"not advertised", false, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			executor := a2asrv.AgentExecutorFunc(func(ctx context.Context, ec *a2asrv.ExecutorContext) iter.Seq2[a2a.Event, error] {
				return func(yield func(a2a.Event, error) bool) {
					msg := a2a.NewMessage(a2a.MessageRoleAgent, a2a.NewTextPart("done"))
					msg.TaskID = a2a.TaskID("task-1")
					msg.ContextID = "ctx-1"
					yield(msg, nil)
				}
			})
			var exts []a2a.AgentExtension
			if tc.advertised {
				exts = append(exts, a2a.AgentExtension{URI: kagentHITLExtensionKey})
			}
			agent := newFakeAgentWithExtensions(t, executor, true, exts...)
			factory := newFactory(t, true)
			client := mustCaller(t, factory, targetFor(agent, Auth{}))
			msg := NewUserMessage("hi", "", "", CallMeta{UserID: "u", AgentID: "a"})
			if _, err := client.SendTurn(context.Background(), msg, CallMeta{UserID: "u", AgentID: "a", HITL: tc.hitl}, turn.NoopSink{}); err != nil {
				t.Fatalf("send: %v", err)
			}
			got := agent.lastHeader(a2a.SvcParamExtensions)
			has := false
			for _, uri := range strings.Split(got, ",") {
				if strings.TrimSpace(uri) == kagentHITLExtensionKey {
					has = true
				}
			}
			if has != tc.want {
				t.Fatalf("A2A-Extensions = %q, want HITL %v", got, tc.want)
			}
		})
	}
}

func TestSendTurnSurfacesHITLRequestAndContinuesSameTask(t *testing.T) {
	var (
		firstTaskID string
		gotMessage  *a2a.Message
	)
	executor := a2asrv.AgentExecutorFunc(func(ctx context.Context, ec *a2asrv.ExecutorContext) iter.Seq2[a2a.Event, error] {
		return func(yield func(a2a.Event, error) bool) {
			if ec.StoredTask == nil {
				if !yield(a2a.NewSubmittedTask(ec, ec.Message), nil) {
					return
				}
				msg := a2a.NewMessageForTask(a2a.MessageRoleAgent, ec, a2a.NewTextPart("Apply requires approval"))
				msg.Extensions = []string{kagentHITLExtensionKey}
				msg.Metadata = map[string]any{
					kagentHITLExtensionKey: map[string]any{
						"type": "tool_approval_request",
						"tools": []any{map[string]any{
							"id": "tool-1", "call_id": "call-1", "name": "kubectl_apply",
							"args": map[string]any{"namespace": "kagent"},
						}},
					},
				}
				firstTaskID = string(ec.TaskID)
				yield(a2a.NewStatusUpdateEvent(ec, a2a.TaskStateInputRequired, msg), nil)
				return
			}
			gotMessage = ec.Message
			done := a2a.NewMessageForTask(a2a.MessageRoleAgent, ec, a2a.NewTextPart("applied"))
			yield(a2a.NewStatusUpdateEvent(ec, a2a.TaskStateCompleted, done), nil)
		}
	})
	agent := newFakeAgentWithExtensions(t, executor, true,
		a2a.AgentExtension{URI: kagentHITLExtensionKey})
	factory := newFactory(t, true)
	caller := mustCaller(t, factory, targetFor(agent, Auth{}))
	meta := CallMeta{UserID: "u_1", AgentID: "ag_test", HITL: true}

	res, err := caller.SendTurn(context.Background(), NewUserMessage("apply", "", "", meta), meta, turn.NoopSink{})
	if err != nil {
		t.Fatalf("first send: %v", err)
	}
	if res.State != turn.StateInputRequired {
		t.Fatalf("state = %q", res.State)
	}
	if res.Pending == nil || res.Pending.Kind != turn.InputRequestToolApproval || len(res.Pending.Tools) != 1 {
		t.Fatalf("pending = %+v", res.Pending)
	}
	if res.Pending.TaskID != res.TaskID || res.Pending.ContextID != res.ContextID {
		t.Fatalf("pending task/context = %s/%s, result = %s/%s",
			res.Pending.TaskID, res.Pending.ContextID, res.TaskID, res.ContextID)
	}
	if res.TaskID == "" || res.TaskID != firstTaskID {
		t.Fatalf("task id = %q, server task = %q", res.TaskID, firstTaskID)
	}

	decision := &turn.InputDecision{
		Kind:      turn.InputRequestToolApproval,
		Approvals: []turn.ToolApprovalDecision{{ID: "tool-1", Approved: true}},
	}
	decisionMsg, err := NewDecisionMessage("", res.Pending, decision, meta)
	if err != nil {
		t.Fatalf("decision message: %v", err)
	}
	res2, err := caller.SendTurn(context.Background(), decisionMsg, meta, turn.NoopSink{})
	if err != nil {
		t.Fatalf("second send: %v", err)
	}
	if res2.State != turn.StateCompleted || res2.TaskID != res.TaskID {
		t.Fatalf("second result = %+v", res2)
	}
	if gotMessage == nil {
		t.Fatal("continuation message not received")
	}
	if string(gotMessage.TaskID) != res.TaskID || gotMessage.ContextID != res.ContextID {
		t.Fatalf("continuation task/context = %s/%s", gotMessage.TaskID, gotMessage.ContextID)
	}
	if !slices.Contains(gotMessage.Extensions, kagentHITLExtensionKey) {
		t.Fatalf("continuation extensions = %v", gotMessage.Extensions)
	}
	payload, ok := gotMessage.Metadata[kagentHITLExtensionKey].(map[string]any)
	if !ok || payload["type"] != "tool_approval_response" {
		t.Fatalf("continuation metadata = %#v", gotMessage.Metadata)
	}
}

func TestSendTurnCombinesUsageAndHITLExtensionsInOneHeader(t *testing.T) {
	executor := a2asrv.AgentExecutorFunc(func(ctx context.Context, ec *a2asrv.ExecutorContext) iter.Seq2[a2a.Event, error] {
		return func(yield func(a2a.Event, error) bool) {
			msg := a2a.NewMessage(a2a.MessageRoleAgent, a2a.NewTextPart("done"))
			msg.TaskID = a2a.TaskID("task-1")
			msg.ContextID = "ctx-1"
			yield(msg, nil)
		}
	})
	agent := newFakeAgentWithExtensions(t, executor, true,
		a2a.AgentExtension{URI: kagentUsageExtensionKey},
		a2a.AgentExtension{URI: kagentHITLExtensionKey})
	caller := mustCaller(t, newFactory(t, true), targetFor(agent, Auth{}))
	meta := CallMeta{UserID: "u", AgentID: "a", HITL: true}
	if _, err := caller.SendTurn(context.Background(), NewUserMessage("hi", "", "", meta), meta, turn.NoopSink{}); err != nil {
		t.Fatalf("send: %v", err)
	}
	got := agent.lastHeader(a2a.SvcParamExtensions)
	parts := strings.Split(got, ",")
	if len(parts) != 2 {
		t.Fatalf("A2A-Extensions = %q, want one comma-separated header with two URIs", got)
	}
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	if !slices.Contains(parts, kagentUsageExtensionKey) || !slices.Contains(parts, kagentHITLExtensionKey) {
		t.Fatalf("A2A-Extensions = %q", got)
	}
}
