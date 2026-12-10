// Package mcp implements the hub's MCP gateway: a stateless Streamable HTTP
// endpoint protected by personal access tokens, exposing core hub tools plus
// proxied upstream MCP tools linked to agents.
package mcp

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	sdkauth "github.com/modelcontextprotocol/go-sdk/auth"
	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/mingjiezxc/a2a-agent-hub/internal/apperr"
	"github.com/mingjiezxc/a2a-agent-hub/internal/audit"
	"github.com/mingjiezxc/a2a-agent-hub/internal/auth"
	"github.com/mingjiezxc/a2a-agent-hub/internal/config"
	"github.com/mingjiezxc/a2a-agent-hub/internal/credentials"
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
	"github.com/mingjiezxc/a2a-agent-hub/internal/httpx"
	"github.com/mingjiezxc/a2a-agent-hub/internal/secrets"
	"github.com/mingjiezxc/a2a-agent-hub/internal/telemetry"
	"github.com/mingjiezxc/a2a-agent-hub/internal/turn"
	"github.com/mingjiezxc/a2a-agent-hub/internal/usage"
)

// AgentProvider is the narrow agent lookup dependency, satisfied directly by
// the agents service. Get accepts an agent id; name resolution is done here
// through List so callers do not need a special lookup method.
type AgentProvider interface {
	List(ctx context.Context) ([]domain.Agent, error)
	Get(ctx context.Context, id string) (*domain.Agent, error)
}

// AgentAccess enforces the per-agent user ACL (implemented by agents.Service).
// A nil dependency keeps the historical token-only behavior.
type AgentAccess interface {
	CanUseAgent(ctx context.Context, userID, agentID string) (bool, error)
	FilterAllowed(ctx context.Context, userID string, agents []domain.Agent) ([]domain.Agent, error)
}

// TaskProvider optionally supplies live A2A task lookup and cancellation.
// When nil, the gateway serves task state remembered from send_message calls.
type TaskProvider interface {
	GetTask(ctx context.Context, userID, agentID, taskID string) (any, error)
	CancelTask(ctx context.Context, userID, agentID, taskID string) (any, error)
}

// Options collects the gateway dependencies.
type Options struct {
	DB          *sql.DB
	Credentials *credentials.Service
	Agents      AgentProvider
	// Access enforces the per-agent user ACL on top of the token allowlist.
	// Nil disables the check.
	Access         AgentAccess
	Runner         turn.Runner
	Tasks          TaskProvider
	Recorder       usage.Recorder
	Audit          audit.Recorder
	Box            *secrets.Box
	Cfg            *config.Config
	TracerProvider trace.TracerProvider
	Metrics        *telemetry.Metrics
	Logger         *slog.Logger
	Version        string
	// Upstream may be supplied by the root so browser admin routes and the MCP
	// proxy share one cache; otherwise it is built from DB/Box/Cfg.
	Upstream *UpstreamService
}

// Gateway is the MCP entry point.
type Gateway struct {
	creds    *credentials.Service
	agents   AgentProvider
	access   AgentAccess
	runner   turn.Runner
	tasks    TaskProvider
	recorder usage.Recorder
	audit    audit.Recorder
	box      *secrets.Box
	cfg      *config.Config
	upstream *UpstreamService
	tracer   trace.Tracer
	metrics  *telemetry.Metrics
	log      *slog.Logger
	version  string

	mem *memoryTasks
}

