package usage

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
	"github.com/mingjiezxc/a2a-agent-hub/internal/testutil"
)

func TestRecordAndSummary(t *testing.T) {
	sqlDB := testutil.NewDB(t)
	user := testutil.SeedUser(t, sqlDB, domain.RoleAdmin)
	agent := testutil.SeedAgent(t, sqlDB, "Research Agent")
	svc := New(sqlDB)
	ctx := context.Background()

	if err := svc.RecordTurn(ctx, TurnUsage{
		UserID: user.ID, AgentID: agent.ID, ConversationID: "cv_1", TurnID: "tn_1",
		Source: domain.SourceWeb, InputTokens: 100, OutputTokens: 50, TotalTokens: 150,
		UsageSource: domain.UsageSourceReported, ToolsJSON: `[{"name":"web_search"}]`, TraceID: "trace-1",
	}); err != nil {
		t.Fatalf("record reported: %v", err)
	}
	if err := svc.RecordTurn(ctx, TurnUsage{
		UserID: user.ID, AgentID: agent.ID, Source: domain.SourceLark, UsageSource: "bogus",
	}); err != nil {
		t.Fatalf("record unknown: %v", err)
	}
	if err := svc.RecordTool(ctx, domain.ToolCall{
		UserID: user.ID, AgentID: agent.ID, Source: domain.SourceMCP, ToolName: "web_search", Status: "ok", DurationMS: 12,
	}); err != nil {
		t.Fatalf("record tool: %v", err)
	}
	if err := svc.RecordTool(ctx, domain.ToolCall{
		UserID: user.ID, AgentID: agent.ID, Source: domain.SourceAgent, ToolName: "code_exec", Status: "error", DurationMS: 40,
	}); err != nil {
		t.Fatalf("record tool: %v", err)
	}

	now := domain.Now()
	summary, err := svc.Summary(ctx, Filters{FromMS: domain.MS(now.Add(-time.Hour)), ToMS: domain.MS(now.Add(time.Hour))})
	if err != nil {
		t.Fatalf("summary: %v", err)
	}
	if summary.Turns != 2 || summary.InputTokens != 100 || summary.OutputTokens != 50 || summary.TotalTokens != 150 {
		t.Fatalf("totals = %+v", summary)
	}
	if summary.ReportedTurns != 1 {
		t.Fatalf("reported_turns = %d", summary.ReportedTurns)
	}
	if summary.ToolCalls != 2 {
		t.Fatalf("tool_calls = %d", summary.ToolCalls)
	}
	if len(summary.ByAgent) != 1 {
		t.Fatalf("by_agent = %+v", summary.ByAgent)
	}
	if summary.ByAgent[0].AgentName != "Research Agent" || summary.ByAgent[0].Turns != 2 ||
		summary.ByAgent[0].TotalTokens != 150 || summary.ByAgent[0].ToolCalls != 2 {
		t.Fatalf("by_agent row = %+v", summary.ByAgent[0])
	}
	tools := map[string]int64{}
	for _, row := range summary.ByTool {
		tools[row.Tool] = row.Calls
	}
	if len(tools) != 2 || tools["web_search"] != 1 || tools["code_exec"] != 1 {
		t.Fatalf("by_tool = %+v", summary.ByTool)
	}
	if len(summary.ByUser) != 1 || summary.ByUser[0].UserName != user.Name || summary.ByUser[0].Turns != 2 {
		t.Fatalf("by_user = %+v", summary.ByUser)
	}

	// A gateway-level tool call without an agent is counted in totals but must
	// not create a blank by-agent row.
	if err := svc.RecordTool(ctx, domain.ToolCall{UserID: user.ID, Source: domain.SourceMCP, ToolName: "send_message", Status: "ok"}); err != nil {
		t.Fatal(err)
	}
	withGateway := mustSummary(t, svc, user.ID)
	if withGateway.ToolCalls != 3 {
		t.Fatalf("tool_calls after unattributed tool = %d", withGateway.ToolCalls)
	}
	if len(withGateway.ByAgent) != 1 || withGateway.ByAgent[0].AgentID != agent.ID {
		t.Fatalf("by_agent after unattributed tool = %+v", withGateway.ByAgent)
	}

	// Agent filter narrows every aggregate.
	other := testutil.SeedAgent(t, sqlDB, "Other Agent")
	filtered, err := svc.Summary(ctx, Filters{
		FromMS:  domain.MS(now.Add(-time.Hour)),
		ToMS:    domain.MS(now.Add(time.Hour)),
		AgentID: other.ID,
	})
	if err != nil {
		t.Fatalf("filtered summary: %v", err)
	}
	if filtered.Turns != 0 || filtered.ToolCalls != 0 || len(filtered.ByAgent) != 0 {
		t.Fatalf("filtered summary = %+v", filtered)
	}
}

