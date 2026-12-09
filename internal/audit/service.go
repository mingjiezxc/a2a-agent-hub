// Package audit implements the append-only audit trail: the Recorder that
// writes audit_logs and the admin HTTP endpoints that read it.
package audit

import (
	"context"
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/mingjiezxc/a2a-agent-hub/internal/apperr"
	"github.com/mingjiezxc/a2a-agent-hub/internal/db"
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
	"github.com/mingjiezxc/a2a-agent-hub/internal/httpx"
)

// Field limits keep audit rows bounded and avoid logging unbounded input.
const (
	maxUserAgentBytes = 512
	maxReasonBytes    = 512
	maxDetailBytes    = 8192
	maxTargetBytes    = 256
	defaultListLimit  = 50
	maxListLimit      = 200
	defaultExportRows = 10000
)

// Item is the API representation of one audit row.
type Item struct {
	ID          string          `json:"id"`
	CreatedAt   time.Time       `json:"created_at"`
	ActorUserID string          `json:"actor_user_id,omitempty"`
	ActorName   string          `json:"actor_name,omitempty"`
	ActorType   string          `json:"actor_type"`
	Action      string          `json:"action"`
	TargetType  string          `json:"target_type,omitempty"`
	TargetID    string          `json:"target_id,omitempty"`
	Outcome     string          `json:"outcome"`
	Reason      string          `json:"reason,omitempty"`
	IP          string          `json:"ip,omitempty"`
	UserAgent   string          `json:"user_agent,omitempty"`
	TraceID     string          `json:"trace_id,omitempty"`
	Detail      json.RawMessage `json:"detail"`
}

// Filter selects audit rows. Zero values do not filter.
type Filter struct {
	Action  string
	Outcome string
	Actor   string
	From    time.Time
	To      time.Time
	Limit   int
	Cursor  string
}

// Service records and lists audit events.
type Service struct {
	db     *sql.DB
	now    func() time.Time
	logger *slog.Logger
	admin  func(http.Handler) http.Handler
}

// Option customises the audit Service.
type Option func(*Service)

// WithClock overrides the clock (tests).
func WithClock(now func() time.Time) Option {
	return func(s *Service) {
		if now != nil {
			s.now = now
		}
	}
}

// WithLogger overrides the logger.
func WithLogger(logger *slog.Logger) Option {
	return func(s *Service) {
		if logger != nil {
			s.logger = logger
		}
	}
}

// WithAdminMiddleware sets the middleware guarding the audit endpoints. Root
// wires auth.RequireAdmin here; when unset the endpoints fail closed with 403.
func WithAdminMiddleware(mw func(http.Handler) http.Handler) Option {
	return func(s *Service) {
		if mw != nil {
			s.admin = mw
		}
	}
}

// NewService builds the audit service.
func NewService(sqlDB *sql.DB, opts ...Option) *Service {
	s := &Service{
		db:     sqlDB,
		now:    time.Now,
		logger: slog.Default(),
	}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

var _ Recorder = (*Service)(nil)

// Record appends one audit event, truncating oversized fields. DetailJSON must
// already be redacted by the caller; invalid JSON is stored as a JSON string.
func (s *Service) Record(ctx context.Context, e Event) error {
	if s == nil || s.db == nil {
		return errors.New("audit: no database configured")
	}
	action := strings.TrimSpace(e.Action)
	if action == "" {
		return errors.New("audit: action is required")
	}
	outcome := strings.TrimSpace(e.Outcome)
	if outcome == "" {
		outcome = domain.AuditOutcomeSuccess
	}
	if outcome != domain.AuditOutcomeSuccess && outcome != domain.AuditOutcomeFailure {
		return fmt.Errorf("audit: invalid outcome %q", outcome)
	}
	actorType := strings.TrimSpace(e.ActorType)
	switch actorType {
	case "user", "token", "system", "anonymous":
	case "":
		actorType = "user"
	default:
		return fmt.Errorf("audit: invalid actor type %q", actorType)
	}
	traceID := strings.TrimSpace(e.TraceID)
	if traceID == "" {
		traceID = httpx.TraceID(ctx)
	}
	entry := domain.AuditLog{
		ID:          domain.NewID("au"),
		ActorUserID: strings.TrimSpace(e.ActorUserID),
		ActorType:   actorType,
		Action:      action,
		TargetType:  truncateUTF8(e.TargetType, maxTargetBytes),
		TargetID:    truncateUTF8(e.TargetID, maxTargetBytes),
		Outcome:     outcome,
		Reason:      truncateUTF8(e.Reason, maxReasonBytes),
		IP:          truncateUTF8(e.IP, 64),
		UserAgent:   truncateUTF8(e.UserAgent, maxUserAgentBytes),
		DetailJSON:  normalizeDetail(e.DetailJSON),
		TraceID:     truncateUTF8(traceID, 128),
		CreatedAt:   s.now().UTC(),
	}
	if err := db.InsertAuditLog(ctx, s.db, entry); err != nil {
		if s.logger != nil {
			s.logger.ErrorContext(ctx, "audit insert failed", "action", action, "err", err)
		}
		return err
	}
	return nil
}

// List returns one page of audit items newest first, plus the next cursor.
func (s *Service) List(ctx context.Context, f Filter) ([]Item, string, error) {
	if s == nil || s.db == nil {
		return nil, "", errors.New("audit: no database configured")
	}
	limit := f.Limit
	if limit <= 0 {
		limit = defaultListLimit
	}
	if limit > maxListLimit {
		limit = maxListLimit
	}
	q := db.AuditQuery{
		Action:  f.Action,
		Outcome: f.Outcome,
		Actor:   f.Actor,
		Cursor:  f.Cursor,
		Limit:   limit + 1,
	}
	if !f.From.IsZero() {
		q.FromMS = domain.MS(f.From)
	}
	if !f.To.IsZero() {
		q.ToMS = domain.MS(f.To)
	}
	rows, err := db.ListAuditLogs(ctx, s.db, q)
	if err != nil {
		return nil, "", err
	}
	next := ""
	if len(rows) > limit {
		next = rows[limit-1].ID
		rows = rows[:limit]
	}
	items := make([]Item, 0, len(rows))
	for _, row := range rows {
		items = append(items, toItem(row))
	}
	return items, next, nil
}

// Handler returns the audit HTTP handler. Both /api/audit and
// /api/audit/export.csv are served; the caller must wrap it with admin auth
// (Register does that for you).
func (s *Service) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/audit", s.handleList)
	mux.HandleFunc("GET /api/audit/export.csv", s.handleExport)
	return mux
}

