// Package virtualtokens manages admin-created, locally verified bearer tokens
// for machine integrations such as ops webhooks. Tokens have a hidden service
// identity and an explicit agent allowlist; only A2A inbound accepts them.
package virtualtokens

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/mingjiezxc/a2a-agent-hub/internal/apperr"
	"github.com/mingjiezxc/a2a-agent-hub/internal/audit"
	"github.com/mingjiezxc/a2a-agent-hub/internal/auth"
	"github.com/mingjiezxc/a2a-agent-hub/internal/db"
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
	"github.com/mingjiezxc/a2a-agent-hub/internal/secrets"
)

// TokenPrefix is the public prefix root of every virtual token. It is
// deliberately distinct from the personal access token prefix ("ahub_").
const TokenPrefix = "ahubvt_"

const (
	tokenRoot     = "ahubvt"
	prefixRandLen = 8
	secretBytes   = 32
	maxNameRunes  = 100
	maxAgentIDs   = 100
	maxAgentIDLen = 80
)

// ErrInvalidToken is wrapped by every failed verification so callers can map
// all rejection reasons to the same 401 response.
var ErrInvalidToken = errors.New("invalid virtual token")

type verifyError struct{ reason string }

func (e *verifyError) Error() string { return "invalid virtual token: " + e.reason }
func (e *verifyError) Unwrap() error { return ErrInvalidToken }

func invalid(reason string) error { return &verifyError{reason: reason} }

// AgentProvider is the narrow agent lookup the service needs to validate
// grants. It is satisfied by the agents service.
type AgentProvider interface {
	Get(ctx context.Context, id string) (*domain.Agent, error)
}

// Service owns virtual-token lifecycle and verification.
type Service struct {
	db     *sql.DB
	agents AgentProvider
	audit  audit.Recorder
	now    func() time.Time
	log    *slog.Logger
}

// New builds the virtual-token service.
func New(sqlDB *sql.DB, agents AgentProvider, recorder audit.Recorder) *Service {
	if recorder == nil {
		recorder = audit.Noop{}
	}
	return &Service{
		db:     sqlDB,
		agents: agents,
		audit:  recorder,
		now:    func() time.Time { return domain.Now() },
		log:    slog.Default(),
	}
}

// SetClock overrides the clock (tests).
func (s *Service) SetClock(now func() time.Time) {
	if now != nil {
		s.now = now
	}
}

// View is the admin-safe representation of a virtual token.
type View struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Prefix     string     `json:"prefix"`
	AgentIDs   []string   `json:"agent_ids"`
	CreatedAt  time.Time  `json:"created_at"`
	UpdatedAt  time.Time  `json:"updated_at"`
	LastUsedAt *time.Time `json:"last_used_at"`
	RevokedAt  *time.Time `json:"revoked_at"`
}

// Created is returned once from Create and is the only copy of the plaintext
// token.
type Created struct {
	View
	Token string `json:"token"`
}

// CreateInput is the POST /api/virtual-tokens payload.
type CreateInput struct {
	Name     string   `json:"name"`
	AgentIDs []string `json:"agent_ids"`
}

// UpdateInput is the PATCH /api/virtual-tokens/{id} payload. Omitted fields
// are kept; AgentIDs replaces the whole grant set when present.
type UpdateInput struct {
	Name     *string   `json:"name"`
	AgentIDs *[]string `json:"agent_ids"`
}