func TestRecordTurnConvertsCumulativeTaskUsageToDelta(t *testing.T) {
	sqlDB := testutil.NewDB(t)
	user := testutil.SeedUser(t, sqlDB, domain.RoleAdmin)
	agent := testutil.SeedAgent(t, sqlDB, "Kagent Agent")
	svc := New(sqlDB)
	ctx := context.Background()
	now := domain.Now()

	const convID, taskID = "cv_task", "task_1"
	if _, err := sqlDB.ExecContext(ctx, `INSERT INTO conversations
		(id, user_id, agent_id, title, source, created_at, updated_at)
		VALUES (?,?,?,?,?,?,?)`,
		convID, user.ID, agent.ID, "task", domain.SourceWeb, domain.MS(now), domain.MS(now)); err != nil {
		t.Fatalf("insert conversation: %v", err)
	}
	insertTurn := func(id, task string) {
		t.Helper()
		if _, err := sqlDB.ExecContext(ctx, `INSERT INTO turns
			(id, conversation_id, user_id, agent_id, state, trace_id, task_id, context_id, started_at, ended_at)
			VALUES (?,?,?,?,?,?,?,?,?,?)`,
			id, convID, user.ID, agent.ID, "completed", "", task, "", domain.MS(now), domain.MS(now)); err != nil {
			t.Fatalf("insert turn %s: %v", id, err)
		}
	}
	insertTurn("tn_1", taskID)
	insertTurn("tn_2", taskID)

	if err := svc.RecordTurn(ctx, TurnUsage{
		UserID: user.ID, AgentID: agent.ID, ConversationID: convID, TurnID: "tn_1", TaskID: taskID,
		Source: domain.SourceWeb, InputTokens: 100, OutputTokens: 50, TotalTokens: 150,
		UsageSource: domain.UsageSourceReported, Cumulative: true,
	}); err != nil {
		t.Fatalf("record first turn: %v", err)
	}
	if err := svc.RecordTurn(ctx, TurnUsage{
		UserID: user.ID, AgentID: agent.ID, ConversationID: convID, TurnID: "tn_2", TaskID: taskID,
		Source: domain.SourceWeb, InputTokens: 160, OutputTokens: 80, TotalTokens: 240,
		UsageSource: domain.UsageSourceReported, Cumulative: true,
	}); err != nil {
		t.Fatalf("record resumed turn: %v", err)
	}

	var input, output, total int64
	if err := sqlDB.QueryRowContext(ctx, `SELECT input_tokens, output_tokens, total_tokens
		FROM usage_events WHERE turn_id = ?`, "tn_2").Scan(&input, &output, &total); err != nil {
		t.Fatalf("read resumed usage: %v", err)
	}
	if input != 60 || output != 30 || total != 90 {
		t.Fatalf("resumed turn delta = %d/%d/%d; want 60/30/90", input, output, total)
	}

	summary, err := svc.Summary(ctx, Filters{FromMS: domain.MS(now.Add(-time.Hour)), ToMS: domain.MS(now.Add(time.Hour))})
	if err != nil {
		t.Fatalf("summary: %v", err)
	}
	if summary.TotalTokens != 240 || summary.InputTokens != 160 || summary.OutputTokens != 80 {
		t.Fatalf("summary = %+v; want the task lifetime total once", summary)
	}

	// A non-cumulative report is already this turn's delta and is stored as-is.
	insertTurn("tn_3", taskID)
	if err := svc.RecordTurn(ctx, TurnUsage{
		UserID: user.ID, AgentID: agent.ID, ConversationID: convID, TurnID: "tn_3", TaskID: taskID,
		Source: domain.SourceWeb, InputTokens: 10, OutputTokens: 5, TotalTokens: 15,
		UsageSource: domain.UsageSourceReported,
	}); err != nil {
		t.Fatalf("record per-response turn: %v", err)
	}
	if err := sqlDB.QueryRowContext(ctx, `SELECT total_tokens FROM usage_events WHERE turn_id = ?`, "tn_3").Scan(&total); err != nil {
		t.Fatalf("read per-response usage: %v", err)
	}
	if total != 15 {
		t.Fatalf("per-response turn total = %d; want 15", total)
	}
}

func TestSubtractTokens(t *testing.T) {
	tests := []struct {
		name    string
		current int
		prior   int64
		want    int
	}{
		{"no prior", 100, 0, 100},
		{"delta", 240, 150, 90},
		{"same", 150, 150, 0},
		{"shrank", 10, 150, 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := subtractTokens(tc.current, tc.prior); got != tc.want {
				t.Fatalf("subtractTokens(%d, %d) = %d; want %d", tc.current, tc.prior, got, tc.want)
			}
		})
	}
}

