// Package credentials issues and verifies personal access tokens (PATs) for
// the MCP gateway. Only the SHA-256 digest of a token is ever stored.
package credentials

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/mingjiezxc/a2a-agent-hub/internal/apperr"
	"github.com/mingjiezxc/a2a-agent-hub/internal/audit"
	"github.com/mingjiezxc/a2a-agent-hub/internal/auth"
	"github.com/mingjiezxc/a2a-agent-hub/internal/db"
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
	"github.com/mingjiezxc/a2a-agent-hub/internal/httpx"
	"github.com/mingjiezxc/a2a-agent-hub/internal/secrets"
)

// ErrInvalidToken is the sentinel returned for every failed bearer check. The
// MCP auth middleware only answers 401 when the error unwraps to it.
var ErrInvalidToken = errors.New("invalid token")

// AllScopes lists every scope a PAT may carry.
var AllScopes = []string{
	domain.ScopeAgentsRead,
	domain.ScopeChatWrite,
	domain.ScopeTasksRead,
	domain.ScopeMCPTools,
}

// ValidScope reports whether scope is a known scope.
func ValidScope(scope string) bool {
	for _, s := range AllScopes {
		if s == scope {
			return true
		}
	}
	return false
}

// NormalizeScopes deduplicates, trims and sorts scopes, rejecting unknown ones.
// At least one scope is required.
func NormalizeScopes(in []string) ([]string, error) {
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, raw := range in {
		s := strings.TrimSpace(raw)
		if s == "" {
			continue
		}
		if !ValidScope(s) {
			return nil, fmt.Errorf("未知 scope: %s", s)
		}
		if _, ok := seen[s]; ok {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	if len(out) == 0 {
		return nil, errors.New("至少需要一个 scope")
	}
	sort.Strings(out)
	return out, nil
}

// UserProvider is the narrow user lookup dependency.
type UserProvider interface {
	GetUser(ctx context.Context, id string) (domain.User, error)
}

// View is the API representation of a credential. It never contains the
// plaintext token or its hash.
type View struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Prefix     string     `json:"prefix"`
	Scopes     []string   `json:"scopes"`
	AgentIDs   []string   `json:"agent_ids"`
	CreatedAt  time.Time  `json:"created_at"`
	ExpiresAt  *time.Time `json:"expires_at"`
	LastUsedAt *time.Time `json:"last_used_at"`
	RevokedAt  *time.Time `json:"revoked_at"`
}

// Created is returned once from Create and carries the only plaintext copy.
type Created struct {
	View
	Token string `json:"token"`
}

// AuthMeta carries request metadata for authentication audit entries.
type AuthMeta struct {
	IP        string
	UserAgent string
	TraceID   string
}

// VerifyError distinguishes verification failures for audit reasons while
// still unwrapping to ErrInvalidToken.
type VerifyError struct{ Reason string }

func (e *VerifyError) Error() string { return "invalid token: " + e.Reason }
func (e *VerifyError) Unwrap() error { return ErrInvalidToken }

func invalid(reason string) error { return &VerifyError{Reason: reason} }

// Service is the PAT service and its HTTP handlers.
type Service struct {
	db    *sql.DB
	users UserProvider
	audit audit.Recorder
	now   func() time.Time
	log   *slog.Logger
}

// New builds the credential service. audit.Recorder may be nil (Noop).
func New(sqlDB *sql.DB, users UserProvider, recorder audit.Recorder) *Service {
	if recorder == nil {
		recorder = audit.Noop{}
	}
	return &Service{
		db:    sqlDB,
		users: users,
		audit: recorder,
		now:   func() time.Time { return domain.Now() },
		log:   slog.Default(),
	}
}

// SetClock overrides the clock (tests).
func (s *Service) SetClock(now func() time.Time) {
	if now != nil {
		s.now = now
	}
}

const (
	prefixRoot    = "ahub"
	prefixRandLen = 8
	secretBytes   = 32
)

// CreateInput is the POST /api/credentials payload.
type CreateInput struct {
	Name          string   `json:"name"`
	Scopes        []string `json:"scopes"`
	AgentIDs      []string `json:"agent_ids"`
	ExpiresInDays int      `json:"expires_in_days"`
}

// Create mints a token, stores its digest and returns the plaintext exactly
// once. Audit entries are written for success and failure.
func (s *Service) Create(ctx context.Context, userID string, in CreateInput) (Created, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return Created{}, apperr.Invalid("凭据名称不能为空")
	}
	if len(name) > 100 {
		return Created{}, apperr.Invalid("凭据名称过长")
	}
	scopes, err := NormalizeScopes(in.Scopes)
	if err != nil {
		return Created{}, apperr.Invalid(err.Error())
	}
	agentIDs, err := normalizeAgentIDs(in.AgentIDs)
	if err != nil {
		return Created{}, apperr.Invalid(err.Error())
	}
	if in.ExpiresInDays < 0 || in.ExpiresInDays > 3650 {
		return Created{}, apperr.Invalid("过期天数必须在 0 到 3650 之间")
	}

	now := s.now()
	prefix, secret, err := newToken()
	if err != nil {
		return Created{}, apperr.Internal(err)
	}
	token := prefix + "_" + secret

	scopesJSON, _ := json.Marshal(scopes)
	agentIDsJSON, _ := json.Marshal(agentIDs)

	tok := domain.APIToken{
		ID:         domain.NewID("pat"),
		UserID:     userID,
		Name:       name,
		Prefix:     prefix,
		TokenHash:  secrets.HashToken(token),
		ScopesJSON: string(scopesJSON),
		AgentIDs:   string(agentIDsJSON),
		CreatedAt:  now,
	}
	if in.ExpiresInDays > 0 {
		exp := now.Add(time.Duration(in.ExpiresInDays) * 24 * time.Hour)
		tok.ExpiresAt = &exp
	}

	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		lastErr = db.InsertAPIToken(ctx, s.db, tok)
		if lastErr == nil {
			break
		}
		// Prefix collisions are astronomically unlikely; retry with a new one.
		if !strings.Contains(lastErr.Error(), "UNIQUE") {
			break
		}
		prefix, secret, err = newToken()
		if err != nil {
			break
		}
		token = prefix + "_" + secret
		tok.Prefix = prefix
		tok.TokenHash = secrets.HashToken(token)
	}
	if lastErr != nil {
		s.recordAudit(ctx, audit.Event{
			ActorUserID: userID, ActorType: "user", Action: audit.ActionCredentialCreate,
			TargetType: "api_token", Outcome: domain.AuditOutcomeFailure,
			Reason: "存储失败", DetailJSON: mustJSON(map[string]any{"name": name}),
		})
		return Created{}, apperr.Internal(lastErr)
	}

	view := ViewOf(tok)
	s.recordAudit(ctx, audit.Event{
		ActorUserID: userID, ActorType: "user", Action: audit.ActionCredentialCreate,
		TargetType: "api_token", TargetID: tok.ID, Outcome: domain.AuditOutcomeSuccess,
		DetailJSON: mustJSON(map[string]any{
			"name": name, "scopes": scopes, "agent_ids": agentIDs, "expires_at": tok.ExpiresAt,
		}),
	})
	return Created{View: view, Token: token}, nil
}

