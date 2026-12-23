package lark

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/mingjiezxc/a2a-agent-hub/internal/turn"
)

const (
	// CardElementAnswer is the element_id of the streaming answer markdown.
	CardElementAnswer = "answer"
	// CardElementStatus is the element_id of the small status/metadata footer.
	CardElementStatus = "status"
	// CardElementActivity is the element_id of the collapsed "thinking and
	// tools" panel above the answer.
	CardElementActivity = "activity"
	// CardElementActivityBody is the element_id of the live markdown body
	// inside the activity panel. It is updated through the element content API
	// while the turn runs so the panel structure (and its expanded state) stays
	// untouched.
	CardElementActivityBody = "activity_body"
	// CardElementStop and CardElementWeb are the element_ids of the top action
	// bar buttons. column_set itself does not document element_id support, so
	// the individual buttons are addressable for removal.
	CardElementStop = "stop"
	CardElementWeb  = "web"

	// CardActionCancelTurn is the callback value of the top stop button. It
	// has the same effect as the /cancel chat command.
	CardActionCancelTurn = "cancel_turn"

	// MaxCardJSONBytes keeps the card entity below the platform's 30 KB limit
	// for card messages.
	MaxCardJSONBytes = 28 * 1024
	// MaxAnswerBytes bounds the streamed markdown so the assembled card (answer
	// + panel + footer, the platform counts the whole card) stays under the
	// 30 KB CardKit limit with room for keys and headers.
	MaxAnswerBytes = 16 * 1024

	// ActivityMaxBodyBytes bounds the collapsed panel body.
	ActivityMaxBodyBytes = 4 * 1024
	// ActivityMaxThoughtBytes bounds the reasoning excerpt inside the panel.
	ActivityMaxThoughtBytes = 1400
	// ActivityMaxNotes and ActivityMaxTools bound the rendered lists.
	ActivityMaxNotes = 40
	ActivityMaxTools = 40
	// ActivityMaxNoteBytes bounds one progress line.
	ActivityMaxNoteBytes = 300
	// Per-section budgets. Tools are rendered last but reserved first so the
	// expandable panel never hides its tool list behind long notes.
	activityThoughtsBudget = ActivityMaxThoughtBytes
	activityNotesBudget    = 1200
	activityToolsBudget    = 1200

	// activityPlaceholder is shown collapsed while the turn is still running.
	activityPlaceholder = "正在记录思考与工具调用…"
	// activityRunningSummary is the first frame of the collapsed running
	// header; activityRunningSummaryAt cycles the trailing dots.
	activityRunningSummary = "**思考与工具** · 进行中."
	// activityRunningFrames is the number of animated running frames.
	activityRunningFrames = 3

	// cardHeaderMaxBytes bounds plain-text header fields (no truncation notice,
	// because plain_text would render the underscores literally).
	cardHeaderMaxBytes = 256

	// truncationNotice replaces the tail of over-long content.
	truncationNotice = "\n\n_…内容过长，已截断_"
)

// CardSpec builds the initial Card JSON 2.0 document for one turn.
type CardSpec struct {
	// Title is the card header title (usually the agent name).
	Title string
	// Subtitle is the optional header subtitle.
	Subtitle string
	// Summary overrides the chat-list preview text (defaults to the title).
	Summary string
	// Answer is the initial answer markdown (usually empty).
	Answer string
	// Status is the initial footer markdown. Streaming cards reserve an empty
	// footer element when this is empty so the sink can update it at finish.
	Status string
	// Streaming enables streaming_mode while the turn runs.
	Streaming bool
	// Template is the card header color (default "blue").
	Template string
	// Activity renders a collapsed process panel above the answer when set.
	Activity *ActivitySpec
	// Actions renders the top action bar when set.
	Actions *ActionBarSpec
}

// ActionBarSpec describes the buttons above the card body.
type ActionBarSpec struct {
	// Stop keeps the stop (/cancel) button available.
	Stop bool
	// WebURL renders an open-in-web button when non-empty.
	WebURL string
}

// ActivitySpec is the collapsed "thinking and tools" panel content.
type ActivitySpec struct {
	// Summary is the panel header markdown (counts).
	Summary string
	// Body is the expandable markdown.
	Body string
}

