// Package testutil provides shared fixtures for Go tests.
package testutil

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mingjiezxc/a2a-agent-hub/internal/apperr"
	"github.com/mingjiezxc/a2a-agent-hub/internal/auth"
	"github.com/mingjiezxc/a2a-agent-hub/internal/config"
	"github.com/mingjiezxc/a2a-agent-hub/internal/db"
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
	"github.com/mingjiezxc/a2a-agent-hub/internal/httpx"
)

// KeyB64 is a valid 32-byte base64 key for tests (all zero bytes).
const KeyB64 = "MDAwMDAwMDAwMDAwMDAwMDAwMDAwMDAwMDAwMDAwMDA="

func NewConfig(t *testing.T) *config.Config {
	t.Helper()
	key, err := base64.StdEncoding.DecodeString(KeyB64)
	if err != nil {
		t.Fatal(err)
	}
	return &config.Config{
		Env:                  "test",
		Addr:                 "127.0.0.1:0",
		PublicBaseURL:        "http://127.0.0.1:8788",
		DBPath:               filepath.Join(t.TempDir(), "test.db"),
		LogLevel:             "error",
		DevLogin:             true,
		EncryptionKey:        key,
		LarkBrand:            "feishu",
		LarkOpenBaseURL:      "https://open.feishu.cn",
		LarkAccountsBaseURL:  "https://accounts.feishu.cn",
		LarkOAuthScopes:      []string{"contact:user.base:readonly"},
		A2AAllowPrivate:      true,
		A2ACardTimeout:       5 * time.Second,
		A2ATurnTimeout:       30 * time.Second,
		MCPAllowPrivate:      true,
		MCPToolTimeout:       10 * time.Second,
		MCPPublicURL:         "http://127.0.0.1:8788/mcp",
		OTELServiceName:      "a2a-agent-hub-test",
		OTELMetricUserLabels: true,
		Version:              "test",
	}
}

func NewLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// NewDB opens the PostgreSQL test database and gives the test a private schema.
//
// TEST_DATABASE_URL is required: decrypt .deploy/pg_test_dsn.genc with genc and
// export it (never echo the DSN). The pool keeps a single connection so the
// SET search_path persists, runs the PostgreSQL migrations in the new schema,
// and drops the schema on cleanup.
func NewDB(t *testing.T) *sql.DB {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("TEST_DATABASE_URL"))
	if dsn == "" {
		t.Fatal("TEST_DATABASE_URL is required for tests: decrypt .deploy/pg_test_dsn.genc with genc and export it")
	}
	sqlDB, err := db.Open(dsn)
	if err != nil {
		t.Fatalf("open test postgres: %v", err)
	}
	sqlDB.SetMaxOpenConns(1)
	sqlDB.SetMaxIdleConns(1)

	ctx := context.Background()
	schema := `"` + strings.ReplaceAll(domain.NewID("s"), "-", "") + `"`
	if _, err := sqlDB.ExecContext(ctx, `CREATE SCHEMA IF NOT EXISTS `+schema); err != nil {
		_ = sqlDB.Close()
		t.Fatalf("create test schema: %v", err)
	}
	if _, err := sqlDB.ExecContext(ctx, `SET search_path TO `+schema+`, public`); err != nil {
		_ = sqlDB.Close()
		t.Fatalf("set test search_path: %v", err)
	}
	if err := db.Migrate(ctx, sqlDB); err != nil {
		_, _ = sqlDB.ExecContext(context.Background(), `DROP SCHEMA IF EXISTS `+schema+` CASCADE`)
		_ = sqlDB.Close()
		t.Fatalf("migrate test schema: %v", err)
	}
	t.Cleanup(func() {
		_, _ = sqlDB.ExecContext(context.Background(), `DROP SCHEMA IF EXISTS `+schema+` CASCADE`)
		_ = sqlDB.Close()
	})
	return sqlDB
}

func SeedUser(t *testing.T, sqlDB *sql.DB, role string) domain.User {
	t.Helper()
	now := domain.Now()
	u := domain.User{
		ID:         domain.NewID("u"),
		LarkOpenID: "ou_" + domain.NewID("test"),
		Name:       "Test User",
		Role:       role,
		Source:     domain.SourceDev,
		Status:     "active",
		CreatedAt:  now,
	}
	_, err := sqlDB.ExecContext(context.Background(), `INSERT INTO users
		(id, lark_open_id, name, role, source, status, created_at)
		VALUES (?,?,?,?,?,?,?)`, u.ID, u.LarkOpenID, u.Name, u.Role, u.Source, u.Status, domain.MS(now))
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func SeedAgent(t *testing.T, sqlDB *sql.DB, name string) domain.Agent {
	t.Helper()
	now := domain.Now()
	a := domain.Agent{
		ID:        domain.NewID("ag"),
		Name:      name,
		URL:       "https://agent.example.com/" + domain.NewID("x"),
		Status:    domain.AgentStatusUnknown,
		AuthType:  domain.AuthTypeNone,
		CreatedAt: now,
		UpdatedAt: now,
	}
	_, err := sqlDB.ExecContext(context.Background(), `INSERT INTO agents
		(id, name, url, status, auth_type, created_at, updated_at)
		VALUES (?,?,?,?,?,?,?)`, a.ID, a.Name, a.URL, a.Status, a.AuthType, domain.MS(now), domain.MS(now))
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func Principal(u domain.User) auth.Principal {
	return auth.Principal{User: u, Via: "session", Scopes: []string{
		domain.ScopeAgentsRead, domain.ScopeChatWrite, domain.ScopeTasksRead, domain.ScopeMCPTools,
	}}
}

func WithPrincipal(h http.Handler, p auth.Principal) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.ServeHTTP(w, r.WithContext(auth.WithPrincipal(r.Context(), p)))
	})
}

func JSONBody(t *testing.T, v any) *bytes.Reader {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return bytes.NewReader(b)
}

func DoJSON(t *testing.T, h http.Handler, method, target string, body any, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	var rdr io.Reader
	if body != nil {
		rdr = JSONBody(t, body)
	}
	req := httptest.NewRequest(method, target, rdr)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// ReadEnvelope decodes the standard JSON envelope.
func ReadEnvelope(t *testing.T, rec *httptest.ResponseRecorder) httpx.Envelope {
	t.Helper()
	var env httpx.Envelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode envelope: %v body=%s", err, rec.Body.String())
	}
	return env
}

func ErrorCode(t *testing.T, rec *httptest.ResponseRecorder) apperr.Code {
	t.Helper()
	env := ReadEnvelope(t, rec)
	return apperr.Code(env.Code)
}
