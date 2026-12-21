// Package auth implements Lark OAuth login, browser sessions, CSRF protection
// and the hub user directory.
package auth

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/mingjiezxc/a2a-agent-hub/internal/apperr"
	"github.com/mingjiezxc/a2a-agent-hub/internal/audit"
	"github.com/mingjiezxc/a2a-agent-hub/internal/config"
	"github.com/mingjiezxc/a2a-agent-hub/internal/db"
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
	"github.com/mingjiezxc/a2a-agent-hub/internal/httpx"
	"github.com/mingjiezxc/a2a-agent-hub/internal/secrets"
)

const (
	// SessionCookieName is the HttpOnly browser session cookie.
	SessionCookieName = "a2a_session"
	// CSRFCookieName is the JS-readable CSRF cookie (double submit with the
	// X-CSRF-Token header).
	CSRFCookieName = "a2a_csrf"
	// OAuthStateCookieName binds an OAuth flow to the browser that started it.
	OAuthStateCookieName = "a2a_oauth_state"

	// SourceLarkOAuth/ SourceLarkBot are users.source values from the schema.
	SourceLarkOAuth = "lark_oauth"
	SourceLarkBot   = "lark_bot"

	userStatusActive   = "active"
	userStatusDisabled = "disabled"

	defaultSessionTTL = 7 * 24 * time.Hour
	oauthStateTTL     = 10 * time.Minute
	seenTouchInterval = 5 * time.Minute
	maxUserAgentBytes = 512
	maxNameRunes      = 64

	// larkHTTPTimeout covers the Feishu OAuth token endpoint. A real app can
	// occasionally take ~10s to answer; the previous 10s client timeout
	// produced token_exchange_failed just before the response arrived.
	larkHTTPTimeout = 30 * time.Second
)

var (
	// ErrNoLoginApp means no Lark web-login app is configured.
	ErrNoLoginApp = errors.New("lark login app is not configured")
	// ErrInvalidSession means a session cookie is unknown, expired or revoked.
	ErrInvalidSession = errors.New("invalid or expired session")
)

// SessionTokens is the plaintext pair handed to the browser once.
type SessionTokens struct {
	SessionToken string
	CSRFToken    string
	Session      domain.Session
}

// LarkUser is the subset of a Lark user profile the hub stores.
type LarkUser struct {
	OpenID    string
	UnionID   string
	UserID    string
	Name      string
	AvatarURL string
	Email     string
	TenantKey string
}

// LarkApp is the login app credentials resolved by LarkAppProvider.
type LarkApp struct {
	ID          string
	AppID       string
	AppSecret   string
	Brand       string
	UseForLogin bool
}

// LarkAppProvider supplies the Lark app used for web login. The root wires the
// Lark service (internal/lark) here; tests use StaticLarkAppProvider.
type LarkAppProvider interface {
	LoginApp(ctx context.Context) (*LarkApp, error)
}

// StaticLarkAppProvider is a fixed provider, mainly for tests and dev wiring.
type StaticLarkAppProvider struct {
	App *LarkApp
	Err error
}

// LoginApp returns the configured app or error.
func (p StaticLarkAppProvider) LoginApp(context.Context) (*LarkApp, error) {
	if p.Err != nil {
		return nil, p.Err
	}
	return p.App, nil
}

// LarkAppProviderFunc adapts a function to LarkAppProvider, which keeps the
// root wiring free of extra types:
//
//	provider := auth.LarkAppProviderFunc(func(ctx context.Context) (*auth.LarkApp, error) {
//		app, err := larkSvc.LoginCredentials(ctx)
//		if err != nil {
//			return nil, err
//		}
//		return &auth.LarkApp{ID: app.ID, AppID: app.AppID, AppSecret: app.AppSecret,
//			Brand: app.Brand, UseForLogin: app.UseForLogin}, nil
//	})
type LarkAppProviderFunc func(ctx context.Context) (*LarkApp, error)