// ActivityNote is one progress note observed during a turn.
type ActivityNote struct {
	// At is the time since the turn started.
	At time.Duration
	// State is the turn state that produced the note.
	State turn.State
	// Detail is the agent-reported status text (already truncated).
	Detail string
}

type cardText struct {
	Tag     string `json:"tag"`
	Content string `json:"content"`
}

type cardHeader struct {
	Title    cardText  `json:"title"`
	Subtitle *cardText `json:"subtitle,omitempty"`
	Template string    `json:"template,omitempty"`
}

type cardSummary struct {
	Content string `json:"content"`
}

type cardConfig struct {
	UpdateMulti   bool         `json:"update_multi"`
	StreamingMode bool         `json:"streaming_mode"`
	Summary       *cardSummary `json:"summary,omitempty"`
}

type cardMarkdown struct {
	Tag       string `json:"tag"`
	ElementID string `json:"element_id,omitempty"`
	Content   string `json:"content"`
	TextSize  string `json:"text_size,omitempty"`
}

type cardIcon struct {
	Tag   string `json:"tag"`
	Token string `json:"token"`
	Color string `json:"color,omitempty"`
	Size  string `json:"size,omitempty"`
}

type cardPanelHeader struct {
	Title             cardText  `json:"title"`
	BackgroundColor   string    `json:"background_color,omitempty"`
	VerticalAlign     string    `json:"vertical_align,omitempty"`
	Padding           string    `json:"padding,omitempty"`
	Width             string    `json:"width,omitempty"`
	Icon              *cardIcon `json:"icon,omitempty"`
	IconPosition      string    `json:"icon_position,omitempty"`
	IconExpandedAngle int       `json:"icon_expanded_angle,omitempty"`
}

type cardBorder struct {
	Color        string `json:"color,omitempty"`
	CornerRadius string `json:"corner_radius,omitempty"`
}

type cardPanel struct {
	Tag             string          `json:"tag"`
	ElementID       string          `json:"element_id,omitempty"`
	Expanded        bool            `json:"expanded"`
	VerticalSpacing string          `json:"vertical_spacing,omitempty"`
	Padding         string          `json:"padding,omitempty"`
	BackgroundColor string          `json:"background_color,omitempty"`
	Header          cardPanelHeader `json:"header"`
	Border          *cardBorder     `json:"border,omitempty"`
	Elements        []cardMarkdown  `json:"elements"`
}

type cardDoc struct {
	Schema string      `json:"schema"`
	Config cardConfig  `json:"config"`
	Header *cardHeader `json:"header,omitempty"`
	Body   struct {
		Elements []any `json:"elements"`
	} `json:"body"`
}

// BuildCard renders the initial Card JSON 2.0 document. The body order is:
// top action bar (optional), collapsed activity panel (optional), streamed
// answer, status footer. The status element is emitted for streaming cards
// even when empty so later updates have a target.
func BuildCard(spec CardSpec) (string, error) {
	template := spec.Template
	if template == "" {
		template = "blue"
	}
	answer := spec.Answer
	if answer == "" {
		answer = " "
	}
	status := spec.Status
	if status == "" && spec.Streaming {
		status = " "
	}

	elements := make([]any, 0, 4)
	if spec.Actions != nil {
		if bar, ok := buildActionBar(spec.Actions.Stop, spec.Actions.WebURL); ok {
			elements = append(elements, bar)
		}
	}
	if spec.Activity != nil {
		panel := buildActivityPanel(*spec.Activity)
		elements = append(elements, panel)
	}
	elements = append(elements, cardMarkdown{Tag: "markdown", ElementID: CardElementAnswer, Content: answer})
	if status != "" {
		elements = append(elements, cardMarkdown{Tag: "markdown", ElementID: CardElementStatus, Content: status, TextSize: "notation"})
	}

	doc := cardDoc{
		Schema: "2.0",
		Config: cardConfig{
			UpdateMulti:   true,
			StreamingMode: spec.Streaming,
			Summary:       &cardSummary{Content: summaryFor(spec)},
		},
	}
	doc.Body.Elements = elements
	if title := strings.TrimSpace(spec.Title); title != "" {
		h := &cardHeader{
			Title:    cardText{Tag: "plain_text", Content: trimToRuneBoundary(title, cardHeaderMaxBytes)},
			Template: template,
		}
		if sub := strings.TrimSpace(spec.Subtitle); sub != "" {
			h.Subtitle = &cardText{Tag: "plain_text", Content: trimToRuneBoundary(sub, cardHeaderMaxBytes)}
		}
		doc.Header = h
	}

	raw, err := marshalCard(doc)
	if err != nil {
		return "", err
	}
	// Shrink the answer first, then the activity body. The loop accounts for
	// JSON escaping, which can make the marshalled document larger than the
	// content budgets suggest.
	for attempt := 0; attempt < 3 && len(raw) > MaxCardJSONBytes; attempt++ {
		over := len(raw) - MaxCardJSONBytes
		for i, element := range doc.Body.Elements {
			switch typed := element.(type) {
			case cardMarkdown:
				if typed.ElementID != CardElementAnswer {
					continue
				}
				if budget := len(typed.Content) - over; budget > 0 {
					typed.Content = TruncateText(typed.Content, budget)
				}
				doc.Body.Elements[i] = typed
			case cardPanel:
				if len(typed.Elements) == 0 {
					continue
				}
				if budget := len(typed.Elements[0].Content) - over; budget > 0 {
					typed.Elements[0].Content = TruncateText(typed.Elements[0].Content, budget)
				}
				doc.Body.Elements[i] = typed
			}
		}
		raw, err = marshalCard(doc)
		if err != nil {
			return "", err
		}
	}
	if len(raw) > MaxCardJSONBytes {
		return "", fmt.Errorf("build card: %d bytes exceeds limit %d", len(raw), MaxCardJSONBytes)
	}
	return string(raw), nil
}