// NewGateway builds a gateway. Missing optional dependencies degrade to no-ops.
func NewGateway(opts Options) *Gateway {
	cfg := opts.Cfg
	if cfg == nil {
		cfg = &config.Config{}
	}
	if cfg.MCPToolTimeout <= 0 {
		cfg.MCPToolTimeout = 60 * time.Second
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	tp := opts.TracerProvider
	if tp == nil {
		tp = otel.GetTracerProvider()
	}
	rec := opts.Audit
	if rec == nil {
		rec = audit.Noop{}
	}
	usageRec := opts.Recorder
	if usageRec == nil {
		usageRec = usage.Noop{}
	}
	metrics := opts.Metrics
	if metrics == nil {
		metrics = telemetry.NewMetrics(nil, true)
	}
	version := opts.Version
	if version == "" {
		version = "dev"
	}

	upstream := opts.Upstream
	if upstream == nil && opts.DB != nil {
		upstream = NewUpstreamService(UpstreamOptions{
			DB:     opts.DB,
			Box:    opts.Box,
			Cfg:    cfg,
			Agents: opts.Agents,
			Logger: logger,
		})
	}

	g := &Gateway{
		creds:    opts.Credentials,
		agents:   opts.Agents,
		access:   opts.Access,
		runner:   opts.Runner,
		tasks:    opts.Tasks,
		recorder: usageRec,
		audit:    rec,
		box:      opts.Box,
		cfg:      cfg,
		upstream: upstream,
		tracer:   tp.Tracer(telemetry.InstrumentationName),
		metrics:  metrics,
		log:      logger,
		version:  version,
		mem:      newMemoryTasks(),
	}
	return g
}

// Register mounts the gateway's browser admin routes (upstream MCP CRUD).
func (g *Gateway) Register(mux *http.ServeMux) {
	if g.upstream != nil {
		g.upstream.Register(mux)
	}
}

// Handler returns the authenticated Streamable HTTP handler for /mcp.
func (g *Gateway) Handler() http.Handler {
	streamable := sdkmcp.NewStreamableHTTPHandler(
		func(r *http.Request) *sdkmcp.Server { return g.serverFor(r.Context()) },
		&sdkmcp.StreamableHTTPOptions{
			Stateless:    true,
			JSONResponse: true,
			Logger:       g.log,
		},
	)
	// Order matters: the bearer middleware must run first so withPrincipal can
	// copy the verified principal into the request context.
	withP := g.withPrincipal(streamable)
	return sdkauth.RequireBearerToken(g.verifyToken, &sdkauth.RequireBearerTokenOptions{
		// PATs may legitimately never expire; expiry is enforced by Verify.
		AllowMissingExpiration: true,
	})(withP)
}

// withPrincipal copies the authenticated principal from the SDK token info into
// the request context so tool handlers and serverFor can read it.
func (g *Gateway) withPrincipal(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ti := sdkauth.TokenInfoFromContext(r.Context()); ti != nil {
			if p, ok := ti.Extra["principal"].(auth.Principal); ok {
				r = r.WithContext(auth.WithPrincipal(r.Context(), p))
			}
		}
		next.ServeHTTP(w, r)
	})
}

// verifyToken is the SDK TokenVerifier backed by the PAT service.
func (g *Gateway) verifyToken(ctx context.Context, token string, r *http.Request) (*sdkauth.TokenInfo, error) {
	ctx, span := g.tracer.Start(ctx, "mcp.authenticate")
	defer span.End()

	if g.creds == nil {
		span.SetStatus(codes.Error, "credential service not configured")
		return nil, fmt.Errorf("%w: credential service not configured", sdkauth.ErrInvalidToken)
	}
	meta := credentials.AuthMeta{
		UserAgent: truncate(r.UserAgent(), 512),
		TraceID:   httpx.TraceID(ctx),
	}
	meta.IP = httpx.ClientIP(r, g.cfg.TrustProxy)
	p, err := g.creds.Authenticate(ctx, token, meta)
	if err != nil {
		span.RecordError(err)
		return nil, fmt.Errorf("%w: invalid bearer token", sdkauth.ErrInvalidToken)
	}
	span.SetAttributes(telemetry.AttrUser(p.User.ID))
	span.SetStatus(codes.Ok, "")
	return &sdkauth.TokenInfo{
		Scopes: p.Scopes,
		UserID: p.User.ID,
		Extra: map[string]any{
			"principal":     p,
			"credential_id": p.TokenID,
		},
	}, nil
}

