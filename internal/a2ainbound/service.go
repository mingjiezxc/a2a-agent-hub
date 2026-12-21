// Package a2ainbound serves Hub agents over the inbound A2A JSON-RPC
// protocol for the official a2a CLI.
package a2ainbound

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strings"

	sdka2a "github.com/a2aproject/a2a-go/v2/a2a"
	asrv "github.com/a2aproject/a2a-go/v2/a2asrv"
	"github.com/a2aproject/a2a-go/v2/a2asrv/limiter"

	huba2a "github.com/mingjiezxc/a2a-agent-hub/internal/a2a"
	"github.com/mingjiezxc/a2a-agent-hub/internal/apperr"
	"github.com/mingjiezxc/a2a-agent-hub/internal/auth"
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
	"github.com/mingjiezxc/a2a-agent-hub/internal/turn"
	"github.com/mingjiezxc/a2a-agent-hub/internal/virtualtokens"
)

// AgentProvider is the narrow agent surface the inbound endpoint needs.
type AgentProvider interface {
	Get(ctx context.Context, id string) (*domain.Agent, error)
	CanUseAgent(ctx context.Context, userID, agentID string) (bool, error)
}

// ChatProvider runs inbound turns through the shared chat service.
type ChatProvider interface {
	Run(ctx context.Context, in turn.Input, sink turn.Sink) (turn.Result, error)
	ResolveA2AContext(ctx context.Context, userID, agentID, contextID string) (string, error)
	CancelTurn(ctx context.Context, userID, turnID string) (bool, error)
	CancelA2APendingTask(ctx context.Context, userID, agentID, conversationID, taskID string) error
}

// CredentialProvider verifies bearer credentials (personal or virtual tokens).
type CredentialProvider interface {
	Verify(ctx context.Context, token string) (auth.Principal, error)
}

// Deps are the inbound service collaborators.
type Deps struct {
	DB            *sql.DB
	Agents        AgentProvider
	Chat          ChatProvider
	Credentials   CredentialProvider
	VirtualTokens CredentialProvider
	PublicBaseURL string
	Logger        *slog.Logger
}

// Service exposes A2A protocol routes for opted-in agents.
type Service struct {
	agents        AgentProvider
	credentials   CredentialProvider
	virtualTokens CredentialProvider
	publicBaseURL string
	logger        *slog.Logger
	exec          *executor
	rpc           http.Handler
}

// New builds the inbound service and its JSON-RPC handler.
func New(d Deps) *Service {
	log := d.Logger
	if log == nil {
		log = slog.Default()
	}
	store := newTaskStore(d.DB)
	s := &Service{
		agents:        d.Agents,
		credentials:   d.Credentials,
		virtualTokens: d.VirtualTokens,
		publicBaseURL: strings.TrimRight(d.PublicBaseURL, "/"),
		logger:        log,
	}
	exec := &executor{chat: d.Chat, store: store, logger: log, active: make(map[sdka2a.TaskID]*activeExecution)}
	s.exec = exec
	requestHandler := asrv.NewHandler(exec,
		asrv.WithTaskStore(store),
		asrv.WithConcurrencyConfig(limiter.ConcurrencyConfig{MaxExecutions: 64}),
	)
	s.rpc = asrv.NewJSONRPCHandler(&inboundHandler{RequestHandler: requestHandler, chat: d.Chat})
	return s
}

func (s *Service) baseURL() string {
	return strings.TrimRight(s.publicBaseURL, "/")
}

func (s *Service) rpcURL(agentID string) string {
	return s.baseURL() + "/a2a/agents/" + url.PathEscape(agentID) + "/rpc"
}

// Register mounts the card and JSON-RPC routes.
func (s *Service) Register(mux *http.ServeMux) {
	mux.Handle("GET /a2a/agents/{id}/.well-known/agent-card.json", s.requireAgent(http.HandlerFunc(s.handleCard)))
	mux.Handle("POST /a2a/agents/{id}/rpc", s.requireAgent(limitBody(s.rpcHandler(), maxRPCBodyBytes)))
}