// List returns the user's own credentials, newest first.
func (s *Service) List(ctx context.Context, userID string) ([]View, error) {
	toks, err := db.ListAPITokensByUser(ctx, s.db, userID)
	if err != nil {
		return nil, apperr.Internal(err)
	}
	out := make([]View, 0, len(toks))
	for _, t := range toks {
		out = append(out, ViewOf(t))
	}
	return out, nil
}

// Revoke revokes one of the user's tokens. Revoking another user's token is
// reported as not found.
func (s *Service) Revoke(ctx context.Context, userID, id string) error {
	ok, err := db.RevokeAPIToken(ctx, s.db, id, userID, domain.MS(s.now()))
	if err != nil {
		return apperr.Internal(err)
	}
	if !ok {
		s.recordAudit(ctx, audit.Event{
			ActorUserID: userID, ActorType: "user", Action: audit.ActionCredentialRevoke,
			TargetType: "api_token", TargetID: id, Outcome: domain.AuditOutcomeFailure,
			Reason: "凭据不存在或已撤销",
		})
		return apperr.NotFound("凭据不存在或已撤销")
	}
	s.recordAudit(ctx, audit.Event{
		ActorUserID: userID, ActorType: "user", Action: audit.ActionCredentialRevoke,
		TargetType: "api_token", TargetID: id, Outcome: domain.AuditOutcomeSuccess,
	})
	return nil
}

