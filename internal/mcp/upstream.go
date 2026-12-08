package mcp

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mingjiezxc/a2a-agent-hub/internal/apperr"
	"github.com/mingjiezxc/a2a-agent-hub/internal/auth"
	"github.com/mingjiezxc/a2a-agent-hub/internal/config"
	"github.com/mingjiezxc/a2a-agent-hub/internal/db"
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
	"github.com/mingjiezxc/a2a-agent-hub/internal/httpx"
	"github.com/mingjiezxc/a2a-agent-hub/internal/secrets"
	"github.com/mingjiezxc/a2a-agent-hub/internal/telemetry"
)

// ToolListTTL is how long a resolved upstream tool catalogue is cached.
const ToolListTTL = 10 * time.Minute

// maxUpstreamToolsPerServer bounds tool enumeration from a hostile server.
const maxUpstreamToolsPerServer = 500

// upstreamTool is the persisted subset of an upstream tool definition. The
// input schema is passed through to the gateway unchanged.
type upstreamTool struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	InputSchema json.RawMessage `json:"input_schema,omitempty"`
}

// ToolView is the API representation of one upstream tool.
type ToolView struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// MCPServerView is the API representation of an upstream MCP server. Secrets
// (headers) are never serialized.
type MCPServerView struct {
	ID               string     `json:"id"`
	AgentID          string     `json:"agent_id"`
	Name             string     `json:"name"`
	URL              string     `json:"url"`
	Enabled          bool       `json:"enabled"`
	Tools            []ToolView `json:"tools"`
	ToolsRefreshedAt *time.Time `json:"tools_refreshed_at"`
	CreatedAt        time.Time  `json:"created_at"`
	UpdatedAt        time.Time  `json:"updated_at"`
}

// MCPServerInput is the POST/PATCH payload for upstream servers.
type MCPServerInput struct {
	Name    string            `json:"name"`
	URL     string            `json:"url"`
	Headers map[string]string `json:"headers"`
	Enabled *bool             `json:"enabled"`
}

// UpstreamOptions collects dependencies of the upstream MCP server service.
type UpstreamOptions struct {
	DB      *sql.DB
	Box     *secrets.Box
	Cfg     *config.Config
	Agents  AgentProvider
	Logger  *slog.Logger
	Version string
}

// UpstreamService manages agent-linked upstream MCP servers.
type UpstreamService struct {
	db      *sql.DB
	box     *secrets.Box
	cfg     *config.Config
	agents  AgentProvider
	log     *slog.Logger
	version string
	now     func() time.Time
	cache   *toolCache
}

// NewUpstreamService builds the upstream MCP server service.
func NewUpstreamService(opts UpstreamOptions) *UpstreamService {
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
	version := opts.Version
	if version == "" {
		version = "dev"
	}
	return &UpstreamService{
		db:      opts.DB,
		box:     opts.Box,
		cfg:     cfg,
		agents:  opts.Agents,
		log:     logger,
		version: version,
		now:     func() time.Time { return domain.Now() },
		cache:   newToolCache(ToolListTTL),
	}
}

// ── Cache ───────────────────────────────────────────────────────────────────

type toolCache struct {
	mu  sync.Mutex
	ttl time.Duration
	m   map[string]toolCacheEntry
}

type toolCacheEntry struct {
	tools   []upstreamTool
	expires time.Time
}

func newToolCache(ttl time.Duration) *toolCache {
	return &toolCache{ttl: ttl, m: make(map[string]toolCacheEntry)}
}

func (c *toolCache) get(key string) ([]upstreamTool, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.m[key]
	if !ok || time.Now().After(e.expires) {
		if ok {
			delete(c.m, key)
		}
		return nil, false
	}
	return e.tools, true
}

func (c *toolCache) put(key string, tools []upstreamTool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.m[key] = toolCacheEntry{tools: tools, expires: time.Now().Add(c.ttl)}
}

func (c *toolCache) invalidate(key string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.m, key)
}

// ── CRUD ────────────────────────────────────────────────────────────────────

// List returns servers linked to an agent.
func (s *UpstreamService) List(ctx context.Context, agentID string) ([]MCPServerView, error) {
	if s.db == nil {
		return nil, apperr.Internal(errors.New("database not configured"))
	}
	rows, err := db.ListMCPServersByAgent(ctx, s.db, agentID)
	if err != nil {
		return nil, apperr.Internal(err)
	}
	out := make([]MCPServerView, 0, len(rows))
	for _, row := range rows {
		out = append(out, s.view(row))
	}
	return out, nil
}

