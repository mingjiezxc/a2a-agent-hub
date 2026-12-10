package auth

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/mingjiezxc/a2a-agent-hub/internal/apperr"
	"github.com/mingjiezxc/a2a-agent-hub/internal/audit"
	"github.com/mingjiezxc/a2a-agent-hub/internal/db"
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
	"github.com/mingjiezxc/a2a-agent-hub/internal/httpx"
	"github.com/mingjiezxc/a2a-agent-hub/internal/secrets"
)

// handleLarkStart starts the Lark OAuth v3 authorization-code flow.
func (s *Service) handleLarkStart(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	w.Header().Set("Cache-Control", "no-store")
	app, err := s.LoginApp(ctx)
	if err != nil {
		s.auditRequest(ctx, r, audit.Event{
			Action:     audit.ActionLoginStart,
			ActorType:  "anonymous",
			Outcome:    domain.AuditOutcomeFailure,
			Reason:     "oauth_unavailable",
			TargetType: "lark_app",
			DetailJSON: jsonDetail(map[string]string{"error": err.Error()}),
		})
		httpx.WriteError(w, r, apperr.Wrap(apperr.CodeUpstream, http.StatusServiceUnavailable,
			"Lark 登录未配置，请联系管理员", err))
		return
	}

	returnTo := SafeReturnTo(r.URL.Query().Get("return_to"))
	state, err := secrets.RandomToken(32)
	if err != nil {
		httpx.WriteError(w, r, apperr.Internal(err))
		return
	}
	now := s.now().UTC()
	if err := db.InsertOAuthState(ctx, s.db, domain.OAuthState{
		ID:        domain.NewID("os"),
		StateHash: secrets.HashToken(state),
		ReturnTo:  returnTo,
		CreatedAt: now,
		ExpiresAt: now.Add(oauthStateTTL),
	}); err != nil {
		s.auditRequest(ctx, r, audit.Event{
			Action:     audit.ActionLoginStart,
			ActorType:  "anonymous",
			Outcome:    domain.AuditOutcomeFailure,
			Reason:     "state_store_failed",
			TargetType: "lark_app",
			TargetID:   app.AppID,
			DetailJSON: jsonDetail(map[string]string{"error": err.Error()}),
		})
		httpx.WriteError(w, r, apperr.Internal(err))
		return
	}
	s.setOAuthStateCookie(w, state)
	s.auditRequest(ctx, r, audit.Event{
		ActorType:  "anonymous",
		Action:     audit.ActionLoginStart,
		TargetType: "lark_app",
		TargetID:   app.AppID,
		Outcome:    domain.AuditOutcomeSuccess,
		DetailJSON: jsonDetail(map[string]string{"return_to": returnTo, "app_id": app.AppID}),
	})
	http.Redirect(w, r, s.authorizeURL(app, state), http.StatusFound)
}