// Verify checks a plaintext bearer token and returns the acting principal.
func (s *Service) Verify(ctx context.Context, token string) (auth.Principal, error) {
	tok, err := s.lookup(ctx, token)
	if err != nil {
		return auth.Principal{}, err
	}
	if tok.RevokedAt != nil {
		return auth.Principal{}, invalid("revoked")
	}
	now := s.now()
	if tok.ExpiresAt != nil && !now.Before(*tok.ExpiresAt) {
		return auth.Principal{}, invalid("expired")
	}
	if s.users == nil {
		return auth.Principal{}, invalid("user lookup unavailable")
	}
	user, err := s.users.GetUser(ctx, tok.UserID)
	if err != nil {
		return auth.Principal{}, invalid("user not found")
	}
	if user.Status != "" && user.Status != "active" {
		return auth.Principal{}, invalid("user disabled")
	}
	// Best effort: never fail an authenticated request on bookkeeping.
	if err := db.TouchAPITokenLastUsed(ctx, s.db, tok.ID, domain.MS(now)); err != nil {
		s.log.WarnContext(ctx, "touch api token", "err", err, "token_id", tok.ID)
	}
	return auth.Principal{
		User:     user,
		TokenID:  tok.ID,
		Scopes:   ParseScopes(tok.ScopesJSON),
		AgentIDs: ParseAgentIDs(tok.AgentIDs),
		Via:      "token",
	}, nil
}

// Authenticate verifies a token and writes an mcp.authenticate.* audit entry.
func (s *Service) Authenticate(ctx context.Context, token string, meta AuthMeta) (auth.Principal, error) {
	p, err := s.Verify(ctx, token)
	if err != nil {
		reason := "invalid token"
		var ve *VerifyError
		if errors.As(err, &ve) {
			reason = ve.Reason
		}
		s.recordAudit(ctx, audit.Event{
			ActorType: "anonymous", Action: audit.ActionMCPAuthFailure,
			TargetType: "mcp", Outcome: domain.AuditOutcomeFailure, Reason: reason,
			IP: meta.IP, UserAgent: meta.UserAgent, TraceID: meta.TraceID,
		})
		return auth.Principal{}, err
	}
	s.recordAudit(ctx, audit.Event{
		ActorUserID: p.User.ID, ActorType: "token", Action: audit.ActionMCPAuthSuccess,
		TargetType: "api_token", TargetID: p.TokenID, Outcome: domain.AuditOutcomeSuccess,
		IP: meta.IP, UserAgent: meta.UserAgent, TraceID: meta.TraceID,
	})
	return p, nil
}

func (s *Service) lookup(ctx context.Context, token string) (domain.APIToken, error) {
	token = strings.TrimSpace(token)
	if token == "" || !strings.HasPrefix(token, prefixRoot+"_") {
		return domain.APIToken{}, invalid("malformed")
	}
	parts := strings.SplitN(token, "_", 3)
	if len(parts) != 3 || parts[0] != prefixRoot || len(parts[1]) != prefixRandLen || parts[2] == "" {
		return domain.APIToken{}, invalid("malformed")
	}
	prefix := parts[0] + "_" + parts[1]
	tok, err := db.GetAPITokenByPrefix(ctx, s.db, prefix)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return domain.APIToken{}, invalid("unknown prefix")
		}
		return domain.APIToken{}, invalid("lookup failed")
	}
	if !secrets.EqualHash(tok.TokenHash, secrets.HashToken(token)) {
		return domain.APIToken{}, invalid("hash mismatch")
	}
	return tok, nil
}

func (s *Service) recordAudit(ctx context.Context, e audit.Event) {
	if s.audit == nil {
		return
	}
	if e.Outcome == "" {
		e.Outcome = domain.AuditOutcomeSuccess
	}
	if err := s.audit.Record(ctx, e); err != nil {
		s.log.WarnContext(ctx, "audit credential event", "err", err, "action", e.Action)
	}
}

