package auth_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/mingjiezxc/a2a-agent-hub/internal/apperr"
	"github.com/mingjiezxc/a2a-agent-hub/internal/audit"
	"github.com/mingjiezxc/a2a-agent-hub/internal/auth"
	"github.com/mingjiezxc/a2a-agent-hub/internal/config"
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
	"github.com/mingjiezxc/a2a-agent-hub/internal/httpx"
	"github.com/mingjiezxc/a2a-agent-hub/internal/testutil"
)

// Compile-time checks that auth.Service keeps satisfying the narrow provider
// interfaces declared by other services (the Lark bot user provider wired
// through internal/wiring and internal/credentials UserProvider).
var (
	_ interface {
		UpsertBotUser(ctx context.Context, openID, unionID, userID, name string) (domain.User, error)
	} = (*auth.Service)(nil)
	_ interface {
		GetUser(ctx context.Context, id string) (domain.User, error)
	} = (*auth.Service)(nil)
)

func TestDevLoginCreatesAdminAndMe(t *testing.T) {
	env := newTestEnv(t, envOptions{})

	rec := env.postJSON(t, "/api/auth/dev-login", map[string]string{"name": "alice"})
	if rec.Code != http.StatusOK {
		t.Fatalf("dev-login status = %d body=%s", rec.Code, rec.Body.String())
	}
	sessionCookie := mustCookie(t, rec, auth.SessionCookieName)
	if !sessionCookie.HttpOnly {
		t.Error("a2a_session cookie must be HttpOnly")
	}
	if sessionCookie.SameSite != http.SameSiteLaxMode {
		t.Errorf("a2a_session SameSite = %v, want Lax", sessionCookie.SameSite)
	}
	csrfCookie := mustCookie(t, rec, auth.CSRFCookieName)
	if csrfCookie.HttpOnly {
		t.Error("a2a_csrf cookie must be readable by JS")
	}
	if csrfCookie.Value == "" {
		t.Error("a2a_csrf cookie is empty")
	}
	me := decodeMe(t, rec)
	if me.User.Role != domain.RoleAdmin {
		t.Errorf("dev user role = %q, want admin", me.User.Role)
	}
	if me.User.OpenID != "dev:alice" {
		t.Errorf("dev user open_id = %q, want dev:alice", me.User.OpenID)
	}
	if me.CSRFToken != csrfCookie.Value {
		t.Errorf("csrf_token = %q, want cookie value %q", me.CSRFToken, csrfCookie.Value)
	}
	if !me.Features.DevLogin {
		t.Error("features.dev_login = false, want true")
	}
	if me.Features.OAuthEnabled {
		t.Error("features.oauth_enabled = true without a Lark provider")
	}
	if me.Version != "test" {
		t.Errorf("version = %q, want test", me.Version)
	}

	meRec := env.get(t, "/api/me", sessionCookie, csrfCookie)
	if meRec.Code != http.StatusOK {
		t.Fatalf("/api/me status = %d body=%s", meRec.Code, meRec.Body.String())
	}
	me2 := decodeMe(t, meRec)
	if me2.User.ID != me.User.ID {
		t.Errorf("me user id = %q, want %q", me2.User.ID, me.User.ID)
	}
	if me2.CSRFToken != csrfCookie.Value {
		t.Errorf("second csrf_token = %q, want %q", me2.CSRFToken, csrfCookie.Value)
	}

	if n := countAudit(t, env.db, audit.ActionLoginSuccess, domain.AuditOutcomeSuccess); n != 1 {
		t.Errorf("auth.login.success audit rows = %d, want 1", n)
	}

	// The audit endpoints are admin-only and should be reachable with the dev
	// admin session.
	auditRec := env.get(t, "/api/audit?action=auth.login.success", sessionCookie)
	if auditRec.Code != http.StatusOK {
		t.Fatalf("/api/audit status = %d body=%s", auditRec.Code, auditRec.Body.String())
	}
	data := decodeDataMap(t, auditRec)
	items, ok := data["items"].([]any)
	if !ok || len(items) != 1 {
		t.Fatalf("audit items = %#v, want one item", data["items"])
	}
}

func TestMeUnauthenticated(t *testing.T) {
	env := newTestEnv(t, envOptions{})
	rec := env.get(t, "/api/me")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
	if code := testutil.ErrorCode(t, rec); code != apperr.CodeUnauthorized {
		t.Fatalf("code = %d, want %d", code, apperr.CodeUnauthorized)
	}
}

