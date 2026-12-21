package credentials

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mingjiezxc/a2a-agent-hub/internal/audit"
	"github.com/mingjiezxc/a2a-agent-hub/internal/auth"
	"github.com/mingjiezxc/a2a-agent-hub/internal/db"
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
	"github.com/mingjiezxc/a2a-agent-hub/internal/secrets"
	"github.com/mingjiezxc/a2a-agent-hub/internal/testutil"
)

type fakeUsers struct {
	mu sync.Mutex
	m  map[string]domain.User
}

func newFakeUsers(users ...domain.User) *fakeUsers {
	f := &fakeUsers{m: make(map[string]domain.User, len(users))}
	for _, u := range users {
		f.m[u.ID] = u
	}
	return f
}

func (f *fakeUsers) GetUser(_ context.Context, id string) (domain.User, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	u, ok := f.m[id]
	if !ok {
		return domain.User{}, sql.ErrNoRows
	}
	return u, nil
}

type recordingAudit struct {
	mu     sync.Mutex
	events []audit.Event
}

func (r *recordingAudit) Record(_ context.Context, e audit.Event) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, e)
	return nil
}

func (r *recordingAudit) snapshot() []audit.Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]audit.Event, len(r.events))
	copy(out, r.events)
	return out
}

func newService(t *testing.T) (*Service, domain.User, *recordingAudit, *sql.DB) {
	t.Helper()
	sqlDB := testutil.NewDB(t)
	user := testutil.SeedUser(t, sqlDB, domain.RoleAdmin)
	users := newFakeUsers(user)
	rec := &recordingAudit{}
	return New(sqlDB, users, rec), user, rec, sqlDB
}

func allScopes() []string {
	return []string{domain.ScopeAgentsRead, domain.ScopeChatWrite, domain.ScopeTasksRead, domain.ScopeMCPTools}
}

func TestCreateTokenFormatAndHash(t *testing.T) {
	svc, user, rec, sqlDB := newService(t)
	ctx := context.Background()
	created, err := svc.Create(ctx, user.ID, CreateInput{
		Name:     "Claude MCP",
		Scopes:   allScopes(),
		AgentIDs: []string{"ag_b", "ag_a", "ag_a"},
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if !strings.HasPrefix(created.Token, "ahub_") {
		t.Fatalf("token prefix = %q", created.Token)
	}
	parts := strings.SplitN(created.Token, "_", 3)
	if len(parts) != 3 || parts[0] != "ahub" || len(parts[1]) != 8 || len(parts[2]) != 43 {
		t.Fatalf("token format unexpected: %q", created.Token)
	}
	if created.Prefix != "ahub_"+parts[1] {
		t.Fatalf("prefix = %q, want ahub_%s", created.Prefix, parts[1])
	}
	if len(created.Scopes) != 4 || created.Scopes[0] != domain.ScopeAgentsRead {
		t.Fatalf("scopes not normalized: %v", created.Scopes)
	}
	if len(created.AgentIDs) != 2 || created.AgentIDs[0] != "ag_a" || created.AgentIDs[1] != "ag_b" {
		t.Fatalf("agent ids not normalized: %v", created.AgentIDs)
	}

	stored, err := db.GetAPITokenByPrefix(ctx, sqlDB, created.Prefix)
	if err != nil {
		t.Fatalf("get token: %v", err)
	}
	if stored.TokenHash == created.Token || strings.Contains(stored.TokenHash, created.Token) {
		t.Fatal("plaintext token leaked into storage")
	}
	if stored.TokenHash != secrets.HashToken(created.Token) {
		t.Fatal("stored hash is not SHA-256 of the token")
	}

	events := rec.snapshot()
	if len(events) != 1 || events[0].Action != audit.ActionCredentialCreate || events[0].Outcome != domain.AuditOutcomeSuccess {
		t.Fatalf("create audit = %+v", events)
	}
}

func TestVerifyRejectsVirtualTokenPrefix(t *testing.T) {
	svc, _, _, _ := newService(t)
	token := "ahubvt_deadbeef_" + strings.Repeat("a", 43)
	if _, err := svc.Verify(context.Background(), token); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("PAT verifier accepted a virtual-token-shaped credential: %v", err)
	}
}

func TestCreateValidation(t *testing.T) {
	svc, user, _, _ := newService(t)
	ctx := context.Background()
	cases := []struct {
		name string
		in   CreateInput
	}{
		{"missing name", CreateInput{Scopes: allScopes()}},
		{"missing scopes", CreateInput{Name: "x"}},
		{"unknown scope", CreateInput{Name: "x", Scopes: []string{"admin:all"}}},
		{"bad expiry", CreateInput{Name: "x", Scopes: allScopes(), ExpiresInDays: -1}},
		{"too long expiry", CreateInput{Name: "x", Scopes: allScopes(), ExpiresInDays: 4000}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := svc.Create(ctx, user.ID, tc.in); err == nil {
				t.Fatal("expected validation error")
			}
		})
	}
}