// Create mints a virtual token, its hidden service identity and explicit agent
// grants in one transaction. The plaintext token is returned exactly once.
func (s *Service) Create(ctx context.Context, actor domain.User, in CreateInput) (Created, error) {
	if !actor.IsAdmin() {
		return Created{}, apperr.Forbidden("需要管理员权限")
	}
	name, err := validateName(in.Name)
	if err != nil {
		return Created{}, apperr.Invalid(err.Error())
	}
	agentIDs, err := normalizeAgentIDs(in.AgentIDs)
	if err != nil {
		return Created{}, apperr.Invalid(err.Error())
	}
	if err := s.validateAgents(ctx, agentIDs); err != nil {
		return Created{}, err
	}

	now := s.now().UTC()
	var (
		lastErr error
		tok     domain.VirtualToken
		token   string
	)
	for attempt := 0; attempt < 3; attempt++ {
		prefix, secret, err := newToken()
		if err != nil {
			lastErr = err
			break
		}
		token = prefix + "_" + secret
		tok = domain.VirtualToken{
			ID:          domain.NewID("vt"),
			Name:        name,
			Prefix:      prefix,
			TokenHash:   secrets.HashToken(token),
			ActorUserID: domain.NewID("u"),
			CreatedBy:   actor.ID,
			AgentIDs:    agentIDs,
			CreatedAt:   now,
			UpdatedAt:   now,
		}
		serviceActor := domain.User{
			ID:         tok.ActorUserID,
			LarkOpenID: "virtual:" + tok.ID,
			Name:       name,
			Role:       domain.RoleMember,
			Source:     domain.UserSourceVirtual,
			Status:     "active",
			CreatedAt:  now,
		}
		lastErr = db.InsertVirtualTokenWithActor(ctx, s.db, tok, serviceActor, agentIDs)
		if lastErr == nil {
			break
		}
		if !db.IsUniqueViolation(lastErr) {
			break
		}
	}
	if lastErr != nil {
		s.recordAudit(ctx, audit.Event{
			ActorUserID: actor.ID, ActorType: "user", Action: audit.ActionVirtualTokenCreate,
			TargetType: "virtual_token", Outcome: domain.AuditOutcomeFailure,
			Reason:     "存储失败",
			DetailJSON: mustJSON(map[string]any{"name": name, "agent_ids": agentIDs}),
		})
		if db.IsForeignKeyViolation(lastErr) {
			return Created{}, apperr.Invalid("Agent 不存在")
		}
		return Created{}, apperr.Internal(lastErr)
	}

	s.recordAudit(ctx, audit.Event{
		ActorUserID: actor.ID, ActorType: "user", Action: audit.ActionVirtualTokenCreate,
		TargetType: "virtual_token", TargetID: tok.ID, Outcome: domain.AuditOutcomeSuccess,
		DetailJSON: mustJSON(map[string]any{"name": name, "agent_ids": agentIDs}),
	})
	return Created{View: ViewOf(tok), Token: token}, nil
}

// List returns every virtual token, newest first, including revoked tokens.
func (s *Service) List(ctx context.Context, actor domain.User) ([]View, error) {
	if !actor.IsAdmin() {
		return nil, apperr.Forbidden("需要管理员权限")
	}
	tokens, err := db.ListVirtualTokens(ctx, s.db)
	if err != nil {
		return nil, apperr.Internal(err)
	}
	out := make([]View, 0, len(tokens))
	for _, tok := range tokens {
		out = append(out, ViewOf(tok))
	}
	return out, nil
}

