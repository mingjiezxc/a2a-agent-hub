package auth

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/mingjiezxc/a2a-agent-hub/internal/apperr"
	"github.com/mingjiezxc/a2a-agent-hub/internal/audit"
	"github.com/mingjiezxc/a2a-agent-hub/internal/db"
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
	"github.com/mingjiezxc/a2a-agent-hub/internal/httpx"
	"github.com/mingjiezxc/a2a-agent-hub/internal/secrets"
)

// Register mounts the full auth paths on mux:
//
//	GET  /api/auth/lark/start
//	GET  /api/auth/lark/callback
//	POST /api/auth/dev-login
//	POST /api/auth/logout
//	GET  /api/me
func (s *Service) Register(mux *http.ServeMux) {
	if mux == nil {
		return
	}
	mux.HandleFunc("GET /api/auth/config", s.handleAuthConfig)
	mux.HandleFunc("GET /api/auth/lark/start", s.handleLarkStart)
	mux.HandleFunc("GET /api/auth/lark/callback", s.handleLarkCallback)
	mux.HandleFunc("POST /api/auth/dev-login", s.handleDevLogin)
	mux.HandleFunc("POST /api/auth/logout", s.handleLogout)
	mux.Handle("GET /api/me", RequireUser(http.HandlerFunc(s.handleMe)))
	mux.Handle("GET /api/users", RequireAdmin(http.HandlerFunc(s.handleListUsers)))
	mux.Handle("PATCH /api/users/{id}", RequireAdmin(http.HandlerFunc(s.handleUpdateUser)))
}

// userPickerResponse is the admin user picker payload.
type userPickerResponse struct {
	Items []domain.UserBrief `json:"items"`
}

func (s *Service) handleListUsers(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	limit := 0
	if raw := strings.TrimSpace(query.Get("limit")); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil {
			limit = parsed
		}
	}
	items, err := s.SearchUsers(r.Context(), query.Get("q"), limit)
	if err != nil {
		httpx.WriteError(w, r, apperr.Internal(err))
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	httpx.WriteJSON(w, http.StatusOK, userPickerResponse{Items: items}, "ok", httpx.TraceID(r.Context()))
}

func (s *Service) handleUpdateUser(w http.ResponseWriter, r *http.Request) {
	p, ok := PrincipalFrom(r.Context())
	if !ok {
		httpx.WriteError(w, r, apperr.Unauthorized("请先登录"))
		return
	}
	var in UpdateUserInput
	if err := httpx.DecodeJSON(w, r, &in, 1<<20); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	ip, userAgent := s.requestMeta(r)
	actorType := "user"
	if p.Via == "token" {
		actorType = "token"
	}
	brief, err := s.UpdateUser(r.Context(), p.User, r.PathValue("id"), in, UserUpdateMeta{
		ActorType: actorType,
		IP:        ip,
		UserAgent: userAgent,
		TraceID:   httpx.TraceID(r.Context()),
	})
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	httpx.WriteJSON(w, http.StatusOK, brief, "ok", httpx.TraceID(r.Context()))
}

type userView struct {
	ID        string `json:"id"`
	OpenID    string `json:"open_id"`
	UnionID   string `json:"union_id"`
	UserID    string `json:"user_id"`
	Name      string `json:"name"`
	AvatarURL string `json:"avatar_url"`
	Email     string `json:"email"`
	Role      string `json:"role"`
}

type featuresView struct {
	DevLogin     bool `json:"dev_login"`
	OAuthEnabled bool `json:"oauth_enabled"`
}

// authConfigResponse is the public (unauthenticated) login configuration.
type authConfigResponse struct {
	DevLogin     bool   `json:"dev_login"`
	OAuthEnabled bool   `json:"oauth_enabled"`
	Version      string `json:"version"`
}

func (s *Service) handleAuthConfig(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	httpx.WriteJSON(w, http.StatusOK, authConfigResponse{
		DevLogin:     s.cfg.DevLogin,
		OAuthEnabled: s.LoginAvailable(r.Context()),
		Version:      s.cfg.Version,
	}, "ok", httpx.TraceID(r.Context()))
}

type meResponse struct {
	User      userView     `json:"user"`
	CSRFToken string       `json:"csrf_token"`
	Features  featuresView `json:"features"`
	Version   string       `json:"version"`
}

func toUserView(u domain.User) userView {
	return userView{
		ID:        u.ID,
		OpenID:    u.LarkOpenID,
		UnionID:   u.LarkUnionID,
		UserID:    u.LarkUserID,
		Name:      u.Name,
		AvatarURL: u.AvatarURL,
		Email:     u.Email,
		Role:      u.Role,
	}
}

func (s *Service) buildMe(ctx context.Context, user domain.User, csrf string) meResponse {
	return meResponse{
		User:      toUserView(user),
		CSRFToken: csrf,
		Features: featuresView{
			DevLogin:     s.cfg.DevLogin,
			OAuthEnabled: s.LoginAvailable(ctx),
		},
		Version: s.cfg.Version,
	}
}

