package agents

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/mingjiezxc/a2a-agent-hub/internal/a2a"
	"github.com/mingjiezxc/a2a-agent-hub/internal/apperr"
	"github.com/mingjiezxc/a2a-agent-hub/internal/audit"
	"github.com/mingjiezxc/a2a-agent-hub/internal/config"
	"github.com/mingjiezxc/a2a-agent-hub/internal/db"
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
	"github.com/mingjiezxc/a2a-agent-hub/internal/httpx"
	"github.com/mingjiezxc/a2a-agent-hub/internal/secrets"
)

// Provider is the narrow agent lookup surface consumed by the Lark bot and the
// MCP gateway (T3/T4). agents.Service implements it.
type Provider interface {
	Get(ctx context.Context, id string) (*domain.Agent, error)
	GetByName(ctx context.Context, name string) (*domain.Agent, error)
	List(ctx context.Context) ([]domain.Agent, error)
	DefaultAgent(ctx context.Context) (*domain.Agent, error)
	Auth(ctx context.Context, a *domain.Agent) (a2a.Auth, error)
}

var _ Provider = (*Service)(nil)

// Actor is the caller recorded in audit entries.
type Actor struct {
	User      domain.User
	ActorType string
	IP        string
	UserAgent string
	TraceID   string
}

// ActorFrom builds an audit Actor from an HTTP request context.
func ActorFrom(ctx context.Context, user domain.User, actorType, ip, userAgent string) Actor {
	return Actor{User: user, ActorType: actorType, IP: ip, UserAgent: userAgent, TraceID: httpx.TraceID(ctx)}
}

// Deps are the service collaborators.
type Deps struct {
	DB     *sql.DB
	Box    *secrets.Box
	A2A    *a2a.Factory
	Audit  audit.Recorder
	Config *config.Config
}

// Service manages registered A2A agents.
type Service struct {
	db      *sql.DB
	box     *secrets.Box
	a2a     *a2a.Factory
	audit   audit.Recorder
	config  *config.Config
	repo    repo
	nowFunc func() time.Time
}

// NewService builds the agents service.
func NewService(d Deps) *Service {
	log := d.Audit
	if log == nil {
		log = audit.Noop{}
	}
	return &Service{
		db:      d.DB,
		box:     d.Box,
		a2a:     d.A2A,
		audit:   log,
		config:  d.Config,
		repo:    repo{db: d.DB},
		nowFunc: domain.Now,
	}
}

// AuthInput is the API auth payload. Token is write-only.
type AuthInput struct {
	Type       string `json:"type"`
	HeaderName string `json:"header_name"`
	Token      string `json:"token"`
}

// CreateInput is the POST /api/agents payload.
type CreateInput struct {
	Name        string     `json:"name"`
	Description string     `json:"description"`
	URL         string     `json:"url"`
	Auth        *AuthInput `json:"auth"`
}

// UpdateInput is the PATCH /api/agents/{id} payload. Omitted fields are kept.
type UpdateInput struct {
	Name        *string    `json:"name"`
	Description *string    `json:"description"`
	URL         *string    `json:"url"`
	Auth        *AuthInput `json:"auth"`
}

// A2ACLIInput is the PUT /api/agents/{id}/a2a-cli payload.
type A2ACLIInput struct {
	Enabled *bool `json:"enabled"`
}

// A2ACLIConfig is the admin view of an agent's inbound a2a CLI endpoint.
type A2ACLIConfig struct {
	Enabled        bool     `json:"enabled"`
	CardURL        string   `json:"card_url"`
	RPCURL         string   `json:"rpc_url"`
	RequiredScopes []string `json:"required_scopes"`
}

// a2aCLIRequiredScopes are the existing PAT scopes needed by a2a CLI calls.
var a2aCLIRequiredScopes = []string{
	domain.ScopeAgentsRead,
	domain.ScopeChatWrite,
	domain.ScopeTasksRead,
}

// A2ACLIConfig returns the endpoint URLs and current switch for one agent.
func (s *Service) A2ACLIConfig(ctx context.Context, id string) (A2ACLIConfig, error) {
	agent, err := s.Get(ctx, id)
	if err != nil {
		return A2ACLIConfig{}, err
	}
	base := ""
	if s.config != nil {
		base = strings.TrimRight(s.config.PublicBaseURL, "/")
	}
	escaped := url.PathEscape(agent.ID)
	return A2ACLIConfig{
		Enabled:        agent.A2ACLIEnabled,
		CardURL:        base + "/a2a/agents/" + escaped + "/.well-known/agent-card.json",
		RPCURL:         base + "/a2a/agents/" + escaped + "/rpc",
		RequiredScopes: append([]string(nil), a2aCLIRequiredScopes...),
	}, nil
}

// SetA2ACLIEnabled toggles the inbound endpoint without re-resolving the card.
func (s *Service) SetA2ACLIEnabled(ctx context.Context, actor Actor, id string, enabled bool) (*domain.Agent, error) {
	agent, err := s.repo.get(ctx, id)
	if err != nil {
		return nil, err
	}
	now := s.nowFunc()
	if err := s.repo.setA2ACLIEnabled(ctx, agent.ID, enabled, now); err != nil {
		return nil, err
	}
	agent.A2ACLIEnabled = enabled
	agent.UpdatedAt = now
	s.record(ctx, actor, audit.ActionAgentA2ACLIUpdate, agent.ID, domain.AuditOutcomeSuccess, "", map[string]any{
		"enabled": enabled,
	})
	s.invalidate(agent.ID)
	return agent, nil
}

