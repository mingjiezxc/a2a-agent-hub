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

	// MaxCardJSONBytes keeps the card entity below the platform's 30 KB limit
	// for card messages.
	MaxCardJSONBytes = 28 * 1024
	// MaxAnswerBytes bounds the streamed markdown so the card, its status
	// element and the JSON envelope stay under MaxCardJSONBytes.
	MaxAnswerBytes = 20 * 1024
	// truncationNotice replaces the tail of over-long answers.
	truncationNotice = "\n\n_…内容过长，已截断_"
)

// CardSpec builds the initial Card JSON 2.0 document for one turn.
type CardSpec struct {
	// Title is the card header title (usually the agent name).
	Title string
	// Subtitle is the optional header subtitle.
	Subtitle string
	// Answer is the initial answer markdown (usually empty).
	Answer string
	// Status is the initial footer markdown.
	Status string
	// Streaming enables streaming_mode while the turn runs.
	Streaming bool
	// Template is the card header color (default "blue").
	Template string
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

type cardElement struct {
	Tag       string `json:"tag"`
	ElementID string `json:"element_id,omitempty"`
	Content   string `json:"content"`
	TextSize  string `json:"text_size,omitempty"`
}

type cardBody struct {
	Elements []cardElement `json:"elements"`
}

type cardDoc struct {
	Schema string      `json:"schema"`
	Config cardConfig  `json:"config"`
	Header *cardHeader `json:"header,omitempty"`
	Body   cardBody    `json:"body"`
}

// BuildCard renders the initial Card JSON 2.0 document.
func BuildCard(spec CardSpec) (string, error) {
	template := spec.Template
	if template == "" {
		template = "blue"
	}
	answer := spec.Answer
	if answer == "" {
		answer = " "
	}
	doc := cardDoc{
		Schema: "2.0",
		Config: cardConfig{
			UpdateMulti:   true,
			StreamingMode: spec.Streaming,
			Summary:       &cardSummary{Content: summaryFor(spec)},
		},
		Body: cardBody{Elements: []cardElement{
			{Tag: "markdown", ElementID: CardElementAnswer, Content: answer},
			{Tag: "markdown", ElementID: CardElementStatus, Content: spec.Status, TextSize: "notation"},
		}},
	}
	if title := strings.TrimSpace(spec.Title); title != "" {
		h := &cardHeader{Title: cardText{Tag: "plain_text", Content: title}, Template: template}
		if sub := strings.TrimSpace(spec.Subtitle); sub != "" {
			h.Subtitle = &cardText{Tag: "plain_text", Content: sub}
		}
		doc.Header = h
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		return "", fmt.Errorf("build card: %w", err)
	}
	if len(raw) > MaxCardJSONBytes {
		// Shrink the answer, then the status, until the document fits.
		over := len(raw) - MaxCardJSONBytes
		doc.Body.Elements[0].Content = TruncateText(spec.Answer, maxInt(0, MaxAnswerBytes-over))
		raw, err = json.Marshal(doc)
		if err != nil {
			return "", fmt.Errorf("build card: %w", err)
		}
	}
	return string(raw), nil
}

func summaryFor(spec CardSpec) string {
	title := strings.TrimSpace(spec.Title)
	if title == "" {
		return "A2A Agent Hub"
	}
	return title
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

// StatusMarkdown renders the footer line: state, duration, usage, tools, trace
// id and a link back to the web console.
func StatusMarkdown(state turn.State, detail string, usage turn.Usage, tools []turn.ToolCall, traceID, webURL string, elapsed time.Duration) string {
	var b strings.Builder
	switch state {
	case turn.StateCompleted:
		b.WriteString("**已完成**")
	case turn.StateFailed:
		b.WriteString("**失败**")
	case turn.StateCanceled:
		b.WriteString("**已取消**")
	case turn.StateInputRequired:
		b.WriteString("**等待补充输入**")
	default:
		if state == "" {
			b.WriteString("**处理中**")
		} else {
			fmt.Fprintf(&b, "**%s**", state)
		}
	}
	if elapsed > 0 {
		fmt.Fprintf(&b, " · %.1fs", elapsed.Seconds())
	}

	var parts []string
	if usage.TotalTokens > 0 || usage.InputTokens > 0 || usage.OutputTokens > 0 {
		parts = append(parts, fmt.Sprintf("Tokens %d / %d / %d", usage.InputTokens, usage.OutputTokens, usage.TotalTokens))
	}
	if ok := countTools(tools); ok > 0 {
		parts = append(parts, fmt.Sprintf("工具 %d 次", ok))
	}
	if detail != "" {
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
	if webURL != "" {
		tail = append(tail, fmt.Sprintf("[在网页中查看](%s)", webURL))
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
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > 120 {
		return string(r[:120]) + "…"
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