func buildActionBar(stop bool, webURL string) (cardColumnSet, bool) {
	columns := make([]cardColumn, 0, 2)
	align := "right"
	if stop {
		columns = append(columns, cardColumn{
			Tag:           "column",
			Width:         "auto",
			VerticalAlign: "center",
			Elements: []any{cardButton{
				Tag:       "button",
				ElementID: CardElementStop,
				Text:      cardText{Tag: "plain_text", Content: "停止"},
				Type:      "default",
				Size:      "small",
				Behaviors: []cardBehavior{{
					Type:  "callback",
					Value: map[string]any{"action": CardActionCancelTurn},
				}},
			}},
		})
	}
	if strings.TrimSpace(webURL) != "" {
		columns = append(columns, cardColumn{
			Tag:           "column",
			Width:         "auto",
			VerticalAlign: "center",
			Elements: []any{cardButton{
				Tag:       "button",
				ElementID: CardElementWeb,
				Text:      cardText{Tag: "plain_text", Content: "在网页中查看"},
				Type:      "default",
				Size:      "small",
				Behaviors: []cardBehavior{{
					Type:       "open_url",
					DefaultURL: webURL,
				}},
			}},
		})
	}
	if len(columns) == 0 {
		return cardColumnSet{}, false
	}
	return cardColumnSet{
		Tag:             "column_set",
		FlexMode:        "none",
		HorizontalAlign: align,
		Columns:         columns,
	}, true
}

// StopDeactivateAction returns the batch_update action that removes the stop
// button from a finished card. When the card has no web link the bar would be
// empty, so the stop button is disabled instead of deleting the whole column.
func StopDeactivateAction(webURL string) (map[string]any, error) {
	if strings.TrimSpace(webURL) != "" {
		return map[string]any{
			"action": "delete_elements",
			"params": map[string]any{"element_ids": []string{CardElementStop}},
		}, nil
	}
	button := cardButton{
		Tag:       "button",
		ElementID: CardElementStop,
		Text:      cardText{Tag: "plain_text", Content: "停止"},
		Type:      "default",
		Size:      "small",
		Behaviors: []cardBehavior{{
			Type:  "callback",
			Value: map[string]any{"action": CardActionCancelTurn},
		}},
		Disabled: true,
	}
	raw, err := json.Marshal(button)
	if err != nil {
		return nil, fmt.Errorf("build disabled stop button: %w", err)
	}
	return map[string]any{
		"action": "update_element",
		"params": map[string]any{
			"element_id": CardElementStop,
			"element":    json.RawMessage(raw),
		},
	}, nil
}

func marshalCard(doc cardDoc) ([]byte, error) {
	raw, err := json.Marshal(doc)
	if err != nil {
		return nil, fmt.Errorf("build card: %w", err)
	}
	return raw, nil
}