// LoginApp calls f.
func (f LarkAppProviderFunc) LoginApp(ctx context.Context) (*LarkApp, error) {
	if f == nil {
		return nil, ErrNoLoginApp
	}
	return f(ctx)
}

// Service owns authentication, sessions and user upserts.
type Service struct {
	cfg      *config.Config
	db       *sql.DB
	recorder audit.Recorder
	provider LarkAppProvider
	client   *http.Client
	now      func() time.Time
	logger   *slog.Logger

	sessionTTL     time.Duration
	allowedTenants map[string]struct{}
}

// Option customises the auth Service.
type Option func(*Service)

// WithHTTPClient overrides the Lark HTTP client.
func WithHTTPClient(c *http.Client) Option {
	return func(s *Service) {
		if c != nil {
			s.client = c
		}
	}
}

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

// WithSessionTTL overrides the browser session lifetime.
func WithSessionTTL(ttl time.Duration) Option {
	return func(s *Service) {
		if ttl > 0 {
			s.sessionTTL = ttl
		}
	}
}

// WithAllowedTenants restricts OAuth login to the given Lark tenant keys. An
// empty list allows every tenant.
func WithAllowedTenants(tenants []string) Option {
	return func(s *Service) {
		if len(tenants) == 0 {
			s.allowedTenants = nil
			return
		}
		m := make(map[string]struct{}, len(tenants))
		for _, t := range tenants {
			if t = strings.TrimSpace(t); t != "" {
				m[t] = struct{}{}
			}
		}
		s.allowedTenants = m
	}
}

// NewService builds the auth service. recorder and provider may be nil: audit
// becomes a no-op and Lark login reports unavailable while dev login keeps
// working.
func NewService(cfg *config.Config, sqlDB *sql.DB, recorder audit.Recorder, provider LarkAppProvider, opts ...Option) (*Service, error) {
	if cfg == nil {
		return nil, errors.New("auth: config is required")
	}
	if sqlDB == nil {
		return nil, errors.New("auth: database is required")
	}
	s := &Service{
		cfg:        cfg,
		db:         sqlDB,
		recorder:   recorder,
		provider:   provider,
		client:     &http.Client{Timeout: larkHTTPTimeout},
		now:        time.Now,
		logger:     slog.Default(),
		sessionTTL: defaultSessionTTL,
	}
	if s.recorder == nil {
		s.recorder = audit.Noop{}
	}
	for _, opt := range opts {
		opt(s)
	}
	return s, nil
}

// Config exposes the effective configuration (read-only use).
func (s *Service) Config() *config.Config { return s.cfg }

// RecordEvent records an audit event best-effort: failures are logged and never
// break the user-facing flow.
func (s *Service) RecordEvent(ctx context.Context, e audit.Event) {
	if s.recorder == nil {
		return
	}
	if err := s.recorder.Record(ctx, e); err != nil {
		s.logger.ErrorContext(ctx, "audit record failed", "action", e.Action, "err", err)
	}
}

// LoginApp returns the Lark app used for web login.
func (s *Service) LoginApp(ctx context.Context) (*LarkApp, error) {
	if s.provider == nil {
		return nil, ErrNoLoginApp
	}
	app, err := s.provider.LoginApp(ctx)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrNoLoginApp, err)
	}
	if app == nil || strings.TrimSpace(app.AppID) == "" || strings.TrimSpace(app.AppSecret) == "" {
		return nil, ErrNoLoginApp
	}
	return app, nil
}

// LoginAvailable reports whether the OAuth login entry point can work.
func (s *Service) LoginAvailable(ctx context.Context) bool {
	_, err := s.LoginApp(ctx)
	return err == nil
}

