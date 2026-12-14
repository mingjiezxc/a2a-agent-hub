package lark

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	if doc.Schema != "2.0" || doc.Header.Title.Content != "切换 Agent" ||
		doc.Header.Subtitle.Content != "当前使用：Alpha" {
		t.Fatalf("card header = %+v", doc)
	}

	var containers []map[string]any
	for _, element := range doc.Body.Elements {
		if element["tag"] == "interactive_container" {
			containers = append(containers, element)
		}
	}
	if len(containers) != 2 {
		t.Fatalf("agent card container count = %d; card=%s", len(containers), raw)
	}

	first := containers[0]
	if first["has_border"] != true || first["border_color"] != "blue" {
		t.Errorf("current agent container style = %+v", first)
	}
	for _, field := range []string{"corner_radius", "padding"} {
		if value, ok := first[field].(string); !ok || value == "" {
			t.Errorf("current agent container %s = %#v", field, first[field])
		}
	}
	firstColumnSets := collectCardElements([]any{first}, "column_set")
	if len(firstColumnSets) != 1 || firstColumnSets[0]["flex_mode"] != "none" ||
		firstColumnSets[0]["background_style"] != "default" {
		t.Errorf("current agent column_set = %+v", firstColumnSets)
	}
	firstColumns, _ := firstColumnSets[0]["columns"].([]any)
	if len(firstColumns) != 2 {
		t.Fatalf("current agent columns = %+v", firstColumns)
	}
	leftColumn, _ := firstColumns[0].(map[string]any)
	rightColumn, _ := firstColumns[1].(map[string]any)
	if leftColumn["width"] != "weighted" || leftColumn["weight"] != float64(5) ||
		rightColumn["width"] != "auto" {
		t.Errorf("current agent column widths = %+v / %+v", leftColumn, rightColumn)
	}
	firstValue := firstBehaviorValue(t, first)
	if firstValue["action"] != CardActionSwitchAgent || firstValue["agent_id"] != "ag_1" {
		t.Errorf("current container callback value = %+v", firstValue)
	}
	firstButtons := collectCardElements([]any{first}, "button")
	if len(firstButtons) != 1 {
		t.Fatalf("first agent buttons = %+v", firstButtons)
	}
	firstButton := firstButtons[0]
	if firstButton["type"] != "primary" {
		t.Errorf("current button type = %v", firstButton["type"])
	}
	if firstButton["size"] != "small" {
		t.Errorf("current button size = %v", firstButton["size"])
	}
	firstText, _ := firstButton["text"].(map[string]any)
	if firstText["content"] != "✓ 当前" {
		t.Errorf("current button text = %v", firstText["content"])
	}
	firstMarkdown := joinCardMarkdown(collectCardElements([]any{first}, "markdown"))
	for _, want := range []string{"**Alpha**", "当前", "第一个 Agent"} {
		if !strings.Contains(firstMarkdown, want) {
			t.Errorf("current agent markdown missing %q: %s", want, firstMarkdown)
		}
	}

	second := containers[1]
	if second["has_border"] != true || second["border_color"] != "grey" {
		t.Errorf("other agent container style = %+v", second)
	}
	secondValue := firstBehaviorValue(t, second)
	if secondValue["action"] != CardActionSwitchAgent || secondValue["agent_id"] != "ag_2" {
		t.Errorf("other container callback value = %+v", secondValue)
	}
	secondButtons := collectCardElements([]any{second}, "button")
	if len(secondButtons) != 1 || secondButtons[0]["type"] != "default" {
		t.Fatalf("other agent buttons = %+v", secondButtons)
	}
	secondText, _ := secondButtons[0]["text"].(map[string]any)
	if secondText["content"] != "切换" {
		t.Errorf("other button text = %v", secondText["content"])
	}
	secondMarkdown := joinCardMarkdown(collectCardElements([]any{second}, "markdown"))
	for _, want := range []string{"**Beta**", "第二个 Agent"} {
		if !strings.Contains(secondMarkdown, want) {
			t.Errorf("other agent markdown missing %q: %s", want, secondMarkdown)
		}
	}

	buttons := collectCardElements(toAnySlice(doc.Body.Elements), "button")
	if len(buttons) != 3 {
		t.Fatalf("button count = %d; card=%s", len(buttons), raw)
	}
	behaviors, _ := firstButton["behaviors"].([]any)
	if len(behaviors) != 1 {
		t.Fatalf("behaviors = %+v", firstButton["behaviors"])
	}
	behavior, _ := behaviors[0].(map[string]any)
	if behavior["type"] != "callback" {
		t.Errorf("behavior type = %v", behavior["type"])
	}
	value, _ := behavior["value"].(map[string]any)
	if value["action"] != CardActionSwitchAgent || value["agent_id"] != "ag_1" {
		t.Errorf("callback value = %+v", value)
	}
	var refresh map[string]any
	for _, button := range buttons {
		buttonValue := firstBehaviorValue(t, button)
		if buttonValue["action"] == CardActionRefreshAgents {
			refresh = button
			break
		}
	}
	if refresh == nil {
		t.Fatalf("refresh button missing; card=%s", raw)
	}
	refreshText, _ := refresh["text"].(map[string]any)
	if refreshText["content"] != "刷新列表" {
		t.Errorf("refresh button text = %v", refreshText["content"])
	}
	if len(collectCardElements(toAnySlice(doc.Body.Elements), "hr")) != 1 {
		t.Errorf("card must separate the agent list from the footer with one divider: %s", raw)
	}
}