// Get returns one server view.
func (s *UpstreamService) Get(ctx context.Context, id string) (MCPServerView, error) {
	srv, err := s.get(ctx, id)
	if err != nil {
		return MCPServerView{}, err
	}
	return s.view(srv), nil
}

// Create links a new upstream MCP server to an agent.
func (s *UpstreamService) Create(ctx context.Context, agentID string, in MCPServerInput) (MCPServerView, error) {
	if s.db == nil {
		return MCPServerView{}, apperr.Internal(errors.New("database not configured"))
	}
	if s.agents != nil {
		agent, err := s.agents.Get(ctx, agentID)
		if err != nil || agent == nil {
			return MCPServerView{}, apperr.NotFound("Agent 不存在")
		}
	}
	in.Name = strings.TrimSpace(in.Name)
	in.URL = strings.TrimSpace(in.URL)
	if err := validateMCPServerInput(in, false); err != nil {
		return MCPServerView{}, apperr.Invalid(err.Error())
	}
	headersEnc, err := s.encryptHeaders(in.Headers)
	if err != nil {
		return MCPServerView{}, apperr.Internal(err)
	}
	now := s.now()
	srv := domain.MCPServer{
		ID:         domain.NewID("mcps"),
		AgentID:    agentID,
		Name:       in.Name,
		URL:        in.URL,
		HeadersEnc: headersEnc,
		Enabled:    true,
		ToolsJSON:  "[]",
		CreatedAt:  now,
		UpdatedAt:  now,
	}
	if in.Enabled != nil {
		srv.Enabled = *in.Enabled
	}
	if err := db.InsertMCPServer(ctx, s.db, srv); err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return MCPServerView{}, apperr.Conflict("同名 MCP Server 已存在")
		}
		return MCPServerView{}, apperr.Internal(err)
	}
	return s.view(srv), nil
}

// Update patches an upstream MCP server. Omitted fields keep their value.
func (s *UpstreamService) Update(ctx context.Context, id string, in MCPServerInput) (MCPServerView, error) {
	srv, err := s.get(ctx, id)
	if err != nil {
		return MCPServerView{}, err
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = srv.Name
	}
	rawURL := strings.TrimSpace(in.URL)
	if rawURL == "" {
		rawURL = srv.URL
	}
	merged := MCPServerInput{Name: name, URL: rawURL, Headers: in.Headers, Enabled: in.Enabled}
	if err := validateMCPServerInput(merged, true); err != nil {
		return MCPServerView{}, apperr.Invalid(err.Error())
	}
	if srv.URL != rawURL {
		s.cache.invalidate(srv.ID)
	}
	srv.Name = name
	srv.URL = rawURL
	if in.Headers != nil {
		headersEnc, err := s.encryptHeaders(in.Headers)
		if err != nil {
			return MCPServerView{}, apperr.Internal(err)
		}
		srv.HeadersEnc = headersEnc
		s.cache.invalidate(srv.ID)
	}
	if in.Enabled != nil {
		srv.Enabled = *in.Enabled
	}
	srv.UpdatedAt = s.now()
	if err := db.UpdateMCPServer(ctx, s.db, srv); err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return MCPServerView{}, apperr.Conflict("同名 MCP Server 已存在")
		}
		return MCPServerView{}, apperr.Internal(err)
	}
	return s.view(srv), nil
}

// Delete removes an upstream MCP server.
func (s *UpstreamService) Delete(ctx context.Context, id string) error {
	if _, err := s.get(ctx, id); err != nil {
		return err
	}
	ok, err := db.DeleteMCPServer(ctx, s.db, id)
	if err != nil {
		return apperr.Internal(err)
	}
	if !ok {
		return apperr.NotFound("MCP Server 不存在")
	}
	s.cache.invalidate(id)
	return nil
}

// Refresh fetches the upstream tool catalogue and persists it.
func (s *UpstreamService) Refresh(ctx context.Context, id string) (MCPServerView, error) {
	srv, err := s.get(ctx, id)
	if err != nil {
		return MCPServerView{}, err
	}
	s.cache.invalidate(srv.ID)
	tools, err := s.fetchTools(ctx, srv)
	if err != nil {
		return MCPServerView{}, apperr.Upstream(fmt.Errorf("刷新 MCP 工具失败: %w", err))
	}
	s.cache.put(srv.ID, tools)
	s.persistTools(ctx, srv.ID, tools)
	srv.ToolsJSON = mustJSONString(tools)
	now := s.now()
	srv.ToolsRefreshedAt = &now
	return s.view(srv), nil
}