// CreateSession issues a new browser session for userID and returns the
// plaintext tokens. Only hashes are persisted.
func (s *Service) CreateSession(ctx context.Context, userID string, r *http.Request) (SessionTokens, error) {
	if strings.TrimSpace(userID) == "" {
		return SessionTokens{}, errors.New("auth: user id is empty")
	}
	sessionToken, err := secrets.RandomToken(32)
	if err != nil {
		return SessionTokens{}, fmt.Errorf("auth: generate session token: %w", err)
	}
	csrfToken, err := secrets.RandomToken(24)
	if err != nil {
		return SessionTokens{}, fmt.Errorf("auth: generate csrf token: %w", err)
	}
	now := s.now().UTC()
	ip, ua := s.requestMeta(r)
	sess := domain.Session{
		ID:         domain.NewID("s"),
		UserID:     userID,
		TokenHash:  secrets.HashToken(sessionToken),
		CSRFHash:   secrets.HashToken(csrfToken),
		IP:         ip,
		UserAgent:  ua,
		CreatedAt:  now,
		LastSeenAt: now,
		ExpiresAt:  now.Add(s.sessionTTL),
	}
	if err := db.InsertSession(ctx, s.db, sess); err != nil {
		return SessionTokens{}, err
	}
	return SessionTokens{SessionToken: sessionToken, CSRFToken: csrfToken, Session: sess}, nil
}

// SessionFromToken validates a session cookie value and returns the session and
// its active user.
func (s *Service) SessionFromToken(ctx context.Context, token string) (domain.Session, domain.User, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return domain.Session{}, domain.User{}, ErrInvalidSession
	}
	sess, err := db.GetSessionByTokenHash(ctx, s.db, secrets.HashToken(token))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return domain.Session{}, domain.User{}, ErrInvalidSession
		}
		return domain.Session{}, domain.User{}, err
	}
	now := s.now().UTC()
	if !sess.RevokedAt.IsZero() || !now.Before(sess.ExpiresAt) {
		return domain.Session{}, domain.User{}, ErrInvalidSession
	}
	user, err := db.GetUserByID(ctx, s.db, sess.UserID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return domain.Session{}, domain.User{}, ErrInvalidSession
		}
		return domain.Session{}, domain.User{}, err
	}
	if user.Status != userStatusActive {
		return domain.Session{}, domain.User{}, ErrInvalidSession
	}
	return sess, user, nil
}

// RevokeSession revokes one session by id.
func (s *Service) RevokeSession(ctx context.Context, sessionID string) error {
	if strings.TrimSpace(sessionID) == "" {
		return nil
	}
	return db.RevokeSession(ctx, s.db, sessionID, s.now().UTC())
}

// RevokeSessionByToken revokes the session identified by a cookie value.
func (s *Service) RevokeSessionByToken(ctx context.Context, token string) error {
	token = strings.TrimSpace(token)
	if token == "" {
		return nil
	}
	sess, err := db.GetSessionByTokenHash(ctx, s.db, secrets.HashToken(token))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	}
	return s.RevokeSession(ctx, sess.ID)
}

// RevokeUserSessions revokes all live sessions of a user.
func (s *Service) RevokeUserSessions(ctx context.Context, userID string) error {
	if strings.TrimSpace(userID) == "" {
		return nil
	}
	return db.RevokeUserSessions(ctx, s.db, userID, s.now().UTC())
}

// GetUser loads one user by id.
func (s *Service) GetUser(ctx context.Context, id string) (domain.User, error) {
	return db.GetUserByID(ctx, s.db, id)
}

// ListUsers lists all known users.
func (s *Service) ListUsers(ctx context.Context) ([]domain.User, error) {
	return db.ListUsers(ctx, s.db)
}

const (
	defaultUserSearchLimit = 200
	maxUserSearchLimit     = 500
)

// SearchUsers returns hub users for the admin access picker. query matches the
// name, email, Lark union_id, Lark user_id or open_id case-insensitively; limit
// defaults to 200 and is capped at 500.
func (s *Service) SearchUsers(ctx context.Context, query string, limit int) ([]domain.UserBrief, error) {
	users, err := db.ListUsers(ctx, s.db)
	if err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = defaultUserSearchLimit
	}
	if limit > maxUserSearchLimit {
		limit = maxUserSearchLimit
	}
	query = strings.ToLower(strings.TrimSpace(query))
	items := make([]domain.UserBrief, 0, limit)
	for _, user := range users {
		if query != "" && !matchesUserQuery(user, query) {
			continue
		}
		items = append(items, domain.Brief(user))
		if len(items) >= limit {
			break
		}
	}
	return items, nil
}