// serverFor builds the per-request MCP server. Stateless HTTP means every HTTP
// request gets a fresh server and tool set scoped to the authenticated token.
func (g *Gateway) serverFor(ctx context.Context) *sdkmcp.Server {
	s := sdkmcp.NewServer(
		&sdkmcp.Implementation{Name: "a2a-agent-hub", Title: "A2A Agent Hub", Version: g.version},
		&sdkmcp.ServerOptions{
			Instructions: "A2A Agent Hub MCP gateway. Use list_agents to discover agents, send_message to talk to one, and upstream mcp__* tools for agent-linked integrations.",
			Logger:       g.log,
		},
	)
	p, ok := auth.PrincipalFrom(ctx)
	if !ok {
		return s
	}
	g.addCoreTools(s)
	if g.upstream != nil && p.HasScope(domain.ScopeMCPTools) {
		g.addUpstreamTools(s, p)
	}
	return s
}

// principalOf resolves the caller inside a tool handler.
func principalOf(ctx context.Context, req *sdkmcp.CallToolRequest) (auth.Principal, bool) {
	if req != nil && req.Extra != nil && req.Extra.TokenInfo != nil {
		if p, ok := req.Extra.TokenInfo.Extra["principal"].(auth.Principal); ok {
			return p, true
		}
	}
	return auth.PrincipalFrom(ctx)
}

func (g *Gateway) headerOf(req *sdkmcp.CallToolRequest) http.Header {
	if req != nil && req.Extra != nil {
		return req.Extra.Header
	}
	return http.Header{}
}

// ── Agent helpers ───────────────────────────────────────────────────────────

func (g *Gateway) resolveAgent(ctx context.Context, ref string) (domain.Agent, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return domain.Agent{}, apperr.Invalid("缺少 agent")
	}
	if g.agents == nil {
		return domain.Agent{}, apperr.Internal(fmt.Errorf("agent provider not configured"))
	}
	if a, err := g.agents.Get(ctx, ref); err == nil && a != nil && a.ID != "" {
		return *a, nil
	}
	agents, err := g.agents.List(ctx)
	if err != nil {
		return domain.Agent{}, apperr.Internal(err)
	}
	var matches []domain.Agent
	for _, a := range agents {
		if a.ID == ref || strings.EqualFold(a.Name, ref) {
			matches = append(matches, a)
		}
	}
	switch len(matches) {
	case 1:
		return matches[0], nil
	case 0:
		return domain.Agent{}, apperr.NotFound("Agent 不存在: " + ref)
	default:
		return domain.Agent{}, apperr.Conflict("Agent 名称不唯一: " + ref)
	}
}

func (g *Gateway) allowedAgents(ctx context.Context, p auth.Principal) ([]domain.Agent, error) {
	if g.agents == nil {
		return nil, apperr.Internal(fmt.Errorf("agent provider not configured"))
	}
	agents, err := g.agents.List(ctx)
	if err != nil {
		return nil, apperr.Internal(err)
	}
	out := make([]domain.Agent, 0, len(agents))
	for _, a := range agents {
		if p.AllowsAgent(a.ID) {
			out = append(out, a)
		}
	}
	if g.access != nil {
		filtered, err := g.access.FilterAllowed(ctx, p.User.ID, out)
		if err != nil {
			return nil, apperr.Internal(err)
		}
		out = filtered
	}
	return out, nil
}

// ensureAgentAccess applies the token allowlist and then the user ACL to one
// agent-scoped tool call. A nil Access keeps the token-only behavior.
func (g *Gateway) ensureAgentAccess(ctx context.Context, p auth.Principal, agentID string) error {
	if !p.AllowsAgent(agentID) {
		return apperr.Forbidden("凭据无权访问该 Agent")
	}
	if g.access == nil {
		return nil
	}
	allowed, err := g.access.CanUseAgent(ctx, p.User.ID, agentID)
	if err != nil {
		return apperr.Internal(err)
	}
	if !allowed {
		return apperr.Forbidden("无权访问该 Agent（用户未被授权）")
	}
	return nil
}

// ── Result helpers ──────────────────────────────────────────────────────────

func textResult(v any) *sdkmcp.CallToolResult {
	raw, err := json.Marshal(v)
	if err != nil {
		return errorResult("结果序列化失败: " + err.Error())
	}
	return &sdkmcp.CallToolResult{
		Content: []sdkmcp.Content{&sdkmcp.TextContent{Text: string(raw)}},
	}
}