// EnabledForAgents returns enabled servers for the agent allowlist. An empty
// allowlist means every agent.
func (s *UpstreamService) EnabledForAgents(ctx context.Context, agentIDs []string) ([]domain.MCPServer, error) {
	if s.db == nil {
		return nil, nil
	}
	return db.ListEnabledMCPServersByAgents(ctx, s.db, agentIDs)
}

func (s *UpstreamService) get(ctx context.Context, id string) (domain.MCPServer, error) {
	if s.db == nil {
		return domain.MCPServer{}, apperr.Internal(errors.New("database not configured"))
	}
	srv, err := db.GetMCPServer(ctx, s.db, id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return domain.MCPServer{}, apperr.NotFound("MCP Server 不存在")
		}
		return domain.MCPServer{}, apperr.Internal(err)
	}
	return srv, nil
}

func (s *UpstreamService) view(srv domain.MCPServer) MCPServerView {
	tools := parseStoredTools(srv.ToolsJSON)
	out := MCPServerView{
		ID:               srv.ID,
		AgentID:          srv.AgentID,
		Name:             srv.Name,
		URL:              srv.URL,
		Enabled:          srv.Enabled,
		Tools:            make([]ToolView, 0, len(tools)),
		ToolsRefreshedAt: srv.ToolsRefreshedAt,
		CreatedAt:        srv.CreatedAt,
		UpdatedAt:        srv.UpdatedAt,
	}
	for _, t := range tools {
		out.Tools = append(out.Tools, ToolView{Name: t.Name, Description: t.Description})
	}
	return out
}

// ── Tool resolution ─────────────────────────────────────────────────────────

// resolveTools returns the upstream tool catalogue, preferring the 10 minute
// in-memory cache and falling back to the last persisted snapshot when the
// upstream is unreachable.
func (s *UpstreamService) resolveTools(ctx context.Context, srv domain.MCPServer) []upstreamTool {
	if tools, ok := s.cache.get(srv.ID); ok {
		return tools
	}
	tools, err := s.fetchTools(ctx, srv)
	if err == nil {
		s.cache.put(srv.ID, tools)
		s.persistTools(ctx, srv.ID, tools)
		return tools
	}
	s.log.WarnContext(ctx, "resolve upstream mcp tools failed, using cached snapshot",
		"err", err, "server_id", srv.ID, "url", srv.URL)
	stored := parseStoredTools(srv.ToolsJSON)
	s.cache.put(srv.ID, stored)
	return stored
}

func (s *UpstreamService) fetchTools(ctx context.Context, srv domain.MCPServer) ([]upstreamTool, error) {
	ctx, cancel := context.WithTimeout(ctx, s.cfg.MCPToolTimeout)
	defer cancel()

	session, err := s.connect(ctx, srv)
	if err != nil {
		return nil, err
	}
	defer func() { _ = session.Close() }()

	var (
		out    []upstreamTool
		cursor string
	)
	for page := 0; page < 10; page++ {
		res, err := session.ListTools(ctx, &sdkmcp.ListToolsParams{Cursor: cursor})
		if err != nil {
			return nil, err
		}
		for _, t := range res.Tools {
			if t == nil || strings.TrimSpace(t.Name) == "" {
				continue
			}
			tool := upstreamTool{Name: t.Name, Description: t.Description}
			if t.InputSchema != nil {
				if raw, err := json.Marshal(t.InputSchema); err == nil && json.Valid(raw) {
					tool.InputSchema = raw
				}
			}
			out = append(out, tool)
			if len(out) >= maxUpstreamToolsPerServer {
				return out, nil
			}
		}
		if res.NextCursor == "" || res.NextCursor == cursor {
			break
		}
		cursor = res.NextCursor
	}
	return out, nil
}

func (s *UpstreamService) persistTools(ctx context.Context, id string, tools []upstreamTool) {
	if s.db == nil {
		return
	}
	if err := db.UpdateMCPServerTools(ctx, s.db, id, mustJSONString(tools), s.now()); err != nil {
		s.log.WarnContext(ctx, "persist upstream mcp tools", "err", err, "server_id", id)
	}
}