func matchesUserQuery(user domain.User, query string) bool {
	return strings.Contains(strings.ToLower(user.Name), query) ||
		strings.Contains(strings.ToLower(user.Email), query) ||
		strings.Contains(strings.ToLower(user.LarkUnionID), query) ||
		strings.Contains(strings.ToLower(user.LarkUserID), query) ||
		strings.Contains(strings.ToLower(user.LarkOpenID), query)
}

// UpdateUserInput is the PATCH /api/users/{id} payload. Both fields are
// optional and an empty payload is rejected.
type UpdateUserInput struct {
	Role   *string `json:"role"`
	Status *string `json:"status"`
}

// UserUpdateMeta carries the audit context of an admin user update.
type UserUpdateMeta struct {
	ActorType string
	IP        string
	UserAgent string
	TraceID   string
}

// UpdateUser changes a user's role and/or status. It refuses to demote or
// disable the calling admin, refuses to remove the last active administrator,
// revokes the target's sessions when it is disabled, and audits every changed
// field. A request that changes nothing returns the current user unchanged and
// writes no audit row.
func (s *Service) UpdateUser(ctx context.Context, actor domain.User, id string,
	in UpdateUserInput, meta UserUpdateMeta) (domain.UserBrief, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return domain.UserBrief{}, apperr.NotFound("用户不存在")
	}
	if in.Role == nil && in.Status == nil {
		return domain.UserBrief{}, apperr.Invalid("没有需要更新的字段")
	}

	var requestedRole string
	if in.Role != nil {
		requestedRole = strings.ToLower(strings.TrimSpace(*in.Role))
		if requestedRole != domain.RoleAdmin && requestedRole != domain.RoleMember {
			return domain.UserBrief{}, apperr.Invalid("角色必须为 admin 或 member")
		}
	}
	var requestedStatus string
	if in.Status != nil {
		requestedStatus = strings.ToLower(strings.TrimSpace(*in.Status))
		if requestedStatus != userStatusActive && requestedStatus != userStatusDisabled {
			return domain.UserBrief{}, apperr.Invalid("状态必须为 active 或 disabled")
		}
	}

	current, err := db.GetUserByID(ctx, s.db, id)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.UserBrief{}, apperr.NotFound("用户不存在")
	}
	if err != nil {
		return domain.UserBrief{}, apperr.Internal(err)
	}
	if current.IsServiceIdentity() {
		return domain.UserBrief{}, apperr.NotFound("用户不存在")
	}

	if id == actor.ID {
		// The caller administers the console; losing the role or the active
		// status would revoke their own access mid-request.
		if (in.Role != nil && requestedRole != domain.RoleAdmin) ||
			(in.Status != nil && requestedStatus != userStatusActive) {
			return domain.UserBrief{}, apperr.Invalid("不能取消自己的管理员权限或禁用自己")
		}
	}

	nextRole := current.Role
	if in.Role != nil {
		nextRole = requestedRole
	}
	nextStatus := current.Status
	if in.Status != nil {
		nextStatus = requestedStatus
	}
	if nextRole == current.Role && nextStatus == current.Status {
		return domain.Brief(current), nil
	}

	// Only the requested columns are written: a concurrent change to the other
	// column must survive this request.
	var roleArg, statusArg *string
	if in.Role != nil {
		roleArg = &nextRole
	}
	if in.Status != nil {
		statusArg = &nextStatus
	}
	if err := db.SetUserRoleStatus(ctx, s.db, id, roleArg, statusArg); err != nil {
		if errors.Is(err, db.ErrLastAdmin) {
			return domain.UserBrief{}, apperr.Invalid("至少保留一名启用状态的管理员")
		}
		if errors.Is(err, sql.ErrNoRows) {
			return domain.UserBrief{}, apperr.NotFound("用户不存在")
		}
		return domain.UserBrief{}, apperr.Internal(err)
	}

	if nextStatus == userStatusDisabled && current.Status != userStatusDisabled {
		if err := s.RevokeUserSessions(ctx, id); err != nil {
			s.logger.WarnContext(ctx, "revoke disabled user sessions failed", "user_id", id, "err", err)
		}
	}

	actorType := meta.ActorType
	if actorType == "" {
		actorType = "user"
	}
	auditBase := audit.Event{
		ActorUserID: actor.ID,
		ActorType:   actorType,
		TargetType:  "user",
		TargetID:    id,
		Outcome:     domain.AuditOutcomeSuccess,
		IP:          meta.IP,
		UserAgent:   truncateBytes(meta.UserAgent, maxUserAgentBytes),
		TraceID:     meta.TraceID,
	}
	if nextRole != current.Role {
		event := auditBase
		event.Action = audit.ActionUserRoleUpdate
		event.DetailJSON = jsonDetail(map[string]string{"from": current.Role, "to": nextRole})
		s.RecordEvent(ctx, event)
	}
	if nextStatus != current.Status {
		event := auditBase
		event.Action = audit.ActionUserStatusUpdate
		event.DetailJSON = jsonDetail(map[string]string{"from": current.Status, "to": nextStatus})
		s.RecordEvent(ctx, event)
	}

	refreshed, err := db.GetUserByID(ctx, s.db, id)
	if err != nil {
		return domain.UserBrief{}, apperr.Internal(err)
	}
	return domain.Brief(refreshed), nil
}