func TestVerifyLifecycle(t *testing.T) {
	svc, user, _, _ := newService(t)
	ctx := context.Background()
	created, err := svc.Create(ctx, user.ID, CreateInput{
		Name: "MCP", Scopes: []string{domain.ScopeAgentsRead, domain.ScopeMCPTools}, AgentIDs: []string{"ag_a"},
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	p, err := svc.Verify(ctx, created.Token)
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if p.User.ID != user.ID || p.TokenID != created.ID || p.Via != "token" {
		t.Fatalf("principal = %+v", p)
	}
	if !p.HasScope(domain.ScopeAgentsRead) || p.HasScope(domain.ScopeChatWrite) {
		t.Fatalf("scopes = %v", p.Scopes)
	}
	if !p.AllowsAgent("ag_a") || p.AllowsAgent("ag_other") {
		t.Fatalf("agent allowlist = %v", p.AgentIDs)
	}

	stored, err := db.GetAPITokenByID(ctx, svc.db, created.ID)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if stored.LastUsedAt == nil {
		t.Fatal("last_used_at was not updated")
	}

	if _, err := svc.Verify(ctx, created.Token+"x"); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("tampered token err = %v, want ErrInvalidToken", err)
	}
	if _, err := svc.Verify(ctx, "ahub_deadbeef_"+strings.Repeat("a", 43)); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("unknown prefix err = %v, want ErrInvalidToken", err)
	}
	if _, err := svc.Verify(ctx, "not-a-token"); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("malformed err = %v, want ErrInvalidToken", err)
	}
}

func TestVerifyExpiryAndRevoke(t *testing.T) {
	svc, user, _, _ := newService(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)
	svc.SetClock(func() time.Time { return now })

	created, err := svc.Create(ctx, user.ID, CreateInput{Name: "short", Scopes: allScopes(), ExpiresInDays: 1})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if _, err := svc.Verify(ctx, created.Token); err != nil {
		t.Fatalf("verify before expiry: %v", err)
	}
	svc.SetClock(func() time.Time { return now.Add(48 * time.Hour) })
	if _, err := svc.Verify(ctx, created.Token); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("expired token err = %v", err)
	}

	svc.SetClock(func() time.Time { return now })
	created, err = svc.Create(ctx, user.ID, CreateInput{Name: "revoke", Scopes: allScopes()})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := svc.Revoke(ctx, user.ID, created.ID); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	if _, err := svc.Verify(ctx, created.Token); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("revoked token err = %v", err)
	}
	if err := svc.Revoke(ctx, user.ID, created.ID); err == nil {
		t.Fatal("second revoke should report not found")
	}
	if err := svc.Revoke(ctx, user.ID, "pat_missing"); err == nil {
		t.Fatal("missing revoke should fail")
	}
}

func TestRevokeOtherUserIsNotFound(t *testing.T) {
	svc, user, rec, sqlDB := newService(t)
	other := testutil.SeedUser(t, sqlDB, domain.RoleMember)
	svc = New(sqlDB, newFakeUsers(user, other), rec)
	ctx := context.Background()
	created, err := svc.Create(ctx, other.ID, CreateInput{Name: "theirs", Scopes: allScopes()})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := svc.Revoke(ctx, user.ID, created.ID); err == nil {
		t.Fatal("revoking another user's token must fail")
	}
	if _, err := svc.Verify(ctx, created.Token); err != nil {
		t.Fatalf("other user's token should stay valid: %v", err)
	}
}

