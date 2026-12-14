package lark

import (
	"fmt"
	"strings"

	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
)

// CardActionSwitchAgent is the callback value used by the /agents picker.
const (
	CardActionSwitchAgent   = "switch_agent"
	CardActionRefreshAgents = "refresh_agents"
)

// AgentPickerSpec renders the interactive agent switcher.
type AgentPickerSpec struct {
	Agents    []domain.Agent
	CurrentID string
}

type cardButton struct {
	Tag       string         `json:"tag"`
	Text      cardText       `json:"text"`
	Type      string         `json:"type,omitempty"`
	Behaviors []cardBehavior `json:"behaviors,omitempty"`
}

type cardBehavior struct {
	Type  string         `json:"type"`
	Value map[string]any `json:"value"`
}

// BuildAgentPicker renders the /agents card: one callback button per available
// agent, with the current agent highlighted.
func BuildAgentPicker(spec AgentPickerSpec) (string, error) {
	elements := make([]any, 0, len(spec.Agents)+3)
	current := ""
	for _, agent := range spec.Agents {
		if agent.ID == spec.CurrentID {
			current = displayAgentName(agent)
			break
		}
	}
	intro := "点击对应 Agent 下方的按钮切换当前会话使用的 Agent。"
	if current != "" {
		intro += fmt.Sprintf("\n当前：**%s**", current)
	}
	elements = append(elements, cardMarkdown{Tag: "markdown", Content: intro})

	for _, agent := range spec.Agents {
		name := displayAgentName(agent)
		description := oneLineTruncate(strings.Join(strings.Fields(agent.Description), " "), 100)
		if description == "" {
			description = "暂无简介"
		}
		elements = append(elements, cardMarkdown{
			Tag:     "markdown",
			Content: fmt.Sprintf("**%s**\n%s", name, description),
		})
		label := "切换"
		buttonType := "default"
		if agent.ID == spec.CurrentID {
			label = "✓ " + name
			buttonType = "primary"
		}
		elements = append(elements, cardButton{
			Tag:  "button",
			Text: cardText{Tag: "plain_text", Content: label},
			Type: buttonType,
			Behaviors: []cardBehavior{{
				Type: "callback",
				Value: map[string]any{
					"action":   CardActionSwitchAgent,
					"agent_id": agent.ID,
				},
			}},
		})
	}
	elements = append(elements, cardButton{
		Tag:  "button",
		Text: cardText{Tag: "plain_text", Content: "刷新列表"},
		Type: "default",
		Behaviors: []cardBehavior{{
			Type:  "callback",
			Value: map[string]any{"action": CardActionRefreshAgents},
		}},
	})
	elements = append(elements, cardMarkdown{
		Tag:      "markdown",
		Content:  "也可以发送 `/agent <名称或ID>` 切换。",
		TextSize: "notation",
	})

	doc := cardDoc{
		Schema: "2.0",
		Config: cardConfig{
			UpdateMulti: true,
			Summary:     &cardSummary{Content: "可用 Agent"},
		},
		Header: &cardHeader{
			Title:    cardText{Tag: "plain_text", Content: "切换 Agent"},
			Template: "blue",
		},
	}
	doc.Body.Elements = elements
	raw, err := marshalCard(doc)
	if err != nil {
		return "", err
	}
	if len(raw) > MaxCardJSONBytes {
		return "", fmt.Errorf("agent picker card exceeds %d bytes", MaxCardJSONBytes)
	}
	return string(raw), nil
}

// agentListText is the plain-text fallback when card creation is unavailable.
func agentListText(agents []domain.Agent, currentID string) string {
	var b strings.Builder
	b.WriteString("**可用 Agent**\n")
	for _, a := range agents {
		marker := ""
		if a.ID == currentID {
			marker = " ← 当前"
		}
		fmt.Fprintf(&b, "• %s（%s）%s\n", displayAgentName(a), a.ID, marker)
	}
	b.WriteString("\n使用 `/agent <名称或ID>` 切换。")
	return b.String()
}