// handleLarkCallback completes the OAuth flow: verify + consume the one-time
// state, exchange the code for a user token, load the profile, upsert the user,
// then create the browser session.
func (s *Service) handleLarkCallback(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	w.Header().Set("Cache-Control", "no-store")
	q := r.URL.Query()
	state := strings.TrimSpace(q.Get("state"))
	code := strings.TrimSpace(q.Get("code"))

	fail := func(reason, detail string) {
		s.auditRequest(ctx, r, audit.Event{
			Action:     audit.ActionLoginFailure,
			ActorType:  "anonymous",
			Outcome:    domain.AuditOutcomeFailure,
			Reason:     reason,
			TargetType: "session",
			DetailJSON: jsonDetail(map[string]string{"error": detail}),
		})
		s.clearOAuthStateCookie(w)
		http.Redirect(w, r, "/login?error="+url.QueryEscape(reason), http.StatusFound)
	}

	if errParam := strings.TrimSpace(q.Get("error")); errParam != "" {
		fail("oauth_denied", "lark returned error: "+errParam)
		return
	}
	if code == "" || state == "" {
		fail("oauth_invalid_request", "callback is missing code or state")
		return
	}
	// The state must match the HttpOnly cookie of the browser that started the
	// flow, otherwise a leaked callback URL could be replayed in another browser.
	stateCookie, err := r.Cookie(OAuthStateCookieName)
	if err != nil || strings.TrimSpace(stateCookie.Value) == "" ||
		subtle.ConstantTimeCompare([]byte(stateCookie.Value), []byte(state)) != 1 {
		fail("state_mismatch", "oauth state cookie does not match callback state")
		return
	}
	st, err := db.ConsumeOAuthState(ctx, s.db, secrets.HashToken(state), s.now().UTC())
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			fail("state_mismatch", "oauth state is unknown, expired or already used")
			return
		}
		fail("internal", "consume oauth state: "+err.Error())
		return
	}
	s.clearOAuthStateCookie(w)

	app, err := s.LoginApp(ctx)
	if err != nil {
		fail("oauth_unavailable", err.Error())
		return
	}
	accessToken, err := s.exchangeCode(ctx, app, code)
	if err != nil {
		fail("token_exchange_failed", err.Error())
		return
	}
	lu, err := s.fetchUserInfo(ctx, accessToken)
	if err != nil {
		fail("user_info_failed", err.Error())
		return
	}
	if !s.tenantAllowed(lu.TenantKey) {
		fail("tenant_not_allowed", "tenant is not in the allowlist")
		return
	}
	user, adminGranted, err := s.UpsertOAuthUser(ctx, lu)
	if err != nil {
		fail("internal", err.Error())
		return
	}
	if user.Status != userStatusActive {
		fail("account_disabled", "user account is disabled")
		return
	}
	// Rotate the browser session on login to avoid session fixation.
	if previous, ok := sessionStateFrom(ctx); ok && previous.ID != "" {
		_ = s.RevokeSession(ctx, previous.ID)
	}
	tokens, err := s.CreateSession(ctx, user.ID, r)
	if err != nil {
		fail("internal", err.Error())
		return
	}
	s.setSessionCookies(w, tokens)
	s.auditRequest(ctx, r, audit.Event{
		ActorUserID: user.ID,
		ActorType:   "user",
		Action:      audit.ActionLoginSuccess,
		TargetType:  "session",
		TargetID:    tokens.Session.ID,
		Outcome:     domain.AuditOutcomeSuccess,
		DetailJSON: jsonDetail(map[string]string{
			"via":          "lark_oauth",
			"app_id":       app.AppID,
			"lark_open_id": user.LarkOpenID,
			"tenant_key":   user.TenantKey,
		}),
	})
	if adminGranted {
		s.auditRequest(ctx, r, audit.Event{
			ActorUserID: user.ID,
			ActorType:   "user",
			Action:      audit.ActionAdminBootstrap,
			TargetType:  "user",
			TargetID:    user.ID,
			Outcome:     domain.AuditOutcomeSuccess,
			DetailJSON: jsonDetail(map[string]string{
				"open_id": user.LarkOpenID,
				"via":     "lark_oauth",
			}),
		})
	}
	http.Redirect(w, r, SafeReturnTo(st.ReturnTo), http.StatusFound)
}

// authorizeURL builds the Lark OAuth v3 authorize URL. The v3 flow names the
// app in `client_id` (same client id as the token endpoint form), not app_id.
func (s *Service) authorizeURL(app *LarkApp, state string) string {
	q := url.Values{}
	q.Set("client_id", strings.TrimSpace(app.AppID))
	q.Set("redirect_uri", s.cfg.LarkRedirectURL())
	q.Set("state", state)
	if len(s.cfg.LarkOAuthScopes) > 0 {
		q.Set("scope", strings.Join(s.cfg.LarkOAuthScopes, " "))
	}
	return s.cfg.LarkAuthorizeURL() + "?" + q.Encode()
}

type larkTokenResponse struct {
	Code             int    `json:"code"`
	Msg              string `json:"msg"`
	AccessToken      string `json:"access_token"`
	TokenType        string `json:"token_type"`
	ExpiresIn        int    `json:"expires_in"`
	Error            string `json:"error"`
	ErrorDescription string `json:"error_description"`
	Data             *struct {
		AccessToken string `json:"access_token"`
	} `json:"data"`
}