func TestAuthenticateAuditsFailureAndSuccess(t *testing.T) {
	svc, user, rec, _ := newService(t)
	ctx := context.Background()
	created, err := svc.Create(ctx, user.ID, CreateInput{Name: "audit", Scopes: allScopes()})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	meta := AuthMeta{IP: "1.2.3.4", UserAgent: "test-agent", TraceID: "trace-1"}
	if _, err := svc.Authenticate(ctx, created.Token, meta); err != nil {
		t.Fatalf("authenticate: %v", err)
	}
	if _, err := svc.Authenticate(ctx, created.Token+"bad", meta); err == nil {
		t.Fatal("bad token should fail")
	}
	var success, failure bool
	for _, e := range rec.snapshot() {
		switch e.Action {
		case audit.ActionMCPAuthSuccess:
			success = success || (e.ActorUserID == user.ID && e.ActorType == "token" && e.IP == "1.2.3.4")
		case audit.ActionMCPAuthFailure:
			failure = failure || (e.Outcome == domain.AuditOutcomeFailure && e.ActorType == "anonymous")
		}
	}
	if !success || !failure {
		t.Fatalf("auth audit missing (success=%v failure=%v): %+v", success, failure, rec.snapshot())
	}
}

func TestListOwnCredentials(t *testing.T) {
	svc, user, rec, sqlDB := newService(t)
	other := testutil.SeedUser(t, sqlDB, domain.RoleMember)
	svc = New(sqlDB, newFakeUsers(user, other), rec)
	ctx := context.Background()
	if _, err := svc.Create(ctx, user.ID, CreateInput{Name: "mine", Scopes: allScopes()}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Create(ctx, other.ID, CreateInput{Name: "theirs", Scopes: allScopes()}); err != nil {
		t.Fatal(err)
	}
	views, err := svc.List(ctx, user.ID)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(views) != 1 || views[0].Name != "mine" {
		t.Fatalf("views = %+v", views)
	}
}

func TestHTTPRoutes(t *testing.T) {
	svc, user, _, _ := newService(t)
	mux := http.NewServeMux()
	svc.Register(mux)
	h := testutil.WithPrincipal(mux, testutil.Principal(user))

	rec := testutil.DoJSON(t, h, http.MethodPost, "/api/credentials", map[string]any{
		"name": "Web token", "scopes": allScopes(), "agent_ids": []string{"ag_a"}, "expires_in_days": 7,
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("create status = %d body=%s", rec.Code, rec.Body.String())
	}
	env := testutil.ReadEnvelope(t, rec)
	data, ok := env.Data.(map[string]any)
	if !ok {
		t.Fatalf("create data = %#v", env.Data)
	}
	token, _ := data["token"].(string)
	if !strings.HasPrefix(token, "ahub_") {
		t.Fatalf("token in create response = %q", token)
	}
	id, _ := data["id"].(string)

	rec = testutil.DoJSON(t, h, http.MethodGet, "/api/credentials", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list status = %d", rec.Code)
	}
	env = testutil.ReadEnvelope(t, rec)
	items, ok := env.Data.([]any)
	if !ok || len(items) != 1 {
		t.Fatalf("list data = %#v", env.Data)
	}
	item := items[0].(map[string]any)
	if strings.Contains(rec.Body.String(), token) {
		t.Fatal("list response leaked the plaintext token")
	}
	if _, exists := item["token_hash"]; exists {
		t.Fatal("list response leaked the token hash")
	}

	rec = testutil.DoJSON(t, h, http.MethodDelete, "/api/credentials/"+id, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("revoke status = %d body=%s", rec.Code, rec.Body.String())
	}
	if _, err := svc.Verify(context.Background(), token); err == nil {
		t.Fatal("revoked token still verifies")
	}

	// Token-authenticated principals may not use the browser credential API.
	tokenPrincipal := testutil.Principal(user)
	tokenPrincipal.Via = "token"
	tokenPrincipal.TokenID = id
	rec = testutil.DoJSON(t, testutil.WithPrincipal(mux, tokenPrincipal), http.MethodGet, "/api/credentials", nil, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("token principal status = %d, want 403", rec.Code)
	}

	// Unauthenticated callers get 401.
	rec = testutil.DoJSON(t, mux, http.MethodGet, "/api/credentials", nil, nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous status = %d, want 401", rec.Code)
	}
}

func TestPrincipalHelpers(t *testing.T) {
	p := auth.Principal{Scopes: []string{domain.ScopeAgentsRead}}
	if !p.HasScope(domain.ScopeAgentsRead) || p.HasScope(domain.ScopeChatWrite) {
		t.Fatal("HasScope broken")
	}
	if !p.AllowsAgent("anything") {
		t.Fatal("empty allowlist must allow all agents")
	}
}