const maxRPCBodyBytes = 4 << 20

// Shutdown cancels active inbound executions and waits for their final task
// updates to be processed.
func (s *Service) Shutdown(ctx context.Context) error {
	if s.exec == nil {
		return nil
	}
	return s.exec.Shutdown(ctx)
}

func limitBody(next http.Handler, limit int64) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.ContentLength > limit {
			writeStatusError(w, http.StatusRequestEntityTooLarge, "请求体过大")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, limit)
		next.ServeHTTP(w, r)
	})
}

type requestAgentKey struct{}

func withRequestAgent(ctx context.Context, agent *domain.Agent) context.Context {
	return context.WithValue(ctx, requestAgentKey{}, agent)
}

func requestAgentFrom(ctx context.Context) (*domain.Agent, bool) {
	agent, ok := ctx.Value(requestAgentKey{}).(*domain.Agent)
	return agent, ok && agent != nil
}

func agentIDFrom(ctx context.Context) (string, bool) {
	agent, ok := requestAgentFrom(ctx)
	if !ok {
		return "", false
	}
	return agent.ID, true
}

func callerScope(ctx context.Context) (userID, agentID string, err error) {
	p, ok := auth.PrincipalFrom(ctx)
	if !ok {
		return "", "", sdka2a.ErrUnauthenticated
	}
	agentID, ok = agentIDFrom(ctx)
	if !ok {
		return "", "", sdka2a.ErrUnauthenticated
	}
	return p.User.ID, agentID, nil
}

// requireAgent authenticates a bearer PAT or virtual token, resolves the path
// agent, and enforces the agent switch, token allowlist, and user ACL. Virtual
// tokens resolve their access through the service-identity branch in
// agents.CanUseAgent, so their explicit grants replace the human ACL.
func (s *Service) requireAgent(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := bearerToken(r.Header.Get("Authorization"))
		if token == "" {
			writeStatusError(w, http.StatusUnauthorized, "需要 Bearer 访问令牌")
			return
		}
		p, err := s.verifyToken(r.Context(), token)
		if err != nil {
			writeStatusError(w, http.StatusUnauthorized, "访问令牌无效或已失效")
			return
		}
		agent, err := s.agents.Get(r.Context(), r.PathValue("id"))
		if err != nil {
			var ae *apperr.Error
			if !errors.As(err, &ae) || ae.Code != apperr.CodeNotFound {
				s.logger.WarnContext(r.Context(), "load a2a agent", "agent_id", r.PathValue("id"), "err", err)
				writeStatusError(w, http.StatusInternalServerError, "无法加载 Agent")
				return
			}
			writeStatusError(w, http.StatusNotFound, "Agent 未开放 A2A CLI 接入")
			return
		}
		if agent == nil || !agent.A2ACLIEnabled {
			writeStatusError(w, http.StatusNotFound, "Agent 未开放 A2A CLI 接入")
			return
		}
		if !p.AllowsAgent(agent.ID) {
			writeStatusError(w, http.StatusForbidden, "访问令牌不允许使用该 Agent")
			return
		}
		allowed, err := s.agents.CanUseAgent(r.Context(), p.User.ID, agent.ID)
		if err != nil {
			s.logger.WarnContext(r.Context(), "check a2a agent access", "agent_id", agent.ID, "err", err)
			writeStatusError(w, http.StatusInternalServerError, "无法校验 Agent 访问权限")
			return
		}
		if !allowed {
			writeStatusError(w, http.StatusForbidden, "无权使用该 Agent")
			return
		}
		ctx := auth.WithPrincipal(r.Context(), p)
		ctx = withRequestAgent(ctx, agent)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func (s *Service) verifyToken(ctx context.Context, token string) (auth.Principal, error) {
	if strings.HasPrefix(token, virtualtokens.TokenPrefix) {
		if s.virtualTokens == nil {
			return auth.Principal{}, errors.New("virtual token verifier is not configured")
		}
		return s.virtualTokens.Verify(ctx, token)
	}
	return s.credentials.Verify(ctx, token)
}

func bearerToken(header string) string {
	parts := strings.Fields(header)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		return ""
	}
	return parts[1]
}

