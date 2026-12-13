// Package usage records token usage / tool calls and serves the usage
// observability API.
package usage

import (
	"context"
	"database/sql"
	"encoding/base64"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/mingjiezxc/a2a-agent-hub/internal/apperr"
	"github.com/mingjiezxc/a2a-agent-hub/internal/auth"
	"github.com/mingjiezxc/a2a-agent-hub/internal/db"
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
	"github.com/mingjiezxc/a2a-agent-hub/internal/httpx"
)

// Service implements the Recorder contract and the usage HTTP API.
type Service struct {
	db  *sql.DB
	now func() time.Time
}

// New builds the usage service.
func New(sqlDB *sql.DB) *Service {
	return &Service{db: sqlDB, now: func() time.Time { return domain.Now() }}
}

// SetClock overrides the clock (tests).
func (s *Service) SetClock(now func() time.Time) {
	if now != nil {
		s.now = now
	}
}

// RecordTurn inserts one usage_events row. Unknown usage is stored as
// "unknown" with the reported zero counts; the hub never estimates tokens.
func (s *Service) RecordTurn(ctx context.Context, u TurnUsage) error {
	usageSource := normalizeUsageSource(u.UsageSource)
	if u.Cumulative && usageSource == domain.UsageSourceReported {
		prior, err := db.TaskUsagePrior(ctx, s.db, u.ConversationID, u.TaskID, u.TurnID)
		if err != nil {
			return err
		}
		u.InputTokens = subtractTokens(u.InputTokens, prior.InputTokens)
		u.OutputTokens = subtractTokens(u.OutputTokens, prior.OutputTokens)
		u.TotalTokens = subtractTokens(u.TotalTokens, prior.TotalTokens)
	}
	event := domain.UsageEvent{
		ID:             domain.NewID("ue"),
		UserID:         u.UserID,
		AgentID:        u.AgentID,
		ConversationID: u.ConversationID,
		TurnID:         u.TurnID,
		Source:         normalizeSource(u.Source),
		InputTokens:    u.InputTokens,
		OutputTokens:   u.OutputTokens,
		TotalTokens:    u.TotalTokens,
		UsageSource:    usageSource,
		ToolsJSON:      u.ToolsJSON,
		TraceID:        u.TraceID,
		CreatedAt:      s.now(),
	}
	return db.InsertUsageEvent(ctx, s.db, event)
}

// subtractTokens converts a cumulative report into this turn's delta. A
// counter that shrank or did not move contributes zero rather than a negative.
func subtractTokens(current int, prior int64) int {
	if prior <= 0 {
		return current
	}
	if int64(current) <= prior {
		return 0
	}
	return current - int(prior)
}

// RecordTool inserts one tool_calls row.
func (s *Service) RecordTool(ctx context.Context, t domain.ToolCall) error {
	if strings.TrimSpace(t.ID) == "" {
		t.ID = domain.NewID("tc")
	}
	if t.Source == "" {
		t.Source = domain.SourceMCP
	}
	if t.Status == "" {
		t.Status = "ok"
	}
	if t.CreatedAt.IsZero() {
		t.CreatedAt = s.now()
	}
	return db.InsertToolCall(ctx, s.db, t)
}

func normalizeSource(src string) string {
	switch src {
	case domain.SourceWeb, domain.SourceLark, domain.SourceMCP:
		return src
	default:
		return domain.SourceWeb
	}
}

func normalizeUsageSource(src string) string {
	if src == domain.UsageSourceReported {
		return domain.UsageSourceReported
	}
	return domain.UsageSourceUnknown
}

// ── HTTP API ────────────────────────────────────────────────────────────────

// Register mounts the usage routes on mux with full paths.
func (s *Service) Register(mux *http.ServeMux) {
	mux.Handle("GET /api/usage/summary", auth.RequireUser(http.HandlerFunc(s.handleSummary)))
	mux.Handle("GET /api/usage/events", auth.RequireUser(http.HandlerFunc(s.handleEvents)))
}

