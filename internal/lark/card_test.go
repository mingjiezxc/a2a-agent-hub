package lark

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/mingjiezxc/a2a-agent-hub/internal/turn"
)

type decodedCard struct {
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
		Elements []map[string]any `json:"elements"`
	} `json:"body"`
}

func decodeCard(t *testing.T, raw string) decodedCard {
	t.Helper()
	var doc decodedCard
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatalf("unmarshal card: %v (%s)", err, raw)
	}
	return doc
}

func TestBuildCardStreamingModeWithActivity(t *testing.T) {
	raw, err := BuildCard(CardSpec{
		Title:     "Research Agent",
		Subtitle:  "web search",
		Streaming: true,
		Activity: &ActivitySpec{
			Summary: activityRunningSummary,
			Body:    activityPlaceholder,
		},
	})
	if err != nil {
		t.Fatalf("BuildCard: %v", err)
	}
	doc := decodeCard(t, raw)
	if doc.Schema != "2.0" {
		t.Errorf("schema = %q, want 2.0", doc.Schema)
	}
	if !doc.Config.StreamingMode || !doc.Config.UpdateMulti {
		t.Errorf("config = %+v", doc.Config)
	}
	if doc.Config.Summary.Content != "Research Agent" {
		t.Errorf("summary = %q", doc.Config.Summary.Content)
	}
	if doc.Header.Title.Content != "Research Agent" || doc.Header.Title.Tag != "plain_text" {
		t.Errorf("header title = %+v", doc.Header.Title)
	}
	if len(doc.Body.Elements) != 3 {
		t.Fatalf("elements = %d, want 3", len(doc.Body.Elements))
	}

	panel := doc.Body.Elements[0]
	if panel["tag"] != "collapsible_panel" || panel["element_id"] != CardElementActivity {
		t.Errorf("activity element = %+v", panel)
	}
	if expanded, _ := panel["expanded"].(bool); expanded {
		t.Error("activity panel must start collapsed")
	}
	header, ok := panel["header"].(map[string]any)
	if !ok {
		t.Fatalf("activity header = %+v", panel["header"])
	}
	title, _ := header["title"].(map[string]any)
	if title["tag"] != "markdown" || !strings.Contains(title["content"].(string), "思考与工具") {
		t.Errorf("activity title = %+v", title)
	}
	border, _ := panel["border"].(map[string]any)
	if border["color"] != "grey" {
		t.Errorf("activity border = %+v", border)
	}
	children, _ := panel["elements"].([]any)
	if len(children) != 1 {
		t.Fatalf("activity children = %+v", children)
	}
	child, _ := children[0].(map[string]any)
	if child["tag"] != "markdown" || !strings.Contains(child["content"].(string), "正在记录") {
		t.Errorf("activity body = %+v", child)
	}

	answer := doc.Body.Elements[1]
	if answer["element_id"] != CardElementAnswer || answer["tag"] != "markdown" {
		t.Errorf("answer element = %+v", answer)
	}
	status := doc.Body.Elements[2]
	if status["element_id"] != CardElementStatus || status["text_size"] != "notation" {
		t.Errorf("status element = %+v", status)
	}
}

func TestBuildCardWithoutHeaderAndNonStreaming(t *testing.T) {
	raw, err := BuildCard(CardSpec{Streaming: false})
	if err != nil {
		t.Fatal(err)
	}
	doc := decodeCard(t, raw)
	if doc.Header.Title.Content != "" || doc.Header.Template != "" {
		t.Errorf("card without a title must not render a header: %s", raw)
	}
	if doc.Config.StreamingMode {
		t.Errorf("expected streaming_mode=false: %s", raw)
	}
	// A static reply has no status target and no activity panel.
	if len(doc.Body.Elements) != 1 || doc.Body.Elements[0]["element_id"] != CardElementAnswer {
		t.Errorf("static card elements = %+v", doc.Body.Elements)
	}
}

