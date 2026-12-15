package a2a

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aclient"
	"github.com/a2aproject/a2a-go/v2/a2acompat/a2av0"
	"github.com/a2aproject/a2a-go/v2/a2aext"
)

// Config configures the client factory.
type Config struct {
	// AllowPrivate permits private/loopback agent URLs (A2A_ALLOW_PRIVATE_HOSTS).
	AllowPrivate bool
	// CardTimeout bounds card resolution (A2A_CARD_TIMEOUT, default 15s).
	CardTimeout time.Duration
	// CacheTTL keeps constructed clients warm. Zero disables caching.
	CacheTTL time.Duration
}

// Target identifies the A2A endpoint to talk to.
type Target struct {
	AgentID string
	// URL is the agent base URL (or a direct card URL).
	URL string
	// CardJSON is the card document stored on the agent row. When empty the
	// factory resolves the card from URL.
	CardJSON string
	// InterfaceURL overrides the JSON-RPC endpoint taken from the card. A
	// source-linked agent sets it to the in-cluster controller URL because
	// kagent cards advertise the public gateway instead.
	InterfaceURL string
	Auth         Auth
}

// Factory builds hardened A2A clients and resolves agent cards.
type Factory struct {
	cfg      Config
	guard    *Guard
	resolver *CardResolver

	mu    sync.Mutex
	cache map[string]cachedCaller
}

type cachedCaller struct {
	caller  *Caller
	expires time.Time
}

// NewFactory constructs a Factory. CacheTTL <= 0 disables client caching.
func NewFactory(cfg Config) *Factory {
	if cfg.CardTimeout <= 0 {
		cfg.CardTimeout = 15 * time.Second
	}
	guard := NewGuard(cfg.AllowPrivate)
	return &Factory{
		cfg:      cfg,
		guard:    guard,
		resolver: NewCardResolver(guard, cfg.CardTimeout),
		cache:    make(map[string]cachedCaller),
	}
}

// Guard exposes the SSRF guard so handlers can validate agent URLs.
func (f *Factory) Guard() *Guard { return f.guard }

// ValidateURL validates an agent URL against the SSRF policy.
func (f *Factory) ValidateURL(ctx context.Context, raw string) error {
	_, err := f.guard.ValidateURL(ctx, raw)
	return err
}

// ResolveCard fetches and parses the agent card at rawURL.
func (f *Factory) ResolveCard(ctx context.Context, rawURL string, auth Auth) (*CardResult, error) {
	headers := auth.Headers()
	headers = HeaderMap(headers, map[string]string{"User-Agent": "a2a-agent-hub"})
	return f.resolver.Resolve(ctx, rawURL, headers)
}

// ResolveCardWithTrace is ResolveCard plus outbound trace headers.
func (f *Factory) ResolveCardWithTrace(ctx context.Context, rawURL string, auth Auth, traceHeaders map[string]string) (*CardResult, error) {
	headers := HeaderMap(auth.Headers(), traceHeaders, map[string]string{"User-Agent": "a2a-agent-hub"})
	return f.resolver.Resolve(ctx, rawURL, headers)
}

// Acquire returns a Caller for tgt, reusing a cached client when possible.
func (f *Factory) Acquire(ctx context.Context, tgt Target) (*Caller, error) {
	if tgt.URL == "" {
		return nil, fmt.Errorf("agent 地址为空")
	}
	if f.cfg.CacheTTL > 0 && tgt.AgentID != "" {
		f.mu.Lock()
		entry, ok := f.cache[tgt.AgentID]
		f.mu.Unlock()
		if ok && time.Now().Before(entry.expires) {
			return entry.caller, nil
		}
	}
	caller, err := f.build(ctx, tgt)
	if err != nil {
		return nil, err
	}
	if f.cfg.CacheTTL > 0 && tgt.AgentID != "" {
		f.mu.Lock()
		if old, ok := f.cache[tgt.AgentID]; ok && old.caller != caller {
			_ = old.caller.Close()
		}
		f.cache[tgt.AgentID] = cachedCaller{caller: caller, expires: time.Now().Add(f.cfg.CacheTTL)}
		f.mu.Unlock()
	}
	return caller, nil
}

// Invalidate drops a cached client, e.g. after a card refresh.
func (f *Factory) Invalidate(agentID string) {
	if agentID == "" {
		return
	}
	f.mu.Lock()
	entry, ok := f.cache[agentID]
	delete(f.cache, agentID)
	f.mu.Unlock()
	if ok {
		_ = entry.caller.Close()
	}
}