// Summary is the GET /api/usage/summary response.
type Summary struct {
	Turns         int64            `json:"turns"`
	InputTokens   int64            `json:"input_tokens"`
	OutputTokens  int64            `json:"output_tokens"`
	TotalTokens   int64            `json:"total_tokens"`
	ToolCalls     int64            `json:"tool_calls"`
	ReportedTurns int64            `json:"reported_turns"`
	ByAgent       []AgentBreakdown `json:"by_agent"`
	ByTool        []ToolBreakdown  `json:"by_tool"`
	ByUser        []UserBreakdown  `json:"by_user"`
}

// AgentBreakdown is one by-agent row.
type AgentBreakdown struct {
	AgentID     string `json:"agent_id"`
	AgentName   string `json:"agent_name"`
	Turns       int64  `json:"turns"`
	TotalTokens int64  `json:"total_tokens"`
	ToolCalls   int64  `json:"tool_calls"`
}

// ToolBreakdown is one by-tool row.
type ToolBreakdown struct {
	Tool  string `json:"tool"`
	Calls int64  `json:"calls"`
}

// UserBreakdown is one by-user row.
type UserBreakdown struct {
	UserID      string `json:"user_id"`
	UserName    string `json:"user_name"`
	Turns       int64  `json:"turns"`
	TotalTokens int64  `json:"total_tokens"`
}

// EventItem is one merged usage_events/tool_calls row.
type EventItem struct {
	Kind           string    `json:"kind"`
	ID             string    `json:"id"`
	CreatedAt      time.Time `json:"created_at"`
	UserID         string    `json:"user_id,omitempty"`
	UserName       string    `json:"user_name,omitempty"`
	AgentID        string    `json:"agent_id,omitempty"`
	AgentName      string    `json:"agent_name,omitempty"`
	ConversationID string    `json:"conversation_id,omitempty"`
	TurnID         string    `json:"turn_id,omitempty"`
	Source         string    `json:"source,omitempty"`
	TraceID        string    `json:"trace_id,omitempty"`
	InputTokens    int       `json:"input_tokens,omitempty"`
	OutputTokens   int       `json:"output_tokens,omitempty"`
	TotalTokens    int       `json:"total_tokens,omitempty"`
	UsageSource    string    `json:"usage_source,omitempty"`
	ToolName       string    `json:"tool_name,omitempty"`
	Status         string    `json:"status,omitempty"`
	DurationMS     int       `json:"duration_ms,omitempty"`
}

// EventsResponse is the GET /api/usage/events response.
type EventsResponse struct {
	Items      []EventItem `json:"items"`
	NextCursor string      `json:"next_cursor"`
}

// Filters selects the usage window and dimension filters. Zero values mean
// "no filter"; the HTTP layer fills defaults and enforces member scoping.
type Filters struct {
	FromMS  int64
	ToMS    int64
	AgentID string
	UserID  string
	Limit   int
}

func (s *Service) handleSummary(w http.ResponseWriter, r *http.Request) {
	p, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		httpx.WriteError(w, r, apperr.Unauthorized("请先登录"))
		return
	}
	q := r.URL.Query()
	f := Filters{
		AgentID: strings.TrimSpace(q.Get("agent_id")),
		UserID:  strings.TrimSpace(q.Get("user_id")),
	}
	now := s.now()
	defaultFrom := now.Add(-30 * 24 * time.Hour)
	fromMS, err := parseTimeParam(q.Get("from"), false, defaultFrom)
	if err != nil {
		httpx.WriteError(w, r, apperr.Invalid("from 时间格式错误"))
		return
	}
	toMS, err := parseTimeParam(q.Get("to"), true, now)
	if err != nil {
		httpx.WriteError(w, r, apperr.Invalid("to 时间格式错误"))
		return
	}
	if fromMS > toMS {
		httpx.WriteError(w, r, apperr.Invalid("from 不能晚于 to"))
		return
	}
	f.FromMS, f.ToMS = fromMS, toMS
	if !p.IsAdmin() {
		f.UserID = p.User.ID
	}
	summary, err := s.Summary(r.Context(), f)
	if err != nil {
		httpx.WriteError(w, r, apperr.Internal(err))
		return
	}
	httpx.WriteJSON(w, http.StatusOK, summary, "ok", httpx.TraceID(r.Context()))
}

