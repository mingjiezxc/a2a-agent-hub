package auth_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mingjiezxc/a2a-agent-hub/internal/apperr"
	"github.com/mingjiezxc/a2a-agent-hub/internal/audit"
	"github.com/mingjiezxc/a2a-agent-hub/internal/auth"
	"github.com/mingjiezxc/a2a-agent-hub/internal/config"
	"github.com/mingjiezxc/a2a-agent-hub/internal/db"
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
	"github.com/mingjiezxc/a2a-agent-hub/internal/testutil"
)

// fakeLark implements the two Lark endpoints the OAuth flow calls.
type fakeLark struct {
	t   *testing.T
	srv *httptest.Server

	mu           sync.Mutex
	tokenStatus  int
	tokenCode    int
	tokenMsg     string
	accessToken  string
	userStatus   int
	userCode     int
	openID       string
	unionID      string
	userID       string
	name         string
	email        string
	tenantKey    string
	avatarURL    string
	tokenForm    url.Values
	userAuth     string
	userInfoHits int
}

func newFakeLark(t *testing.T) *fakeLark {
	t.Helper()
	f := &fakeLark{
		t:           t,
		accessToken: "u-token-abc",
		openID:      "ou_alice",
		unionID:     "un_alice",
		userID:      "on_alice",
		name:        "Alice",
		email:       "alice@example.com",
		tenantKey:   "tk_1",
		avatarURL:   "https://example.com/alice.png",
	}
	f.srv = httptest.NewServer(http.HandlerFunc(f.handle))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeLark) apply(cfg *config.Config) {
	cfg.LarkAccountsBaseURL = f.srv.URL
	cfg.LarkOpenBaseURL = f.srv.URL
}

func (f *fakeLark) setProfile(openID, name, email, tenantKey string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.openID = openID
	f.unionID = derivedLarkID("un", openID)
	f.userID = derivedLarkID("on", openID)
	f.name = name
	f.email = email
	f.tenantKey = tenantKey
}

// setIdentity overrides the raw Lark ids without touching the profile, which
// lets tests model the same person logging in through another app (same
// union_id, different open_id).
func (f *fakeLark) setIdentity(openID, unionID, userID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.openID = openID
	f.unionID = unionID
	f.userID = userID
}

// derivedLarkID builds a deterministic union_id/user_id from an open_id so two
// profiles in one test are two different people.
func derivedLarkID(prefix, openID string) string {
	suffix := strings.TrimPrefix(strings.TrimSpace(openID), "ou_")
	if suffix == "" {
		return ""
	}
	return prefix + "_" + suffix
}

func (f *fakeLark) capturedTokenForm() url.Values {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.tokenForm.Clone()
}

func (f *fakeLark) capturedUserAuthHeader() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.userAuth
}

func (f *fakeLark) handle(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/open-apis/authen/v2/oauth/token":
		if err := r.ParseForm(); err != nil {
			writeLarkJSON(w, http.StatusBadRequest, map[string]any{"error": "bad_form"})
			return
		}
		f.mu.Lock()
		f.tokenForm = r.PostForm.Clone()
		status, code, msg, token := f.tokenStatus, f.tokenCode, f.tokenMsg, f.accessToken
		f.mu.Unlock()
		if status != 0 {
			writeLarkJSON(w, status, map[string]any{"code": code, "msg": msg})
			return
		}
		if code != 0 {
			writeLarkJSON(w, http.StatusOK, map[string]any{"code": code, "msg": msg})
			return
		}
		writeLarkJSON(w, http.StatusOK, map[string]any{
			"code":         0,
			"access_token": token,
			"token_type":   "Bearer",
			"expires_in":   7200,
		})
	case "/open-apis/authen/v1/user_info":
		f.mu.Lock()
		f.userAuth = r.Header.Get("Authorization")
		f.userInfoHits++
		status, code, openID := f.userStatus, f.userCode, f.openID
		name, email, tenantKey := f.name, f.email, f.tenantKey
		unionID, userID, avatarURL := f.unionID, f.userID, f.avatarURL
		f.mu.Unlock()
		if status != 0 {
			writeLarkJSON(w, status, map[string]any{"code": code, "msg": "upstream failed"})
			return
		}
		if code != 0 {
			writeLarkJSON(w, http.StatusOK, map[string]any{"code": code, "msg": "user info rejected"})
			return
		}
		writeLarkJSON(w, http.StatusOK, map[string]any{
			"code": 0,
			"msg":  "success",
			"data": map[string]any{
				"open_id":    openID,
				"union_id":   unionID,
				"user_id":    userID,
				"name":       name,
				"email":      email,
				"tenant_key": tenantKey,
				"avatar_url": avatarURL,
			},
		})
	default:
		http.NotFound(w, r)
	}
}

func writeLarkJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func testProvider() auth.LarkAppProvider {
	return auth.StaticLarkAppProvider{App: &auth.LarkApp{
		ID:          "la_test",
		AppID:       "cli_test",
		AppSecret:   "test-secret",
		Brand:       "feishu",
		UseForLogin: true,
	}}
}

func (e *testEnv) startOAuth(t *testing.T, returnTo string) (*httptest.ResponseRecorder, string, *http.Cookie) {
	t.Helper()
	target := "/api/auth/lark/start"
	if returnTo != "" {
		target += "?return_to=" + url.QueryEscape(returnTo)
	}
	rec := e.get(t, target)
	if rec.Code != http.StatusFound {
		t.Fatalf("oauth start status = %d, want 302 body=%s", rec.Code, rec.Body.String())
	}
	loc := redirectLocation(rec)
	if loc == nil {
		t.Fatalf("oauth start has no Location header")
	}
	state := loc.Query().Get("state")
	if state == "" {
		t.Fatalf("oauth start redirect has no state: %s", loc.String())
	}
	stateCookie := mustCookie(t, rec, auth.OAuthStateCookieName)
	if stateCookie.Value != state {
		t.Fatalf("state cookie %q != redirect state %q", stateCookie.Value, state)
	}
	return rec, state, stateCookie
}

func (e *testEnv) oauthCallback(t *testing.T, code, state string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	target := "/api/auth/lark/callback?code=" + url.QueryEscape(code) + "&state=" + url.QueryEscape(state)
	return e.request(t, http.MethodGet, target, nil, cookies, nil)
}

func newOAuthEnv(t *testing.T, fake *fakeLark, opts ...auth.Option) *testEnv {
	t.Helper()
	return newTestEnv(t, envOptions{
		mutate:      fake.apply,
		provider:    testProvider(),
		serviceOpts: opts,
	})
}

func TestOAuthLoginBootstrapAdmin(t *testing.T) {
	fake := newFakeLark(t)
	env := newOAuthEnv(t, fake)

	startRec, state, stateCookie := env.startOAuth(t, "/agents")
	loc := redirectLocation(startRec)
	if !strings.HasPrefix(loc.String(), fake.srv.URL+"/open-apis/authen/v1/authorize?") {
		t.Fatalf("authorize URL = %s, want prefix %s", loc.String(), fake.srv.URL+"/open-apis/authen/v1/authorize?")
	}
	q := loc.Query()
	if q.Get("client_id") != "cli_test" {
		t.Errorf("authorize client_id = %q, want cli_test", q.Get("client_id"))
	}
	if q.Get("app_id") != "" {
		t.Errorf("authorize app_id = %q, want it absent (v3 uses client_id)", q.Get("app_id"))
	}
	if q.Get("redirect_uri") != env.cfg.LarkRedirectURL() {
		t.Errorf("authorize redirect_uri = %q, want %q", q.Get("redirect_uri"), env.cfg.LarkRedirectURL())
	}
	if q.Get("state") != state {
		t.Errorf("authorize state = %q, want %q", q.Get("state"), state)
	}

	rec := env.oauthCallback(t, "auth-code-1", state, stateCookie)
	if rec.Code != http.StatusFound {
		t.Fatalf("callback status = %d, want 302 body=%s", rec.Code, rec.Body.String())
	}
	if got := redirectLocation(rec).Path; got != "/agents" {
		t.Fatalf("callback redirect = %q, want /agents", got)
	}
	sessionCookie := mustCookie(t, rec, auth.SessionCookieName)
	if !sessionCookie.HttpOnly {
		t.Error("session cookie not HttpOnly")
	}
	csrfCookie := mustCookie(t, rec, auth.CSRFCookieName)
	if csrfCookie.Value == "" {
		t.Error("csrf cookie is empty")
	}

	// Token exchange was form-encoded with the documented v3 parameters.
	form := fake.capturedTokenForm()
	wantForm := map[string]string{
		"grant_type":    "authorization_code",
		"client_id":     "cli_test",
		"client_secret": "test-secret",
		"code":          "auth-code-1",
		"redirect_uri":  env.cfg.LarkRedirectURL(),
	}
	for k, want := range wantForm {
		if got := form.Get(k); got != want {
			t.Errorf("token form %s = %q, want %q", k, got, want)
		}
	}
	if got := fake.capturedUserAuthHeader(); got != "Bearer u-token-abc" {
		t.Errorf("user info Authorization = %q, want Bearer u-token-abc", got)
	}

	user, err := db.GetUserByOpenID(context.Background(), env.db, "ou_alice")
	if err != nil {
		t.Fatalf("get oauth user: %v", err)
	}
	if user.Role != domain.RoleAdmin {
		t.Errorf("first oauth user role = %q, want admin", user.Role)
	}
	if user.Source != auth.SourceLarkOAuth {
		t.Errorf("first oauth user source = %q, want %s", user.Source, auth.SourceLarkOAuth)
	}
	if user.Email != "alice@example.com" || user.Name != "Alice" || user.TenantKey != "tk_1" {
		t.Errorf("unexpected user profile: %+v", user)
	}

	meRec := env.get(t, "/api/me", sessionCookie)
	if meRec.Code != http.StatusOK {
		t.Fatalf("/api/me status = %d body=%s", meRec.Code, meRec.Body.String())
	}
	me := decodeMe(t, meRec)
	if me.User.Role != domain.RoleAdmin {
		t.Errorf("/api/me role = %q, want admin", me.User.Role)
	}
	if me.User.OpenID != "ou_alice" {
		t.Errorf("/api/me open_id = %q, want ou_alice", me.User.OpenID)
	}

	if n := countAudit(t, env.db, audit.ActionLoginSuccess, domain.AuditOutcomeSuccess); n != 1 {
		t.Errorf("auth.login.success rows = %d, want 1", n)
	}
	if n := countAudit(t, env.db, audit.ActionAdminBootstrap, domain.AuditOutcomeSuccess); n != 1 {
		t.Errorf("auth.admin.bootstrap rows = %d, want 1", n)
	}
	if n := countTable(t, env.db, `SELECT COUNT(*) FROM oauth_states WHERE consumed_at IS NOT NULL`); n != 1 {
		t.Errorf("consumed oauth states = %d, want 1", n)
	}
}