func summaryFor(spec CardSpec) string {
	if summary := strings.TrimSpace(spec.Summary); summary != "" {
		return oneLineTruncate(summary, 60)
	}
	if title := strings.TrimSpace(spec.Title); title != "" {
		return title
	}
	return "A2A Agent Hub"
}

// buildActivityPanel assembles the collapsed collapsible_panel element.
func buildActivityPanel(spec ActivitySpec) cardPanel {
	summary := strings.TrimSpace(spec.Summary)
	if summary == "" {
		summary = "**思考与工具**"
	}
	body := strings.TrimSpace(spec.Body)
	if body == "" {
		body = activityPlaceholder
	}
	return cardPanel{
		Tag:             "collapsible_panel",
		ElementID:       CardElementActivity,
		Expanded:        false,
		VerticalSpacing: "8px",
		Padding:         "8px 8px 8px 8px",
		Header:          activityPanelHeader(summary),
		Border:          &cardBorder{Color: "grey", CornerRadius: "5px"},
		Elements: []cardMarkdown{{
			Tag:       "markdown",
			ElementID: CardElementActivityBody,
			Content:   TruncateText(body, ActivityMaxBodyBytes),
		}},
	}
}

// activityPanelHeader renders the collapsible header shared by the initial
// card, the running animation partial updates and the final panel.
func activityPanelHeader(summary string) cardPanelHeader {
	summary = strings.TrimSpace(summary)
	if summary == "" {
		summary = "**思考与工具**"
	}
	return cardPanelHeader{
		Title:             cardText{Tag: "markdown", Content: oneLineTruncate(summary, 200)},
		VerticalAlign:     "center",
		Icon:              &cardIcon{Tag: "standard_icon", Token: "down-small-ccm_outlined", Size: "16px 16px"},
		IconPosition:      "right",
		IconExpandedAngle: -180,
	}
}

// activityRunningSummaryAt returns the running header frame with 1..N dots.
func activityRunningSummaryAt(frame int) string {
	return "**思考与工具** · 进行中" + activityRunningDots(frame)
}

// activityRunningDots returns the animated trailing dots for a running header
// frame.
func activityRunningDots(frame int) string {
	if frame < 0 {
		frame = -frame
	}
	return strings.Repeat(".", frame%activityRunningFrames+1)
}

// ActivityLiveSummary renders the collapsed header while a turn is running:
// the counts observed so far followed by the animated running suffix. It stays
// in step with ActivitySummary so the final header does not jump to a different
// vocabulary.
func ActivityLiveSummary(frame int, thoughts string, notes []ActivityNote, tools []turn.ToolCall) string {
	parts := activityCounts(thoughts, notes, tools)
	if len(parts) == 0 {
		return activityRunningSummaryAt(frame)
	}
	return "**思考与工具** · " + strings.Join(parts, " · ") + " · 进行中" + activityRunningDots(frame)
}

// activityAnimationAction builds the partial component update that changes
// only the collapsed header. It deliberately omits expanded, elements and
// border so expanding the panel or its recorded body is not reset.
func activityAnimationAction(summary string) map[string]any {
	return map[string]any{
		"action": "partial_update_element",
		"params": map[string]any{
			"element_id": CardElementActivity,
			"partial_element": map[string]any{
				"header": activityPanelHeader(summary),
			},
		},
	}
}

// BuildActivityPanel renders the final activity panel element JSON for the
// CardKit element update API, including the collapsed header counts.
func BuildActivityPanel(thoughts string, notes []ActivityNote, tools []turn.ToolCall) (string, error) {
	panel := buildActivityPanel(ActivitySpec{
		Summary: ActivitySummary(thoughts, notes, tools),
		Body:    activityBody(thoughts, notes, tools),
	})
	raw, err := json.Marshal(panel)
	if err != nil {
		return "", fmt.Errorf("build activity panel: %w", err)
	}
	return string(raw), nil
}

// ActivitySummary renders the collapsed header: one line of counts.
func ActivitySummary(thoughts string, notes []ActivityNote, tools []turn.ToolCall) string {
	parts := activityCounts(thoughts, notes, tools)
	if len(parts) == 0 {
		return "**思考与工具** · 无过程记录"
	}
	return "**思考与工具** · " + strings.Join(parts, " · ")
}

