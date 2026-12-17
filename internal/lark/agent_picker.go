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

// maxPickerAgents bounds the rendered cards: the platform allows 200 elements
// per card and each agent card uses seven, leaving room for card chrome. Larger
// binding sets show the first cards (always keeping the current agent) plus a
// hint to switch by command; the byte limit is enforced separately.
const maxPickerAgents = 20

// AgentPickerSpec renders the interactive agent switcher.
type AgentPickerSpec struct {
	Agents    []domain.Agent
	CurrentID string
}

type cardButton struct {
	Tag       string         `json:"tag"`
	ElementID string         `json:"element_id,omitempty"`
	Text      cardText       `json:"text"`
	Type      string         `json:"type,omitempty"`
	Size      string         `json:"size,omitempty"`
	Disabled  bool           `json:"disabled,omitempty"`
	Behaviors []cardBehavior `json:"behaviors,omitempty"`
}

type cardBehavior struct {
	Type       string         `json:"type"`
	Value      map[string]any `json:"value,omitempty"`
	DefaultURL string         `json:"default_url,omitempty"`
	PCURL      string         `json:"pc_url,omitempty"`
	IOSURL     string         `json:"ios_url,omitempty"`
	AndroidURL string         `json:"android_url,omitempty"`
}

type cardColumn struct {
	Tag             string `json:"tag"`
	Width           string `json:"width,omitempty"`
	Weight          int    `json:"weight,omitempty"`
	VerticalAlign   string `json:"vertical_align,omitempty"`
	VerticalSpacing string `json:"vertical_spacing,omitempty"`
	Elements        []any  `json:"elements"`
}

type cardColumnSet struct {
	Tag               string       `json:"tag"`
	ElementID         string       `json:"element_id,omitempty"`
	FlexMode          string       `json:"flex_mode,omitempty"`
	HorizontalSpacing string       `json:"horizontal_spacing,omitempty"`
	HorizontalAlign   string       `json:"horizontal_align,omitempty"`
	BackgroundStyle   string       `json:"background_style,omitempty"`
	Columns           []cardColumn `json:"columns"`
}

type cardInteractiveContainer struct {
	Tag             string         `json:"tag"`
	Width           string         `json:"width,omitempty"`
	Margin          string         `json:"margin,omitempty"`
	BackgroundStyle string         `json:"background_style,omitempty"`
	HasBorder       bool           `json:"has_border"`
	BorderColor     string         `json:"border_color,omitempty"`
	CornerRadius    string         `json:"corner_radius,omitempty"`
	Padding         string         `json:"padding,omitempty"`
	VerticalSpacing string         `json:"vertical_spacing,omitempty"`
	Behaviors       []cardBehavior `json:"behaviors"`
	Elements        []any          `json:"elements"`
}

type cardDivider struct {
	Tag    string `json:"tag"`
	Margin string `json:"margin,omitempty"`
}

// BuildAgentPicker renders the /agents card: one bordered, clickable card per
// available agent with its name, description and switch button; the current
// agent is highlighted.
func BuildAgentPicker(spec AgentPickerSpec) (string, error) {
	current := ""
	for _, agent := range spec.Agents {
		if agent.ID == spec.CurrentID {
			current = pickerAgentName(agent)
			break
		}
	}
	shown, omitted := selectPickerAgents(spec.Agents, spec.CurrentID, maxPickerAgents)
	for {
		doc := buildAgentPickerDoc(shown, spec.CurrentID, current, len(spec.Agents), omitted)
		raw, err := marshalCard(doc)
		if err != nil {
			return "", err
		}
		if len(raw) <= MaxCardJSONBytes {
			return string(raw), nil
		}
		trimmed, ok := dropLastNonCurrent(shown, spec.CurrentID)
		if !ok {
			return "", fmt.Errorf("agent picker card exceeds %d bytes", MaxCardJSONBytes)
		}
		shown = trimmed
		omitted = len(spec.Agents) - len(shown)
	}
}

func pickerAgentName(agent domain.Agent) string {
	name := strings.Join(strings.Fields(displayAgentName(agent)), " ")
	return oneLineTruncate(name, 60)
}

// escapeCardMarkdown keeps user/agent-supplied text from being interpreted as
// Feishu markdown/HTML tags (for example <at id=all>) or markdown syntax such
// as links and emphasis. Numeric entities are the escaping form the card
// markdown renderer documents; embedded line breaks become spaces.
func escapeCardMarkdown(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	replacements := [][2]string{
		{"&", "&#38;"},
		{"<", "&#60;"},
		{">", "&#62;"},
		{"[", "&#91;"},
		{"]", "&#93;"},
		{"*", "&#42;"},
		{"_", "&#95;"},
		{"`", "&#96;"},
		{"~", "&#126;"},
		{"\\", "&#92;"},
	}
	for _, pair := range replacements {
		s = strings.ReplaceAll(s, pair[0], pair[1])
	}
	return s
}