func TestDevLoginDisabled(t *testing.T) {
	env := newTestEnv(t, envOptions{mutate: func(cfg *config.Config) { cfg.DevLogin = false }})
	rec := env.postJSON(t, "/api/auth/dev-login", map[string]string{"name": "eve"})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403 body=%s", rec.Code, rec.Body.String())
	}
	if code := testutil.ErrorCode(t, rec); code != apperr.CodeForbidden {
		t.Fatalf("code = %d, want %d", code, apperr.CodeForbidden)
	}
}

func TestCSRFProtectionAndExemptions(t *testing.T) {
	env := newTestEnv(t, envOptions{
		mount: func(mux *http.ServeMux) {
			mux.HandleFunc("POST /api/echo", func(w http.ResponseWriter, r *http.Request) {
				p, ok := auth.PrincipalFrom(r.Context())
				if !ok {
					httpx.WriteError(w, r, apperr.Unauthorized("no principal"))
					return
				}
				httpx.WriteJSON(w, http.StatusOK, map[string]string{"user_id": p.User.ID}, "ok", httpx.TraceID(r.Context()))
			})
			mux.HandleFunc("POST /mcp", func(w http.ResponseWriter, r *http.Request) {
				httpx.WriteJSON(w, http.StatusOK, map[string]string{"ok": "mcp"}, "ok", httpx.TraceID(r.Context()))
			})
			mux.HandleFunc("POST /api/agents", func(w http.ResponseWriter, r *http.Request) {
				httpx.WriteJSON(w, http.StatusOK, map[string]string{"ok": "agents"}, "ok", httpx.TraceID(r.Context()))
			})
			mux.HandleFunc("POST /api/lark/events/{appID}", func(w http.ResponseWriter, r *http.Request) {
				httpx.WriteJSON(w, http.StatusOK, map[string]string{"ok": "webhook"}, "ok", httpx.TraceID(r.Context()))
			})
		},
	})
	sessionCookie, csrfCookie, me := env.devLogin(t, "alice")

	t.Run("missing header", func(t *testing.T) {
		rec := env.request(t, http.MethodPost, "/api/echo", map[string]string{"x": "y"}, []*http.Cookie{sessionCookie}, nil)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403 body=%s", rec.Code, rec.Body.String())
		}
		if code := testutil.ErrorCode(t, rec); code != apperr.CodeForbidden {
			t.Fatalf("code = %d, want %d", code, apperr.CodeForbidden)
		}
	})

	t.Run("wrong header", func(t *testing.T) {
		rec := env.request(t, http.MethodPost, "/api/echo", map[string]string{"x": "y"},
			[]*http.Cookie{sessionCookie, csrfCookie}, map[string]string{"X-CSRF-Token": "not-the-token"})
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403 body=%s", rec.Code, rec.Body.String())
		}
	})

	t.Run("cookie equals header", func(t *testing.T) {
		rec := env.request(t, http.MethodPost, "/api/echo", map[string]string{"x": "y"},
			[]*http.Cookie{sessionCookie, csrfCookie}, map[string]string{"X-CSRF-Token": csrfCookie.Value})
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 body=%s", rec.Code, rec.Body.String())
		}
		data := decodeDataMap(t, rec)
		if data["user_id"] != me.User.ID {
			t.Errorf("user_id = %v, want %s", data["user_id"], me.User.ID)
		}
	})

	t.Run("safe method needs no csrf", func(t *testing.T) {
		rec := env.get(t, "/api/me", sessionCookie, csrfCookie)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 body=%s", rec.Code, rec.Body.String())
		}
	})

	t.Run("agents api requires csrf", func(t *testing.T) {
		rec := env.request(t, http.MethodPost, "/api/agents", map[string]string{"url": "https://agent.example.com"},
			[]*http.Cookie{sessionCookie}, nil)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403 body=%s", rec.Code, rec.Body.String())
		}
		if code := testutil.ErrorCode(t, rec); code != apperr.CodeForbidden {
			t.Fatalf("code = %d, want %d", code, apperr.CodeForbidden)
		}
		rec = env.request(t, http.MethodPost, "/api/agents", map[string]string{"url": "https://agent.example.com"},
			[]*http.Cookie{sessionCookie, csrfCookie}, map[string]string{"X-CSRF-Token": csrfCookie.Value})
		if rec.Code != http.StatusOK {
			t.Fatalf("status with csrf = %d, want 200 body=%s", rec.Code, rec.Body.String())
		}
	})

	t.Run("lark webhook is exempt", func(t *testing.T) {
		// POST /api/lark/events/{appID} is authenticated by the Lark signature,
		// not by cookies, so it must bypass CSRF.
		rec := env.request(t, http.MethodPost, "/api/lark/events/cli_test", map[string]string{"type": "event_callback"}, nil, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 body=%s", rec.Code, rec.Body.String())
		}
	})

	t.Run("mcp is exempt", func(t *testing.T) {
		rec := env.request(t, http.MethodPost, "/mcp", map[string]string{"jsonrpc": "2.0"},
			[]*http.Cookie{sessionCookie}, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 body=%s", rec.Code, rec.Body.String())
		}
	})

	t.Run("api auth is exempt", func(t *testing.T) {
		// dev-login is a POST /api/auth/* and must not require CSRF.
		rec := env.postJSON(t, "/api/auth/dev-login", map[string]string{"name": "bob"})
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 body=%s", rec.Code, rec.Body.String())
		}
	})

	t.Run("logout without csrf revokes session", func(t *testing.T) {
		rec := env.postJSON(t, "/api/auth/logout", nil, sessionCookie)
		if rec.Code != http.StatusOK {
			t.Fatalf("logout status = %d body=%s", rec.Code, rec.Body.String())
		}
		meRec := env.get(t, "/api/me", sessionCookie)
		if meRec.Code != http.StatusUnauthorized {
			t.Fatalf("post-logout /api/me status = %d, want 401", meRec.Code)
		}
		if n := countAudit(t, env.db, audit.ActionLogout, domain.AuditOutcomeSuccess); n != 1 {
			t.Errorf("auth.logout audit rows = %d, want 1", n)
		}
	})
}