func errorResult(message string) *sdkmcp.CallToolResult {
	return &sdkmcp.CallToolResult{
		IsError: true,
		Content: []sdkmcp.Content{&sdkmcp.TextContent{Text: message}},
	}
}

func resultText(res *sdkmcp.CallToolResult) string {
	if res == nil || len(res.Content) == 0 {
		return ""
	}
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*sdkmcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String()
}

// instrument wraps one tool invocation with a span, audit entry, usage record
// and metric. Authorization failures inside fn are reported as tool errors.
func (g *Gateway) instrument(ctx context.Context, p auth.Principal, tool, source, agentID, server string, headers http.Header, fn func(context.Context) (*sdkmcp.CallToolResult, error)) *sdkmcp.CallToolResult {
	start := time.Now()
	ctx, span := g.tracer.Start(ctx, "mcp.tool.call")
	span.SetAttributes(
		attribute.String(telemetry.AttrUserID, p.User.ID),
		attribute.String(telemetry.AttrAgentID, agentID),
		attribute.String(telemetry.AttrToolName, tool),
		attribute.String(telemetry.AttrToolSource, source),
	)
	if server != "" {
		span.SetAttributes(attribute.String(telemetry.AttrMCPServer, server))
	}

	res, err := fn(ctx)
	status := "ok"
	if err != nil || (res != nil && res.IsError) {
		status = "error"
	}
	span.SetAttributes(telemetry.AttrStatus(status))
	if status == "error" {
		span.SetStatus(codes.Error, "tool call failed")
	} else {
		span.SetStatus(codes.Ok, "")
	}
	span.End()

	traceID := span.SpanContext().TraceID().String()
	if !span.SpanContext().IsValid() {
		traceID = httpx.TraceID(ctx)
	}

	duration := time.Since(start)

	if g.audit != nil {
		outcome := domain.AuditOutcomeSuccess
		reason := ""
		if status == "error" {
			outcome = domain.AuditOutcomeFailure
			reason = truncate(resultText(res), 500)
			if err != nil {
				reason = truncate(err.Error(), 500)
			}
		}
		detail := map[string]any{"source": source, "agent_id": agentID, "server": server}
		if headers != nil {
			if ua := headers.Get("User-Agent"); ua != "" {
				detail["user_agent"] = truncate(ua, 200)
			}
		}
		detailJSON, _ := json.Marshal(detail)
		if aerr := g.audit.Record(ctx, audit.Event{
			ActorUserID: p.User.ID, ActorType: "token", Action: audit.ActionMCPToolCall,
			TargetType: "tool", TargetID: tool, Outcome: outcome, Reason: reason,
			DetailJSON: string(detailJSON), TraceID: traceID,
		}); aerr != nil {
			g.log.WarnContext(ctx, "audit mcp tool call", "err", aerr, "tool", tool)
		}
	}

	if g.recorder != nil {
		detailJSON, _ := json.Marshal(map[string]any{"source": source, "server": server, "status": status})
		if rerr := g.recorder.RecordTool(ctx, domain.ToolCall{
			ID:         domain.NewID("tc"),
			UserID:     p.User.ID,
			AgentID:    agentID,
			Source:     domain.SourceMCP,
			ToolName:   tool,
			Status:     status,
			DurationMS: int(duration.Milliseconds()),
			TraceID:    traceID,
			DetailJSON: string(detailJSON),
			CreatedAt:  domain.Now(),
		}); rerr != nil {
			g.log.WarnContext(ctx, "record mcp tool call", "err", rerr, "tool", tool)
		}
	}
	if g.metrics != nil {
		g.metrics.MCPToolCall(ctx, agentID, tool, status, p.User.ID)
	}

	if err != nil {
		return errorResult("工具调用失败: " + err.Error())
	}
	if res == nil {
		return errorResult("工具调用没有返回结果")
	}
	return res
}

func truncate(s string, max int) string {
	if max <= 0 || len(s) <= max {
		return s
	}
	return s[:max]
}
