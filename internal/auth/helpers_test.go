package auth_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/mingjiezxc/a2a-agent-hub/internal/audit"
	"github.com/mingjiezxc/a2a-agent-hub/internal/auth"
	"github.com/mingjiezxc/a2a-agent-hub/internal/config"
	"github.com/mingjiezxc/a2a-agent-hub/internal/db"
	"github.com/mingjiezxc/a2a-agent-hub/internal/httpx"
	"github.com/mingjiezxc/a2a-agent-hub/internal/testutil"
)

type envOptions struct {
	mutate      func(*config.Config)
	provider    auth.LarkAppProvider
	mount       func(*http.ServeMux)
	serviceOpts []auth.Option
}

type testEnv struct {
	cfg     *config.Config
	db      *sql.DB
	svc     *auth.Service
	audit   *audit.Service
	mux     *http.ServeMux
	handler http.Handler
}

func newTestEnv(t *testing.T, opts envOptions) *testEnv {
	t.Helper()
	cfg := testutil.NewConfig(t)
	if opts.mutate != nil {
		opts.mutate(cfg)
	}
	sqlDB := testutil.NewDB(t)
	logger := testutil.NewLogger()
	auditSvc := audit.NewService(sqlDB, audit.WithLogger(logger))
	svcOpts := append([]auth.Option{auth.WithLogger(logger)}, opts.serviceOpts...)
	svc, err := auth.NewService(cfg, sqlDB, auditSvc, opts.provider, svcOpts...)
	if err != nil {
		t.Fatalf("new auth service: %v", err)
	}
	mux := http.NewServeMux()
	svc.Register(mux)
	auditSvc.Register(mux, auth.RequireAdmin)
	if opts.mount != nil {
		opts.mount(mux)
	}
	handler := httpx.Chain(mux, httpx.RequestID, svc.Middleware, svc.CSRFMiddleware)
	return &testEnv{cfg: cfg, db: sqlDB, svc: svc, audit: auditSvc, mux: mux, handler: handler}
}

// request sends a request through the full middleware chain.
func (e *testEnv) request(t *testing.T, method, target string, body any, cookies []*http.Cookie, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	var rdr io.Reader
	if body != nil {
		rdr = testutil.JSONBody(t, body)
	}
	req := httptest.NewRequest(method, target, rdr)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	for _, c := range cookies {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	e.handler.ServeHTTP(rec, req)
	return rec
}

func (e *testEnv) get(t *testing.T, target string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	return e.request(t, http.MethodGet, target, nil, cookies, nil)
}

func (e *testEnv) postJSON(t *testing.T, target string, body any, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	return e.request(t, http.MethodPost, target, body, cookies, nil)
}

// devLogin logs in through the dev endpoint and returns the session and CSRF
// cookies plus the decoded /api/me payload.
func (e *testEnv) devLogin(t *testing.T, name string) (*http.Cookie, *http.Cookie, meData) {
	t.Helper()
	rec := e.postJSON(t, "/api/auth/dev-login", map[string]string{"name": name})
	if rec.Code != http.StatusOK {
		t.Fatalf("dev-login status = %d body=%s", rec.Code, rec.Body.String())
	}
	sessionCookie := findCookie(t, rec, auth.SessionCookieName)
	csrfCookie := findCookie(t, rec, auth.CSRFCookieName)
	return sessionCookie, csrfCookie, decodeMe(t, rec)
}

func findCookie(t *testing.T, rec *httptest.ResponseRecorder, name string) *http.Cookie {
	t.Helper()
	for _, c := range rec.Result().Cookies() {
		if c.Name == name {
			return c
		}
	}
	return nil
}

func mustCookie(t *testing.T, rec *httptest.ResponseRecorder, name string) *http.Cookie {
	t.Helper()
	c := findCookie(t, rec, name)
	if c == nil {
		t.Fatalf("response has no %s cookie; cookies=%v", name, rec.Result().Cookies())
	}
	return c
}

type meData struct {
	User struct {
		ID        string `json:"id"`
		OpenID    string `json:"open_id"`
		Name      string `json:"name"`
		AvatarURL string `json:"avatar_url"`
		Email     string `json:"email"`
		Role      string `json:"role"`
	} `json:"user"`
	CSRFToken string `json:"csrf_token"`
	Features  struct {
		DevLogin     bool `json:"dev_login"`
		OAuthEnabled bool `json:"oauth_enabled"`
	} `json:"features"`
	Version string `json:"version"`
}

func decodeMe(t *testing.T, rec *httptest.ResponseRecorder) meData {
	t.Helper()
	env := testutil.ReadEnvelope(t, rec)
	raw, err := json.Marshal(env.Data)
	if err != nil {
		t.Fatalf("marshal me data: %v", err)
	}
	var out meData
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode me data: %v raw=%s", err, raw)
	}
	return out
}

func decodeDataMap(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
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

func listAuditRows(t *testing.T, sqlDB *sql.DB, action string) []db.AuditRow {
	t.Helper()
	rows, err := db.ListAuditLogs(context.Background(), sqlDB, db.AuditQuery{Action: action, Limit: 100})
	if err != nil {
		t.Fatalf("list audit rows: %v", err)
	}
	return rows
}

func countAudit(t *testing.T, sqlDB *sql.DB, action, outcome string) int {
	t.Helper()
	var n int
	var err error
	if outcome == "" {
		err = sqlDB.QueryRowContext(context.Background(),
			`SELECT COUNT(*) FROM audit_logs WHERE action = ?`, action).Scan(&n)
	} else {
		err = sqlDB.QueryRowContext(context.Background(),
			`SELECT COUNT(*) FROM audit_logs WHERE action = ? AND outcome = ?`, action, outcome).Scan(&n)
	}
	if err != nil {
		t.Fatalf("count audit rows: %v", err)
	}
	return n
}

func countTable(t *testing.T, sqlDB *sql.DB, query string, args ...any) int {
	t.Helper()
	var n int
	if err := sqlDB.QueryRowContext(context.Background(), query, args...).Scan(&n); err != nil {
		t.Fatalf("count rows (%s): %v", query, err)
	}
	return n
}

func redirectLocation(rec *httptest.ResponseRecorder) *url.URL {
	loc, err := url.Parse(rec.Header().Get("Location"))
	if err != nil {
		return nil
	}
	return loc
}