// List returns every registered agent, newest first.
func (s *Service) List(ctx context.Context) ([]domain.Agent, error) {
	return s.repo.list(ctx)
}

// ListBySource returns the agents linked to one source.
func (s *Service) ListBySource(ctx context.Context, sourceID string) ([]domain.Agent, error) {
	sourceID = strings.TrimSpace(sourceID)
	if sourceID == "" {
		return nil, nil
	}
	return s.repo.listBySource(ctx, sourceID)
}

// Get loads one agent by id.
func (s *Service) Get(ctx context.Context, id string) (*domain.Agent, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, ErrNotFound
	}
	return s.repo.get(ctx, id)
}

// GetByName resolves an agent by name (case-insensitive). The MCP gateway
// accepts either an id or a unique name.
func (s *Service) GetByName(ctx context.Context, name string) (*domain.Agent, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, ErrNotFound
	}
	a, err := s.repo.getByName(ctx, name)
	if err != nil {
		return nil, err
	}
	if a == nil {
		return nil, ErrNotFound
	}
	return a, nil
}

// Resolve looks an agent up by id first, then by name.
func (s *Service) Resolve(ctx context.Context, ref string) (*domain.Agent, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return nil, ErrNotFound
	}
	if strings.HasPrefix(ref, "ag_") {
		return s.Get(ctx, ref)
	}
	if a, err := s.Get(ctx, ref); err == nil {
		return a, nil
	}
	return s.GetByName(ctx, ref)
}

// DefaultAgent returns the fallback agent for entry points that do not carry an
// explicit agent choice: the oldest online agent, else the oldest agent.
func (s *Service) DefaultAgent(ctx context.Context) (*domain.Agent, error) {
	return s.repo.defaultAgent(ctx)
}

const (
	// maxAccessUsers / maxAccessGroups cap each ACL list so one request cannot
	// rewrite an unbounded policy.
	maxAccessUsers  = 500
	maxAccessGroups = 500
	// userStatusActive is the users.status value that may use the hub.
	userStatusActive = "active"
)

// AccessInput is the PUT /api/agents/{id}/access payload. It replaces the whole
// policy: an omitted list is stored as empty.
type AccessInput struct {
	Mode        string   `json:"mode"`
	Allow       []string `json:"allow_user_ids"`
	Deny        []string `json:"deny_user_ids"`
	AllowGroups []string `json:"allow_group_ids"`
	DenyGroups  []string `json:"deny_group_ids"`
}

// AccessView is the admin representation of one agent ACL. Every list is always
// non-nil so the JSON shape is stable.
type AccessView struct {
	Mode        string                  `json:"mode"`
	Allow       []domain.UserBrief      `json:"allow"`
	Deny        []domain.UserBrief      `json:"deny"`
	AllowGroups []domain.UserGroupBrief `json:"allow_groups"`
	DenyGroups  []domain.UserGroupBrief `json:"deny_groups"`
}

// AccessPolicy returns the ACL of one agent with resolved user briefs.
func (s *Service) AccessPolicy(ctx context.Context, agentID string) (AccessView, error) {
	agentID = strings.TrimSpace(agentID)
	if agentID == "" {
		return AccessView{}, ErrNotFound
	}
	mode, entries, err := db.ListAgentAccess(ctx, s.db, agentID)
	if errors.Is(err, sql.ErrNoRows) {
		return AccessView{}, ErrNotFound
	}
	if err != nil {
		return AccessView{}, apperr.Internal(err)
	}
	groups, err := db.ListAgentGroupAccess(ctx, s.db, agentID)
	if err != nil {
		return AccessView{}, apperr.Internal(err)
	}
	view := AccessView{
		Mode:        normalizeAccessMode(mode),
		Allow:       []domain.UserBrief{},
		Deny:        []domain.UserBrief{},
		AllowGroups: []domain.UserGroupBrief{},
		DenyGroups:  []domain.UserGroupBrief{},
	}
	for _, entry := range entries {
		switch entry.Effect {
		case domain.AgentAccessAllow:
			view.Allow = append(view.Allow, entry.User)
		case domain.AgentAccessDeny:
			view.Deny = append(view.Deny, entry.User)
		}
	}
	for _, entry := range groups {
		switch entry.Effect {
		case domain.AgentAccessAllow:
			view.AllowGroups = append(view.AllowGroups, entry.Group)
		case domain.AgentAccessDeny:
			view.DenyGroups = append(view.DenyGroups, entry.Group)
		}
	}
	return view, nil
}