func TestOAuthStateMismatchAndReplay(t *testing.T) {
	fake := newFakeLark(t)
	env := newOAuthEnv(t, fake)
	_, state, stateCookie := env.startOAuth(t, "")

	// Missing state cookie.
	rec := env.oauthCallback(t, "code", state)
	if got := redirectLocation(rec).String(); got != "/login?error=state_mismatch" {
		t.Fatalf("missing cookie redirect = %q", got)
	}
	// Cookie does not match the query state.
	rec = env.oauthCallback(t, "code", "not-the-state", stateCookie)
	if got := redirectLocation(rec).String(); got != "/login?error=state_mismatch" {
		t.Fatalf("state mismatch redirect = %q", got)
	}
	if n := countTable(t, env.db, `SELECT COUNT(*) FROM sessions`); n != 0 {
		t.Fatalf("sessions after failed states = %d, want 0", n)
	}

	// First successful exchange consumes the state.
	rec = env.oauthCallback(t, "code", state, stateCookie)
	if rec.Code != http.StatusFound || redirectLocation(rec).Path != "/" {
		t.Fatalf("first callback = %d %q, want 302 /", rec.Code, redirectLocation(rec))
	}
	if n := countTable(t, env.db, `SELECT COUNT(*) FROM sessions`); n != 1 {
		t.Fatalf("sessions after success = %d, want 1", n)
	}

	// Replaying the same callback must not create another session.
	rec = env.oauthCallback(t, "code", state, stateCookie)
	if got := redirectLocation(rec).String(); got != "/login?error=state_mismatch" {
		t.Fatalf("replay redirect = %q, want state_mismatch", got)
	}
	if n := countTable(t, env.db, `SELECT COUNT(*) FROM sessions`); n != 1 {
		t.Fatalf("sessions after replay = %d, want 1", n)
	}
	if n := countAudit(t, env.db, audit.ActionLoginFailure, domain.AuditOutcomeFailure); n != 3 {
		t.Errorf("auth.login.failure rows = %d, want 3", n)
	}
	if n := countTable(t, env.db, `SELECT COUNT(*) FROM users`); n != 1 {
		t.Errorf("users = %d, want 1", n)
	}
}