// UpsertOAuthUser creates or refreshes a user from a successful Lark OAuth
// login. The first OAuth login becomes admin when the hub has no admin yet;
// configured allowlists always win. The second return value reports whether an
// admin role was granted by either rule.
func (s *Service) UpsertOAuthUser(ctx context.Context, lu LarkUser) (domain.User, bool, error) {
	openID := strings.TrimSpace(lu.OpenID)
	if openID == "" {
		return domain.User{}, false, errors.New("auth: lark open_id is empty")
	}
	now := s.now().UTC()
	unionID := strings.TrimSpace(lu.UnionID)
	userID := strings.TrimSpace(lu.UserID)
	user, created, err := db.UpsertUser(ctx, s.db, domain.User{
		ID:          domain.NewID("u"),
		LarkOpenID:  openID,
		LarkUnionID: unionID,
		LarkUserID:  userID,
		Name:        displayName(lu.Name, identityFallback(unionID, userID, openID)),
		AvatarURL:   strings.TrimSpace(lu.AvatarURL),
		Email:       strings.TrimSpace(lu.Email),
		TenantKey:   strings.TrimSpace(lu.TenantKey),
		Role:        domain.RoleMember,
		Source:      SourceLarkOAuth,
		Status:      userStatusActive,
		CreatedAt:   now,
		LastLoginAt: &now,
	})
	if err != nil {
		return domain.User{}, false, err
	}
	if created {
		s.joinDefaultGroups(ctx, user.ID)
	}

	adminGranted := false
	if user.Role != domain.RoleAdmin && s.isAllowlistedAdmin(user) {
		changed, err := db.SetUserRole(ctx, s.db, user.ID, domain.RoleAdmin)
		if err != nil {
			return domain.User{}, false, err
		}
		adminGranted = changed
	}
	if user.Role != domain.RoleAdmin && !adminGranted {
		changed, err := db.PromoteFirstOAuthUserToAdmin(ctx, s.db, user.ID)
		if err != nil {
			return domain.User{}, false, err
		}
		adminGranted = changed
	}
	if err := db.TouchUserLogin(ctx, s.db, user.ID, now); err != nil {
		return domain.User{}, false, err
	}
	if adminGranted {
		refreshed, err := db.GetUserByID(ctx, s.db, user.ID)
		if err != nil {
			return domain.User{}, false, err
		}
		user = refreshed
	} else {
		user.LastLoginAt = &now
	}
	return user, adminGranted, nil
}