// Close releases every cached client.
func (f *Factory) Close() error {
	f.mu.Lock()
	cached := f.cache
	f.cache = make(map[string]cachedCaller)
	f.mu.Unlock()
	var errs []error
	for _, entry := range cached {
		if err := entry.caller.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (f *Factory) build(ctx context.Context, tgt Target) (*Caller, error) {
	card, err := f.card(ctx, tgt)
	if err != nil {
		return nil, err
	}
	preferred := preferredInterface(card)
	if preferred == nil {
		return nil, fmt.Errorf("agent card 未声明可用的通信接口")
	}
	if tgt.InterfaceURL != "" {
		pinCardInterfaces(card, tgt.InterfaceURL)
		preferred = preferredInterface(card)
		if preferred == nil {
			return nil, fmt.Errorf("agent card 未声明可用的通信接口")
		}
	}
	// The card is remote input: never dial an interface that bypasses the SSRF
	// policy (for example a metadata address declared by a hostile card).
	if _, err := f.guard.ValidateURL(ctx, preferred.URL); err != nil {
		return nil, fmt.Errorf("Agent Card 接口地址不安全: %w", err)
	}
	protocol, transport, legacy := describeCard(card)

	// The streaming turn lifetime is owned by the upstream agent. Callers pass
	// their own context (user cancel, shutdown) for cancellation; no whole
	// request timeout is installed on the A2A client.
	httpClient := f.guard.HTTPClient(0)
	options := []a2aclient.FactoryOption{
		a2aclient.WithDefaultsDisabled(),
		a2aclient.WithJSONRPCTransport(httpClient),
		a2av0.WithJSONRPCTransport(a2av0.JSONRPCTransportConfig{Client: httpClient}),
		// kagent advertises the token-usage extension on the card and emits it
		// regardless, but the A2A spec expects a client that reads it to opt
		// in. The activator is a no-op for agents that do not advertise it.
		a2aclient.WithCallInterceptors(a2aext.NewActivator(kagentUsageExtensionKey)),
		a2aclient.WithConfig(a2aclient.Config{
			PreferredTransports: []a2a.TransportProtocol{a2a.TransportProtocolJSONRPC},
		}),
	}
	client, err := a2aclient.NewFromCard(ctx, card, options...)
	if err != nil {
		return nil, fmt.Errorf("无法连接 Agent: %w", err)
	}
	return &Caller{
		factory:   f,
		client:    client,
		card:      card,
		protocol:  protocol,
		transport: transport,
		legacy:    legacy,
		agentID:   tgt.AgentID,
		streaming: card.Capabilities.Streaming,
	}, nil
}

func (f *Factory) card(ctx context.Context, tgt Target) (*a2a.AgentCard, error) {
	if card, err := ParseStoredCard(tgt.CardJSON); err == nil && len(card.SupportedInterfaces) > 0 {
		return card, nil
	}
	resolved, err := f.ResolveCard(ctx, tgt.URL, tgt.Auth)
	if err != nil {
		return nil, fmt.Errorf("解析 agent card 失败: %w", err)
	}
	return resolved.Card, nil
}

// Caller is a connected A2A client bound to one agent.
type Caller struct {
	factory   *Factory
	client    *a2aclient.Client
	card      *a2a.AgentCard
	protocol  string
	transport string
	legacy    bool
	agentID   string
	streaming bool
}

// Card returns the card the client was built from.
func (c *Caller) Card() *a2a.AgentCard { return c.card }

// ProtocolVersion is "1.0" or "0.3".
func (c *Caller) ProtocolVersion() string { return c.protocol }

// Legacy reports whether the endpoint speaks the v0.3 protocol.
func (c *Caller) Legacy() bool { return c.legacy }

// Transport is the protocol binding recorded for the agent ("JSONRPC").
func (c *Caller) Transport() string { return c.transport }

// Streaming reports whether the agent advertises streaming support.
func (c *Caller) Streaming() bool { return c.streaming }

// Close releases transport resources.
func (c *Caller) Close() error {
	if c.client == nil {
		return nil
	}
	return c.client.Destroy()
}

// GetTask fetches a task from the agent.
func (c *Caller) GetTask(ctx context.Context, taskID string) (*a2a.Task, error) {
	if taskID == "" {
		return nil, fmt.Errorf("task_id 为空")
	}
	task, err := c.client.GetTask(ctx, &a2a.GetTaskRequest{ID: a2a.TaskID(taskID)})
	if err != nil {
		return nil, err
	}
	return task, nil
}

// CancelTask asks the agent to cancel a running task.
func (c *Caller) CancelTask(ctx context.Context, taskID string) error {
	if taskID == "" {
		return fmt.Errorf("task_id 为空")
	}
	_, err := c.client.CancelTask(ctx, &a2a.CancelTaskRequest{ID: a2a.TaskID(taskID)})
	return err
}