// CallTool invokes one upstream tool. The tool schema is passed through
// unchanged; arguments are forwarded as JSON.
func (s *UpstreamService) CallTool(ctx context.Context, srv domain.MCPServer, toolName string, args any) (*sdkmcp.CallToolResult, error) {
	ctx, cancel := context.WithTimeout(ctx, s.cfg.MCPToolTimeout)
	defer cancel()

	session, err := s.connect(ctx, srv)
	if err != nil {
		return nil, err
	}
	defer func() { _ = session.Close() }()

	if args == nil {
		args = map[string]any{}
	}
	return session.CallTool(ctx, &sdkmcp.CallToolParams{Name: toolName, Arguments: args})
}

func (s *UpstreamService) connect(ctx context.Context, srv domain.MCPServer) (*sdkmcp.ClientSession, error) {
	headers, err := s.decryptHeaders(srv.HeadersEnc)
	if err != nil {
		return nil, fmt.Errorf("解密 headers 失败: %w", err)
	}
	client := sdkmcp.NewClient(&sdkmcp.Implementation{
		Name:    "a2a-agent-hub",
		Version: s.version,
	}, nil)
	transport := &sdkmcp.StreamableClientTransport{
		Endpoint:             srv.URL,
		HTTPClient:           s.httpClient(headers),
		MaxRetries:           -1,
		DisableStandaloneSSE: true,
	}
	return client.Connect(ctx, transport, nil)
}

// ── Headers and HTTP transport ──────────────────────────────────────────────

func (s *UpstreamService) encryptHeaders(h map[string]string) (string, error) {
	if len(h) == 0 {
		return "", nil
	}
	if s.box == nil {
		return "", errors.New("加密密钥未配置")
	}
	return s.box.EncryptJSON(h)
}

func (s *UpstreamService) decryptHeaders(enc string) (map[string]string, error) {
	if strings.TrimSpace(enc) == "" {
		return nil, nil
	}
	if s.box == nil {
		return nil, errors.New("加密密钥未配置")
	}
	var h map[string]string
	if err := s.box.DecryptJSON(enc, &h); err != nil {
		return nil, err
	}
	return h, nil
}

type headerRoundTripper struct {
	base    http.RoundTripper
	headers map[string]string
}

func (h *headerRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	r := req.Clone(req.Context())
	for k, v := range h.headers {
		r.Header.Set(k, v)
	}
	telemetry.InjectTraceHeaders(req.Context(), r.Header)
	return h.base.RoundTrip(r)
}

func (s *UpstreamService) httpClient(headers map[string]string) *http.Client {
	base := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           s.dialContext(),
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          20,
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: time.Second,
	}
	return &http.Client{
		Transport: &headerRoundTripper{base: base, headers: headers},
		Timeout:   s.cfg.MCPToolTimeout,
	}
}

// dialContext refuses private destinations unless MCP_ALLOW_PRIVATE_HOSTS is
// enabled, and pins the resolved IP to avoid DNS-rebinding races.
func (s *UpstreamService) dialContext() func(context.Context, string, string) (net.Conn, error) {
	dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	allowPrivate := s.cfg.MCPAllowPrivate
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		if allowPrivate {
			return dialer.DialContext(ctx, network, addr)
		}
		ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
		if err != nil {
			return nil, err
		}
		for _, ip := range ips {
			if !isPublicMCPIP(ip.IP) {
				return nil, fmt.Errorf("MCP 目标地址不允许访问内网: %s", host)
			}
		}
		if len(ips) == 0 {
			return nil, fmt.Errorf("MCP 目标地址无法解析: %s", host)
		}
		return dialer.DialContext(ctx, network, net.JoinHostPort(ips[0].IP.String(), port))
	}
}