// Update changes the name and/or explicit agent grants of an active token.
func (s *Service) Update(ctx context.Context, actor domain.User, id string, in UpdateInput) (View, error) {
	if !actor.IsAdmin() {
		return View{}, apperr.Forbidden("需要管理员权限")
	}
	id = strings.TrimSpace(id)
	if in.Name == nil && in.AgentIDs == nil {
		return View{}, apperr.Invalid("没有需要更新的字段")
	}
	var name *string
	if in.Name != nil {
		validated, err := validateName(*in.Name)
		if err != nil {
			return View{}, apperr.Invalid(err.Error())
		}
		name = &validated
	}
	var agentIDs *[]string
	if in.AgentIDs != nil {
		normalized, err := normalizeAgentIDs(*in.AgentIDs)
		if err != nil {
			return View{}, apperr.Invalid(err.Error())
		}
		if err := s.validateAgents(ctx, normalized); err != nil {
			return View{}, err
		}
		agentIDs = &normalized
	}
	current, err := db.GetVirtualTokenByID(ctx, s.db, id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return View{}, apperr.NotFound("虚拟令牌不存在或已撤销")
		}
		return View{}, apperr.Internal(err)
	}
	if current.RevokedAt != nil {
		return View{}, apperr.NotFound("虚拟令牌不存在或已撤销")
	}

	now := s.now().UTC()
	ok, err := db.UpdateVirtualToken(ctx, s.db, id, name, agentIDs, now)
	if err != nil {
		s.recordAudit(ctx, audit.Event{
			ActorUserID: actor.ID, ActorType: "user", Action: audit.ActionVirtualTokenUpdate,
			TargetType: "virtual_token", TargetID: id, Outcome: domain.AuditOutcomeFailure,
			Reason: "更新失败",
		})
		if db.IsForeignKeyViolation(err) {
			return View{}, apperr.Invalid("Agent 不存在")
		}
		return View{}, apperr.Internal(err)
	}
	if !ok {
		s.recordAudit(ctx, audit.Event{
			ActorUserID: actor.ID, ActorType: "user", Action: audit.ActionVirtualTokenUpdate,
			TargetType: "virtual_token", TargetID: id, Outcome: domain.AuditOutcomeFailure,
			Reason: "虚拟令牌不存在或已撤销",
		})
		return View{}, apperr.NotFound("虚拟令牌不存在或已撤销")
	}
	updated, err := db.GetVirtualTokenByID(ctx, s.db, id)
	if err != nil {
		return View{}, apperr.Internal(err)
	}
	s.recordAudit(ctx, audit.Event{
		ActorUserID: actor.ID, ActorType: "user", Action: audit.ActionVirtualTokenUpdate,
		TargetType: "virtual_token", TargetID: id, Outcome: domain.AuditOutcomeSuccess,
		DetailJSON: mustJSON(map[string]any{"name": updated.Name, "agent_ids": updated.AgentIDs}),
	})
	return ViewOf(updated), nil
}

// Revoke disables a token while keeping its record and service-identity
// history. Revoking an unknown or already revoked token is reported as not
// found.
func (s *Service) Revoke(ctx context.Context, actor domain.User, id string) error {
	if !actor.IsAdmin() {
		return apperr.Forbidden("需要管理员权限")
	}
	id = strings.TrimSpace(id)
	ok, err := db.RevokeVirtualToken(ctx, s.db, id, s.now().UTC())
	if err != nil {
		return apperr.Internal(err)
	}
	if !ok {
		s.recordAudit(ctx, audit.Event{
			ActorUserID: actor.ID, ActorType: "user", Action: audit.ActionVirtualTokenRevoke,
			TargetType: "virtual_token", TargetID: id, Outcome: domain.AuditOutcomeFailure,
			Reason: "虚拟令牌不存在或已撤销",
		})
		return apperr.NotFound("虚拟令牌不存在或已撤销")
	}
	s.recordAudit(ctx, audit.Event{
		ActorUserID: actor.ID, ActorType: "user", Action: audit.ActionVirtualTokenRevoke,
		TargetType: "virtual_token", TargetID: id, Outcome: domain.AuditOutcomeSuccess,
	})
	return nil
}

// Verify checks a plaintext bearer token and returns the virtual caller
// principal. A valid token with no remaining grants still authenticates, but
// its principal never has wildcard agent access.
func (s *Service) Verify(ctx context.Context, token string) (auth.Principal, error) {
	tok, err := s.lookup(ctx, token)
	if err != nil {
		return auth.Principal{}, err
	}
	if tok.RevokedAt != nil {
		return auth.Principal{}, invalid("revoked")
	}
	actor, err := db.GetUserByID(ctx, s.db, tok.ActorUserID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return auth.Principal{}, invalid("actor not found")
		}
		return auth.Principal{}, invalid("actor lookup failed")
	}
	if !actor.IsServiceIdentity() || actor.Role != domain.RoleMember ||
		(actor.Status != "" && actor.Status != "active") {
		return auth.Principal{}, invalid("actor unavailable")
	}
	if err := db.TouchVirtualTokenLastUsed(ctx, s.db, tok.ID, s.now().UTC()); err != nil {
		s.log.WarnContext(ctx, "touch virtual token", "err", err, "token_id", tok.ID)
	}
	scopes := append([]string(nil), a2aScopes...)
	agentIDs := append([]string(nil), tok.AgentIDs...)
	return auth.Principal{
		User:     actor,
		TokenID:  tok.ID,
		Scopes:   scopes,
		AgentIDs: agentIDs,
		Via:      auth.ViaVirtualToken,
	}, nil
}