func (s *Service) handleEvents(w http.ResponseWriter, r *http.Request) {
	p, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		httpx.WriteError(w, r, apperr.Unauthorized("请先登录"))
		return
	}
	q := r.URL.Query()
	f := Filters{
		AgentID: strings.TrimSpace(q.Get("agent_id")),
		UserID:  strings.TrimSpace(q.Get("user_id")),
	}
	fromMS, err := parseTimeParam(q.Get("from"), false, time.Time{})
	if err != nil {
		httpx.WriteError(w, r, apperr.Invalid("from 时间格式错误"))
		return
	}
	toMS, err := parseTimeParam(q.Get("to"), true, time.Time{})
	if err != nil {
		httpx.WriteError(w, r, apperr.Invalid("to 时间格式错误"))
		return
	}
	f.FromMS, f.ToMS = fromMS, toMS
	if !p.IsAdmin() {
		f.UserID = p.User.ID
	}
	f.Limit = 50
	if v := strings.TrimSpace(q.Get("limit")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			httpx.WriteError(w, r, apperr.Invalid("limit 非法"))
			return
		}
		if n > 200 {
			n = 200
		}
		f.Limit = n
	}
	beforeMS, beforeID := int64(0), ""
	if cur := strings.TrimSpace(q.Get("cursor")); cur != "" {
		ts, id, err := decodeCursor(cur)
		if err != nil {
			httpx.WriteError(w, r, apperr.Invalid("cursor 非法"))
			return
		}
		beforeMS, beforeID = ts, id
	}
	resp, err := s.Events(r.Context(), f, beforeMS, beforeID)
	if err != nil {
		httpx.WriteError(w, r, apperr.Internal(err))
		return
	}
	httpx.WriteJSON(w, http.StatusOK, resp, "ok", httpx.TraceID(r.Context()))
}