// SetAccess validates and atomically replaces the ACL of one agent.
func (s *Service) SetAccess(ctx context.Context, actor Actor, agentID string, in AccessInput) error {
	agentID = strings.TrimSpace(agentID)
	if agentID == "" {
		return ErrNotFound
	}
	if _, err := s.repo.get(ctx, agentID); err != nil {
		return err
	}

	mode := strings.ToLower(strings.TrimSpace(in.Mode))
	if mode != domain.AgentAccessOpen && mode != domain.AgentAccessRestricted {
		return apperr.Invalid("访问模式必须为 open 或 restricted")
	}
	allow := normalizeAccessIDs(in.Allow)
	deny := normalizeAccessIDs(in.Deny)
	allowGroups := normalizeAccessIDs(in.AllowGroups)
	denyGroups := normalizeAccessIDs(in.DenyGroups)
	if len(allow) > maxAccessUsers || len(deny) > maxAccessUsers {
		return apperr.Invalid(fmt.Sprintf("白名单和黑名单最多各 %d 人", maxAccessUsers))
	}
	if len(allowGroups) > maxAccessGroups || len(denyGroups) > maxAccessGroups {
		return apperr.Invalid(fmt.Sprintf("白名单组和黑名单组最多各 %d 个", maxAccessGroups))
	}
	if err := s.validateAccessUsers(ctx, allow, deny); err != nil {
		return err
	}
	if err := s.validateAccessGroups(ctx, allowGroups, denyGroups); err != nil {
		return err
	}

	now := s.nowFunc()
	entries := make([]domain.AgentAccessEntry, 0, len(allow)+len(deny))
	for _, userID := range allow {
		entries = append(entries, domain.AgentAccessEntry{
			AgentID: agentID, UserID: userID, Effect: domain.AgentAccessAllow,
			CreatedBy: actor.User.ID, CreatedAt: now,
		})
	}
	for _, userID := range deny {
		entries = append(entries, domain.AgentAccessEntry{
			AgentID: agentID, UserID: userID, Effect: domain.AgentAccessDeny,
			CreatedBy: actor.User.ID, CreatedAt: now,
		})
	}
	groupEntries := make([]domain.AgentGroupAccessEntry, 0, len(allowGroups)+len(denyGroups))
	for _, groupID := range allowGroups {
		groupEntries = append(groupEntries, domain.AgentGroupAccessEntry{
			AgentID: agentID, GroupID: groupID, Effect: domain.AgentAccessAllow,
			CreatedBy: actor.User.ID, CreatedAt: now,
		})
	}
	for _, groupID := range denyGroups {
		groupEntries = append(groupEntries, domain.AgentGroupAccessEntry{
			AgentID: agentID, GroupID: groupID, Effect: domain.AgentAccessDeny,
			CreatedBy: actor.User.ID, CreatedAt: now,
		})
	}
	if err := db.ReplaceAgentAccess(ctx, s.db, agentID, mode, entries, groupEntries); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return apperr.Internal(err)
	}
	s.record(ctx, actor, audit.ActionAgentAccessUpdate, agentID, domain.AuditOutcomeSuccess, "", map[string]any{
		"mode":              mode,
		"allow_count":       len(allow),
		"deny_count":        len(deny),
		"allow_user_ids":    allow,
		"deny_user_ids":     deny,
		"allow_group_count": len(allowGroups),
		"deny_group_count":  len(denyGroups),
		"allow_group_ids":   allowGroups,
		"deny_group_ids":    denyGroups,
	})
	return nil
}

// CanUseAgent reports whether userID may use agentID: active admins always may,
// missing or disabled users never may, otherwise a deny entry wins over an allow
// entry and an open mode only denies explicit entries. Virtual-token service
// identities are governed solely by their token's explicit grants.
func (s *Service) CanUseAgent(ctx context.Context, userID, agentID string) (bool, error) {
	user, err := s.activeUser(ctx, userID)
	if err != nil {
		return false, err
	}
	if user == nil {
		return false, nil
	}
	if user.IsServiceIdentity() {
		allowed, err := db.VirtualTokenAllowsAgent(ctx, s.db, user.ID, agentID)
		if err != nil {
			return false, apperr.Internal(err)
		}
		return allowed, nil
	}
	if user.IsAdmin() {
		return true, nil
	}
	agentID = strings.TrimSpace(agentID)
	modes, err := db.ListAgentAccessModes(ctx, s.db, []string{agentID})
	if err != nil {
		return false, apperr.Internal(err)
	}
	mode, ok := modes[agentID]
	if !ok {
		// A missing agent stays "no access" rather than a server error.
		return false, nil
	}
	effects, err := db.ListAgentAccessEffects(ctx, s.db, agentID)
	if err != nil {
		return false, apperr.Internal(err)
	}
	groupIDs, err := db.ListUserGroupIDs(ctx, s.db, user.ID)
	if err != nil {
		return false, apperr.Internal(err)
	}
	return accessFacts{Mode: mode, Effects: effects, GroupIDs: groupIDs}.allowed(user.ID), nil
}

// FilterAllowed keeps the agents the user may use, preserving their order.
func (s *Service) FilterAllowed(ctx context.Context, userID string, agents []domain.Agent) ([]domain.Agent, error) {
	out := make([]domain.Agent, 0, len(agents))
	user, err := s.activeUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	if user == nil {
		return out, nil
	}
	if user.IsServiceIdentity() {
		allowedIDs, err := db.VirtualTokenAllowedAgentIDs(ctx, s.db, user.ID)
		if err != nil {
			return nil, apperr.Internal(err)
		}
		allowed := make(map[string]struct{}, len(allowedIDs))
		for _, id := range allowedIDs {
			allowed[id] = struct{}{}
		}
		for _, agent := range agents {
			if _, ok := allowed[agent.ID]; ok {
				out = append(out, agent)
			}
		}
		return out, nil
	}
	if user.IsAdmin() {
		return append(out, agents...), nil
	}
	ids := make([]string, 0, len(agents))
	for _, agent := range agents {
		ids = append(ids, agent.ID)
	}
	grouped, err := db.ListAgentAccessEffectsForAgents(ctx, s.db, ids)
	if err != nil {
		return nil, apperr.Internal(err)
	}
	// The stored mode is authoritative; the caller-provided value is only a
	// fallback for synthetic lists that are not backed by the agents table.
	modes, err := db.ListAgentAccessModes(ctx, s.db, ids)
	if err != nil {
		return nil, apperr.Internal(err)
	}
	groupIDs, err := db.ListUserGroupIDs(ctx, s.db, user.ID)
	if err != nil {
		return nil, apperr.Internal(err)
	}
	for _, agent := range agents {
		mode := modes[agent.ID]
		if mode == "" {
			mode = agent.AccessMode
		}
		facts := accessFacts{Mode: mode, Effects: grouped[agent.ID], GroupIDs: groupIDs}
		if facts.allowed(user.ID) {
			out = append(out, agent)
		}
	}
	return out, nil
}