func TestOAuthStateExpired(t *testing.T) {
	current := time.Now().UTC()
	fake := newFakeLark(t)
	env := newOAuthEnv(t, fake, auth.WithClock(func() time.Time { return current }))
	_, state, stateCookie := env.startOAuth(t, "")

	current = current.Add(11 * time.Minute)
	rec := env.oauthCallback(t, "code", state, stateCookie)
	if got := redirectLocation(rec).String(); got != "/login?error=state_mismatch" {
		t.Fatalf("expired state redirect = %q", got)
	}
	if n := countTable(t, env.db, `SELECT COUNT(*) FROM sessions`); n != 0 {
		t.Errorf("sessions = %d, want 0", n)
	}
}

func TestOAuthTokenExchangeFailures(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*fakeLark)
	}{
		{"lark error code", func(f *fakeLark) { f.tokenCode = 20001; f.tokenMsg = "invalid code" }},
		{"http 500", func(f *fakeLark) { f.tokenStatus = http.StatusInternalServerError }},
		{"missing token", func(f *fakeLark) { f.accessToken = "" }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			fake := newFakeLark(t)
			tc.mutate(fake)
			env := newOAuthEnv(t, fake)
			_, state, stateCookie := env.startOAuth(t, "")
			rec := env.oauthCallback(t, "code", state, stateCookie)
			if got := redirectLocation(rec).String(); got != "/login?error=token_exchange_failed" {
				t.Fatalf("redirect = %q, want token_exchange_failed", got)
			}
			if n := countTable(t, env.db, `SELECT COUNT(*) FROM sessions`); n != 0 {
				t.Errorf("sessions = %d, want 0", n)
			}
			if n := countTable(t, env.db, `SELECT COUNT(*) FROM users`); n != 0 {
				t.Errorf("users = %d, want 0", n)
			}
			if n := countAudit(t, env.db, audit.ActionLoginFailure, domain.AuditOutcomeFailure); n != 1 {
				t.Errorf("auth.login.failure rows = %d, want 1", n)
			}
		})
	}
}

func TestOAuthUserInfoFailures(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*fakeLark)
	}{
		{"lark error code", func(f *fakeLark) { f.userCode = 99991663 }},
		{"missing open id", func(f *fakeLark) { f.openID = "" }},
		{"http 500", func(f *fakeLark) { f.userStatus = http.StatusInternalServerError }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			fake := newFakeLark(t)
			tc.mutate(fake)
			env := newOAuthEnv(t, fake)
			_, state, stateCookie := env.startOAuth(t, "")
			rec := env.oauthCallback(t, "code", state, stateCookie)
			if got := redirectLocation(rec).String(); got != "/login?error=user_info_failed" {
				t.Fatalf("redirect = %q, want user_info_failed", got)
			}
			if n := countTable(t, env.db, `SELECT COUNT(*) FROM sessions`); n != 0 {
				t.Errorf("sessions = %d, want 0", n)
			}
		})
	}
}

func TestOAuthUnavailableButDevLoginWorks(t *testing.T) {
	env := newTestEnv(t, envOptions{provider: nil})
	rec := env.get(t, "/api/auth/lark/start?return_to=/agents")
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("start status = %d, want 503 body=%s", rec.Code, rec.Body.String())
	}
	if code := testutil.ErrorCode(t, rec); code != apperr.CodeUpstream {
		t.Errorf("start error code = %d, want %d", code, apperr.CodeUpstream)
	}

	loginRec := env.postJSON(t, "/api/auth/dev-login", map[string]string{"name": "dev"})
	if loginRec.Code != http.StatusOK {
		t.Fatalf("dev-login status = %d body=%s", loginRec.Code, loginRec.Body.String())
	}
	sessionCookie := mustCookie(t, loginRec, auth.SessionCookieName)
	me := decodeMe(t, env.get(t, "/api/me", sessionCookie))
	if me.Features.OAuthEnabled {
		t.Error("features.oauth_enabled = true, want false")
	}
	if !me.Features.DevLogin {
		t.Error("features.dev_login = false, want true")
	}
}

func TestOAuthProviderErrorIs503(t *testing.T) {
	env := newTestEnv(t, envOptions{provider: auth.StaticLarkAppProvider{Err: errors.New("lark service down")}})
	rec := env.get(t, "/api/auth/lark/start")
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503 body=%s", rec.Code, rec.Body.String())
	}
}

