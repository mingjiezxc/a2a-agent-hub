// Package telemetry configures OpenTelemetry tracing and metrics for the hub.
//
// Setup installs global providers even when no OTLP endpoint is configured:
// in that case the global providers are no-ops, so callers never need nil
// checks. Export failures are always non-blocking.
package telemetry

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetrichttp"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/metric"
	metricnoop "go.opentelemetry.io/otel/metric/noop"
	"go.opentelemetry.io/otel/propagation"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
	tracenoop "go.opentelemetry.io/otel/trace/noop"

	"github.com/mingjiezxc/a2a-agent-hub/internal/config"
)

// InstrumentationName identifies hub spans and metrics.
const InstrumentationName = "github.com/mingjiezxc/a2a-agent-hub"

// Attribute keys required by docs/otlp-conventions.md.
const (
	AttrUserID        = "user_id"
	AttrAgentID       = "agent_id"
	AttrToolName      = "tool.name"
	AttrToolSource    = "tool.source"
	AttrToolStatus    = "tool.status"
	AttrUsageInput    = "gen_ai.usage.input_tokens"
	AttrUsageOutput   = "gen_ai.usage.output_tokens"
	AttrUsageTotal    = "gen_ai.usage.total_tokens"
	AttrUsageSource   = "gen_ai.usage.source"
	AttrLarkOpenID    = "lark.open_id"
	AttrLarkAppID     = "lark.app_id"
	AttrLarkChatID    = "lark.chat_id"
	AttrA2ATaskID     = "a2a.task_id"
	AttrA2AContextID  = "a2a.context_id"
	AttrA2ATransport  = "a2a.transport"
	AttrAgentURL      = "agent.url"
	AttrChatSource    = "chat.source"
	AttrMCPServer     = "mcp.server"
	AttrLarkMessageID = "lark.message_id"
)

// Provider bundles the tracer/meter providers and their shutdown hooks.
type Provider struct {
	tp        trace.TracerProvider
	mp        metric.MeterProvider
	metrics   *Metrics
	shutdowns []func(context.Context) error
}

// Setup builds providers from config. An empty OTLP endpoint yields a no-op
// provider, but the global providers and W3C propagator are still installed so
// instrumentation calls are always safe.
func Setup(ctx context.Context, cfg *config.Config) (*Provider, error) {
	if cfg == nil {
		return nil, fmt.Errorf("telemetry: nil config")
	}
	endpoint := strings.TrimSpace(cfg.OTLPEndpoint)
	if endpoint == "" {
		p := Noop()
		p.SetGlobal()
		return p, nil
	}

	res := resource.NewWithAttributes("",
		attribute.String("service.name", nonEmpty(cfg.OTELServiceName, "a2a-agent-hub")),
		attribute.String("service.version", nonEmpty(cfg.Version, "dev")),
		attribute.String("deployment.environment", nonEmpty(cfg.Env, "development")),
	)

	traceOpts, err := traceExporterOptions(endpoint)
	if err != nil {
		return nil, err
	}
	traceExporter, err := otlptracehttp.New(ctx, traceOpts...)
	if err != nil {
		return nil, fmt.Errorf("telemetry: trace exporter: %w", err)
	}
	bsp := sdktrace.NewBatchSpanProcessor(traceExporter)
	tp := sdktrace.NewTracerProvider(
		sdktrace.WithResource(res),
		sdktrace.WithSpanProcessor(bsp),
		sdktrace.WithSampler(sdktrace.ParentBased(sdktrace.AlwaysSample())),
	)

	metricOpts, err := metricExporterOptions(endpoint)
	if err != nil {
		_ = tp.Shutdown(ctx)
		return nil, err
	}
	metricExporter, err := otlpmetrichttp.New(ctx, metricOpts...)
	if err != nil {
		_ = tp.Shutdown(ctx)
		return nil, fmt.Errorf("telemetry: metric exporter: %w", err)
	}
	mp := sdkmetric.NewMeterProvider(
		sdkmetric.WithResource(res),
		sdkmetric.WithReader(sdkmetric.NewPeriodicReader(metricExporter)),
	)

	p := &Provider{
		tp:      tp,
		mp:      mp,
		metrics: NewMetrics(mp.Meter(InstrumentationName), cfg.OTELMetricUserLabels),
		shutdowns: []func(context.Context) error{
			mp.Shutdown,
			tp.Shutdown,
		},
	}
	p.SetGlobal()
	return p, nil
}

