package audit_test

import (
	"context"
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mingjiezxc/a2a-agent-hub/internal/apperr"
	"github.com/mingjiezxc/a2a-agent-hub/internal/audit"
	"github.com/mingjiezxc/a2a-agent-hub/internal/db"
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
	"github.com/mingjiezxc/a2a-agent-hub/internal/httpx"
	"github.com/mingjiezxc/a2a-agent-hub/internal/testutil"
)

type auditEnv struct {
	svc  *audit.Service
	db   *sql.DB
	now  time.Time
	mux  *http.ServeMux
	user domain.User
}

func newAuditEnv(t *testing.T) *auditEnv {
	t.Helper()
	sqlDB := testutil.NewDB(t)
	e := &auditEnv{db: sqlDB, now: time.Date(2026, 12, 9, 7, 0, 0, 0, time.UTC)}
	e.svc = audit.NewService(sqlDB,
		audit.WithLogger(testutil.NewLogger()),
		audit.WithClock(func() time.Time { return e.now }),
	)
	return e
}

func (e *auditEnv) record(t *testing.T, ev audit.Event) {
	t.Helper()
	if err := e.svc.Record(context.Background(), ev); err != nil {
		t.Fatalf("record audit event: %v", err)
	}
}

func TestRecordPersistsAndTruncates(t *testing.T) {
	env := newAuditEnv(t)
	user := testutil.SeedUser(t, env.db, domain.RoleAdmin)
	ctx := context.Background()

	longUA := strings.Repeat("u", 2000)
	longReason := strings.Repeat("r", 1000)
	env.record(t, audit.Event{
		ActorUserID: user.ID,
		ActorType:   "user",
		Action:      audit.ActionAgentCreate,
		TargetType:  "agent",
		TargetID:    "ag_1",
		Outcome:     domain.AuditOutcomeSuccess,
		Reason:      longReason,
		IP:          "203.0.113.9",
		UserAgent:   longUA,
		DetailJSON:  `{"name":"Research Agent"}`,
		TraceID:     "trace-abc",
	})

	rows, err := db.ListAuditLogs(ctx, env.db, db.AuditQuery{Action: audit.ActionAgentCreate})
	if err != nil {
		t.Fatalf("list audit: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want 1", len(rows))
	}
	row := rows[0]
	if len(row.UserAgent) != 512 {
		t.Errorf("user_agent length = %d, want 512", len(row.UserAgent))
	}
	if len(row.Reason) != 512 {
		t.Errorf("reason length = %d, want 512", len(row.Reason))
	}
	if !json.Valid([]byte(row.DetailJSON)) {
		t.Errorf("detail is not valid JSON: %q", row.DetailJSON)
	}
	if row.IP != "203.0.113.9" || row.TraceID != "trace-abc" {
		t.Errorf("ip/trace = %q/%q, want 203.0.113.9/trace-abc", row.IP, row.TraceID)
	}
	if row.ActorName != user.Name {
		t.Errorf("actor_name = %q, want %q", row.ActorName, user.Name)
	}
	if !strings.HasPrefix(row.ID, "au_") {
		t.Errorf("audit id = %q, want au_ prefix", row.ID)
	}
	if row.CreatedAt.IsZero() {
		t.Error("created_at is zero")
	}
}

func TestRecordNormalizesDetailAndValidates(t *testing.T) {
	env := newAuditEnv(t)
	env.record(t, audit.Event{Action: "custom.action", DetailJSON: "not json"})
	rows, err := db.ListAuditLogs(context.Background(), env.db, db.AuditQuery{Action: "custom.action"})
	if err != nil {
		t.Fatalf("list audit: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want 1", len(rows))
	}
	var detail map[string]string
	if err := json.Unmarshal([]byte(rows[0].DetailJSON), &detail); err != nil {
		t.Fatalf("detail is not a JSON object: %v (%q)", err, rows[0].DetailJSON)
	}
	if detail["raw"] != "not json" {
		t.Errorf("detail raw = %q, want not json", detail["raw"])
	}

	if err := env.svc.Record(context.Background(), audit.Event{Action: ""}); err == nil {
		t.Error("Record with empty action succeeded, want error")
	}
	if err := env.svc.Record(context.Background(), audit.Event{Action: "x", Outcome: "maybe"}); err == nil {
		t.Error("Record with invalid outcome succeeded, want error")
	}
	if err := env.svc.Record(context.Background(), audit.Event{Action: "x", ActorType: "robot"}); err == nil {
		t.Error("Record with invalid actor type succeeded, want error")
	}
}