func isPublicMCPIP(ip net.IP) bool {
	if ip == nil {
		return false
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsUnspecified() || ip.IsMulticast() {
		return false
	}
	return true
}

// ── Validation ──────────────────────────────────────────────────────────────

func validateMCPServerInput(in MCPServerInput, partial bool) error {
	if in.Name == "" && !partial {
		return errors.New("name 不能为空")
	}
	if in.Name != "" {
		if len(in.Name) > 64 {
			return errors.New("name 过长")
		}
		for _, r := range in.Name {
			ok := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') ||
				(r >= '0' && r <= '9') || r == '_' || r == '-' || r == '.'
			if !ok {
				return errors.New("name 只允许字母、数字、下划线、中划线和点")
			}
		}
	}
	if in.URL == "" && !partial {
		return errors.New("url 不能为空")
	}
	if in.URL != "" {
		lower := strings.ToLower(in.URL)
		if !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://") {
			return errors.New("url 必须是 http 或 https")
		}
		if len(in.URL) > 2048 {
			return errors.New("url 过长")
		}
	}
	if len(in.Headers) > 20 {
		return errors.New("headers 最多 20 个")
	}
	for k, v := range in.Headers {
		if strings.TrimSpace(k) == "" || len(k) > 128 {
			return errors.New("header 名称非法")
		}
		if len(v) > 4096 || strings.ContainsAny(v, "\r\n") {
			return errors.New("header 值非法")
		}
	}
	return nil
}

// ── HTTP handlers ───────────────────────────────────────────────────────────

// Register mounts the admin routes for upstream MCP server management.
func (s *UpstreamService) Register(mux *http.ServeMux) {
	mux.Handle("GET /api/agents/{id}/mcp-servers", auth.RequireAdmin(http.HandlerFunc(s.handleList)))
	mux.Handle("POST /api/agents/{id}/mcp-servers", auth.RequireAdmin(http.HandlerFunc(s.handleCreate)))
	mux.Handle("PATCH /api/mcp-servers/{id}", auth.RequireAdmin(http.HandlerFunc(s.handleUpdate)))
	mux.Handle("DELETE /api/mcp-servers/{id}", auth.RequireAdmin(http.HandlerFunc(s.handleDelete)))
	mux.Handle("POST /api/mcp-servers/{id}/refresh", auth.RequireAdmin(http.HandlerFunc(s.handleRefresh)))
}

func (s *UpstreamService) handleList(w http.ResponseWriter, r *http.Request) {
	agentID := strings.TrimSpace(r.PathValue("id"))
	if agentID == "" {
		httpx.WriteError(w, r, apperr.Invalid("缺少 agent id"))
		return
	}
	views, err := s.List(r.Context(), agentID)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, views, "ok", httpx.TraceID(r.Context()))
}

func (s *UpstreamService) handleCreate(w http.ResponseWriter, r *http.Request) {
	agentID := strings.TrimSpace(r.PathValue("id"))
	if agentID == "" {
		httpx.WriteError(w, r, apperr.Invalid("缺少 agent id"))
		return
	}
	var in MCPServerInput
	if err := httpx.DecodeJSON(w, r, &in, 64<<10); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	view, err := s.Create(r.Context(), agentID, in)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, view, "ok", httpx.TraceID(r.Context()))
}

func (s *UpstreamService) handleUpdate(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		httpx.WriteError(w, r, apperr.Invalid("缺少 id"))
		return
	}
	var in MCPServerInput
	if err := httpx.DecodeJSON(w, r, &in, 64<<10); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	view, err := s.Update(r.Context(), id, in)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, view, "ok", httpx.TraceID(r.Context()))
}

func (s *UpstreamService) handleDelete(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		httpx.WriteError(w, r, apperr.Invalid("缺少 id"))
		return
	}
	if err := s.Delete(r.Context(), id); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"id": id, "deleted": true}, "ok", httpx.TraceID(r.Context()))
}

func (s *UpstreamService) handleRefresh(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		httpx.WriteError(w, r, apperr.Invalid("缺少 id"))
		return
	}
	view, err := s.Refresh(r.Context(), id)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, view, "ok", httpx.TraceID(r.Context()))
}

// ── Helpers ─────────────────────────────────────────────────────────────────

func parseStoredTools(raw string) []upstreamTool {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var tools []upstreamTool
	if err := json.Unmarshal([]byte(raw), &tools); err != nil {
		return nil
	}
	return tools
}

func mustJSONString(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return "[]"
	}
	return string(b)
}

// ── Upstream tool exposure on the gateway ───────────────────────────────────

type upstreamBinding struct {
	agent   domain.Agent
	server  domain.MCPServer
	tool    string // upstream tool name
	exposed string // gateway tool name
}