// activeUser loads a user that may hold access. A nil user means missing or
// disabled; ACL callers treat both as "no access" without a server error.
func (s *Service) activeUser(ctx context.Context, userID string) (*domain.User, error) {
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return nil, nil
	}
	user, err := db.GetUserByID(ctx, s.db, userID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, apperr.Internal(err)
	}
	if user.Status != userStatusActive {
		return nil, nil
	}
	return &user, nil
}

// validateAccessUsers rejects a user that appears in both lists and any id that
// no longer exists, reading only the requested rows.
func (s *Service) validateAccessUsers(ctx context.Context, allow, deny []string) error {
	if len(allow) == 0 && len(deny) == 0 {
		return nil
	}
	allowSet := make(map[string]struct{}, len(allow))
	for _, id := range allow {
		allowSet[id] = struct{}{}
	}
	for _, id := range deny {
		if _, ok := allowSet[id]; ok {
			return apperr.Invalid("同一用户不能同时出现在白名单和黑名单中")
		}
	}
	combined := make([]string, 0, len(allow)+len(deny))
	combined = append(combined, allow...)
	combined = append(combined, deny...)
	missing, err := db.MissingUserIDs(ctx, s.db, combined)
	if err != nil {
		return apperr.Internal(err)
	}
	if len(missing) > 0 {
		return apperr.Invalid("所选用户不存在或已被删除: " + truncate(strings.Join(missing, ", "), 200))
	}
	return nil
}

// validateAccessGroups rejects a group that appears in both lists and any id
// that no longer exists.
func (s *Service) validateAccessGroups(ctx context.Context, allow, deny []string) error {
	if len(allow) == 0 && len(deny) == 0 {
		return nil
	}
	allowSet := make(map[string]struct{}, len(allow))
	for _, id := range allow {
		allowSet[id] = struct{}{}
	}
	for _, id := range deny {
		if _, ok := allowSet[id]; ok {
			return apperr.Invalid("同一用户组不能同时出现在白名单和黑名单中")
		}
	}
	combined := make([]string, 0, len(allow)+len(deny))
	combined = append(combined, allow...)
	combined = append(combined, deny...)
	missing, err := db.MissingGroupIDs(ctx, s.db, combined)
	if err != nil {
		return apperr.Internal(err)
	}
	if len(missing) > 0 {
		return apperr.Invalid("所选用户组不存在或已被删除: " + truncate(strings.Join(missing, ", "), 200))
	}
	return nil
}

// Auth decrypts the stored credential for outbound calls.
func (s *Service) Auth(ctx context.Context, a *domain.Agent) (a2a.Auth, error) {
	if a == nil {
		return a2a.Auth{}, apperr.Invalid("Agent 为空")
	}
	auth := a2a.Auth{Type: a.AuthType, HeaderName: a.AuthHeaderName}
	if auth.Type == "" {
		auth.Type = a2a.AuthNone
	}
	if auth.Type == a2a.AuthNone || a.AuthSecretEnc == "" {
		return a2a.Auth{Type: a2a.AuthNone}, nil
	}
	if s.box == nil {
		return a2a.Auth{}, apperr.Internal(fmt.Errorf("secrets box 未初始化"))
	}
	token, err := s.box.Decrypt(a.AuthSecretEnc)
	if err != nil {
		return a2a.Auth{}, apperr.Internal(fmt.Errorf("解密 Agent 凭据失败: %w", err))
	}
	auth.Token = token
	return auth, nil
}