// Noop returns a provider backed by no-op implementations.
func Noop() *Provider {
	mp := metricnoop.NewMeterProvider()
	return &Provider{
		tp:      tracenoop.NewTracerProvider(),
		mp:      mp,
		metrics: NewMetrics(mp.Meter(InstrumentationName), true),
	}
}

// NewProvider wraps externally built providers (tests, embedding).
func NewProvider(tp trace.TracerProvider, mp metric.MeterProvider, shutdowns ...func(context.Context) error) *Provider {
	if tp == nil {
		tp = tracenoop.NewTracerProvider()
	}
	if mp == nil {
		mp = metricnoop.NewMeterProvider()
	}
	return &Provider{
		tp:        tp,
		mp:        mp,
		metrics:   NewMetrics(mp.Meter(InstrumentationName), true),
		shutdowns: shutdowns,
	}
}

// SetGlobal installs this provider as the process-wide OpenTelemetry provider
// and sets the W3C trace-context propagator.
func (p *Provider) SetGlobal() {
	if p == nil {
		return
	}
	otel.SetTracerProvider(p.tp)
	otel.SetMeterProvider(p.mp)
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(
		propagation.TraceContext{},
		propagation.Baggage{},
	))
}

// Shutdown flushes and stops exporters. It is safe to call on a no-op provider.
func (p *Provider) Shutdown(ctx context.Context) error {
	if p == nil {
		return nil
	}
	var firstErr error
	for _, fn := range p.shutdowns {
		if fn == nil {
			continue
		}
		if err := fn(ctx); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// TracerProvider returns the provider's tracer provider.
func (p *Provider) TracerProvider() trace.TracerProvider {
	if p == nil || p.tp == nil {
		return tracenoop.NewTracerProvider()
	}
	return p.tp
}

// MeterProvider returns the provider's meter provider.
func (p *Provider) MeterProvider() metric.MeterProvider {
	if p == nil || p.mp == nil {
		return metricnoop.NewMeterProvider()
	}
	return p.mp
}

// Tracer returns a tracer bound to the provider.
func (p *Provider) Tracer() trace.Tracer {
	return p.TracerProvider().Tracer(InstrumentationName)
}

// Metrics returns the metric instruments bound to the provider.
func (p *Provider) Metrics() *Metrics { return p.metrics }

// Start starts a span on the provider.
func (p *Provider) Start(ctx context.Context, name string, opts ...trace.SpanStartOption) (context.Context, trace.Span) {
	return p.Tracer().Start(ctx, name, opts...)
}

// StartSpan starts a span using the configured global tracer provider.
func StartSpan(ctx context.Context, name string, attrs ...attribute.KeyValue) (context.Context, trace.Span) {
	ctx, span := otel.Tracer(InstrumentationName).Start(ctx, name)
	if len(attrs) > 0 {
		span.SetAttributes(attrs...)
	}
	return ctx, span
}

// EndSpan finishes a span with the standard error/ok status.
func EndSpan(span trace.Span, err error) {
	if span == nil {
		return
	}
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
	} else {
		span.SetStatus(codes.Ok, "")
	}
	span.End()
}

// InjectTraceHeaders writes W3C trace propagation headers into h.
func InjectTraceHeaders(ctx context.Context, h http.Header) {
	otel.GetTextMapPropagator().Inject(ctx, propagation.HeaderCarrier(h))
}

// ── Attribute helpers ───────────────────────────────────────────────────────

func AttrUser(id string) attribute.KeyValue    { return attribute.String(AttrUserID, id) }
func AttrAgent(id string) attribute.KeyValue   { return attribute.String(AttrAgentID, id) }
func AttrTool(name string) attribute.KeyValue  { return attribute.String(AttrToolName, name) }
func AttrSource(src string) attribute.KeyValue { return attribute.String(AttrToolSource, src) }
func AttrStatus(status string) attribute.KeyValue {
	return attribute.String(AttrToolStatus, status)
}

// ToolAttrs composes the required tool attributes for one invocation.
func ToolAttrs(toolName, source, status string) []attribute.KeyValue {
	return []attribute.KeyValue{
		attribute.String(AttrToolName, toolName),
		attribute.String(AttrToolSource, source),
		attribute.String(AttrToolStatus, status),
	}
}

// UsageAttrs returns the gen_ai.usage.* attributes. Token counts are only
// reported when the source says they were actually reported; nothing is ever
// estimated.
func UsageAttrs(input, output, total int, usageSource string) []attribute.KeyValue {
	if usageSource == "" {
		usageSource = "unknown"
	}
	attrs := []attribute.KeyValue{attribute.String(AttrUsageSource, usageSource)}
	if usageSource == "reported" {
		attrs = append(attrs,
			attribute.Int(AttrUsageInput, input),
			attribute.Int(AttrUsageOutput, output),
			attribute.Int(AttrUsageTotal, total),
		)
	}
	return attrs
}

// ── Metrics ─────────────────────────────────────────────────────────────────

// Metrics groups the instruments from docs/otlp-conventions.md.
type Metrics struct {
	includeUser     bool
	chatTurns       metric.Int64Counter
	chatDuration    metric.Float64Histogram
	genAITokens     metric.Int64Counter
	mcpToolCalls    metric.Int64Counter
	larkCardUpdates metric.Int64Counter
}

// NewMetrics creates the hub instruments. Instrument creation is best effort:
// a failure leaves a nil instrument and its recording call becomes a no-op.
func NewMetrics(m metric.Meter, includeUser bool) *Metrics {
	if m == nil {
		m = metricnoop.NewMeterProvider().Meter(InstrumentationName)
	}
	out := &Metrics{includeUser: includeUser}
	out.chatTurns, _ = m.Int64Counter("chat_turns_total",
		metric.WithDescription("Chat turns by agent, source and status"))
	out.chatDuration, _ = m.Float64Histogram("chat_turn_duration_seconds",
		metric.WithDescription("Chat turn duration"))
	out.genAITokens, _ = m.Int64Counter("gen_ai_tokens_total",
		metric.WithDescription("Reported token usage"))
	out.mcpToolCalls, _ = m.Int64Counter("mcp_tool_calls_total",
		metric.WithDescription("MCP tool invocations"))
	out.larkCardUpdates, _ = m.Int64Counter("lark_card_updates_total",
		metric.WithDescription("Lark CardKit update calls"))
	return out
}

func (m *Metrics) userAttrs(userID string) []attribute.KeyValue {
	if m == nil || !m.includeUser || userID == "" {
		return nil
	}
	return []attribute.KeyValue{attribute.String(AttrUserID, userID)}
}

// ChatTurn records one finished turn.
func (m *Metrics) ChatTurn(ctx context.Context, agentID, source, status, userID string, duration time.Duration) {
	if m == nil {
		return
	}
	base := []attribute.KeyValue{
		attribute.String(AttrAgentID, agentID),
		attribute.String("source", source),
		attribute.String("status", status),
	}
	m.add(ctx, m.chatTurns, 1, append(base, m.userAttrs(userID)...)...)
	if m.chatDuration != nil {
		m.chatDuration.Record(ctx, duration.Seconds(), metric.WithAttributes(
			attribute.String(AttrAgentID, agentID),
			attribute.String("source", source),
		))
	}
}

// Tokens records reported token usage. Unknown usage is never counted.
func (m *Metrics) Tokens(ctx context.Context, agentID, userID string, input, output, total int) {
	if m == nil || m.genAITokens == nil {
		return
	}
	attrs := append([]attribute.KeyValue{attribute.String(AttrAgentID, agentID)}, m.userAttrs(userID)...)
	m.add(ctx, m.genAITokens, int64(input), append(attrs, attribute.String("type", "input"))...)
	m.add(ctx, m.genAITokens, int64(output), append(attrs, attribute.String("type", "output"))...)
	m.add(ctx, m.genAITokens, int64(total), append(attrs, attribute.String("type", "total"))...)
}

// MCPToolCall records one MCP tool invocation.
func (m *Metrics) MCPToolCall(ctx context.Context, agentID, tool, status, userID string) {
	if m == nil {
		return
	}
	attrs := []attribute.KeyValue{
		attribute.String(AttrAgentID, agentID),
		attribute.String("tool", tool),
		attribute.String("status", status),
	}
	m.add(ctx, m.mcpToolCalls, 1, append(attrs, m.userAttrs(userID)...)...)
}

// LarkCardUpdate records one CardKit call.
func (m *Metrics) LarkCardUpdate(ctx context.Context, appID, status string) {
	m.add(ctx, m.larkCardUpdates, 1,
		attribute.String(AttrLarkAppID, appID),
		attribute.String("status", status),
	)
}

func (m *Metrics) add(ctx context.Context, counter metric.Int64Counter, v int64, attrs ...attribute.KeyValue) {
	if m == nil || counter == nil {
		return
	}
	counter.Add(ctx, v, metric.WithAttributes(attrs...))
}

// ── Endpoint helpers ────────────────────────────────────────────────────────

// splitEndpoint distinguishes "host:port" (path defaults are kept) from a URL
// that already carries an explicit path.
func splitEndpoint(endpoint string) (scheme, host, path string, err error) {
	raw := endpoint
	if !strings.Contains(raw, "://") {
		raw = "http://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", "", "", fmt.Errorf("telemetry: invalid OTLP endpoint %q: %w", endpoint, err)
	}
	if u.Host == "" {
		return "", "", "", fmt.Errorf("telemetry: invalid OTLP endpoint %q", endpoint)
	}
	scheme = strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", "", "", fmt.Errorf("telemetry: unsupported OTLP scheme %q", scheme)
	}
	return scheme, u.Host, u.Path, nil
}