func TestBuildCardSummaryOverride(t *testing.T) {
	raw, err := BuildCard(CardSpec{Title: "Bot", Summary: "可用命令", Streaming: false})
	if err != nil {
		t.Fatal(err)
	}
	doc := decodeCard(t, raw)
	if doc.Config.Summary.Content != "可用命令" {
		t.Errorf("summary = %q", doc.Config.Summary.Content)
	}
}

func TestBuildCardStaysUnderLimit(t *testing.T) {
	raw, err := BuildCard(CardSpec{
		Title:  strings.Repeat("标题", 200),
		Answer: strings.Repeat("内容", 20000),
		Status: strings.Repeat("状态", 2000),
		Activity: &ActivitySpec{
			Summary: strings.Repeat("摘要", 100),
			Body:    strings.Repeat("过程", 5000),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) > MaxCardJSONBytes {
		t.Errorf("card JSON is %d bytes, want <= %d", len(raw), MaxCardJSONBytes)
	}
}

func TestBuildActivityPanel(t *testing.T) {
	notes := []ActivityNote{
		{At: 2 * time.Second, State: turn.StateSubmitted},
		{At: 65 * time.Second, State: turn.StateWorking, Detail: "正在查询服务列表"},
	}
	tools := []turn.ToolCall{
		{Name: "web_search", Status: "ok", DurationMS: 120},
		{Name: "fetch", Status: "called"},
	}
	raw, err := BuildActivityPanel("先想一想", notes, tools)
	if err != nil {
		t.Fatal(err)
	}
	var panel map[string]any
	if err := json.Unmarshal([]byte(raw), &panel); err != nil {
		t.Fatalf("panel must be valid JSON: %v (%s)", err, raw)
	}
	if panel["tag"] != "collapsible_panel" || panel["element_id"] != CardElementActivity {
		t.Errorf("panel = %+v", panel)
	}
	if expanded, _ := panel["expanded"].(bool); expanded {
		t.Error("panel must be collapsed")
	}
	header := panel["header"].(map[string]any)
	title := header["title"].(map[string]any)
	summary := title["content"].(string)
	for _, want := range []string{"思考 4 字", "进度 2 条", "工具 2 次"} {
		if !strings.Contains(summary, want) {
			t.Errorf("activity summary missing %q: %s", want, summary)
		}
	}
	children := panel["elements"].([]any)
	body := children[0].(map[string]any)["content"].(string)
	for _, want := range []string{
		"**思考**", "先想一想", "**进度**", "00:02", "已提交",
		"01:05", "处理中", "正在查询服务列表",
		"**工具**", "`web_search` · 成功 · 120ms", "`fetch` · 已调用",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("activity body missing %q:\n%s", want, body)
		}
	}
}

func TestBuildActivityPanelEmptyAndTruncated(t *testing.T) {
	raw, err := BuildActivityPanel("", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	var panel map[string]any
	if err := json.Unmarshal([]byte(raw), &panel); err != nil {
		t.Fatal(err)
	}
	title := panel["header"].(map[string]any)["title"].(map[string]any)["content"].(string)
	if !strings.Contains(title, "无过程记录") {
		t.Errorf("empty summary = %q", title)
	}
	body := panel["elements"].([]any)[0].(map[string]any)["content"].(string)
	if !strings.Contains(body, "没有记录到思考或工具调用") {
		t.Errorf("empty body = %q", body)
	}

	raw, err = BuildActivityPanel(strings.Repeat("思考内容", 2000), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(raw), &panel); err != nil {
		t.Fatal(err)
	}
	body = panel["elements"].([]any)[0].(map[string]any)["content"].(string)
	if len(body) > ActivityMaxBodyBytes {
		t.Errorf("activity body is %d bytes, want <= %d", len(body), ActivityMaxBodyBytes)
	}
	if !strings.Contains(body, "已截断") {
		t.Errorf("expected a truncation notice in %q", body[maxInt(0, len(body)-40):])
	}
}

func TestActivitySummaryCounts(t *testing.T) {
	if got := ActivitySummary("", nil, nil); !strings.Contains(got, "无过程记录") {
		t.Errorf("empty summary = %q", got)
	}
	got := ActivitySummary("想", []ActivityNote{{State: turn.StateWorking}}, []turn.ToolCall{{Name: "t"}})
	for _, want := range []string{"思考 1 字", "进度 1 条", "工具 1 次"} {
		if !strings.Contains(got, want) {
			t.Errorf("summary missing %q: %s", want, got)
		}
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
	got := StatusMarkdown(turn.StateCompleted, "过程细节", turn.Usage{InputTokens: 128, OutputTokens: 64, TotalTokens: 192},
		"trace-abc", 3200*time.Millisecond)
	for _, want := range []string{
		"**已完成**", "3.2s", "Tokens 128 / 64 / 192",
		"Trace `trace-abc`",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("status markdown missing %q in:\n%s", want, got)
		}
	}
	for _, unwanted := range []string{"过程细节", "工具 2 次", "在网页中查看"} {
		if strings.Contains(got, unwanted) {
			t.Errorf("footer repeats %q: %s", unwanted, got)
		}
	}

	failed := StatusMarkdown(turn.StateFailed, "上游超时", turn.Usage{}, "", 0)
	if !strings.Contains(failed, "**失败**") || !strings.Contains(failed, "上游超时") {
		t.Errorf("failed status = %q", failed)
	}
	canceled := StatusMarkdown(turn.StateCanceled, "取消原因", turn.Usage{}, "", 0)
	if !strings.Contains(canceled, "**已取消**") {
		t.Errorf("canceled status = %q", canceled)
	}
	if strings.Contains(canceled, "取消原因") {
		t.Errorf("canceled footer repeats detail: %q", canceled)
	}
	waiting := StatusMarkdown(turn.StateInputRequired, "我无法直接重启 uat-middleware/redis：很长的重复说明", turn.Usage{TotalTokens: 321131}, "trace-1", 83500*time.Millisecond)
	if strings.Contains(waiting, "我无法直接重启") {
		t.Errorf("input_required footer repeats the agent message: %q", waiting)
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
		{"/sessions", CommandSessions, ""},
		{"/history", CommandSessions, ""},
		{"/session cv_1", CommandSession, "cv_1"},
		{"/goto 写诗", CommandSession, "写诗"},
		{"/switch ag_2", CommandAgent, "ag_2"},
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

func TestActivityPanelKeepsToolsVisibleUnderLongNotes(t *testing.T) {
	notes := make([]ActivityNote, 40)
	for i := range notes {
		notes[i] = ActivityNote{
			At:     time.Duration(i) * time.Second,
			State:  turn.StateWorking,
			Detail: strings.Repeat("很长的进度说明", 60),
		}
	}
	tools := []turn.ToolCall{{Name: "list_services", Status: "ok", DurationMS: 30}}
	raw, err := BuildActivityPanel("", notes, tools)
	if err != nil {
		t.Fatal(err)
	}
	var panel map[string]any
	if err := json.Unmarshal([]byte(raw), &panel); err != nil {
		t.Fatal(err)
	}
	body := panel["elements"].([]any)[0].(map[string]any)["content"].(string)
	if len(body) > ActivityMaxBodyBytes {
		t.Errorf("activity body is %d bytes, want <= %d", len(body), ActivityMaxBodyBytes)
	}
	if !strings.Contains(body, "`list_services`") {
		t.Errorf("tool list was pushed out of the panel:\n%s", body)
	}
	summary := panel["header"].(map[string]any)["title"].(map[string]any)["content"].(string)
	if !strings.Contains(summary, "工具 1 次") {
		t.Errorf("summary lost the tool count: %s", summary)
	}
}