func TestRevokedSessionRejected(t *testing.T) {
	env := newTestEnv(t, envOptions{})
	sessionCookie, _, _ := env.devLogin(t, "alice")
	if err := env.svc.RevokeSessionByToken(context.Background(), sessionCookie.Value); err != nil {
		t.Fatalf("revoke session: %v", err)
	}
	rec := env.get(t, "/api/me", sessionCookie)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401 body=%s", rec.Code, rec.Body.String())
	}
}

func TestSafeReturnTo(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"", "/"},
		{"/agents", "/agents"},
		{"/agents?tab=1", "/agents?tab=1"},
		{"https://evil.example.com/x", "/"},
		{"//evil.example.com/x", "/"},
		{"/\\evil.example.com", "/"},
		{"javascript:alert(1)", "/"},
		{"agents", "/"},
		{"/ok/../still-ok", "/ok/../still-ok"},
		{"/" + string(make([]byte, 600)), "/"},
	}
	for _, tc := range cases {
		if got := auth.SafeReturnTo(tc.in); got != tc.want {
			t.Errorf("SafeReturnTo(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestBotUserNeverAutoAdmin(t *testing.T) {
	env := newTestEnv(t, envOptions{mutate: func(cfg *config.Config) {
		cfg.AdminOpenIDs = []string{"ou_bot"}
	}})
	user, err := env.svc.UpsertBotUser(context.Background(), "ou_bot", "", "", "Bot User")
	if err != nil {
		t.Fatalf("upsert bot user: %v", err)
	}
	if user.Role != domain.RoleMember {
		t.Errorf("bot user role = %q, want member", user.Role)
	}
	if user.Source != auth.SourceLarkBot {
		t.Errorf("bot user source = %q, want %s", user.Source, auth.SourceLarkBot)
	}
	if n := countTable(t, env.db, `SELECT COUNT(*) FROM users WHERE role = 'admin'`); n != 0 {
		t.Errorf("admin users = %d, want 0", n)
	}

	// The admin allowlist is ignored for bot provisioning, but the same person
	// logging in through OAuth is allowlisted and becomes admin.
	refreshed, granted, err := env.svc.UpsertOAuthUser(context.Background(), auth.LarkUser{
		OpenID: "ou_bot", Name: "Bot User", Email: "bot@example.com",
	})
	if err != nil {
		t.Fatalf("upsert oauth user: %v", err)
	}
	if !granted || refreshed.Role != domain.RoleAdmin {
		t.Fatalf("oauth login role = %q granted=%v, want allowlisted admin", refreshed.Role, granted)
	}
	if refreshed.ID != user.ID {
		t.Errorf("user id changed on OAuth login: %q -> %q", user.ID, refreshed.ID)
	}
}

func TestAuthConfigIsPublic(t *testing.T) {
	env := newTestEnv(t, envOptions{mutate: func(cfg *config.Config) { cfg.DevLogin = true }})
	rec := env.get(t, "/api/auth/config")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	var body struct {
		Data struct {
			DevLogin     bool   `json:"dev_login"`
			OAuthEnabled bool   `json:"oauth_enabled"`
			Version      string `json:"version"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if !body.Data.DevLogin || body.Data.OAuthEnabled || body.Data.Version != "test" {
		t.Fatalf("config = %+v", body.Data)
	}
}