func writeStatusError(w http.ResponseWriter, status int, message string) {
	if status == http.StatusUnauthorized {
		w.Header().Set("WWW-Authenticate", `Bearer realm="a2a-agent-hub"`)
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": message})
}

func requireScope(ctx context.Context, scope string) error {
	p, ok := auth.PrincipalFrom(ctx)
	if !ok {
		return sdka2a.ErrUnauthenticated
	}
	if !p.HasScope(scope) {
		return fmtScope(scope)
	}
	return nil
}

func fmtScope(scope string) error {
	return &scopeError{scope: scope}
}

type scopeError struct{ scope string }

func (e *scopeError) Error() string { return "缺少 scope: " + e.scope }
func (e *scopeError) Unwrap() error { return sdka2a.ErrUnauthorized }

func (s *Service) handleCard(w http.ResponseWriter, r *http.Request) {
	if err := requireScope(r.Context(), domain.ScopeAgentsRead); err != nil {
		writeStatusError(w, http.StatusForbidden, err.Error())
		return
	}
	agent, ok := requestAgentFrom(r.Context())
	if !ok {
		writeStatusError(w, http.StatusNotFound, "Agent 未开放 A2A CLI 接入")
		return
	}
	card := s.agentCard(agent)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if err := json.NewEncoder(w).Encode(card); err != nil {
		s.logger.WarnContext(r.Context(), "encode a2a agent card", "agent_id", agent.ID, "err", err)
	}
}

func (s *Service) agentCard(agent *domain.Agent) *sdka2a.AgentCard {
	card := &sdka2a.AgentCard{
		Name:        agent.Name,
		Description: agent.Description,
		SupportedInterfaces: []*sdka2a.AgentInterface{
			sdka2a.NewAgentInterface(s.rpcURL(agent.ID), sdka2a.TransportProtocolJSONRPC),
		},
		Capabilities:       sdka2a.AgentCapabilities{Streaming: true},
		DefaultInputModes:  []string{"text/plain"},
		DefaultOutputModes: []string{"text/plain"},
		Skills:             []sdka2a.AgentSkill{},
		Version:            "1.0",
	}
	upstream, err := huba2a.ParseCard([]byte(agent.CardJSON))
	if err != nil || upstream == nil {
		return card
	}
	if card.Name == "" {
		card.Name = upstream.Name
	}
	if card.Description == "" {
		card.Description = upstream.Description
	}
	if upstream.Version != "" {
		card.Version = upstream.Version
	}
	if len(upstream.Skills) > 0 {
		card.Skills = make([]sdka2a.AgentSkill, 0, len(upstream.Skills))
		for _, skill := range upstream.Skills {
			// The inbound endpoint accepts text parts only, even when the
			// upstream agent advertises file/data input per skill.
			skill.InputModes = []string{"text/plain"}
			card.Skills = append(card.Skills, skill)
		}
	}
	if len(upstream.DefaultOutputModes) > 0 {
		card.DefaultOutputModes = upstream.DefaultOutputModes
	}
	return card
}

func (s *Service) rpcHandler() http.Handler {
	return s.rpc
}

func asA2AError(err error) error {
	if err == nil {
		return nil
	}
	var ae *apperr.Error
	if errors.As(err, &ae) {
		switch ae.Code {
		case apperr.CodeNotFound:
			return &paramError{message: ae.Message}
		case apperr.CodeUnauthorized, apperr.CodeForbidden:
			return &unauthorizedError{message: ae.Message}
		}
	}
	return err
}

type paramError struct{ message string }

func (e *paramError) Error() string { return e.message }
func (e *paramError) Unwrap() error { return sdka2a.ErrInvalidParams }

type unauthorizedError struct{ message string }

func (e *unauthorizedError) Error() string { return e.message }
func (e *unauthorizedError) Unwrap() error { return sdka2a.ErrUnauthorized }