func (s *Service) handleMe(w http.ResponseWriter, r *http.Request) {
	p, ok := PrincipalFrom(r.Context())
	if !ok {
		httpx.WriteError(w, r, apperr.Unauthorized("请先登录"))
		return
	}
	csrf, err := s.ensureCSRFToken(w, r)
	if err != nil {
		httpx.WriteError(w, r, apperr.Internal(err))
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	httpx.WriteJSON(w, http.StatusOK, s.buildMe(r.Context(), p.User, csrf), "ok", httpx.TraceID(r.Context()))
}

func (s *Service) handleDevLogin(w http.ResponseWriter, r *http.Request) {
	if !s.cfg.DevLogin {
		httpx.WriteError(w, r, apperr.Forbidden("开发登录未启用"))
		return
	}
	ctx := r.Context()
	var req struct {
		Name string `json:"name"`
	}
	if err := decodeOptionalJSON(r, &req, 4<<10); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	user, err := s.UpsertDevUser(ctx, req.Name)
	if err != nil {
		httpx.WriteError(w, r, apperr.Internal(err))
		return
	}
	if previous, ok := sessionStateFrom(ctx); ok && previous.ID != "" {
		_ = s.RevokeSession(ctx, previous.ID)
	}
	tokens, err := s.CreateSession(ctx, user.ID, r)
	if err != nil {
		httpx.WriteError(w, r, apperr.Internal(err))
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
		DetailJSON:  jsonDetail(map[string]string{"via": "dev", "name": user.Name}),
	})
	w.Header().Set("Cache-Control", "no-store")
	httpx.WriteJSON(w, http.StatusOK, s.buildMe(ctx, user, tokens.CSRFToken), "ok", httpx.TraceID(ctx))
}

func (s *Service) handleLogout(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	sessionID := ""
	if st, ok := sessionStateFrom(ctx); ok {
		sessionID = st.ID
	}
	// Revoke by cookie even when the principal could not be loaded, so a stale
	// session is always invalidated.
	if cookie, err := r.Cookie(SessionCookieName); err == nil && strings.TrimSpace(cookie.Value) != "" {
		if sessionID == "" {
			_ = s.RevokeSessionByToken(ctx, cookie.Value)
		} else {
			_ = s.RevokeSession(ctx, sessionID)
		}
	} else if sessionID != "" {
		_ = s.RevokeSession(ctx, sessionID)
	}
	if p, ok := PrincipalFrom(ctx); ok {
		s.auditRequest(ctx, r, audit.Event{
			ActorUserID: p.User.ID,
			ActorType:   "user",
			Action:      audit.ActionLogout,
			TargetType:  "session",
			TargetID:    sessionID,
			Outcome:     domain.AuditOutcomeSuccess,
		})
	}
	s.clearAuthCookies(w)
	w.Header().Set("Cache-Control", "no-store")
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true}, "ok", httpx.TraceID(ctx))
}

// ensureCSRFToken returns the current CSRF token, minting and persisting a new
// one when the cookie is missing or does not match the session hash.
func (s *Service) ensureCSRFToken(w http.ResponseWriter, r *http.Request) (string, error) {
	cookieVal := ""
	if c, err := r.Cookie(CSRFCookieName); err == nil {
		cookieVal = strings.TrimSpace(c.Value)
	}
	st, hasSession := sessionStateFrom(r.Context())
	if hasSession && st.CSRFHash != "" {
		if cookieVal != "" && secrets.EqualHash(secrets.HashToken(cookieVal), st.CSRFHash) {
			return cookieVal, nil
		}
		token, err := secrets.RandomToken(24)
		if err != nil {
			return "", err
		}
		if err := db.UpdateSessionCSRF(r.Context(), s.db, st.ID, secrets.HashToken(token)); err != nil {
			return "", err
		}
		s.setCSRFCookie(w, token)
		return token, nil
	}
	if cookieVal != "" {
		return cookieVal, nil
	}
	token, err := secrets.RandomToken(24)
	if err != nil {
		return "", err
	}
	s.setCSRFCookie(w, token)
	return token, nil
}

// decodeOptionalJSON decodes an optional JSON body. An empty body leaves dst
// untouched; unknown fields and trailing objects are rejected.
func decodeOptionalJSON(r *http.Request, dst any, maxBytes int64) error {
	if r.Body == nil {
		return nil
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxBytes+1))
	if err != nil {
		return apperr.Invalid("读取请求体失败")
	}
	if int64(len(body)) > maxBytes {
		return apperr.Invalid("请求体过大")
	}
	body = bytes.TrimSpace(body)
	if len(body) == 0 {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		var syntaxErr *json.SyntaxError
		if errors.As(err, &syntaxErr) {
			return apperr.Invalid("请求体格式错误: " + syntaxErr.Error())
		}
		return apperr.Invalid("请求体格式错误: " + err.Error())
	}
	if dec.More() {
		return apperr.Invalid("请求体只能包含一个 JSON 对象")
	}
	return nil
}