// Create validates the URL, resolves the card synchronously and stores the
// agent even when card resolution fails (status=error).
func (s *Service) Create(ctx context.Context, actor Actor, in CreateInput) (*domain.Agent, error) {
	targetURL := strings.TrimSpace(in.URL)
	if targetURL == "" {
		return nil, apperr.Invalid("Agent 地址不能为空")
	}
	if err := s.validateTarget(ctx, targetURL); err != nil {
		return nil, err
	}
	existing, err := s.repo.getByURL(ctx, targetURL)
	if err != nil {
		return nil, err
	}
	if existing != nil {
		return nil, apperr.Conflict("该地址的 Agent 已存在")
	}

	authType, headerName, token, err := normalizeAuth(in.Auth, "", "")
	if err != nil {
		return nil, err
	}
	secretEnc, err := s.encryptSecret(token)
	if err != nil {
		return nil, err
	}

	now := s.nowFunc()
	agent := domain.Agent{
		ID:             domain.NewID("ag"),
		Name:           strings.TrimSpace(in.Name),
		Description:    strings.TrimSpace(in.Description),
		URL:            targetURL,
		CardURL:        a2a.CardURLFor(targetURL),
		AuthType:       authType,
		AuthHeaderName: headerName,
		AuthSecretEnc:  secretEnc,
		Status:         domain.AgentStatusUnknown,
		CreatedBy:      actor.User.ID,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	plainAuth := a2a.Auth{Type: authType, HeaderName: headerName, Token: token}
	s.resolveInto(ctx, &agent, plainAuth)
	if agent.Name == "" {
		agent.Name = fallbackName(agent.URL, agent.ID)
	}

	if err := s.repo.insert(ctx, agent); err != nil {
		if db.IsUniqueViolation(err) {
			return nil, apperr.Conflict("该地址的 Agent 已存在")
		}
		return nil, apperr.Internal(err)
	}
	s.record(ctx, actor, audit.ActionAgentCreate, agent.ID, domain.AuditOutcomeSuccess, "", map[string]any{
		"url":    agent.URL,
		"status": agent.Status,
	})
	s.invalidate(agent.ID)
	return &agent, nil
}

// Update applies a partial update. An omitted auth.token keeps the stored one.
func (s *Service) Update(ctx context.Context, actor Actor, id string, in UpdateInput) (*domain.Agent, error) {
	agent, err := s.repo.get(ctx, id)
	if err != nil {
		return nil, err
	}
	changed := map[string]any{}

	if in.Name != nil {
		agent.Name = strings.TrimSpace(*in.Name)
		changed["name"] = agent.Name
	}
	if in.Description != nil {
		agent.Description = strings.TrimSpace(*in.Description)
		changed["description"] = agent.Description
	}
	urlChanged := false
	if in.URL != nil {
		newURL := strings.TrimSpace(*in.URL)
		if newURL != agent.URL {
			if err := s.validateTarget(ctx, newURL); err != nil {
				return nil, err
			}
			existing, err := s.repo.getByURL(ctx, newURL)
			if err != nil {
				return nil, err
			}
			if existing != nil && existing.ID != agent.ID {
				return nil, apperr.Conflict("该地址的 Agent 已存在")
			}
			agent.URL = newURL
			agent.CardURL = a2a.CardURLFor(newURL)
			urlChanged = true
			changed["url"] = newURL
		}
	}

	authChanged := false
	if in.Auth != nil {
		authType, headerName, token, err := normalizeAuth(in.Auth, agent.AuthType, agent.AuthHeaderName)
		if err != nil {
			return nil, err
		}
		switch authType {
		case a2a.AuthNone:
			if agent.AuthSecretEnc != "" || agent.AuthHeaderName != "" {
				authChanged = true
			}
			agent.AuthType = a2a.AuthNone
			agent.AuthHeaderName = ""
			agent.AuthSecretEnc = ""
		default:
			if authType != agent.AuthType || headerName != agent.AuthHeaderName || token != "" {
				authChanged = true
			}
			agent.AuthType = authType
			agent.AuthHeaderName = headerName
			if token != "" {
				enc, err := s.encryptSecret(token)
				if err != nil {
					return nil, err
				}
				agent.AuthSecretEnc = enc
			}
		}
		changed["auth_type"] = agent.AuthType
	}
	if len(changed) > 0 {
		changed["auth_changed"] = authChanged
	}

	plainAuth, err := s.Auth(ctx, agent)
	if err != nil {
		return nil, err
	}
	// The console always sends the URL on edit and expects the card to be
	// re-resolved; a rename-only PATCH keeps the stored card.
	if in.URL != nil || urlChanged || authChanged || len(agent.CardJSON) == 0 {
		s.resolveInto(ctx, agent, plainAuth)
	}
	agent.UpdatedAt = s.nowFunc()
	if err := s.repo.update(ctx, *agent); err != nil {
		return nil, err
	}
	s.record(ctx, actor, audit.ActionAgentUpdate, agent.ID, domain.AuditOutcomeSuccess, "", changed)
	s.invalidate(agent.ID)
	return agent, nil
}

// Delete removes an agent. Conversations block the delete unless cascade is set.
func (s *Service) Delete(ctx context.Context, actor Actor, id string, cascade bool) error {
	agent, err := s.repo.get(ctx, id)
	if err != nil {
		return err
	}
	conversations, err := s.repo.countConversations(ctx, id)
	if err != nil {
		return apperr.Internal(err)
	}
	if conversations > 0 && !cascade {
		return apperr.Conflict(fmt.Sprintf("该 Agent 下存在 %d 个会话，确认删除请携带 cascade=true", conversations))
	}
	if err := s.repo.delete(ctx, id); err != nil {
		return err
	}
	s.invalidate(id)
	s.record(ctx, actor, audit.ActionAgentDelete, id, domain.AuditOutcomeSuccess, "", map[string]any{
		"url":           agent.URL,
		"conversations": conversations,
		"cascade":       cascade,
	})
	return nil
}

// Refresh re-resolves the agent card and records the audit event.
func (s *Service) Refresh(ctx context.Context, actor Actor, id string) (*domain.Agent, error) {
	agent, err := s.RefreshCard(ctx, id)
	if err != nil {
		return nil, err
	}
	outcome := domain.AuditOutcomeSuccess
	reason := ""
	if agent.Status == domain.AgentStatusError {
		outcome = domain.AuditOutcomeFailure
		reason = agent.StatusDetail
	}
	s.record(ctx, actor, audit.ActionAgentRefresh, agent.ID, outcome, reason, map[string]any{
		"url":    agent.URL,
		"status": agent.Status,
	})
	return agent, nil
}

// RefreshCard re-resolves the agent card without writing an audit event. The
// source sync calls it per discovered agent, where one sync audit row is enough.
func (s *Service) RefreshCard(ctx context.Context, id string) (*domain.Agent, error) {
	agent, err := s.repo.get(ctx, id)
	if err != nil {
		return nil, err
	}
	plainAuth, err := s.Auth(ctx, agent)
	if err != nil {
		return nil, err
	}
	s.resolveInto(ctx, agent, plainAuth)
	agent.UpdatedAt = s.nowFunc()
	if err := s.repo.update(ctx, *agent); err != nil {
		return nil, err
	}
	s.invalidate(agent.ID)
	return agent, nil
}

// ImportInput is one discovered agent the source sync wants to register. It
// deliberately skips card resolution: the sync refreshes the cards afterwards
// with a bounded worker pool.
type ImportInput struct {
	Name        string
	Description string
	URL         string
	// AccessMode is the source's default ACL for new agents.
	AccessMode  string
	SourceID    string
	SourceRef   string
	SourceState string
	SourceMeta  string
}

// Import registers a discovered agent without resolving its card. It returns
// created=false when the URL is already registered (the caller adopts the row).
func (s *Service) Import(ctx context.Context, actor Actor, in ImportInput) (*domain.Agent, bool, error) {
	targetURL := strings.TrimSpace(in.URL)
	if targetURL == "" {
		return nil, false, apperr.Invalid("Agent 地址不能为空")
	}
	if err := s.validateTarget(ctx, targetURL); err != nil {
		return nil, false, err
	}
	existing, err := s.repo.getByURL(ctx, targetURL)
	if err != nil {
		return nil, false, err
	}
	if existing != nil {
		return existing, false, nil
	}

	now := s.nowFunc()
	state := strings.TrimSpace(in.SourceState)
	if state == "" {
		state = domain.AgentSourceStateActive
	}
	accessMode := strings.TrimSpace(in.AccessMode)
	if accessMode != domain.AgentAccessRestricted {
		accessMode = domain.AgentAccessOpen
	}
	agent := domain.Agent{
		ID:          domain.NewID("ag"),
		Name:        strings.TrimSpace(in.Name),
		Description: strings.TrimSpace(in.Description),
		URL:         targetURL,
		CardURL:     a2a.CardURLFor(targetURL),
		AuthType:    domain.AuthTypeNone,
		Status:      domain.AgentStatusUnknown,
		AccessMode:  accessMode,
		SourceID:    strings.TrimSpace(in.SourceID),
		SourceRef:   strings.TrimSpace(in.SourceRef),
		SourceState: state,
		SourceMeta:  in.SourceMeta,
		CreatedBy:   actor.User.ID,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	if agent.Name == "" {
		agent.Name = strings.TrimSpace(in.SourceRef)
	}
	if err := s.repo.insert(ctx, agent); err != nil {
		if db.IsUniqueViolation(err) {
			return nil, false, apperr.Conflict("该地址的 Agent 已存在")
		}
		return nil, false, apperr.Internal(err)
	}
	s.record(ctx, actor, audit.ActionAgentCreate, agent.ID, domain.AuditOutcomeSuccess, "", map[string]any{
		"url":         agent.URL,
		"status":      agent.Status,
		"access_mode": agent.AccessMode,
		"source_ref":  agent.SourceRef,
	})
	s.invalidate(agent.ID)
	return &agent, true, nil
}

// LinkPatch is the discovery link the source sync applies to an existing agent.
// ClearAuth clears gateway credentials when the source talks to the controller
// directly (no per-agent key).
type LinkPatch struct {
	SourceID    string
	SourceRef   string
	SourceState string
	SourceMeta  string
	// Description fills an empty hub description; a non-empty one is kept.
	Description string
	URL         string
	ClearAuth   bool
}

// LinkSource converges one agent onto a source. It reports whether anything
// changed so the sync can distinguish adopted/updated rows.
func (s *Service) LinkSource(ctx context.Context, actor Actor, id string, patch LinkPatch) (*domain.Agent, bool, error) {
	agent, err := s.repo.get(ctx, id)
	if err != nil {
		return nil, false, err
	}
	if patch.SourceID != "" && agent.SourceID != "" && agent.SourceID != patch.SourceID {
		return nil, false, ErrSourceConflict
	}
	changed := false
	if patch.SourceID != "" && agent.SourceID != patch.SourceID {
		agent.SourceID = patch.SourceID
		changed = true
	}
	if patch.SourceRef != "" && agent.SourceRef != patch.SourceRef {
		agent.SourceRef = patch.SourceRef
		changed = true
	}
	if patch.SourceState != "" && agent.SourceState != patch.SourceState {
		agent.SourceState = patch.SourceState
		changed = true
	}
	if patch.SourceMeta != "" && agent.SourceMeta != patch.SourceMeta {
		agent.SourceMeta = patch.SourceMeta
		changed = true
	}
	if desc := strings.TrimSpace(patch.Description); desc != "" && strings.TrimSpace(agent.Description) == "" {
		agent.Description = desc
		changed = true
	}
	urlChanged := false
	if target := strings.TrimSpace(patch.URL); target != "" && target != agent.URL {
		if err := s.validateTarget(ctx, target); err != nil {
			return nil, false, err
		}
		agent.URL = target
		agent.CardURL = a2a.CardURLFor(target)
		urlChanged = true
		changed = true
	}
	authCleared := false
	if patch.ClearAuth && (agent.AuthType != domain.AuthTypeNone || agent.AuthSecretEnc != "" || agent.AuthHeaderName != "") {
		agent.AuthType = domain.AuthTypeNone
		agent.AuthHeaderName = ""
		agent.AuthSecretEnc = ""
		authCleared = true
		changed = true
	}
	if !changed {
		return agent, false, nil
	}
	agent.UpdatedAt = s.nowFunc()
	if err := s.repo.updateSourceLink(ctx, *agent); err != nil {
		return nil, false, err
	}
	if urlChanged || authCleared {
		s.invalidate(agent.ID)
	}
	s.record(ctx, actor, audit.ActionAgentUpdate, agent.ID, domain.AuditOutcomeSuccess, "", map[string]any{
		"source_ref":   agent.SourceRef,
		"url":          agent.URL,
		"url_changed":  urlChanged,
		"auth_cleared": authCleared,
	})
	return agent, true, nil
}

// MarkSourceMissing keeps the row (and its conversations/ACL) but records that
// the upstream agent disappeared. The next sync reactivates it if it returns.
func (s *Service) MarkSourceMissing(ctx context.Context, actor Actor, id, detail string) (bool, error) {
	agent, err := s.repo.get(ctx, id)
	if err != nil {
		return false, err
	}
	if agent.SourceState == domain.AgentSourceStateMissing && agent.Status == domain.AgentStatusOffline {
		return false, nil
	}
	agent.SourceState = domain.AgentSourceStateMissing
	agent.Status = domain.AgentStatusOffline
	agent.StatusDetail = truncate(detail, 500)
	agent.UpdatedAt = s.nowFunc()
	if err := s.repo.updateSourceLink(ctx, *agent); err != nil {
		return false, err
	}
	s.invalidate(agent.ID)
	s.record(ctx, actor, audit.ActionAgentUpdate, agent.ID, domain.AuditOutcomeSuccess, "source_missing", map[string]any{
		"source_ref": agent.SourceRef,
	})
	return true, nil
}

// UnlinkSource detaches every agent of a source without deleting the agents.
func (s *Service) UnlinkSource(ctx context.Context, sourceID string) (int64, error) {
	return db.ClearAgentSourceLinks(ctx, s.db, sourceID, s.nowFunc())
}

// ToDTO renders the public representation used by the API and other services.
func (s *Service) ToDTO(ctx context.Context, agent domain.Agent, withCard bool) AgentDTO {
	meta := ParseCardMeta(agent.CardJSON)
	dto := AgentDTO{
		ID:              agent.ID,
		Name:            agent.Name,
		Description:     agent.Description,
		URL:             agent.URL,
		CardURL:         agent.CardURL,
		ProtocolVersion: agent.ProtocolVersion,
		Transport:       agent.Transport,
		Status:          agent.Status,
		StatusDetail:    agent.StatusDetail,
		AccessMode:      normalizeAccessMode(agent.AccessMode),
		A2ACLIEnabled:   agent.A2ACLIEnabled,
		AuthType:        agent.AuthType,
		AuthHeaderName:  agent.AuthHeaderName,
		HasAuth:         agent.AuthSecretEnc != "",
		Skills:          meta.Skills,
		Capabilities:    meta.Capabilities,
		Interfaces:      meta.Interfaces,
		CreatedAt:       agent.CreatedAt,
		UpdatedAt:       agent.UpdatedAt,
		LastCheckedAt:   agent.LastCheckedAt,
	}
	if agent.AuthType == "" {
		dto.AuthType = domain.AuthTypeNone
	}
	if count, err := s.repo.countMCPServers(ctx, agent.ID); err == nil {
		dto.MCPServerCount = count
	}
	kagentMeta := ParseKagentMeta(agent.SourceMeta)
	if agent.SourceID != "" {
		dto.Source = &AgentSourceBrief{
			ID:        agent.SourceID,
			Name:      agent.SourceName,
			Kind:      agent.SourceKind,
			ClusterID: agent.SourceClusterID,
			Ref:       agent.SourceRef,
			State:     agent.SourceState,
			Ready:     kagentMeta != nil && kagentMeta.Ready,
		}
	}
	if withCard {
		dto.Card = RawCard(agent.CardJSON)
		dto.Kagent = kagentMeta
	}
	return dto
}

// validateTarget applies the SSRF policy used for outbound A2A traffic.
func (s *Service) validateTarget(ctx context.Context, raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return apperr.Invalid("Agent 地址格式不正确")
	}
	if s.a2a == nil {
		return nil
	}
	if err := s.a2a.ValidateURL(ctx, raw); err != nil {
		return apperr.Invalid(err.Error())
	}
	return nil
}

// resolveInto fetches the card and fills the card/status fields. Failures are
// recorded in status/status_detail instead of aborting the request.
func (s *Service) resolveInto(ctx context.Context, agent *domain.Agent, auth a2a.Auth) {
	now := s.nowFunc()
	agent.LastCheckedAt = &now
	if s.a2a == nil {
		agent.Status = domain.AgentStatusUnknown
		return
	}
	traceHeaders := map[string]string{}
	if tp := a2a.TraceparentFromContext(ctx); tp != "" {
		traceHeaders[a2a.HeaderTraceparent] = tp
	}
	timeout := 15 * time.Second
	if s.config != nil && s.config.A2ACardTimeout > 0 {
		timeout = s.config.A2ACardTimeout
	}
	resolveCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	resolved, err := s.a2a.ResolveCardWithTrace(resolveCtx, agent.URL, auth, traceHeaders)
	if err != nil {
		agent.Status = domain.AgentStatusError
		agent.StatusDetail = truncate(err.Error(), 500)
		if agent.CardURL == "" {
			agent.CardURL = a2a.CardURLFor(agent.URL)
		}
		return
	}
	rawCard := resolved.JSON
	if agent.SourceID != "" {
		// kagent cards advertise the public gateway URL; a source-linked agent
		// talks to the controller directly, so pin the JSON-RPC interface.
		if pinned, pinErr := a2a.PinJSONRPCInterfaces(rawCard, agent.URL); pinErr == nil {
			rawCard = pinned
		}
	}
	agent.CardJSON = a2a.CardRawJSON(rawCard)
	agent.CardURL = resolved.CardURL
	agent.ProtocolVersion = resolved.ProtocolVersion
	agent.Transport = resolved.Transport
	if resolved.Card == nil || len(resolved.Card.SupportedInterfaces) == 0 {
		agent.Status = domain.AgentStatusError
		agent.StatusDetail = "Agent Card 未声明可用的通信接口（supportedInterfaces 为空）"
		return
	}
	agent.Status = domain.AgentStatusOnline
	agent.StatusDetail = ""
	if strings.TrimSpace(agent.Name) == "" {
		agent.Name = strings.TrimSpace(resolved.Card.Name)
	}
	if strings.TrimSpace(agent.Description) == "" {
		agent.Description = strings.TrimSpace(resolved.Card.Description)
	}
}

func (s *Service) encryptSecret(token string) (string, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return "", nil
	}
	if s.box == nil {
		return "", apperr.Internal(fmt.Errorf("secrets box 未初始化"))
	}
	enc, err := s.box.Encrypt(token)
	if err != nil {
		return "", apperr.Internal(fmt.Errorf("加密 Agent 凭据失败: %w", err))
	}
	return enc, nil
}