// signalPath applies the OTLP endpoint path convention: a base path is a
// prefix and each signal appends its own /v1/<signal> suffix. An endpoint with
// no path keeps the exporter default path.
func signalPath(basePath, signal string) string {
	basePath = strings.TrimSuffix(basePath, "/")
	if basePath == "" || basePath == "/" {
		return ""
	}
	for _, s := range []string{"traces", "metrics", "logs"} {
		basePath = strings.TrimSuffix(basePath, "/v1/"+s)
	}
	return basePath + "/v1/" + signal
}

func traceExporterOptions(endpoint string) ([]otlptracehttp.Option, error) {
	scheme, host, path, err := splitEndpoint(endpoint)
	if err != nil {
		return nil, err
	}
	opts := []otlptracehttp.Option{otlptracehttp.WithEndpoint(host)}
	if scheme == "http" {
		opts = append(opts, otlptracehttp.WithInsecure())
	}
	if p := signalPath(path, "traces"); p != "" {
		opts = append(opts, otlptracehttp.WithURLPath(p))
	}
	return opts, nil
}

func metricExporterOptions(endpoint string) ([]otlpmetrichttp.Option, error) {
	scheme, host, path, err := splitEndpoint(endpoint)
	if err != nil {
		return nil, err
	}
	opts := []otlpmetrichttp.Option{otlpmetrichttp.WithEndpoint(host)}
	if scheme == "http" {
		opts = append(opts, otlpmetrichttp.WithInsecure())
	}
	if p := signalPath(path, "metrics"); p != "" {
		opts = append(opts, otlpmetrichttp.WithURLPath(p))
	}
	return opts, nil
}

func nonEmpty(v, fallback string) string {
	if strings.TrimSpace(v) == "" {
		return fallback
	}
	return v
}