// escapeCardMarkdownLines is escapeCardMarkdown for text that should keep its
// paragraph/line structure (questions, hints). Each line is escaped
// independently so markdown cannot be injected, while line breaks survive.
func escapeCardMarkdownLines(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	lines := strings.Split(strings.TrimSpace(s), "\n")
	for i, line := range lines {
		lines[i] = escapeCardMarkdown(line)
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

func selectPickerAgents(agents []domain.Agent, currentID string, limit int) ([]domain.Agent, int) {
	if len(agents) <= limit {
		return agents, 0
	}
	currentIndex := -1
	for i, agent := range agents {
		if agent.ID == currentID {
			currentIndex = i
			break
		}
	}
	if currentIndex >= limit {
		shown := make([]domain.Agent, 0, limit)
		shown = append(shown, agents[:limit-1]...)
		shown = append(shown, agents[currentIndex])
		return shown, len(agents) - len(shown)
	}
	return agents[:limit], len(agents) - limit
}

func dropLastNonCurrent(agents []domain.Agent, currentID string) ([]domain.Agent, bool) {
	for i := len(agents) - 1; i >= 0; i-- {
		if agents[i].ID == currentID {
			continue
		}
		out := make([]domain.Agent, 0, len(agents)-1)
		out = append(out, agents[:i]...)
		out = append(out, agents[i+1:]...)
		return out, true
	}
	return nil, false
}

func buildAgentPickerDoc(shown []domain.Agent, currentID, currentName string, total, omitted int) cardDoc {
	elements := make([]any, 0, len(shown)+4)
	intro := fmt.Sprintf("共 **%d** 个可用 Agent，点击卡片或按钮切换当前会话使用的 Agent。", total)
	elements = append(elements, cardMarkdown{Tag: "markdown", Content: intro})
	for _, agent := range shown {
		elements = append(elements, buildAgentPickerCard(agent, currentID))
	}
	if omitted > 0 {
		elements = append(elements, cardMarkdown{
			Tag:      "markdown",
			Content:  fmt.Sprintf("<font color='grey'>另有 %d 个 Agent 未显示，请发送 `/agent <名称或ID>` 切换。</font>", omitted),
			TextSize: "notation",
		})
	}
	elements = append(elements, cardDivider{Tag: "hr", Margin: "12px 0px 0px 0px"})
	elements = append(elements, buildAgentPickerFooter())

	header := &cardHeader{
		Title:    cardText{Tag: "plain_text", Content: "切换 Agent"},
		Template: "blue",
	}
	if currentName != "" {
		header.Subtitle = &cardText{
			Tag:     "plain_text",
			Content: trimToRuneBoundary("当前使用："+currentName, cardHeaderMaxBytes),
		}
	}
	doc := cardDoc{
		Schema: "2.0",
		Config: cardConfig{
			UpdateMulti: true,
			Summary:     &cardSummary{Content: "可用 Agent"},
		},
		Header: header,
	}
	doc.Body.Elements = elements
	return doc
}

func buildAgentPickerCard(agent domain.Agent, currentID string) cardInteractiveContainer {
	name := escapeCardMarkdown(pickerAgentName(agent))
	description := oneLineTruncate(strings.Join(strings.Fields(agent.Description), " "), 100)
	if description == "" {
		description = "暂无简介"
	}
	description = escapeCardMarkdown(description)
	isCurrent := agent.ID == currentID
	nameMarkdown := "**" + name + "**"
	if isCurrent {
		nameMarkdown += " <text_tag color='green'>当前</text_tag>"
	}
	label := "切换"
	buttonType := "default"
	borderColor := "grey"
	if isCurrent {
		label = "✓ 当前"
		buttonType = "primary"
		borderColor = "blue"
	}
	button := cardButton{
		Tag:  "button",
		Text: cardText{Tag: "plain_text", Content: label},
		Type: buttonType,
		Size: "small",
		Behaviors: []cardBehavior{{
			Type: "callback",
			Value: map[string]any{
				"action":   CardActionSwitchAgent,
				"agent_id": agent.ID,
			},
		}},
	}
	row := cardColumnSet{
		Tag:               "column_set",
		FlexMode:          "none",
		HorizontalSpacing: "8px",
		HorizontalAlign:   "left",
		BackgroundStyle:   "default",
		Columns: []cardColumn{
			{
				Tag:             "column",
				Width:           "weighted",
				Weight:          5,
				VerticalAlign:   "center",
				VerticalSpacing: "2px",
				Elements: []any{
					cardMarkdown{Tag: "markdown", Content: nameMarkdown},
					cardMarkdown{Tag: "markdown", Content: "<font color='grey'>" + description + "</font>", TextSize: "notation"},
				},
			},
			{
				Tag:           "column",
				Width:         "auto",
				VerticalAlign: "center",
				Elements:      []any{button},
			},
		},
	}
	return cardInteractiveContainer{
		Tag:             "interactive_container",
		Width:           "fill",
		Margin:          "8px 0px 0px 0px",
		BackgroundStyle: "default",
		HasBorder:       true,
		BorderColor:     borderColor,
		CornerRadius:    "10px",
		Padding:         "10px 12px 10px 12px",
		VerticalSpacing: "8px",
		Behaviors: []cardBehavior{{
			Type: "callback",
			Value: map[string]any{
				"action":   CardActionSwitchAgent,
				"agent_id": agent.ID,
			},
		}},
		Elements: []any{row},
	}
}

func buildAgentPickerFooter() cardColumnSet {
	refresh := cardButton{
		Tag:  "button",
		Text: cardText{Tag: "plain_text", Content: "刷新列表"},
		Type: "default",
		Size: "small",
		Behaviors: []cardBehavior{{
			Type:  "callback",
			Value: map[string]any{"action": CardActionRefreshAgents},
		}},
	}
	return cardColumnSet{
		Tag:               "column_set",
		FlexMode:          "none",
		HorizontalSpacing: "8px",
		HorizontalAlign:   "left",
		BackgroundStyle:   "default",
		Columns: []cardColumn{
			{
				Tag:           "column",
				Width:         "weighted",
				Weight:        4,
				VerticalAlign: "center",
				Elements: []any{
					cardMarkdown{
						Tag:      "markdown",
						Content:  "<font color='grey'>也可以发送 `/agent <名称或ID>` 切换</font>",
						TextSize: "notation",
					},
				},
			},
			{
				Tag:           "column",
				Width:         "auto",
				VerticalAlign: "center",
				Elements:      []any{refresh},
			},
		},
	}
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