func (s *Service) invalidate(agentID string) {
	if s.a2a != nil {
		s.a2a.Invalidate(agentID)
	}
}

func (s *Service) record(ctx context.Context, actor Actor, action, targetID, outcome, reason string, detail map[string]any) {
	if s.audit == nil {
		return
	}
	actorType := actor.ActorType
	if actorType == "" {
		actorType = "user"
	}
	detailJSON := ""
	if len(detail) > 0 {
		if raw, err := json.Marshal(detail); err == nil {
			detailJSON = string(raw)
		}
	}
	_ = s.audit.Record(ctx, audit.Event{
		ActorUserID: actor.User.ID,
		ActorType:   actorType,
		Action:      action,
		TargetType:  "agent",
		TargetID:    targetID,
		Outcome:     outcome,
		Reason:      truncate(reason, 500),
		IP:          actor.IP,
		UserAgent:   truncate(actor.UserAgent, 300),
		DetailJSON:  detailJSON,
		TraceID:     actor.TraceID,
	})
}

// normalizeAuth validates the requested auth mode. existing* lets updates keep
// the stored secret when the payload omits the token.
func normalizeAuth(in *AuthInput, existingType, existingHeader string) (authType, headerName, token string, err error) {
	if in == nil {
		if existingType == "" {
			return a2a.AuthNone, "", "", nil
		}
		return existingType, existingHeader, "", nil
	}
	authType = strings.ToLower(strings.TrimSpace(in.Type))
	if authType == "" {
		if existingType == "" {
			authType = a2a.AuthNone
		} else {
			authType = existingType
		}
	}
	switch authType {
	case a2a.AuthNone:
		return a2a.AuthNone, "", "", nil
	case a2a.AuthBearer:
		return a2a.AuthBearer, "", strings.TrimSpace(in.Token), nil
	case a2a.AuthHeader:
		headerName = strings.TrimSpace(in.HeaderName)
		if headerName == "" {
			headerName = strings.TrimSpace(existingHeader)
		}
		if headerName == "" {
			headerName = "Authorization"
		}
		return a2a.AuthHeader, headerName, strings.TrimSpace(in.Token), nil
	default:
		return "", "", "", apperr.Invalid("不支持的认证类型：" + authType)
	}
}