// Register mounts the admin-only audit endpoints. The optional admin middleware
// overrides the one from WithAdminMiddleware; pass auth.RequireAdmin. When no
// middleware is configured at all the endpoints fail closed with 403.
func (s *Service) Register(mux *http.ServeMux, admin ...func(http.Handler) http.Handler) {
	mw := s.admin
	if len(admin) > 0 && admin[0] != nil {
		mw = admin[0]
	}
	if mw == nil {
		mw = denyAll
	}
	h := s.Handler()
	mux.Handle("GET /api/audit", mw(h))
	mux.Handle("GET /api/audit/export.csv", mw(h))
}

func denyAll(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		httpx.WriteError(w, r, apperr.Forbidden("需要管理员权限"))
	})
}

func (s *Service) handleList(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	f, err := parseFilter(r, defaultListLimit, maxListLimit)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	items, next, err := s.List(r.Context(), f)
	if err != nil {
		httpx.WriteError(w, r, apperr.Internal(err))
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"items":       items,
		"next_cursor": next,
	}, "ok", httpx.TraceID(r.Context()))
}

func (s *Service) handleExport(w http.ResponseWriter, r *http.Request) {
	f, err := parseFilter(r, defaultExportRows, defaultExportRows)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	f.Cursor = ""
	if f.Limit <= 0 || f.Limit > defaultExportRows {
		f.Limit = defaultExportRows
	}
	q := db.AuditQuery{
		Action:  f.Action,
		Outcome: f.Outcome,
		Actor:   f.Actor,
		Limit:   f.Limit,
	}
	if !f.From.IsZero() {
		q.FromMS = domain.MS(f.From)
	}
	if !f.To.IsZero() {
		q.ToMS = domain.MS(f.To)
	}
	rows, err := db.ListAuditLogs(r.Context(), s.db, q)
	if err != nil {
		httpx.WriteError(w, r, apperr.Internal(err))
		return
	}

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="audit-%s.csv"`, s.now().UTC().Format("20060102-150405")))
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	cw := csv.NewWriter(w)
	_ = cw.Write([]string{
		"id", "created_at", "actor_user_id", "actor_name", "actor_type", "action",
		"target_type", "target_id", "outcome", "reason", "ip", "user_agent",
		"trace_id", "detail",
	})
	for _, row := range rows {
		detail := row.DetailJSON
		if strings.TrimSpace(detail) == "" {
			detail = "{}"
		}
		_ = cw.Write([]string{
			csvSafe(row.ID),
			row.CreatedAt.UTC().Format(time.RFC3339),
			csvSafe(row.ActorUserID),
			csvSafe(row.ActorName),
			csvSafe(row.ActorType),
			csvSafe(row.Action),
			csvSafe(row.TargetType),
			csvSafe(row.TargetID),
			csvSafe(row.Outcome),
			csvSafe(row.Reason),
			csvSafe(row.IP),
			csvSafe(row.UserAgent),
			csvSafe(row.TraceID),
			csvSafe(detail),
		})
	}
	cw.Flush()
	if err := cw.Error(); err != nil && s.logger != nil {
		s.logger.ErrorContext(r.Context(), "audit csv export failed", "err", err)
	}
}

// csvSafe prevents spreadsheet formula injection from attacker-controlled
// audit fields such as user_agent and reason.
func csvSafe(value string) string {
	if value == "" {
		return value
	}
	switch value[0] {
	case '=', '+', '-', '@', '\t', '\r':
		return "'" + value
	default:
		return value
	}
}

func toItem(row db.AuditRow) Item {
	detail := json.RawMessage("{}")
	if raw := strings.TrimSpace(row.DetailJSON); raw != "" && json.Valid([]byte(raw)) {
		detail = json.RawMessage(raw)
	}
	return Item{
		ID:          row.ID,
		CreatedAt:   row.CreatedAt,
		ActorUserID: row.ActorUserID,
		ActorName:   row.ActorName,
		ActorType:   row.ActorType,
		Action:      row.Action,
		TargetType:  row.TargetType,
		TargetID:    row.TargetID,
		Outcome:     row.Outcome,
		Reason:      row.Reason,
		IP:          row.IP,
		UserAgent:   row.UserAgent,
		TraceID:     row.TraceID,
		Detail:      detail,
	}
}

func parseFilter(r *http.Request, defaultLimit, maxLimit int) (Filter, error) {
	q := r.URL.Query()
	f := Filter{
		Action:  strings.TrimSpace(q.Get("action")),
		Outcome: strings.TrimSpace(q.Get("outcome")),
		Actor:   strings.TrimSpace(q.Get("actor")),
		Cursor:  strings.TrimSpace(q.Get("cursor")),
	}
	if len(f.Action) > 256 || len(f.Actor) > 256 || len(f.Cursor) > 256 {
		return Filter{}, apperr.Invalid("过滤条件过长")
	}
	if f.Outcome != "" && f.Outcome != domain.AuditOutcomeSuccess && f.Outcome != domain.AuditOutcomeFailure {
		return Filter{}, apperr.Invalid("outcome 只能是 success 或 failure")
	}
	from, _, err := parseTimeParam(q.Get("from"))
	if err != nil {
		return Filter{}, apperr.Invalid("from 时间格式错误")
	}
	to, toDateOnly, err := parseTimeParam(q.Get("to"))
	if err != nil {
		return Filter{}, apperr.Invalid("to 时间格式错误")
	}
	if toDateOnly {
		to = to.Add(24*time.Hour - time.Millisecond)
	}
	f.From, f.To = from, to

	f.Limit = defaultLimit
	if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 {
			return Filter{}, apperr.Invalid("limit 必须是正整数")
		}
		if n > maxLimit {
			n = maxLimit
		}
		f.Limit = n
	}
	return f, nil
}

// parseTimeParam accepts RFC3339, "2006-01-02 15:04:05", a date (reported as
// dateOnly), and unix seconds/milliseconds. Empty input is the zero time.
func parseTimeParam(raw string) (time.Time, bool, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, false, nil
	}
	if isDigits(raw) {
		switch {
		case len(raw) == 8:
			t, err := time.ParseInLocation("20060102", raw, time.UTC)
			if err != nil {
				return time.Time{}, false, err
			}
			return t.UTC(), true, nil
		case len(raw) == 10:
			n, err := strconv.ParseInt(raw, 10, 64)
			if err != nil {
				return time.Time{}, false, err
			}
			return time.Unix(n, 0).UTC(), false, nil
		default:
			n, err := strconv.ParseInt(raw, 10, 64)
			if err != nil {
				return time.Time{}, false, err
			}
			return time.UnixMilli(n).UTC(), false, nil
		}
	}
	layouts := []struct {
		layout   string
		dateOnly bool
	}{
		{time.RFC3339Nano, false},
		{time.RFC3339, false},
		{"2006-01-02T15:04:05", false},
		{"2006-01-02 15:04:05", false},
		{"2006-01-02", true},
	}
	for _, l := range layouts {
		if t, err := time.ParseInLocation(l.layout, raw, time.UTC); err == nil {
			return t.UTC(), l.dateOnly, nil
		}
	}
	return time.Time{}, false, fmt.Errorf("unsupported time %q", raw)
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func normalizeDetail(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "{}"
	}
	if len(raw) > maxDetailBytes {
		raw = raw[:maxDetailBytes]
		if json.Valid([]byte(raw)) {
			return raw
		}
		return `{"truncated":true}`
	}
	if !json.Valid([]byte(raw)) {
		b, err := json.Marshal(map[string]string{"raw": raw})
		if err != nil {
			return "{}"
		}
		return string(b)
	}
	return raw
}

// truncateUTF8 cuts s to at most max bytes without splitting a rune.
func truncateUTF8(s string, max int) string {
	if len(s) <= max {
		return s
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}