// exchangeCode trades an authorization code for a Lark user_access_token. The
// v3 token endpoint is form-encoded and returns access_token at the top level.
func (s *Service) exchangeCode(ctx context.Context, app *LarkApp, code string) (string, error) {
	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("client_id", app.AppID)
	form.Set("client_secret", app.AppSecret)
	form.Set("code", code)
	form.Set("redirect_uri", s.cfg.LarkRedirectURL())

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.cfg.LarkTokenURL(), strings.NewReader(form.Encode()))
	if err != nil {
		return "", fmt.Errorf("build lark token request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")

	resp, err := s.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("call lark token endpoint: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", fmt.Errorf("read lark token response: %w", err)
	}
	if resp.StatusCode >= 500 {
		return "", fmt.Errorf("lark token endpoint returned HTTP %d", resp.StatusCode)
	}
	var tr larkTokenResponse
	if err := json.Unmarshal(body, &tr); err != nil {
		return "", fmt.Errorf("decode lark token response (HTTP %d): %w", resp.StatusCode, err)
	}
	if tr.Error != "" {
		return "", fmt.Errorf("lark token error: %s (%s)", tr.Error, tr.ErrorDescription)
	}
	if tr.Code != 0 {
		return "", fmt.Errorf("lark token error code=%d msg=%s", tr.Code, tr.Msg)
	}
	if resp.StatusCode >= 400 {
		return "", fmt.Errorf("lark token endpoint returned HTTP %d", resp.StatusCode)
	}
	token := strings.TrimSpace(tr.AccessToken)
	if token == "" && tr.Data != nil {
		token = strings.TrimSpace(tr.Data.AccessToken)
	}
	if token == "" {
		return "", errors.New("lark token response has no access_token")
	}
	return token, nil
}

type larkUserInfoResponse struct {
	Code int    `json:"code"`
	Msg  string `json:"msg"`
	Data struct {
		OpenID          string `json:"open_id"`
		UnionID         string `json:"union_id"`
		UserID          string `json:"user_id"`
		Name            string `json:"name"`
		EnName          string `json:"en_name"`
		AvatarURL       string `json:"avatar_url"`
		Email           string `json:"email"`
		EnterpriseEmail string `json:"enterprise_email"`
		TenantKey       string `json:"tenant_key"`
	} `json:"data"`
}

// fetchUserInfo loads the Lark user profile for a user access token.
func (s *Service) fetchUserInfo(ctx context.Context, accessToken string) (LarkUser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.cfg.LarkUserInfoURL(), nil)
	if err != nil {
		return LarkUser{}, fmt.Errorf("build lark user info request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Accept", "application/json")

	resp, err := s.client.Do(req)
	if err != nil {
		return LarkUser{}, fmt.Errorf("call lark user info: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return LarkUser{}, fmt.Errorf("read lark user info response: %w", err)
	}
	if resp.StatusCode >= 500 {
		return LarkUser{}, fmt.Errorf("lark user info endpoint returned HTTP %d", resp.StatusCode)
	}
	var uir larkUserInfoResponse
	if err := json.Unmarshal(body, &uir); err != nil {
		return LarkUser{}, fmt.Errorf("decode lark user info (HTTP %d): %w", resp.StatusCode, err)
	}
	if uir.Code != 0 {
		return LarkUser{}, fmt.Errorf("lark user info error code=%d msg=%s", uir.Code, uir.Msg)
	}
	if resp.StatusCode >= 400 {
		return LarkUser{}, fmt.Errorf("lark user info endpoint returned HTTP %d", resp.StatusCode)
	}
	openID := strings.TrimSpace(uir.Data.OpenID)
	if openID == "" {
		return LarkUser{}, errors.New("lark user info is missing open_id")
	}
	name := strings.TrimSpace(uir.Data.Name)
	if name == "" {
		name = strings.TrimSpace(uir.Data.EnName)
	}
	email := strings.TrimSpace(uir.Data.Email)
	if email == "" {
		email = strings.TrimSpace(uir.Data.EnterpriseEmail)
	}
	return LarkUser{
		OpenID:    openID,
		UnionID:   strings.TrimSpace(uir.Data.UnionID),
		UserID:    strings.TrimSpace(uir.Data.UserID),
		Name:      name,
		AvatarURL: strings.TrimSpace(uir.Data.AvatarURL),
		Email:     email,
		TenantKey: strings.TrimSpace(uir.Data.TenantKey),
	}, nil
}

// SafeReturnTo keeps only same-origin relative redirect targets.
func SafeReturnTo(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > 512 {
		return "/"
	}
	if !strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "//") {
		return "/"
	}
	if strings.ContainsAny(raw, "\\\r\n\t") {
		return "/"
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "" || u.Host != "" || u.User != nil {
		return "/"
	}
	if u.Path == "" {
		return "/"
	}
	return raw
}

func (s *Service) auditRequest(ctx context.Context, r *http.Request, e audit.Event) {
	if e.IP == "" {
		e.IP = httpx.ClientIP(r, s.cfg.TrustProxy)
	}
	if e.UserAgent == "" {
		e.UserAgent = r.UserAgent()
	}
	if e.TraceID == "" {
		e.TraceID = httpx.TraceID(ctx)
	}
	s.RecordEvent(ctx, e)
}

func jsonDetail(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return "{}"
	}
	return string(b)
}