// Summary aggregates usage for the filters.
func (s *Service) Summary(ctx context.Context, f Filters) (Summary, error) {
	usageQ := db.UsageQuery{
		UserID:  f.UserID,
		AgentID: f.AgentID,
		FromMS:  f.FromMS,
		ToMS:    f.ToMS,
	}
	toolQ := db.ToolCallQuery{
		UserID:  f.UserID,
		AgentID: f.AgentID,
		FromMS:  f.FromMS,
		ToMS:    f.ToMS,
	}
	totals, err := db.SumUsage(ctx, s.db, usageQ)
	if err != nil {
		return Summary{}, err
	}
	toolCalls, err := db.CountToolCalls(ctx, s.db, toolQ)
	if err != nil {
		return Summary{}, err
	}
	agentRows, err := db.UsageByAgent(ctx, s.db, usageQ)
	if err != nil {
		return Summary{}, err
	}
	toolByAgent, err := db.ToolCallCountsByAgent(ctx, s.db, toolQ)
	if err != nil {
		return Summary{}, err
	}
	toolRows, err := db.ToolCallCountsByTool(ctx, s.db, toolQ)
	if err != nil {
		return Summary{}, err
	}
	userRows, err := db.UsageByUser(ctx, s.db, usageQ)
	if err != nil {
		return Summary{}, err
	}

	out := Summary{
		Turns:         totals.Turns,
		InputTokens:   totals.InputTokens,
		OutputTokens:  totals.OutputTokens,
		TotalTokens:   totals.TotalTokens,
		ToolCalls:     toolCalls,
		ReportedTurns: totals.ReportedTurns,
		ByAgent:       []AgentBreakdown{},
		ByTool:        []ToolBreakdown{},
		ByUser:        []UserBreakdown{},
	}

	byAgent := make(map[string]*AgentBreakdown, len(agentRows))
	order := make([]string, 0, len(agentRows))
	for _, row := range agentRows {
		b := &AgentBreakdown{
			AgentID:     row.AgentID,
			AgentName:   row.AgentName,
			Turns:       row.Turns,
			TotalTokens: row.TotalTokens,
			ToolCalls:   toolByAgent[row.AgentID],
		}
		byAgent[row.AgentID] = b
		order = append(order, row.AgentID)
	}
	for agentID, calls := range toolByAgent {
		if agentID == "" {
			// Calls without an agent (e.g. gateway-level tools) are counted in
			// the totals but cannot form a by-agent row.
			continue
		}
		if _, ok := byAgent[agentID]; ok {
			continue
		}
		byAgent[agentID] = &AgentBreakdown{AgentID: agentID, ToolCalls: calls}
		order = append(order, agentID)
	}
	for _, id := range order {
		out.ByAgent = append(out.ByAgent, *byAgent[id])
	}
	sort.SliceStable(out.ByAgent, func(i, j int) bool {
		a, b := out.ByAgent[i], out.ByAgent[j]
		if a.Turns != b.Turns {
			return a.Turns > b.Turns
		}
		if a.TotalTokens != b.TotalTokens {
			return a.TotalTokens > b.TotalTokens
		}
		return a.AgentID < b.AgentID
	})
	for _, row := range toolRows {
		out.ByTool = append(out.ByTool, ToolBreakdown{Tool: row.Tool, Calls: row.Calls})
	}
	for _, row := range userRows {
		out.ByUser = append(out.ByUser, UserBreakdown{
			UserID: row.UserID, UserName: row.UserName,
			Turns: row.Turns, TotalTokens: row.TotalTokens,
		})
	}
	return out, nil
}

// Events merges recent usage_events and tool_calls rows, newest first.
func (s *Service) Events(ctx context.Context, f Filters, beforeMS int64, beforeID string) (EventsResponse, error) {
	limit := f.Limit
	if limit <= 0 {
		limit = 50
	}
	usageRows, err := db.ListUsageEvents(ctx, s.db, db.UsageQuery{
		UserID:          f.UserID,
		AgentID:         f.AgentID,
		FromMS:          f.FromMS,
		ToMS:            f.ToMS,
		BeforeCreatedMS: beforeMS,
		BeforeID:        beforeID,
		Limit:           limit + 1,
	})
	if err != nil {
		return EventsResponse{}, err
	}
	toolRows, err := db.ListToolCalls(ctx, s.db, db.ToolCallQuery{
		UserID:          f.UserID,
		AgentID:         f.AgentID,
		FromMS:          f.FromMS,
		ToMS:            f.ToMS,
		BeforeCreatedMS: beforeMS,
		BeforeID:        beforeID,
		Limit:           limit + 1,
	})
	if err != nil {
		return EventsResponse{}, err
	}

	items := make([]EventItem, 0, len(usageRows)+len(toolRows))
	for _, u := range usageRows {
		items = append(items, EventItem{
			Kind:           "usage_event",
			ID:             u.ID,
			CreatedAt:      u.CreatedAt,
			UserID:         u.UserID,
			AgentID:        u.AgentID,
			ConversationID: u.ConversationID,
			TurnID:         u.TurnID,
			Source:         u.Source,
			TraceID:        u.TraceID,
			InputTokens:    u.InputTokens,
			OutputTokens:   u.OutputTokens,
			TotalTokens:    u.TotalTokens,
			UsageSource:    u.UsageSource,
		})
	}
	for _, t := range toolRows {
		items = append(items, EventItem{
			Kind:           "tool_call",
			ID:             t.ID,
			CreatedAt:      t.CreatedAt,
			UserID:         t.UserID,
			AgentID:        t.AgentID,
			ConversationID: t.ConversationID,
			TurnID:         t.TurnID,
			Source:         t.Source,
			TraceID:        t.TraceID,
			ToolName:       t.ToolName,
			Status:         t.Status,
			DurationMS:     t.DurationMS,
		})
	}
	sort.SliceStable(items, func(i, j int) bool {
		if !items[i].CreatedAt.Equal(items[j].CreatedAt) {
			return items[i].CreatedAt.After(items[j].CreatedAt)
		}
		return items[i].ID > items[j].ID
	})
	resp := EventsResponse{Items: items, NextCursor: ""}
	if len(items) > limit {
		resp.Items = items[:limit]
		last := resp.Items[limit-1]
		resp.NextCursor = encodeCursor(last.CreatedAt, last.ID)
	}
	if resp.Items == nil {
		resp.Items = []EventItem{}
	}
	if err := s.attachEventNames(ctx, resp.Items); err != nil {
		return EventsResponse{}, err
	}
	return resp, nil
}