func TestListFiltersAndPagination(t *testing.T) {
	env := newAuditEnv(t)
	alice := testutil.SeedUser(t, env.db, domain.RoleAdmin)
	bob := testutil.SeedUser(t, env.db, domain.RoleMember)
	if _, err := env.db.ExecContext(context.Background(), `UPDATE users SET name = ? WHERE id = ?`, "Alice Admin", alice.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := env.db.ExecContext(context.Background(), `UPDATE users SET name = ? WHERE id = ?`, "Bob Member", bob.ID); err != nil {
		t.Fatal(err)
	}

	base := env.now
	events := []struct {
		actor   domain.User
		action  string
		outcome string
		offset  time.Duration
	}{
		{alice, audit.ActionLoginSuccess, domain.AuditOutcomeSuccess, 0},
		{alice, audit.ActionAgentCreate, domain.AuditOutcomeSuccess, time.Second},
		{bob, audit.ActionLoginFailure, domain.AuditOutcomeFailure, 2 * time.Second},
		{bob, audit.ActionMCPToolCall, domain.AuditOutcomeSuccess, 3 * time.Second},
		{alice, audit.ActionLoginFailure, domain.AuditOutcomeFailure, 4 * time.Second},
	}
	for _, ev := range events {
		env.now = base.Add(ev.offset)
		env.record(t, audit.Event{
			ActorUserID: ev.actor.ID,
			Action:      ev.action,
			Outcome:     ev.outcome,
		})
	}

	t.Run("action filter", func(t *testing.T) {
		items, next, err := env.svc.List(context.Background(), audit.Filter{Action: audit.ActionLoginFailure})
		if err != nil {
			t.Fatalf("list: %v", err)
		}
		if len(items) != 2 || next != "" {
			t.Fatalf("items=%d next=%q, want 2 and empty", len(items), next)
		}
	})

	t.Run("outcome filter", func(t *testing.T) {
		items, _, err := env.svc.List(context.Background(), audit.Filter{Outcome: domain.AuditOutcomeFailure})
		if err != nil {
			t.Fatalf("list: %v", err)
		}
		if len(items) != 2 {
			t.Fatalf("items = %d, want 2", len(items))
		}
	})

	t.Run("actor name filter", func(t *testing.T) {
		items, _, err := env.svc.List(context.Background(), audit.Filter{Actor: "Alice"})
		if err != nil {
			t.Fatalf("list: %v", err)
		}
		if len(items) != 3 {
			t.Fatalf("items = %d, want 3", len(items))
		}
		for _, it := range items {
			if it.ActorName != "Alice Admin" {
				t.Errorf("actor_name = %q, want Alice Admin", it.ActorName)
			}
		}
	})

	t.Run("actor id filter", func(t *testing.T) {
		items, _, err := env.svc.List(context.Background(), audit.Filter{Actor: bob.ID})
		if err != nil {
			t.Fatalf("list: %v", err)
		}
		if len(items) != 2 {
			t.Fatalf("items = %d, want 2", len(items))
		}
	})

	t.Run("time range filter", func(t *testing.T) {
		items, _, err := env.svc.List(context.Background(), audit.Filter{
			From: base.Add(2 * time.Second),
			To:   base.Add(3 * time.Second),
		})
		if err != nil {
			t.Fatalf("list: %v", err)
		}
		if len(items) != 2 {
			t.Fatalf("items = %d, want 2", len(items))
		}
	})

	t.Run("pagination", func(t *testing.T) {
		page1, cursor, err := env.svc.List(context.Background(), audit.Filter{Limit: 2})
		if err != nil {
			t.Fatalf("page1: %v", err)
		}
		if len(page1) != 2 || cursor == "" {
			t.Fatalf("page1 items=%d cursor=%q, want 2 and cursor", len(page1), cursor)
		}
		page2, cursor2, err := env.svc.List(context.Background(), audit.Filter{Limit: 2, Cursor: cursor})
		if err != nil {
			t.Fatalf("page2: %v", err)
		}
		if len(page2) != 2 {
			t.Fatalf("page2 items = %d, want 2", len(page2))
		}
		if cursor2 == cursor {
			t.Error("page2 cursor did not advance")
		}
		seen := map[string]bool{}
		for _, it := range page1 {
			seen[it.ID] = true
		}
		for _, it := range page2 {
			if seen[it.ID] {
				t.Errorf("item %s appears on both pages", it.ID)
			}
		}
	})
}

func auditAdminMux(env *auditEnv, user domain.User) *http.ServeMux {
	mux := http.NewServeMux()
	admin := func(next http.Handler) http.Handler {
		return testutil.WithPrincipal(next, testutil.Principal(user))
	}
	env.svc.Register(mux, admin)
	return mux
}

func TestAuditHTTPListAndExport(t *testing.T) {
	env := newAuditEnv(t)
	adminUser := testutil.SeedUser(t, env.db, domain.RoleAdmin)
	env.record(t, audit.Event{
		ActorUserID: adminUser.ID, Action: audit.ActionLoginSuccess,
		Outcome: domain.AuditOutcomeSuccess, DetailJSON: `{"via":"dev"}`,
	})
	env.record(t, audit.Event{
		ActorUserID: adminUser.ID, Action: audit.ActionLoginFailure,
		Outcome: domain.AuditOutcomeFailure, Reason: "bad_state",
	})
	mux := auditAdminMux(env, adminUser)
	handler := httpx.Chain(mux, httpx.RequestID)

	get := func(t *testing.T, target string) *httptest.ResponseRecorder {
		t.Helper()
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
		return rec
	}

	t.Run("list", func(t *testing.T) {
		rec := get(t, "/api/audit")
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
		}
		data := decodeEnvelopeMap(t, rec)
		items, ok := data["items"].([]any)
		if !ok || len(items) != 2 {
			t.Fatalf("items = %#v, want 2", data["items"])
		}
		if data["next_cursor"] != "" {
			t.Errorf("next_cursor = %v, want empty", data["next_cursor"])
		}
		first := items[0].(map[string]any)
		if first["action"] != audit.ActionLoginFailure {
			t.Errorf("first item action = %v, want newest auth.login.failure", first["action"])
		}
		if first["outcome"] != domain.AuditOutcomeFailure {
			t.Errorf("first item outcome = %v", first["outcome"])
		}
		if first["detail"] == nil {
			t.Error("detail is nil, want an object")
		}
	})

	t.Run("outcome filter", func(t *testing.T) {
		rec := get(t, "/api/audit?outcome=failure")
		data := decodeEnvelopeMap(t, rec)
		items := data["items"].([]any)
		if len(items) != 1 {
			t.Fatalf("items = %d, want 1", len(items))
		}
	})

	t.Run("limit and cursor", func(t *testing.T) {
		rec := get(t, "/api/audit?limit=1")
		data := decodeEnvelopeMap(t, rec)
		items := data["items"].([]any)
		if len(items) != 1 {
			t.Fatalf("items = %d, want 1", len(items))
		}
		cursor, _ := data["next_cursor"].(string)
		if cursor == "" {
			t.Fatal("next_cursor is empty")
		}
		rec = get(t, "/api/audit?limit=1&cursor="+cursor)
		page2 := decodeEnvelopeMap(t, rec)
		if len(page2["items"].([]any)) != 1 {
			t.Fatalf("page2 items = %d, want 1", len(page2["items"].([]any)))
		}
	})

	t.Run("bad filters", func(t *testing.T) {
		for _, target := range []string{
			"/api/audit?from=nonsense",
			"/api/audit?outcome=maybe",
			"/api/audit?limit=0",
			"/api/audit?limit=abc",
		} {
			rec := get(t, target)
			if rec.Code != http.StatusBadRequest {
				t.Errorf("%s status = %d, want 400", target, rec.Code)
			}
			if code := testutil.ErrorCode(t, rec); code != apperr.CodeInvalidRequest {
				t.Errorf("%s code = %d, want %d", target, code, apperr.CodeInvalidRequest)
			}
		}
	})

	t.Run("export csv", func(t *testing.T) {
		rec := get(t, "/api/audit/export.csv?action=auth.login.failure")
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
		}
		if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/csv") {
			t.Errorf("Content-Type = %q, want text/csv", ct)
		}
		if cd := rec.Header().Get("Content-Disposition"); !strings.Contains(cd, "attachment") {
			t.Errorf("Content-Disposition = %q, want attachment", cd)
		}
		records, err := csv.NewReader(strings.NewReader(rec.Body.String())).ReadAll()
		if err != nil {
			t.Fatalf("parse csv: %v body=%s", err, rec.Body.String())
		}
		if len(records) != 2 {
			t.Fatalf("csv rows = %d, want header + 1", len(records))
		}
		if len(records[0]) != 14 {
			t.Errorf("csv columns = %d, want 14", len(records[0]))
		}
		if records[1][5] != audit.ActionLoginFailure {
			t.Errorf("csv action = %q, want %q", records[1][5], audit.ActionLoginFailure)
		}
	})
}

func TestAuditEndpointsFailClosedWithoutAdminMiddleware(t *testing.T) {
	env := newAuditEnv(t)
	mux := http.NewServeMux()
	env.svc.Register(mux) // no admin middleware configured
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/audit", nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403 body=%s", rec.Code, rec.Body.String())
	}
	if code := testutil.ErrorCode(t, rec); code != apperr.CodeForbidden {
		t.Errorf("code = %d, want %d", code, apperr.CodeForbidden)
	}
}

func decodeEnvelopeMap(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	env := testutil.ReadEnvelope(t, rec)
	raw, err := json.Marshal(env.Data)
	if err != nil {
		t.Fatalf("marshal envelope data: %v", err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode envelope data: %v raw=%s", err, raw)
	}
	return out
}