var a2aScopes = []string{
	domain.ScopeAgentsRead,
	domain.ScopeChatWrite,
	domain.ScopeTasksRead,
}

func (s *Service) lookup(ctx context.Context, token string) (domain.VirtualToken, error) {
	token = strings.TrimSpace(token)
	if !strings.HasPrefix(token, TokenPrefix) {
		return domain.VirtualToken{}, invalid("malformed")
	}
	parts := strings.SplitN(token, "_", 3)
	if len(parts) != 3 || parts[0] != tokenRoot || len(parts[1]) != prefixRandLen || parts[2] == "" {
		return domain.VirtualToken{}, invalid("malformed")
	}
	if _, err := hex.DecodeString(parts[1]); err != nil {
		return domain.VirtualToken{}, invalid("malformed")
	}
	prefix := parts[0] + "_" + parts[1]
	tok, err := db.GetVirtualTokenByPrefix(ctx, s.db, prefix)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return domain.VirtualToken{}, invalid("unknown prefix")
		}
		return domain.VirtualToken{}, invalid("lookup failed")
	}
	if !secrets.EqualHash(tok.TokenHash, secrets.HashToken(token)) {
		return domain.VirtualToken{}, invalid("hash mismatch")
	}
	return tok, nil
}

func (s *Service) validateAgents(ctx context.Context, agentIDs []string) error {
	if s.agents == nil {
		return apperr.Internal(errors.New("virtual tokens: agent provider is not configured"))
	}
	for _, id := range agentIDs {
		agent, err := s.agents.Get(ctx, id)
		if err != nil {
			var ae *apperr.Error
			if errors.As(err, &ae) && ae.Code == apperr.CodeNotFound {
				return apperr.Invalid("Agent 不存在: " + id)
			}
			return apperr.Internal(err)
		}
		if agent == nil {
			return apperr.Invalid("Agent 不存在: " + id)
		}
	}
	return nil
}

func validateName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" {
		return "", errors.New("虚拟令牌名称不能为空")
	}
	if utf8.RuneCountInString(name) > maxNameRunes {
		return "", errors.New("虚拟令牌名称过长")
	}
	return name, nil
}

func normalizeAgentIDs(in []string) ([]string, error) {
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, raw := range in {
		id := strings.TrimSpace(raw)
		if id == "" {
			continue
		}
		if len(id) > maxAgentIDLen {
			return nil, errors.New("agent_id 过长")
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	if len(out) == 0 {
		return nil, errors.New("至少需要授权一个 Agent")
	}
	if len(out) > maxAgentIDs {
		return nil, fmt.Errorf("最多授权 %d 个 Agent", maxAgentIDs)
	}
	sort.Strings(out)
	return out, nil
}

func newToken() (prefix, secret string, err error) {
	var raw [4]byte
	if _, err = rand.Read(raw[:]); err != nil {
		return "", "", err
	}
	prefix = TokenPrefix + hex.EncodeToString(raw[:])
	secret, err = secrets.RandomToken(secretBytes)
	if err != nil {
		return "", "", err
	}
	return prefix, secret, nil
}

// ViewOf converts a stored token to its admin representation.
func ViewOf(t domain.VirtualToken) View {
	agents := append([]string(nil), t.AgentIDs...)
	if agents == nil {
		agents = []string{}
	}
	return View{
		ID:         t.ID,
		Name:       t.Name,
		Prefix:     t.Prefix,
		AgentIDs:   agents,
		CreatedAt:  t.CreatedAt,
		UpdatedAt:  t.UpdatedAt,
		LastUsedAt: t.LastUsedAt,
		RevokedAt:  t.RevokedAt,
	}
}

func (s *Service) recordAudit(ctx context.Context, e audit.Event) {
	if s.audit == nil {
		return
	}
	if e.Outcome == "" {
		e.Outcome = domain.AuditOutcomeSuccess
	}
	if err := s.audit.Record(ctx, e); err != nil {
		s.log.WarnContext(ctx, "audit virtual token event", "err", err, "action", e.Action)
	}
}

func mustJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(b)
}