func TestSummaryMemberPrivacyAndHTTP(t *testing.T) {
	sqlDB := testutil.NewDB(t)
	admin := testutil.SeedUser(t, sqlDB, domain.RoleAdmin)
	member := testutil.SeedUser(t, sqlDB, domain.RoleMember)
	agent := testutil.SeedAgent(t, sqlDB, "Agent")
	svc := New(sqlDB)
	ctx := context.Background()
	for _, u := range []domain.User{admin, member} {
		if err := svc.RecordTurn(ctx, TurnUsage{
			UserID: u.ID, AgentID: agent.ID, Source: domain.SourceWeb,
			InputTokens: 10, OutputTokens: 5, TotalTokens: 15, UsageSource: domain.UsageSourceReported,
		}); err != nil {
			t.Fatal(err)
		}
	}

	mux := http.NewServeMux()
	svc.Register(mux)

	// Member asking for another user still sees only themselves.
	memberH := testutil.WithPrincipal(mux, testutil.Principal(member))
	rec := testutil.DoJSON(t, memberH, http.MethodGet, "/api/usage/summary?user_id="+admin.ID, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("member summary status = %d body=%s", rec.Code, rec.Body.String())
	}
	env := testutil.ReadEnvelope(t, rec)
	data := env.Data.(map[string]any)
	if data["turns"].(float64) != 1 {
		t.Fatalf("member turns = %v, want 1 (own only)", data["turns"])
	}
	byUser := data["by_user"].([]any)
	if len(byUser) != 1 || byUser[0].(map[string]any)["user_id"] != member.ID {
		t.Fatalf("member by_user = %#v", byUser)
	}

	// Admin sees everyone and can filter explicitly.
	adminH := testutil.WithPrincipal(mux, testutil.Principal(admin))
	rec = testutil.DoJSON(t, adminH, http.MethodGet, "/api/usage/summary", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("admin summary status = %d body=%s", rec.Code, rec.Body.String())
	}
	data = testutil.ReadEnvelope(t, rec).Data.(map[string]any)
	if data["turns"].(float64) != 2 {
		t.Fatalf("admin turns = %v, want 2", data["turns"])
	}
	rec = testutil.DoJSON(t, adminH, http.MethodGet, "/api/usage/summary?user_id="+admin.ID, nil, nil)
	data = testutil.ReadEnvelope(t, rec).Data.(map[string]any)
	if data["turns"].(float64) != 1 {
		t.Fatalf("admin filtered turns = %v, want 1", data["turns"])
	}

	// Anonymous callers are rejected.
	rec = testutil.DoJSON(t, mux, http.MethodGet, "/api/usage/summary", nil, nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous status = %d", rec.Code)
	}
}

func TestEventsPaginationAndKinds(t *testing.T) {
	sqlDB := testutil.NewDB(t)
	user := testutil.SeedUser(t, sqlDB, domain.RoleAdmin)
	agent := testutil.SeedAgent(t, sqlDB, "Agent")
	svc := New(sqlDB)
	ctx := context.Background()

	for i := 0; i < 2; i++ {
		if err := svc.RecordTurn(ctx, TurnUsage{UserID: user.ID, AgentID: agent.ID, Source: domain.SourceWeb, TotalTokens: 10, UsageSource: domain.UsageSourceUnknown}); err != nil {
			t.Fatal(err)
		}
		if err := svc.RecordTool(ctx, domain.ToolCall{UserID: user.ID, AgentID: agent.ID, Source: domain.SourceMCP, ToolName: "t", Status: "ok"}); err != nil {
			t.Fatal(err)
		}
	}
	mux := http.NewServeMux()
	svc.Register(mux)
	h := testutil.WithPrincipal(mux, testutil.Principal(user))

	rec := testutil.DoJSON(t, h, http.MethodGet, "/api/usage/events?limit=2", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("events status = %d body=%s", rec.Code, rec.Body.String())
	}
	first := testutil.ReadEnvelope(t, rec).Data.(map[string]any)
	items := first["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("first page items = %d", len(items))
	}
	cursor, _ := first["next_cursor"].(string)
	if cursor == "" {
		t.Fatal("expected next_cursor for a full first page")
	}
	for _, raw := range items {
		kind := raw.(map[string]any)["kind"].(string)
		if kind != "usage_event" && kind != "tool_call" {
			t.Fatalf("unexpected kind %q", kind)
		}
	}

	rec = testutil.DoJSON(t, h, http.MethodGet, "/api/usage/events?limit=2&cursor="+cursor, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("second page status = %d body=%s", rec.Code, rec.Body.String())
	}
	second := testutil.ReadEnvelope(t, rec).Data.(map[string]any)
	if len(second["items"].([]any)) != 2 {
		t.Fatalf("second page items = %d", len(second["items"].([]any)))
	}
	if second["next_cursor"].(string) != "" {
		t.Fatalf("second page next_cursor = %q, want empty", second["next_cursor"])
	}

	rec = testutil.DoJSON(t, h, http.MethodGet, "/api/usage/events?cursor=garbage", nil, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid cursor status = %d, want 400", rec.Code)
	}
	rec = testutil.DoJSON(t, h, http.MethodGet, "/api/usage/events?limit=abc", nil, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid limit status = %d, want 400", rec.Code)
	}
}