func TestBuildAgentPickerCapsLargeAgentSets(t *testing.T) {
	agents := make([]domain.Agent, maxPickerAgents+5)
	for i := range agents {
		agents[i] = domain.Agent{ID: fmt.Sprintf("ag_%02d", i), Name: fmt.Sprintf("Agent %02d", i)}
	}
	currentID := agents[len(agents)-1].ID
	raw, err := BuildAgentPicker(AgentPickerSpec{Agents: agents, CurrentID: currentID})
	if err != nil {
		t.Fatalf("BuildAgentPicker: %v", err)
	}
	var doc struct {
		Body struct {
			Elements []map[string]any `json:"elements"`
		} `json:"body"`
	}
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatalf("decode card: %v\n%s", err, raw)
	}
	if len(doc.Body.Elements) == 0 {
		t.Fatal("empty card body")
	}
	containers := collectCardElements(toAnySlice(doc.Body.Elements), "interactive_container")
	if len(containers) != maxPickerAgents {
		t.Fatalf("container count = %d; want %d", len(containers), maxPickerAgents)
	}
	seen := make(map[string]bool, len(containers))
	currentShown := false
	for _, container := range containers {
		value := firstBehaviorValue(t, container)
		id, _ := value["agent_id"].(string)
		if id == "" || seen[id] {
			t.Fatalf("container agent_id = %q duplicate=%v", id, seen[id])
		}
		seen[id] = true
		if id == currentID {
			currentShown = true
			if container["border_color"] != "blue" {
				t.Errorf("current container border_color = %v", container["border_color"])
			}
		}
	}
	if !currentShown {
		t.Error("current agent must stay visible when the list is capped")
	}
	wantHint := fmt.Sprintf("另有 %d 个 Agent 未显示", len(agents)-maxPickerAgents)
	if !strings.Contains(raw, wantHint) {
		t.Errorf("card missing overflow hint %q: %s", wantHint, raw)
	}
}

func TestBuildAgentPickerFitsSizeLimitForMaxAgents(t *testing.T) {
	agents := make([]domain.Agent, 50)
	for i := range agents {
		agents[i] = domain.Agent{
			ID:          fmt.Sprintf("ag_%02d", i),
			Name:        fmt.Sprintf("Agent %02d", i),
			Description: strings.Repeat("描述", 50),
		}
	}
	raw, err := BuildAgentPicker(AgentPickerSpec{Agents: agents, CurrentID: agents[0].ID})
	if err != nil {
		t.Fatalf("BuildAgentPicker: %v", err)
	}
	if len(raw) > MaxCardJSONBytes {
		t.Fatalf("card length = %d; limit %d", len(raw), MaxCardJSONBytes)
	}
	var doc struct {
		Body struct {
			Elements []map[string]any `json:"elements"`
		} `json:"body"`
	}
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatalf("decode card: %v\n%s", err, raw)
	}
	if n := countCardElements(toAnySlice(doc.Body.Elements)); n > 200 {
		t.Fatalf("card elements = %d; limit 200", n)
	}
	containers := collectCardElements(toAnySlice(doc.Body.Elements), "interactive_container")
	if len(containers) == 0 || len(containers) > maxPickerAgents {
		t.Fatalf("container count = %d; want 1..%d", len(containers), maxPickerAgents)
	}
	wantHint := fmt.Sprintf("另有 %d 个 Agent 未显示", len(agents)-len(containers))
	if !strings.Contains(raw, wantHint) {
		t.Errorf("card missing overflow hint %q: %s", wantHint, raw)
	}
}

func toAnySlice(values []map[string]any) []any {
	out := make([]any, 0, len(values))
	for _, value := range values {
		out = append(out, value)
	}
	return out
}