func TestOAuthSecondLoginGetsMember(t *testing.T) {
	fake := newFakeLark(t)
	env := newOAuthEnv(t, fake)

	_, state, stateCookie := env.startOAuth(t, "")
	if rec := env.oauthCallback(t, "code-1", state, stateCookie); rec.Code != http.StatusFound {
		t.Fatalf("first callback status = %d", rec.Code)
	}
	fake.setProfile("ou_bob", "Bob", "bob@example.com", "tk_1")
	_, state2, stateCookie2 := env.startOAuth(t, "")
	if rec := env.oauthCallback(t, "code-2", state2, stateCookie2); rec.Code != http.StatusFound {
		t.Fatalf("second callback status = %d body=%s", rec.Code, rec.Body.String())
	}

	alice, err := db.GetUserByOpenID(context.Background(), env.db, "ou_alice")
	if err != nil {
		t.Fatalf("get alice: %v", err)
	}
	bob, err := db.GetUserByOpenID(context.Background(), env.db, "ou_bob")
	if err != nil {
		t.Fatalf("get bob: %v", err)
	}
	if alice.Role != domain.RoleAdmin {
		t.Errorf("alice role = %q, want admin", alice.Role)
	}
	if bob.Role != domain.RoleMember {
		t.Errorf("bob role = %q, want member", bob.Role)
	}
	if n := countAudit(t, env.db, audit.ActionAdminBootstrap, domain.AuditOutcomeSuccess); n != 1 {
		t.Errorf("bootstrap audits = %d, want 1", n)
	}
	if n := countAudit(t, env.db, audit.ActionLoginSuccess, domain.AuditOutcomeSuccess); n != 2 {
		t.Errorf("login success audits = %d, want 2", n)
	}
}

func TestOAuthAdminAllowlist(t *testing.T) {
	fake := newFakeLark(t)
	env := newTestEnv(t, envOptions{
		mutate: func(cfg *config.Config) {
			fake.apply(cfg)
			cfg.AdminOpenIDs = []string{"ou_boss"}
		},
		provider: testProvider(),
	})
	// An admin already exists, so the bootstrap rule cannot promote anyone.
	testutil.SeedUser(t, env.db, domain.RoleAdmin)

	fake.setProfile("ou_boss", "Boss", "boss@example.com", "tk_1")
	_, state, stateCookie := env.startOAuth(t, "")
	if rec := env.oauthCallback(t, "code-boss", state, stateCookie); rec.Code != http.StatusFound {
		t.Fatalf("boss callback status = %d body=%s", rec.Code, rec.Body.String())
	}
	boss, err := db.GetUserByOpenID(context.Background(), env.db, "ou_boss")
	if err != nil {
		t.Fatalf("get boss: %v", err)
	}
	if boss.Role != domain.RoleAdmin {
		t.Errorf("allowlisted user role = %q, want admin", boss.Role)
	}
	if n := countAudit(t, env.db, audit.ActionAdminBootstrap, domain.AuditOutcomeSuccess); n != 1 {
		t.Errorf("bootstrap audit rows = %d, want 1", n)
	}

	fake.setProfile("ou_member", "Member", "member@example.com", "tk_1")
	_, state2, stateCookie2 := env.startOAuth(t, "")
	if rec := env.oauthCallback(t, "code-member", state2, stateCookie2); rec.Code != http.StatusFound {
		t.Fatalf("member callback status = %d", rec.Code)
	}
	member, err := db.GetUserByOpenID(context.Background(), env.db, "ou_member")
	if err != nil {
		t.Fatalf("get member: %v", err)
	}
	if member.Role != domain.RoleMember {
		t.Errorf("non-allowlisted user role = %q, want member", member.Role)
	}
}

func TestOAuthTenantAllowlist(t *testing.T) {
	fake := newFakeLark(t)
	env := newOAuthEnv(t, fake, auth.WithAllowedTenants([]string{"tk_allowed"}))

	fake.setProfile("ou_alice", "Alice", "alice@example.com", "tk_other")
	_, state, stateCookie := env.startOAuth(t, "")
	rec := env.oauthCallback(t, "code", state, stateCookie)
	if got := redirectLocation(rec).String(); got != "/login?error=tenant_not_allowed" {
		t.Fatalf("redirect = %q, want tenant_not_allowed", got)
	}
	if n := countTable(t, env.db, `SELECT COUNT(*) FROM users`); n != 0 {
		t.Errorf("users = %d, want 0", n)
	}

	fake.setProfile("ou_alice", "Alice", "alice@example.com", "tk_allowed")
	_, state2, stateCookie2 := env.startOAuth(t, "")
	rec = env.oauthCallback(t, "code", state2, stateCookie2)
	if got := redirectLocation(rec).Path; got != "/" {
		t.Fatalf("allowed tenant redirect = %q, want /", got)
	}
}