// accessFacts is the resolved input of one ACL decision: the stored mode, the
// agent's allow/deny entries (users and groups) and the caller's group ids.
type accessFacts struct {
	Mode     string
	Effects  []db.AccessEffect
	GroupIDs map[string]struct{}
}

// allowed applies the deny-wins rule: a deny entry (direct or inherited from a
// group) rejects, an allow entry (direct or inherited) admits, and otherwise the
// open mode decides.
func (f accessFacts) allowed(userID string) bool {
	allowed := normalizeAccessMode(f.Mode) == domain.AgentAccessOpen
	for _, effect := range f.Effects {
		if !f.matches(effect, userID) {
			continue
		}
		switch effect.Effect {
		case domain.AgentAccessDeny:
			return false
		case domain.AgentAccessAllow:
			allowed = true
		}
	}
	return allowed
}

// matches reports whether one entry applies to the caller: a user entry by id, a
// group entry by the caller's memberships.
func (f accessFacts) matches(effect db.AccessEffect, userID string) bool {
	if effect.Kind == domain.AccessSubjectGroup {
		_, ok := f.GroupIDs[effect.Subject]
		return ok
	}
	return effect.Subject == userID
}

// normalizeAccessMode maps an empty value to open so clients always see a
// concrete mode (rows carry the migration default).
func normalizeAccessMode(mode string) string {
	mode = strings.ToLower(strings.TrimSpace(mode))
	if mode == "" {
		return domain.AgentAccessOpen
	}
	return mode
}

// normalizeAccessIDs trims and de-duplicates a requested ACL id list (users or
// groups) while preserving the caller's order.
func normalizeAccessIDs(ids []string) []string {
	out := make([]string, 0, len(ids))
	seen := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

func fallbackName(rawURL, id string) string {
	if u, err := url.Parse(rawURL); err == nil && u.Hostname() != "" {
		return u.Hostname()
	}
	return id
}

// truncate limits a string by runes so multi-byte text is never cut mid-rune.
func truncate(s string, limit int) string {
	if limit <= 0 {
		return ""
	}
	if len(s) <= limit {
		return s
	}
	runes := []rune(s)
	if len(runes) <= limit {
		return s
	}
	return string(runes[:limit])
}
