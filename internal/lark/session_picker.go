package lark

import (
	"fmt"
	"strings"

	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
)

// Card action values used by the /sessions picker.
const (
	CardActionSwitchSession   = "switch_session"
	CardActionRefreshSessions = "refresh_sessions"
)

// maxPickerSessions bounds the rendered cards to the ten most recent sessions.
const maxPickerSessions = 10

// SessionPickerSpec renders the interactive session switcher for one agent.
type SessionPickerSpec struct {
	Conversations []domain.Conversation
	CurrentID     string
	AgentName     string
}

// BuildSessionPicker renders the /sessions card: one bordered, clickable card
// per recent session with its title, state and switch button. The current
// session is highlighted.
func BuildSessionPicker(spec SessionPickerSpec) (string, error) {
	shown, omitted := selectPickerConversations(spec.Conversations, spec.CurrentID, maxPickerSessions)
	for {
		doc := buildSessionPickerDoc(shown, spec.CurrentID, spec.AgentName, len(spec.Conversations), omitted)
		raw, err := marshalCard(doc)
		if err != nil {
			return "", err
		}
		if len(raw) <= MaxCardJSONBytes {
			return string(raw), nil
		}
		trimmed, ok := dropLastNonCurrentConversation(shown, spec.CurrentID)
		if !ok {
			return "", fmt.Errorf("session picker card exceeds %d bytes", MaxCardJSONBytes)
		}
		shown = trimmed
		omitted = len(spec.Conversations) - len(shown)
	}
}

func selectPickerConversations(convs []domain.Conversation, currentID string, limit int) ([]domain.Conversation, int) {
	if len(convs) <= limit {
		return convs, 0
	}
	currentIndex := -1
	for i, conv := range convs {
		if conv.ID == currentID {
			currentIndex = i
			break
		}
	}
	if currentIndex >= limit {
		shown := make([]domain.Conversation, 0, limit)
		shown = append(shown, convs[:limit-1]...)
		shown = append(shown, convs[currentIndex])
		return shown, len(convs) - len(shown)
	}
	return convs[:limit], len(convs) - limit
}

func dropLastNonCurrentConversation(convs []domain.Conversation, currentID string) ([]domain.Conversation, bool) {
	for i := len(convs) - 1; i >= 0; i-- {
		if convs[i].ID == currentID {
			continue
		}
		out := make([]domain.Conversation, 0, len(convs)-1)
		out = append(out, convs[:i]...)
		out = append(out, convs[i+1:]...)
		return out, true
	}
	return nil, false
}

func buildSessionPickerDoc(shown []domain.Conversation, currentID, agentName string, total, omitted int) cardDoc {
	elements := make([]any, 0, len(shown)+4)
	intro := fmt.Sprintf("共 **%d** 条会话，点击卡片或按钮切换上下文。", total)
	elements = append(elements, cardMarkdown{Tag: "markdown", Content: intro})
	for _, conv := range shown {
		elements = append(elements, buildSessionPickerCard(conv, currentID))
	}
	if omitted > 0 {
		elements = append(elements, cardMarkdown{
			Tag:      "markdown",
			Content:  fmt.Sprintf("<font color='grey'>另有 %d 条会话未显示，请发送 `/session <ID或标题>` 切换。</font>", omitted),
			TextSize: "notation",
		})
	}
	elements = append(elements, cardDivider{Tag: "hr", Margin: "12px 0px 0px 0px"})
	elements = append(elements, buildSessionPickerFooter())

	header := &cardHeader{
		Title:    cardText{Tag: "plain_text", Content: "切换 Session"},
		Template: "blue",
	}
	if name := strings.TrimSpace(agentName); name != "" {
		header.Subtitle = &cardText{
			Tag:     "plain_text",
			Content: trimToRuneBoundary("当前 Agent："+name, cardHeaderMaxBytes),
		}
	}
	doc := cardDoc{
		Schema: "2.0",
		Config: cardConfig{
			UpdateMulti: true,
			Summary:     &cardSummary{Content: "Agent 会话"},
		},
		Header: header,
	}
	doc.Body.Elements = elements
	return doc
}

func buildSessionPickerCard(conv domain.Conversation, currentID string) cardInteractiveContainer {
	title := oneLineTruncate(conv.Title, 60)
	if strings.TrimSpace(title) == "" {
		title = "（无标题会话）"
	}
	title = escapeCardMarkdown(title)
	isCurrent := conv.ID == currentID
	titleMarkdown := "**" + title + "**"
	if isCurrent {
		titleMarkdown += " <text_tag color='green'>当前</text_tag>"
	}
	state := sessionPickerState(conv)
	meta := fmt.Sprintf("%s · %s", state, conv.UpdatedAt.Format("2006-01-02 15:04"))
	meta = escapeCardMarkdown(meta)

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
				"action":     CardActionSwitchSession,
				"session_id": conv.ID,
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
					cardMarkdown{Tag: "markdown", Content: titleMarkdown},
					cardMarkdown{Tag: "markdown", Content: "<font color='grey'>" + meta + "</font>", TextSize: "notation"},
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
				"action":     CardActionSwitchSession,
				"session_id": conv.ID,
			},
		}},
		Elements: []any{row},
	}
}

// sessionPickerState prefers live turn activity over the chat-binding state:
// an archived session whose turn is still running (or queued) is still active
// work and must not be presented as archived.
func sessionPickerState(conv domain.Conversation) string {
	switch {
	case conv.RunningTurn:
		return "生成中"
	case conv.QueuedTurnCount > 0:
		return "排队中"
	case conv.State == "archived":
		return "已归档"
	default:
		return "活跃中"
	}
}

func buildSessionPickerFooter() cardColumnSet {
	refresh := cardButton{
		Tag:  "button",
		Text: cardText{Tag: "plain_text", Content: "刷新列表"},
		Type: "default",
		Size: "small",
		Behaviors: []cardBehavior{{
			Type:  "callback",
			Value: map[string]any{"action": CardActionRefreshSessions},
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
						Content:  "<font color='grey'>也可以发送 `/session <ID或标题>` 切换</font>",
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

// sessionListText is the plain-text fallback when card creation is unavailable.
func sessionListText(convs []domain.Conversation, currentID string) string {
	var b strings.Builder
	b.WriteString("**Agent 会话**\n")
	for _, conv := range convs {
		marker := ""
		if conv.ID == currentID {
			marker = " ← 当前"
		}
		title := oneLineTruncate(conv.Title, 40)
		if strings.TrimSpace(title) == "" {
			title = "（无标题会话）"
		}
		// Titles come from chat members' messages. Feishu text messages still
		// interpret <at> tags and auto-link bare URLs, so neutralize both here
		// (the card path already escapes via escapeCardMarkdown).
		safeTitle := strings.NewReplacer("<", "＜", ">", "＞", "http://", "hxxp://", "https://", "hxxps://").Replace(title)
		fmt.Fprintf(&b, "• %s（%s）%s\n", safeTitle, conv.ID, marker)
	}
	b.WriteString("\n使用 `/sessions` 查看卡片，或 `/session <ID或标题>` 切换。")
	return b.String()
}