// UpsertBotUser creates or refreshes a user discovered through a Lark bot
// message. Bot-provisioned users are never auto-promoted to admin. The Lark
// message handler passes the tenant-wide union_id/user_id when the event
// carries them; either identity may complete a legacy open_id-only row.
//
// name is the already-resolved display name, or empty when the message did not
// resolve one. An empty name must never fall back here: the db layer fills the
// identity fallback only on insert, so a name resolved earlier is preserved
// instead of being reset to an id by the next message.
func (s *Service) UpsertBotUser(ctx context.Context, openID, unionID, userID, name string) (domain.User, error) {
	openID = strings.TrimSpace(openID)
	unionID = strings.TrimSpace(unionID)
	userID = strings.TrimSpace(userID)
	if openID == "" && unionID == "" {
		return domain.User{}, errors.New("auth: lark open_id and union_id are empty")
	}
	now := s.now().UTC()
	user, created, err := db.UpsertUser(ctx, s.db, domain.User{
		ID:          domain.NewID("u"),
		LarkOpenID:  openID,
		LarkUnionID: unionID,
		LarkUserID:  userID,
		Name:        strings.TrimSpace(name),
		Role:        domain.RoleMember,
		Source:      SourceLarkBot,
		Status:      userStatusActive,
		CreatedAt:   now,
		LastLoginAt: &now,
	})
	if err != nil {
		return domain.User{}, err
	}
	if created {
		s.joinDefaultGroups(ctx, user.ID)
	}
	return user, nil
}

// joinDefaultGroups adds a newly created user to every group flagged default. A
// failure is logged and never blocks the login: the user row already exists and
// an admin can add the group manually, whereas failing the login would lock a
// brand-new Lark user out of the console.
func (s *Service) joinDefaultGroups(ctx context.Context, userID string) {
	if _, err := db.JoinDefaultGroups(ctx, s.db, userID, s.now().UTC()); err != nil {
		s.logger.WarnContext(ctx, "join default groups failed", "user_id", userID, "err", err)
	}
}

// UpsertDevUser creates or refreshes a local development account. Dev accounts
// are admins so the console is usable without a Lark app.
func (s *Service) UpsertDevUser(ctx context.Context, name string) (domain.User, error) {
	name = sanitizeDevName(name)
	now := s.now().UTC()
	user, created, err := db.UpsertUser(ctx, s.db, domain.User{
		ID:          domain.NewID("u"),
		LarkOpenID:  "dev:" + name,
		Name:        name,
		Role:        domain.RoleAdmin,
		Source:      domain.SourceDev,
		Status:      userStatusActive,
		CreatedAt:   now,
		LastLoginAt: &now,
	})
	if err != nil {
		return domain.User{}, err
	}
	if created {
		s.joinDefaultGroups(ctx, user.ID)
	}
	if user.Role != domain.RoleAdmin {
		if _, err := db.SetUserRole(ctx, s.db, user.ID, domain.RoleAdmin); err != nil {
			return domain.User{}, err
		}
		if refreshed, err := db.GetUserByID(ctx, s.db, user.ID); err == nil {
			user = refreshed
		}
	}
	if err := db.TouchUserLogin(ctx, s.db, user.ID, now); err != nil {
		return domain.User{}, err
	}
	user.LastLoginAt = &now
	return user, nil
}

// IsAllowlistedAdmin reports whether the user matches ADMIN_OPEN_IDS or
// ADMIN_EMAILS.
func (s *Service) IsAllowlistedAdmin(u domain.User) bool { return s.isAllowlistedAdmin(u) }

func (s *Service) isAllowlistedAdmin(u domain.User) bool {
	if s.cfg == nil {
		return false
	}
	for _, openID := range s.cfg.AdminOpenIDs {
		if strings.TrimSpace(openID) != "" && strings.TrimSpace(openID) == u.LarkOpenID {
			return true
		}
	}
	email := strings.ToLower(strings.TrimSpace(u.Email))
	if email == "" {
		return false
	}
	for _, allowed := range s.cfg.AdminEmails {
		if strings.ToLower(strings.TrimSpace(allowed)) == email {
			return true
		}
	}
	return false
}