// attachEventNames resolves the display names of the users and agents on the
// returned page, so observability can prefer names and fall back to ids.
func (s *Service) attachEventNames(ctx context.Context, items []EventItem) error {
	if len(items) == 0 {
		return nil
	}
	userIDs := make([]string, 0, len(items))
	agentIDs := make([]string, 0, len(items))
	for _, item := range items {
		if item.UserID != "" {
			userIDs = append(userIDs, item.UserID)
		}
		if item.AgentID != "" {
			agentIDs = append(agentIDs, item.AgentID)
		}
	}
	userNames, err := db.UserNamesByIDs(ctx, s.db, userIDs)
	if err != nil {
		return err
	}
	agentNames, err := db.AgentNamesByIDs(ctx, s.db, agentIDs)
	if err != nil {
		return err
	}
	for i := range items {
		if name := strings.TrimSpace(userNames[items[i].UserID]); name != "" {
			items[i].UserName = name
		}
		if name := strings.TrimSpace(agentNames[items[i].AgentID]); name != "" {
			items[i].AgentName = name
		}
	}
	return nil
}

// ── Time and cursor helpers ─────────────────────────────────────────────────

// parseTimeParam accepts RFC3339, a date (YYYY-MM-DD), Unix seconds or Unix
// milliseconds. Empty input yields the fallback.
func parseTimeParam(raw string, endOfDay bool, fallback time.Time) (int64, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		if fallback.IsZero() {
			return 0, nil
		}
		return domain.MS(fallback), nil
	}
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return domain.MS(t), nil
	}
	if t, err := time.Parse("2006-01-02", raw); err == nil {
		t = t.UTC()
		if endOfDay {
			t = t.Add(24*time.Hour - time.Millisecond)
		}
		return domain.MS(t), nil
	}
	if n, err := strconv.ParseInt(raw, 10, 64); err == nil {
		if n <= 0 {
			return 0, fmt.Errorf("invalid timestamp")
		}
		// Ten digits (or fewer) are seconds; otherwise milliseconds.
		if len(raw) <= 10 {
			return n * 1000, nil
		}
		return n, nil
	}
	return 0, fmt.Errorf("invalid timestamp")
}

func encodeCursor(t time.Time, id string) string {
	raw := fmt.Sprintf("%d:%s", domain.MS(t), id)
	return base64.RawURLEncoding.EncodeToString([]byte(raw))
}

func decodeCursor(cursor string) (int64, string, error) {
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return 0, "", err
	}
	parts := strings.SplitN(string(raw), ":", 2)
	if len(parts) != 2 {
		return 0, "", fmt.Errorf("invalid cursor")
	}
	ms, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || ms < 0 || parts[1] == "" {
		return 0, "", fmt.Errorf("invalid cursor")
	}
	return ms, parts[1], nil
}