// activityCounts renders the count fragments shared by the running header,
// the final header and the live body budget.
func activityCounts(thoughts string, notes []ActivityNote, tools []turn.ToolCall) []string {
	parts := make([]string, 0, 3)
	if trimmed := strings.TrimSpace(thoughts); trimmed != "" {
		parts = append(parts, fmt.Sprintf("思考 %d 字", utf8.RuneCountInString(trimmed)))
	}
	if len(notes) > 0 {
		parts = append(parts, fmt.Sprintf("进度 %d 条", len(notes)))
	}
	if n := countTools(tools); n > 0 {
		parts = append(parts, fmt.Sprintf("工具 %d 次", n))
	}
	return parts
}

// activityLiveBody renders the body while a turn is running. Until something
// has been observed it keeps the placeholder from the initial card instead of
// claiming the turn has no process record.
func activityLiveBody(thoughts string, notes []ActivityNote, tools []turn.ToolCall) string {
	if strings.TrimSpace(thoughts) == "" && len(notes) == 0 && countTools(tools) == 0 {
		return activityPlaceholder
	}
	return activityBody(thoughts, notes, tools)
}

func activityBody(thoughts string, notes []ActivityNote, tools []turn.ToolCall) string {
	sections := make([]string, 0, 3)
	if trimmed := strings.TrimSpace(thoughts); trimmed != "" {
		sections = append(sections, "**思考**\n"+TruncateText(trimmed, activityThoughtsBudget))
	}
	if len(notes) > 0 {
		sections = append(sections, TruncateText(renderNotes(notes), activityNotesBudget))
	}
	if countTools(tools) > 0 {
		sections = append(sections, TruncateText(renderTools(tools), activityToolsBudget))
	}
	out := strings.TrimSpace(strings.Join(sections, "\n\n"))
	if out == "" {
		return "（本次回复没有记录到思考或工具调用）"
	}
	if len(out) > ActivityMaxBodyBytes {
		out = TruncateText(out, ActivityMaxBodyBytes)
	}
	return out
}

func renderNotes(notes []ActivityNote) string {
	var b strings.Builder
	b.WriteString("**进度**\n")
	shown := notes
	omitted := 0
	if len(shown) > ActivityMaxNotes {
		omitted = len(shown) - ActivityMaxNotes
		shown = shown[:ActivityMaxNotes]
	}
	for _, note := range shown {
		fmt.Fprintf(&b, "- %s **%s**", formatAt(note.At), stateLabel(note.State))
		if detail := strings.TrimSpace(note.Detail); detail != "" {
			b.WriteString(" ")
			b.WriteString(TruncateText(oneLine(detail), ActivityMaxNoteBytes))
		}
		b.WriteString("\n")
	}
	if omitted > 0 {
		fmt.Fprintf(&b, "- …还有 %d 条进度已省略\n", omitted)
	}
	return strings.TrimSpace(b.String())
}

func renderTools(tools []turn.ToolCall) string {
	var b strings.Builder
	b.WriteString("**工具**\n")
	shown := tools
	omitted := 0
	if len(shown) > ActivityMaxTools {
		omitted = len(shown) - ActivityMaxTools
		shown = shown[:ActivityMaxTools]
	}
	for _, tool := range shown {
		if strings.TrimSpace(tool.Name) == "" {
			continue
		}
		fmt.Fprintf(&b, "- `%s` · %s", tool.Name, toolLabel(tool.Status))
		if tool.DurationMS > 0 {
			fmt.Fprintf(&b, " · %s", formatDurationMS(tool.DurationMS))
		}
		b.WriteString("\n")
	}
	if omitted > 0 {
		fmt.Fprintf(&b, "- …还有 %d 个工具已省略\n", omitted)
	}
	return strings.TrimSpace(b.String())
}

func stateLabel(state turn.State) string {
	switch state {
	case turn.StateSubmitted:
		return "已提交"
	case turn.StateQueued:
		return "排队中"
	case turn.StateWorking:
		return "处理中"
	case turn.StateInputRequired:
		return "等待补充输入"
	case turn.StateCompleted:
		return "已完成"
	case turn.StateFailed:
		return "失败"
	case turn.StateCanceled:
		return "已取消"
	default:
		return "处理中"
	}
}

func formatAt(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	seconds := int(d.Seconds())
	return fmt.Sprintf("%02d:%02d", seconds/60, seconds%60)
}

