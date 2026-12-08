package lark

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/mingjiezxc/a2a-agent-hub/internal/turn"
)

func TestBuildCardStreamingMode(t *testing.T) {
	raw, err := BuildCard(CardSpec{
		Title:     "Research Agent",
		Subtitle:  "web search",
		Status:    "正在思考…",
		Streaming: true,
	})
	if err != nil {
		t.Fatalf("BuildCard: %v", err)
	}
	var doc struct {
		Schema string `json:"schema"`
		Config struct {
			UpdateMulti   bool `json:"update_multi"`
			StreamingMode bool `json:"streaming_mode"`
			Summary       struct {
				Content string `json:"content"`
			} `json:"summary"`
		} `json:"config"`
		Header struct {
			Title struct {
				Tag     string `json:"tag"`
				Content string `json:"content"`
			} `json:"title"`
			Template string `json:"template"`
		} `json:"header"`
		Body struct {
			Elements []struct {
				Tag       string `json:"tag"`
				ElementID string `json:"element_id"`
				Content   string `json:"content"`
				TextSize  string `json:"text_size"`
			} `json:"elements"`
		} `json:"body"`
	}
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatalf("unmarshal card: %v", err)
	}
	if doc.Schema != "2.0" {
		t.Errorf("schema = %q, want 2.0", doc.Schema)
	}
	if !doc.Config.StreamingMode {
		t.Error("streaming_mode must be true for the initial card")
	}
	if !doc.Config.UpdateMulti {
		t.Error("update_multi must be true for cardkit updates")
	}
	if doc.Config.Summary.Content != "Research Agent" {
		t.Errorf("summary = %q", doc.Config.Summary.Content)
	}
	if doc.Header.Title.Content != "Research Agent" || doc.Header.Title.Tag != "plain_text" {
		t.Errorf("header title = %+v", doc.Header.Title)
	}
	if len(doc.Body.Elements) != 2 {
		t.Fatalf("elements = %d, want 2", len(doc.Body.Elements))
	}
	if doc.Body.Elements[0].ElementID != CardElementAnswer || doc.Body.Elements[0].Tag != "markdown" {
		t.Errorf("answer element = %+v", doc.Body.Elements[0])
	}
	if doc.Body.Elements[1].ElementID != CardElementStatus {
		t.Errorf("status element = %+v", doc.Body.Elements[1])
	}
	if doc.Body.Elements[1].TextSize != "notation" {
		t.Errorf("status text_size = %q", doc.Body.Elements[1].TextSize)
	}
}

func TestBuildCardWithoutHeaderAndNonStreaming(t *testing.T) {
	raw, err := BuildCard(CardSpec{Streaming: false})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(raw, `"header"`) {
		t.Errorf("card without a title must not render a header: %s", raw)
	}
	if !strings.Contains(raw, `"streaming_mode":false`) {
		t.Errorf("expected streaming_mode=false: %s", raw)
	}
}

func TestBuildCardStaysUnderLimit(t *testing.T) {
	raw, err := BuildCard(CardSpec{
		Title:  strings.Repeat("标题", 200),
		Answer: strings.Repeat("内容", 20000),
		Status: strings.Repeat("状态", 2000),
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) > MaxCardJSONBytes {
		t.Errorf("card JSON is %d bytes, want <= %d", len(raw), MaxCardJSONBytes)
	}
}

func TestTruncateText(t *testing.T) {
	short := "你好世界"
	if got := TruncateText(short, 100); got != short {
		t.Errorf("short text changed: %q", got)
	}
	long := strings.Repeat("测试内容", 100) // 1200 bytes
	got := TruncateText(long, 300)
	if len(got) > 300 {
		t.Errorf("truncated to %d bytes, want <= 300", len(got))
	}
	if !strings.HasSuffix(got, truncationNotice) {
		t.Errorf("expected truncation notice, got %q", got[len(got)-30:])
	}
	if !utf8.ValidString(got) {
		t.Error("truncated text must stay valid UTF-8")
	}
	// Multi-byte runes must not be split.
	half := TruncateText(strings.Repeat("😀", 100), 13)
	for _, r := range half {
		if r == '\uFFFD' {
			t.Fatalf("runes were split: %q", half)
		}
	}
	if got := TruncateText("abc", 0); got != "" {
		t.Errorf("TruncateText(_, 0) = %q, want empty", got)
	}
}

func TestCardSettings(t *testing.T) {
	raw, err := CardSettings(false, "答案摘要")
	if err != nil {
		t.Fatal(err)
	}
	var payload struct {
		Config struct {
			StreamingMode bool `json:"streaming_mode"`
			Summary       struct {
				Content string `json:"content"`
			} `json:"summary"`
		} `json:"config"`
	}
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		t.Fatalf("settings must be valid JSON: %v (%s)", err, raw)
	}
	if payload.Config.StreamingMode {
		t.Error("settings must disable streaming_mode")
	}
	if payload.Config.Summary.Content != "答案摘要" {
		t.Errorf("summary = %q", payload.Config.Summary.Content)
	}
}

func TestStatusMarkdown(t *testing.T) {
	got := StatusMarkdown(turn.StateCompleted, "", turn.Usage{InputTokens: 128, OutputTokens: 64, TotalTokens: 192},
		[]turn.ToolCall{{Name: "web_search", Status: "ok"}, {Name: "fetch"}},
		"trace-abc", "https://hub.example.com/?conversation=cv_1", 3200*time.Millisecond)
	for _, want := range []string{
		"**已完成**", "3.2s", "Tokens 128 / 64 / 192", "工具 2 次",
		"Trace `trace-abc`", "[在网页中查看](https://hub.example.com/?conversation=cv_1)",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("status markdown missing %q in:\n%s", want, got)
		}
	}

	failed := StatusMarkdown(turn.StateFailed, "上游超时", turn.Usage{}, nil, "", "", 0)
	if !strings.Contains(failed, "**失败**") || !strings.Contains(failed, "上游超时") {
		t.Errorf("failed status = %q", failed)
	}
	canceled := StatusMarkdown(turn.StateCanceled, "", turn.Usage{}, nil, "", "", 0)
	if !strings.Contains(canceled, "**已取消**") {
		t.Errorf("canceled status = %q", canceled)
	}
}

func TestParseCommand(t *testing.T) {
	cases := []struct {
		in   string
		kind CommandKind
		arg  string
	}{
		{"hello", CommandNone, ""},
		{"/help", CommandHelp, ""},
		{"  /HELP  ", CommandHelp, ""},
		{"/agents", CommandAgents, ""},
		{"/agent Research Agent", CommandAgent, "Research Agent"},
		{"/agent@a2a_bot my agent", CommandAgent, "my agent"},
		{"/new", CommandNew, ""},
		{"/cancel", CommandCancel, ""},
		{"/whoami", CommandWhoAmI, ""},
		{"/unknowncmd foo", CommandUnknown, "unknowncmd"},
		{"/", CommandNone, ""},
	}
	for _, tc := range cases {
		got := ParseCommand(tc.in)
		if got.Kind != tc.kind || got.Arg != tc.arg {
			t.Errorf("ParseCommand(%q) = {%q,%q}, want {%q,%q}", tc.in, got.Kind, got.Arg, tc.kind, tc.arg)
		}
	}
}
