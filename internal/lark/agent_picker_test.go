package lark

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
)

func TestBuildAgentPicker(t *testing.T) {
	raw, err := BuildAgentPicker(AgentPickerSpec{
		Agents: []domain.Agent{
			{ID: "ag_1", Name: "Alpha", Description: "第一个 Agent"},
			{ID: "ag_2", Name: "Beta", Description: "第二个 Agent"},
		},
		CurrentID: "ag_1",
	})
	if err != nil {
		t.Fatalf("BuildAgentPicker: %v", err)
	}
	var doc struct {
		Schema string `json:"schema"`
		Header struct {
			Title struct {
				Content string `json:"content"`
			} `json:"title"`
		} `json:"header"`
		Body struct {
			Elements []map[string]any `json:"elements"`
		} `json:"body"`
	}
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatalf("decode card: %v\n%s", err, raw)
	}
	if doc.Schema != "2.0" || doc.Header.Title.Content != "切换 Agent" {
		t.Fatalf("card header = %+v", doc)
	}

	var buttons []map[string]any
	for _, element := range doc.Body.Elements {
		if element["tag"] == "button" {
			buttons = append(buttons, element)
		}
	}
	if len(buttons) != 3 {
		t.Fatalf("button count = %d; card=%s", len(buttons), raw)
	}
	first := buttons[0]
	if first["type"] != "primary" {
		t.Errorf("current button type = %v", first["type"])
	}
	firstText, _ := first["text"].(map[string]any)
	if firstText["content"] != "✓ Alpha" {
		t.Errorf("current button text = %v", firstText["content"])
	}
	behaviors, _ := first["behaviors"].([]any)
	if len(behaviors) != 1 {
		t.Fatalf("behaviors = %+v", first["behaviors"])
	}
	behavior, _ := behaviors[0].(map[string]any)
	if behavior["type"] != "callback" {
		t.Errorf("behavior type = %v", behavior["type"])
	}
	value, _ := behavior["value"].(map[string]any)
	if value["action"] != CardActionSwitchAgent || value["agent_id"] != "ag_1" {
		t.Errorf("callback value = %+v", value)
	}
	if buttons[1]["type"] != "default" {
		t.Errorf("other button type = %v", buttons[1]["type"])
	}
	refresh := buttons[2]
	refreshText, _ := refresh["text"].(map[string]any)
	if refreshText["content"] != "刷新列表" {
		t.Errorf("refresh button text = %v", refreshText["content"])
	}
	refreshBehaviors, _ := refresh["behaviors"].([]any)
	refreshBehavior, _ := refreshBehaviors[0].(map[string]any)
	refreshValue, _ := refreshBehavior["value"].(map[string]any)
	if refreshValue["action"] != CardActionRefreshAgents {
		t.Errorf("refresh callback value = %+v", refreshValue)
	}
	if !strings.Contains(raw, "第一个 Agent") || !strings.Contains(raw, "第二个 Agent") {
		t.Errorf("agent descriptions missing from card: %s", raw)
	}
}

func TestHandleCardActionSwitchesAgent(t *testing.T) {
	ctx := context.Background()
	f := newHandlerFixture(t, nil)
	resp, err := f.h.HandleCardAction(ctx, f.rt, CardAction{
		OpenID:  "ou_user_1",
		ChatID:  "oc_p2p_1",
		Action:  CardActionSwitchAgent,
		AgentID: "ag_2",
	})
	if err != nil {
		t.Fatalf("HandleCardAction: %v", err)
	}
	if resp == nil || resp.ToastType != "success" || !strings.Contains(resp.Toast, "Writer Bot") {
		t.Fatalf("response = %+v", resp)
	}
	binding, err := f.convs.GetBinding(ctx, "la_1", "oc_p2p_1")
	if err != nil || binding.AgentID != "ag_2" {
		t.Fatalf("binding = %+v err=%v", binding, err)
	}
	if !strings.Contains(resp.CardJSON, "✓ Writer Bot") {
		t.Fatalf("updated card does not mark the new agent: %s", resp.CardJSON)
	}
}

func TestHandleCardActionRejectsUnavailableAgent(t *testing.T) {
	ctx := context.Background()
	f := newHandlerFixture(t, nil)
	resp, err := f.h.HandleCardAction(ctx, f.rt, CardAction{
		OpenID:  "ou_user_1",
		ChatID:  "oc_p2p_1",
		Action:  CardActionSwitchAgent,
		AgentID: "ag_missing",
	})
	if err != nil {
		t.Fatalf("HandleCardAction: %v", err)
	}
	if resp == nil || resp.ToastType != "error" {
		t.Fatalf("response = %+v", resp)
	}
	if _, err := f.convs.GetBinding(ctx, "la_1", "oc_p2p_1"); err == nil {
		t.Fatal("binding must not be written for an unavailable agent")
	}
}

func TestHandleCardActionRefreshesAgents(t *testing.T) {
	ctx := context.Background()
	f := newHandlerFixture(t, nil)
	if err := f.convs.SetBindingAgent(ctx, "la_1", "oc_p2p_1", "u_ou_user_1", "ag_2"); err != nil {
		t.Fatal(err)
	}
	resp, err := f.h.HandleCardAction(ctx, f.rt, CardAction{
		OpenID: "ou_user_1",
		ChatID: "oc_p2p_1",
		Action: CardActionRefreshAgents,
	})
	if err != nil {
		t.Fatalf("HandleCardAction: %v", err)
	}
	if resp == nil || resp.ToastType != "success" || !strings.Contains(resp.Toast, "已刷新") {
		t.Fatalf("response = %+v", resp)
	}
	if !strings.Contains(resp.CardJSON, "✓ Writer Bot") {
		t.Fatalf("refreshed card lost the current binding: %s", resp.CardJSON)
	}
	binding, err := f.convs.GetBinding(ctx, "la_1", "oc_p2p_1")
	if err != nil || binding.AgentID != "ag_2" {
		t.Fatalf("refresh must not change the binding: %+v err=%v", binding, err)
	}
}

func TestHandleCardActionRejectsUnknownAction(t *testing.T) {
	f := newHandlerFixture(t, nil)
	if _, err := f.h.HandleCardAction(context.Background(), f.rt, CardAction{
		OpenID: "ou_user_1", ChatID: "oc_p2p_1", Action: "unknown",
	}); err == nil {
		t.Fatal("unknown action must be rejected")
	}
}

func TestAgentsCommandFallsBackToText(t *testing.T) {
	f := newHandlerFixture(t, nil)
	f.card.createErr = errors.New("card create failed")
	if err := f.h.HandleMessage(context.Background(), f.rt, p2pMessage("/agents")); err != nil {
		t.Fatalf("HandleMessage: %v", err)
	}
	texts := f.card.callsOf("send_text")
	if len(texts) != 1 || !strings.Contains(texts[0].Text, "Research Agent") {
		t.Fatalf("fallback text = %+v", texts)
	}
}
