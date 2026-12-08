package telemetry

import (
	"context"
	"net/http"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/mingjiezxc/a2a-agent-hub/internal/testutil"
)

func TestSetupWithoutEndpointInstallsNoopGlobals(t *testing.T) {
	cfg := testutil.NewConfig(t)
	cfg.OTLPEndpoint = ""
	p, err := Setup(context.Background(), cfg)
	if err != nil {
		t.Fatalf("setup: %v", err)
	}
	if p == nil {
		t.Fatal("nil provider")
	}
	if got := otel.GetTracerProvider(); got != p.TracerProvider() {
		t.Fatal("global tracer provider was not installed")
	}
	if p.Metrics() == nil {
		t.Fatal("metrics were not initialized")
	}
	// Must not panic and must record nothing.
	ctx, span := p.Start(context.Background(), "noop")
	span.SetAttributes(AttrUser("u_1"))
	EndSpan(span, nil)
	if span.SpanContext().IsSampled() {
		t.Fatal("noop span unexpectedly sampled")
	}
	_ = ctx
	if err := p.Shutdown(context.Background()); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
}

func TestSpanAttributes(t *testing.T) {
	exp := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(
		sdktrace.WithSyncer(exp),
		sdktrace.WithSampler(sdktrace.AlwaysSample()),
	)
	p := NewProvider(tp, nil)
	ctx, span := p.Start(context.Background(), "mcp.tool.call")
	span.SetAttributes(
		AttrUser("u_01"),
		AttrAgent("ag_01"),
		AttrTool("web_search"),
		AttrSource("mcp"),
		AttrStatus("ok"),
	)
	span.SetAttributes(UsageAttrs(128, 64, 192, "reported")...)
	EndSpan(span, nil)
	_ = ctx

	spans := exp.GetSpans()
	if len(spans) != 1 {
		t.Fatalf("spans = %d", len(spans))
	}
	got := map[string]string{}
	for _, a := range spans[0].Attributes {
		got[string(a.Key)] = a.Value.Emit()
	}
	want := map[string]string{
		"user_id":                    "u_01",
		"agent_id":                   "ag_01",
		"tool.name":                  "web_search",
		"tool.source":                "mcp",
		"tool.status":                "ok",
		"gen_ai.usage.input_tokens":  "128",
		"gen_ai.usage.output_tokens": "64",
		"gen_ai.usage.total_tokens":  "192",
		"gen_ai.usage.source":        "reported",
	}
	for k, v := range want {
		if got[k] != v {
			t.Fatalf("attribute %s = %q, want %q (all=%v)", k, got[k], v, got)
		}
	}
}

func TestUsageAttrsNeverEstimate(t *testing.T) {
	attrs := UsageAttrs(0, 0, 0, "unknown")
	keys := map[string]bool{}
	for _, a := range attrs {
		keys[string(a.Key)] = true
	}
	if keys[AttrUsageInput] || keys[AttrUsageOutput] || keys[AttrUsageTotal] {
		t.Fatalf("unknown usage must not carry token attributes: %v", keys)
	}
	if !keys[AttrUsageSource] {
		t.Fatal("usage source attribute missing")
	}
}

func TestMetricsRecording(t *testing.T) {
	m := NewMetrics(nil, true)
	ctx := context.Background()
	// No-op instruments must accept every call.
	m.ChatTurn(ctx, "ag_1", "web", "completed", "u_1", time.Second)
	m.Tokens(ctx, "ag_1", "u_1", 1, 2, 3)
	m.MCPToolCall(ctx, "ag_1", "web_search", "ok", "u_1")
	m.LarkCardUpdate(ctx, "cli_1", "ok")
	var nilMetrics *Metrics
	nilMetrics.ChatTurn(ctx, "ag_1", "web", "ok", "u_1", time.Second)
}

func TestSplitEndpoint(t *testing.T) {
	cases := []struct {
		in     string
		scheme string
		host   string
		path   string
		wantOK bool
	}{
		{"http://192.168.188.103:4318", "http", "192.168.188.103:4318", "", true},
		{"https://collector.example.com", "https", "collector.example.com", "", true},
		{"http://collector:4318/custom/v1/traces", "http", "collector:4318", "/custom/v1/traces", true},
		{"collector:4318", "http", "collector:4318", "", true},
		{"ftp://collector:4318", "", "", "", false},
		{"", "", "", "", false},
	}
	for _, tc := range cases {
		scheme, host, path, err := splitEndpoint(tc.in)
		if tc.wantOK && err != nil {
			t.Fatalf("%q: %v", tc.in, err)
		}
		if !tc.wantOK && err == nil {
			t.Fatalf("%q: expected error", tc.in)
		}
		if tc.wantOK && (scheme != tc.scheme || host != tc.host || path != tc.path) {
			t.Fatalf("%q -> (%q,%q,%q), want (%q,%q,%q)", tc.in, scheme, host, path, tc.scheme, tc.host, tc.path)
		}
	}
}

func TestSignalPath(t *testing.T) {
	cases := map[string]string{
		"":                   "",
		"/":                  "",
		"/otlp":              "/otlp/v1/traces",
		"/otlp/":             "/otlp/v1/traces",
		"/custom/v1/traces":  "/custom/v1/traces",
		"/custom/v1/metrics": "/custom/v1/traces",
		"/v1/traces":         "/v1/traces",
	}
	for in, want := range cases {
		if got := signalPath(in, "traces"); got != want {
			t.Fatalf("signalPath(%q) = %q, want %q", in, got, want)
		}
	}
	if got := signalPath("/custom/v1/traces", "metrics"); got != "/custom/v1/metrics" {
		t.Fatalf("metrics path = %q", got)
	}
	if got := signalPath("/otlp", "metrics"); got != "/otlp/v1/metrics" {
		t.Fatalf("metrics base path = %q", got)
	}
}

func TestTraceHeaderInjection(t *testing.T) {
	exp := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(
		sdktrace.WithSyncer(exp),
		sdktrace.WithSampler(sdktrace.AlwaysSample()),
	)
	p := NewProvider(tp, nil)
	ctx, span := p.Start(context.Background(), "parent")
	defer span.End()
	h := http.Header{}
	InjectTraceHeaders(ctx, h)
	if h.Get("traceparent") == "" {
		t.Fatalf("traceparent missing: %v", h)
	}
}

func TestToolAttrsLength(t *testing.T) {
	attrs := ToolAttrs("t", "mcp", "ok")
	if len(attrs) != 3 {
		t.Fatalf("attrs = %v", attrs)
	}
}