// addUpstreamTools registers the mcp__<agent>__<server>__<tool> proxy tools.
func (g *Gateway) addUpstreamTools(s *sdkmcp.Server, p auth.Principal) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	agents, err := g.allowedAgents(ctx, p)
	if err != nil {
		g.log.Warn("list agents for mcp tools", "err", err)
		return
	}
	agentByID := make(map[string]domain.Agent, len(agents))
	agentIDs := make([]string, 0, len(agents))
	for _, a := range agents {
		agentByID[a.ID] = a
		agentIDs = append(agentIDs, a.ID)
	}
	if len(agentIDs) == 0 {
		return
	}
	servers, err := g.upstream.EnabledForAgents(ctx, agentIDs)
	if err != nil {
		g.log.Warn("list upstream mcp servers", "err", err)
		return
	}
	seen := make(map[string]struct{})
	for _, srv := range servers {
		agent, ok := agentByID[srv.AgentID]
		if !ok {
			continue
		}
		tools := g.upstream.resolveTools(ctx, srv)
		for _, t := range tools {
			exposed := upstreamToolName(agent, srv, t.Name)
			if _, dup := seen[exposed]; dup {
				g.log.Warn("duplicate upstream mcp tool name skipped", "tool", exposed, "server_id", srv.ID)
				continue
			}
			seen[exposed] = struct{}{}
			binding := upstreamBinding{agent: agent, server: srv, tool: t.Name, exposed: exposed}
			schema := parseInputSchema(t.InputSchema)
			description := t.Description
			if description == "" {
				description = fmt.Sprintf("Upstream MCP tool %q from agent %s (server %s).", t.Name, agent.Name, srv.Name)
			}
			s.AddTool(&sdkmcp.Tool{
				Name:        exposed,
				Description: description,
				InputSchema: schema,
			}, g.upstreamToolHandler(binding))
		}
	}
}

func (g *Gateway) upstreamToolHandler(b upstreamBinding) sdkmcp.ToolHandler {
	return func(ctx context.Context, req *sdkmcp.CallToolRequest) (*sdkmcp.CallToolResult, error) {
		p, ok := principalOf(ctx, req)
		if !ok {
			return errorResult("未认证的调用"), nil
		}
		var args any
		if req != nil && req.Params != nil && len(req.Params.Arguments) > 0 {
			if err := json.Unmarshal(req.Params.Arguments, &args); err != nil {
				return errorResult("参数格式错误: " + err.Error()), nil
			}
		}
		return g.instrument(ctx, p, b.exposed, "mcp", b.agent.ID, b.server.Name, g.headerOf(req), func(ctx context.Context) (*sdkmcp.CallToolResult, error) {
			if !p.HasScope(domain.ScopeMCPTools) {
				return errorResult("缺少 scope: " + domain.ScopeMCPTools), nil
			}
			if !p.AllowsAgent(b.agent.ID) {
				return errorResult("凭据无权访问该 Agent"), nil
			}
			res, err := g.upstream.CallTool(ctx, b.server, b.tool, args)
			if err != nil {
				return errorResult("上游 MCP 调用失败: " + err.Error()), nil
			}
			return res, nil
		}), nil
	}
}

// parseInputSchema returns the upstream schema unchanged, falling back to an
// empty object schema when the upstream sent nothing usable.
func parseInputSchema(raw json.RawMessage) any {
	if len(raw) == 0 || !json.Valid(raw) {
		return objectSchema(nil)
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return objectSchema(nil)
	}
	if m, ok := v.(map[string]any); ok {
		if len(m) == 0 {
			return objectSchema(nil)
		}
		return m
	}
	return objectSchema(nil)
}

// slugify lowercases and replaces characters that are not valid in MCP tool
// names.
func slugify(in string) string {
	var b strings.Builder
	prevUnderscore := false
	for _, r := range strings.ToLower(strings.TrimSpace(in)) {
		valid := (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '.'
		if valid {
			b.WriteRune(r)
			prevUnderscore = false
			continue
		}
		if b.Len() > 0 && !prevUnderscore {
			b.WriteByte('_')
			prevUnderscore = true
		}
	}
	out := strings.Trim(b.String(), "_-.")
	if out == "" {
		return "x"
	}
	return out
}

func upstreamToolName(agent domain.Agent, srv domain.MCPServer, tool string) string {
	agentSlug := slugify(agent.Name)
	if strings.TrimSpace(agent.Name) == "" {
		agentSlug = slugify(agent.ID)
	}
	full := "mcp__" + agentSlug + "__" + slugify(srv.Name) + "__" + slugify(tool)
	if len(full) <= 128 {
		return full
	}
	short := truncate(full, 119)
	return strings.TrimRight(short, "_-.") + "_" + shortHash(full)
}

func shortHash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:4])
}