func toolLabel(status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "ok", "success":
		return "成功"
	case "error", "failed", "failure":
		return "失败"
	case "running":
		return "运行中"
	case "called":
		return "已调用"
	case "":
		return "已调用"
	default:
		return status
	}
}

func formatDurationMS(ms int) string {
	switch {
	case ms < 1:
		return "<1ms"
	case ms < 1000:
		return fmt.Sprintf("%dms", ms)
	default:
		return fmt.Sprintf("%.1fs", float64(ms)/1000.0)
	}
}

// CardSettings renders the settings payload used to close streaming mode.
func CardSettings(streaming bool, summary string) (string, error) {
	cfg := map[string]any{"streaming_mode": streaming}
	if summary != "" {
		cfg["summary"] = map[string]string{"content": summary}
	}
	raw, err := json.Marshal(map[string]any{"config": cfg})
	if err != nil {
		return "", fmt.Errorf("build card settings: %w", err)
	}
	return string(raw), nil
}

// TruncateText shortens s to at most maxBytes of UTF-8 without splitting a
// rune, appending a notice when it had to cut. The result is never longer than
// max(maxBytes, len(notice)).
func TruncateText(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	limit := maxBytes - len(truncationNotice)
	if limit < 0 {
		// Not enough room for the notice: cut to the byte budget only.
		return trimToRuneBoundary(s, maxBytes)
	}
	return trimToRuneBoundary(s, limit) + truncationNotice
}

func trimToRuneBoundary(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	idx := maxBytes
	for idx > 0 && !utf8.RuneStart(s[idx]) {
		idx--
	}
	out := s[:idx]
	// Drop a trailing partial word only when it ends mid-grapheme cluster; a
	// clean cut is preferable for markdown.
	if i := strings.LastIndexAny(out, "\n"); i > 0 && len(out)-i < 40 {
		return out
	}
	return strings.TrimRightFunc(out, func(r rune) bool {
		return r == ' ' || r == '\t' || r == '\r'
	})
}

// StatusMarkdown renders the compact footer: state, duration, token usage, a
// short failure reason (failed turns only) and the trace id. The tool count
// lives in the activity panel and the web link lives in the top action bar, so
// neither is repeated here.
func StatusMarkdown(state turn.State, detail string, usage turn.Usage, traceID string, elapsed time.Duration) string {
	var b strings.Builder
	fmt.Fprintf(&b, "**%s**", stateLabel(state))
	if elapsed > 0 {
		fmt.Fprintf(&b, " · %.1fs", elapsed.Seconds())
	}

	var parts []string
	if usage.TotalTokens > 0 || usage.InputTokens > 0 || usage.OutputTokens > 0 {
		parts = append(parts, fmt.Sprintf("Tokens %d / %d / %d", usage.InputTokens, usage.OutputTokens, usage.TotalTokens))
	}
	if state == turn.StateFailed && strings.TrimSpace(detail) != "" {
		parts = append(parts, oneLine(detail))
	}
	if len(parts) > 0 {
		b.WriteString("\n")
		b.WriteString(strings.Join(parts, " · "))
	}

	var tail []string
	if traceID != "" {
		tail = append(tail, fmt.Sprintf("Trace `%s`", traceID))
	}
	if len(tail) > 0 {
		b.WriteString("\n")
		b.WriteString(strings.Join(tail, " · "))
	}
	return b.String()
}

func countTools(tools []turn.ToolCall) int {
	n := 0
	for _, t := range tools {
		if strings.TrimSpace(t.Name) != "" {
			n++
		}
	}
	return n
}

func oneLine(s string) string {
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	return oneLineTruncate(strings.TrimSpace(s), 200)
}

func oneLineTruncate(s string, maxRunes int) string {
	r := []rune(s)
	if len(r) > maxRunes {
		return string(r[:maxRunes]) + "…"
	}
	return s
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// collapseSpaces trims and squeezes horizontal whitespace while keeping line
// breaks, used after mention stripping.
func collapseSpaces(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	prevSpace := false
	for _, r := range s {
		if r == '\n' {
			b.WriteRune(r)
			prevSpace = false
			continue
		}
		if unicode.IsSpace(r) {
			if !prevSpace {
				b.WriteByte(' ')
				prevSpace = true
			}
			continue
		}
		b.WriteRune(r)
		prevSpace = false
	}
	return strings.TrimSpace(b.String())
}