// ViewOf converts a stored token to its API representation.
func ViewOf(t domain.APIToken) View {
	return View{
		ID:         t.ID,
		Name:       t.Name,
		Prefix:     t.Prefix,
		Scopes:     ParseScopes(t.ScopesJSON),
		AgentIDs:   ParseAgentIDs(t.AgentIDs),
		CreatedAt:  t.CreatedAt,
		ExpiresAt:  t.ExpiresAt,
		LastUsedAt: t.LastUsedAt,
		RevokedAt:  t.RevokedAt,
	}
}

// ParseScopes decodes the stored JSON scope array.
func ParseScopes(raw string) []string {
	out := []string{}
	if strings.TrimSpace(raw) == "" {
		return out
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil || out == nil {
		return []string{}
	}
	return out
}

// ParseAgentIDs decodes the stored JSON agent allowlist.
func ParseAgentIDs(raw string) []string {
	out := []string{}
	if strings.TrimSpace(raw) == "" {
		return out
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil || out == nil {
		return []string{}
	}
	return out
}

func normalizeAgentIDs(in []string) ([]string, error) {
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, raw := range in {
		id := strings.TrimSpace(raw)
		if id == "" {
			continue
		}
		if len(id) > 80 {
			return nil, errors.New("agent_id 过长")
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	if len(out) > 100 {
		return nil, errors.New("agent_ids 最多 100 个")
	}
	sort.Strings(out)
	return out, nil
}

func newToken() (prefix, secret string, err error) {
	var raw [4]byte
	if _, err = rand.Read(raw[:]); err != nil {
		return "", "", err
	}
	prefix = prefixRoot + "_" + hex.EncodeToString(raw[:])
	secret, err = secrets.RandomToken(secretBytes)
	if err != nil {
		return "", "", err
	}
	return prefix, secret, nil
}

func mustJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(b)
}

// ── HTTP handlers ───────────────────────────────────────────────────────────

// Register mounts the credential routes on mux with full paths.
func (s *Service) Register(mux *http.ServeMux) {
	mux.Handle("GET /api/credentials", auth.RequireUser(http.HandlerFunc(s.handleList)))
	mux.Handle("POST /api/credentials", auth.RequireUser(http.HandlerFunc(s.handleCreate)))
	mux.Handle("DELETE /api/credentials/{id}", auth.RequireUser(http.HandlerFunc(s.handleRevoke)))
}

func (s *Service) handleList(w http.ResponseWriter, r *http.Request) {
	p, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		httpx.WriteError(w, r, apperr.Unauthorized("请先登录"))
		return
	}
	if p.TokenID != "" {
		httpx.WriteError(w, r, apperr.Forbidden("该接口仅支持浏览器会话"))
		return
	}
	views, err := s.List(r.Context(), p.User.ID)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, views, "ok", httpx.TraceID(r.Context()))
}

func (s *Service) handleCreate(w http.ResponseWriter, r *http.Request) {
	p, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		httpx.WriteError(w, r, apperr.Unauthorized("请先登录"))
		return
	}
	if p.TokenID != "" {
		httpx.WriteError(w, r, apperr.Forbidden("该接口仅支持浏览器会话"))
		return
	}
	var in CreateInput
	if err := httpx.DecodeJSON(w, r, &in, 64<<10); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	created, err := s.Create(r.Context(), p.User.ID, in)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, created, "ok", httpx.TraceID(r.Context()))
}

func (s *Service) handleRevoke(w http.ResponseWriter, r *http.Request) {
	p, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		httpx.WriteError(w, r, apperr.Unauthorized("请先登录"))
		return
	}
	if p.TokenID != "" {
		httpx.WriteError(w, r, apperr.Forbidden("该接口仅支持浏览器会话"))
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		httpx.WriteError(w, r, apperr.Invalid("缺少凭据 id"))
		return
	}
	if err := s.Revoke(r.Context(), p.User.ID, id); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"id": id, "revoked": true}, "ok", httpx.TraceID(r.Context()))
}