func (s *Service) tenantAllowed(tenantKey string) bool {
	if len(s.allowedTenants) == 0 {
		return true
	}
	_, ok := s.allowedTenants[strings.TrimSpace(tenantKey)]
	return ok
}

func (s *Service) requestMeta(r *http.Request) (ip, userAgent string) {
	if r == nil {
		return "", ""
	}
	ip = httpx.ClientIP(r, s.cfg.TrustProxy)
	userAgent = truncateBytes(r.UserAgent(), maxUserAgentBytes)
	return ip, userAgent
}

// setSessionCookies writes a2a_session (HttpOnly) and a2a_csrf (JS readable).
func (s *Service) setSessionCookies(w http.ResponseWriter, tokens SessionTokens) {
	maxAge := int(s.sessionTTL.Seconds())
	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookieName,
		Value:    tokens.SessionToken,
		Path:     "/",
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   s.cfg.CookieSecure,
		SameSite: http.SameSiteLaxMode,
	})
	http.SetCookie(w, &http.Cookie{
		Name:     CSRFCookieName,
		Value:    tokens.CSRFToken,
		Path:     "/",
		MaxAge:   maxAge,
		HttpOnly: false,
		Secure:   s.cfg.CookieSecure,
		SameSite: http.SameSiteLaxMode,
	})
}

func (s *Service) clearAuthCookies(w http.ResponseWriter) {
	s.clearCookie(w, SessionCookieName)
	s.clearCookie(w, CSRFCookieName)
	s.clearCookie(w, OAuthStateCookieName)
}

func (s *Service) setCSRFCookie(w http.ResponseWriter, token string) {
	http.SetCookie(w, &http.Cookie{
		Name:     CSRFCookieName,
		Value:    token,
		Path:     "/",
		MaxAge:   int(s.sessionTTL.Seconds()),
		HttpOnly: false,
		Secure:   s.cfg.CookieSecure,
		SameSite: http.SameSiteLaxMode,
	})
}

func (s *Service) setOAuthStateCookie(w http.ResponseWriter, state string) {
	http.SetCookie(w, &http.Cookie{
		Name:     OAuthStateCookieName,
		Value:    state,
		Path:     "/",
		MaxAge:   int(oauthStateTTL.Seconds()),
		HttpOnly: true,
		Secure:   s.cfg.CookieSecure,
		SameSite: http.SameSiteLaxMode,
	})
}

func (s *Service) clearOAuthStateCookie(w http.ResponseWriter) {
	s.clearCookie(w, OAuthStateCookieName)
}

func (s *Service) clearCookie(w http.ResponseWriter, name string) {
	http.SetCookie(w, &http.Cookie{
		Name:     name,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		Expires:  time.Unix(1, 0).UTC(),
		HttpOnly: name != CSRFCookieName,
		Secure:   s.cfg.CookieSecure,
		SameSite: http.SameSiteLaxMode,
	})
}

// identityFallback picks the preferred display-name fallback for a Lark
// identity: union_id is tenant-wide, then the Lark user_id, then open_id.
func identityFallback(unionID, userID, openID string) string {
	for _, candidate := range []string{unionID, userID, openID} {
		if candidate = strings.TrimSpace(candidate); candidate != "" {
			return candidate
		}
	}
	return ""
}

func displayName(name, fallback string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		name = fallback
	}
	return truncateBytes(name, maxNameRunes*4)
}

// truncateBytes cuts s to at most max bytes without splitting a rune.
func truncateBytes(s string, max int) string {
	if len(s) <= max {
		return s
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

func sanitizeDevName(name string) string {
	name = strings.TrimSpace(name)
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, name)
	runes := []rune(name)
	if len(runes) > 32 {
		runes = runes[:32]
	}
	if len(runes) == 0 {
		return "dev"
	}
	return string(runes)
}