func countCardElements(nodes []any) int {
	n := 0
	for _, node := range nodes {
		element, ok := node.(map[string]any)
		if !ok {
			continue
		}
		if _, ok := element["tag"]; ok {
			n++
		}
		if children, ok := element["elements"].([]any); ok {
			n += countCardElements(children)
		}
		if columns, ok := element["columns"].([]any); ok {
			n += countCardElements(columns)
		}
	}
	return n
}

func collectCardElements(nodes []any, tag string) []map[string]any {
	var out []map[string]any
	for _, node := range nodes {
		element, ok := node.(map[string]any)
		if !ok {
			continue
		}
		if element["tag"] == tag {
			out = append(out, element)
		}
		if children, ok := element["elements"].([]any); ok {
			out = append(out, collectCardElements(children, tag)...)
		}
		if columns, ok := element["columns"].([]any); ok {
			out = append(out, collectCardElements(columns, tag)...)
		}
	}
	return out
}

func joinCardMarkdown(elements []map[string]any) string {
	contents := make([]string, 0, len(elements))
	for _, element := range elements {
		content, _ := element["content"].(string)
		contents = append(contents, content)
	}
	return strings.Join(contents, "\n")
}

func firstBehaviorValue(t *testing.T, element map[string]any) map[string]any {
	t.Helper()
	behaviors, _ := element["behaviors"].([]any)
	if len(behaviors) == 0 {
		t.Fatalf("element has no behaviors: %+v", element)
	}
	behavior, _ := behaviors[0].(map[string]any)
	if behavior["type"] != "callback" {
		t.Fatalf("element behavior type = %v", behavior["type"])
	}
	value, _ := behavior["value"].(map[string]any)
	return value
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
	if !strings.Contains(resp.CardJSON, "当前使用：Writer Bot") ||
		!strings.Contains(resp.CardJSON, "✓ 当前") {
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

func TestHandleCardActionCurrentAgentIsNoop(t *testing.T) {
	ctx := context.Background()
	f := newHandlerFixture(t, nil)
	resp, err := f.h.HandleCardAction(ctx, f.rt, CardAction{
		OpenID:  "ou_user_1",
		ChatID:  "oc_p2p_1",
		Action:  CardActionSwitchAgent,
		AgentID: "ag_1",
	})
	if err != nil {
		t.Fatalf("HandleCardAction: %v", err)
	}
	if resp == nil || resp.ToastType != "info" || !strings.Contains(resp.Toast, "当前已是") {
		t.Fatalf("response = %+v", resp)
	}
	if !strings.Contains(resp.CardJSON, "当前使用：Research Agent") {
		t.Fatalf("current-agent no-op must still refresh the card: %s", resp.CardJSON)
	}
	if _, err := f.convs.GetBinding(ctx, "la_1", "oc_p2p_1"); err == nil {
		t.Fatal("clicking the current agent must not write a binding")
	}
}

func TestBuildAgentPickerEscapesAgentMarkdown(t *testing.T) {
	raw, err := BuildAgentPicker(AgentPickerSpec{
		Agents: []domain.Agent{{
			ID:          "ag_1",
			Name:        "<at id=all></at>\nAgent *x*",
			Description: "</font><at id=all></at> & 描述\n[点击](https://evil.example) *强调* `code`",
		}},
		CurrentID: "ag_1",
	})
	if err != nil {
		t.Fatalf("BuildAgentPicker: %v", err)
	}
	var doc struct {
		Body struct {
			Elements []map[string]any `json:"elements"`
		} `json:"body"`
	}
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatalf("decode card: %v\n%s", err, raw)
	}
	markdown := joinCardMarkdown(collectCardElements(toAnySlice(doc.Body.Elements), "markdown"))
	for _, rawMarkup := range []string{"<at", "</font><at", "](https://evil.example)"} {
		if strings.Contains(markdown, rawMarkup) {
			t.Fatalf("agent-supplied markup %q leaked into card markdown: %s", rawMarkup, markdown)
		}
	}
	for _, want := range []string{
		"&#60;at id=all&#62;",
		"Agent &#42;x&#42;",
		"&#60;/font&#62;",
		"&#38; 描述",
		"&#91;点击&#93;(https://evil.example)",
		"&#42;强调&#42;",
		"&#96;code&#96;",
	} {
		if !strings.Contains(markdown, want) {
			t.Errorf("escaped markdown missing %q: %s", want, markdown)
		}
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
	if !strings.Contains(resp.CardJSON, "当前使用：Writer Bot") ||
		!strings.Contains(resp.CardJSON, "✓ 当前") {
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