func TestParseTimeParam(t *testing.T) {
	fallback := time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)
	if ms, err := parseTimeParam("", false, fallback); err != nil || ms != domain.MS(fallback) {
		t.Fatalf("fallback = %d, %v", ms, err)
	}
	if ms, err := parseTimeParam("", false, time.Time{}); err != nil || ms != 0 {
		t.Fatalf("zero fallback = %d, %v", ms, err)
	}
	if ms, err := parseTimeParam("2026-12-09", false, time.Time{}); err != nil || ms != domain.MS(time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("date = %d, %v", ms, err)
	}
	if ms, err := parseTimeParam("2026-12-09", true, time.Time{}); err != nil || ms != domain.MS(time.Date(2026, 12, 9, 23, 59, 59, 999e6, time.UTC)) {
		t.Fatalf("date endOfDay = %d, %v", ms, err)
	}
	if ms, err := parseTimeParam("1765238400", false, time.Time{}); err != nil || ms != 1765238400000 {
		t.Fatalf("unix seconds = %d, %v", ms, err)
	}
	if ms, err := parseTimeParam("1765238400123", false, time.Time{}); err != nil || ms != 1765238400123 {
		t.Fatalf("unix ms = %d, %v", ms, err)
	}
	if ms, err := parseTimeParam("2026-12-09T08:00:00Z", false, time.Time{}); err != nil || ms == 0 {
		t.Fatalf("rfc3339 = %d, %v", ms, err)
	}
	if _, err := parseTimeParam("not-a-time", false, time.Time{}); err == nil {
		t.Fatal("invalid time must fail")
	}
}

func mustSummary(t *testing.T, svc *Service, userID string) Summary {
	t.Helper()
	now := domain.Now()
	s, err := svc.Summary(context.Background(), Filters{
		FromMS: domain.MS(now.Add(-time.Hour)),
		ToMS:   domain.MS(now.Add(time.Hour)),
		UserID: userID,
	})
	if err != nil {
		t.Fatalf("summary: %v", err)
	}
	return s
}

func TestEventsResolveUserAndAgentNames(t *testing.T) {
	sqlDB := testutil.NewDB(t)
	user := testutil.SeedUser(t, sqlDB, domain.RoleAdmin)
	agent := testutil.SeedAgent(t, sqlDB, "Named Agent")
	svc := New(sqlDB)
	ctx := context.Background()

	if err := svc.RecordTurn(ctx, TurnUsage{
		UserID: user.ID, AgentID: agent.ID, Source: domain.SourceWeb,
		TotalTokens: 7, UsageSource: domain.UsageSourceReported,
	}); err != nil {
		t.Fatalf("record turn: %v", err)
	}
	if err := svc.RecordTool(ctx, domain.ToolCall{
		UserID: user.ID, AgentID: agent.ID, Source: domain.SourceMCP, ToolName: "web_search", Status: "ok",
	}); err != nil {
		t.Fatalf("record tool: %v", err)
	}

	resp, err := svc.Events(ctx, Filters{Limit: 10}, 0, "")
	if err != nil {
		t.Fatalf("events: %v", err)
	}
	if len(resp.Items) != 2 {
		t.Fatalf("items = %+v, want 2", resp.Items)
	}
	for _, item := range resp.Items {
		if item.UserName != user.Name {
			t.Fatalf("item %s user_name = %q, want %q", item.Kind, item.UserName, user.Name)
		}
		if item.AgentName != "Named Agent" {
			t.Fatalf("item %s agent_name = %q, want Named Agent", item.Kind, item.AgentName)
		}
	}

	// Rows without a known user/agent keep empty names instead of leaking ids.
	if err := svc.RecordTool(ctx, domain.ToolCall{Source: domain.SourceMCP, ToolName: "global", Status: "ok"}); err != nil {
		t.Fatalf("record global tool: %v", err)
	}
	resp, err = svc.Events(ctx, Filters{Limit: 10}, 0, "")
	if err != nil {
		t.Fatalf("events after global tool: %v", err)
	}
	for _, item := range resp.Items {
		if item.ToolName == "global" && (item.UserName != "" || item.AgentName != "") {
			t.Fatalf("unattributed tool got names: %+v", item)
		}
	}
}
