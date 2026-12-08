package chat_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	collectortrace "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/protobuf/proto"

	"go.opentelemetry.io/otel"
	metricnoop "go.opentelemetry.io/otel/metric/noop"
	tracenoop "go.opentelemetry.io/otel/trace/noop"

	"github.com/mingjiezxc/a2a-agent-hub/internal/chat"
	"github.com/mingjiezxc/a2a-agent-hub/internal/telemetry"
	"github.com/mingjiezxc/a2a-agent-hub/internal/testutil"
	"github.com/mingjiezxc/a2a-agent-hub/internal/turn"
)

// otlpCollector captures OTLP/HTTP trace exports from the real exporter.
type otlpCollector struct {
	mu    sync.Mutex
	spans []*tracepb.ResourceSpans
}

func (c *otlpCollector) exported() []*tracepb.ResourceSpans {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]*tracepb.ResourceSpans(nil), c.spans...)
}

func (c *otlpCollector) allSpans() []*tracepb.Span {
	var out []*tracepb.Span
	for _, rs := range c.exported() {
		for _, scope := range rs.ScopeSpans {
			out = append(out, scope.Spans...)
		}
	}
	return out
}

func TestTurnSpansReachOTLPExporter(t *testing.T) {
	collector := &otlpCollector{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if r.URL.Path == "/v1/traces" {
			var req collectortrace.ExportTraceServiceRequest
			if err := proto.Unmarshal(body, &req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			collector.mu.Lock()
			collector.spans = append(collector.spans, req.ResourceSpans...)
			collector.mu.Unlock()
		}
		w.Header().Set("Content-Type", "application/x-protobuf")
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	cfg := testutil.NewConfig(t)
	cfg.OTLPEndpoint = server.URL
	cfg.OTELServiceName = "a2a-agent-hub-test"
	ctx := context.Background()
	provider, err := telemetry.Setup(ctx, cfg)
	if err != nil {
		t.Fatalf("telemetry setup: %v", err)
	}
	// Restore no-op globals so later tests never touch the shut-down exporter.
	t.Cleanup(func() {
		otel.SetTracerProvider(tracenoop.NewTracerProvider())
		otel.SetMeterProvider(metricnoop.NewMeterProvider())
	})

	agentSrv := newFakeAgentServer(t, true)
	env := newTestEnvWithOptions(t, agentSrv.url, envOptions{
		tracerProvider: provider.TracerProvider(),
		metrics:        provider.Metrics(),
	})
	conv := env.createConversation()
	if _, err := env.svc.Run(ctx, turn.Input{
		UserID:         env.user.ID,
		AgentID:        env.agentID,
		ConversationID: conv.ID,
		Text:           "你好",
		Source:         turn.SourceWeb,
	}, turn.NoopSink{}); err != nil {
		t.Fatalf("run: %v", err)
	}
	// Shutdown flushes the batch span processor to the collector.
	if err := provider.Shutdown(ctx); err != nil {
		t.Fatalf("shutdown telemetry: %v", err)
	}

	spans := collector.allSpans()
	if len(spans) == 0 {
		t.Fatal("no spans reached the OTLP exporter")
	}
	var turnSpan *tracepb.Span
	for _, span := range spans {
		if span.Name == chat.SpanChatTurn {
			turnSpan = span
		}
	}
	if turnSpan == nil {
		t.Fatalf("chat.turn span not exported; got %d spans", len(spans))
	}
	attrs := map[string]string{}
	for _, kv := range turnSpan.Attributes {
		if kv.Value == nil {
			continue
		}
		switch v := kv.Value.Value.(type) {
		case *commonpb.AnyValue_StringValue:
			attrs[kv.Key] = v.StringValue
		case *commonpb.AnyValue_IntValue:
			attrs[kv.Key] = itoa(v.IntValue)
		}
	}
	if attrs[telemetry.AttrUserID] != env.user.ID {
		t.Fatalf("exported user_id = %q", attrs[telemetry.AttrUserID])
	}
	if attrs[telemetry.AttrAgentID] != env.agentID {
		t.Fatalf("exported agent_id = %q", attrs[telemetry.AttrAgentID])
	}
	if attrs[telemetry.AttrUsageTotal] != "192" {
		t.Fatalf("exported gen_ai.usage.total_tokens = %q", attrs[telemetry.AttrUsageTotal])
	}
	if attrs[telemetry.AttrUsageSource] != "reported" {
		t.Fatalf("exported gen_ai.usage.source = %q", attrs[telemetry.AttrUsageSource])
	}
	if attrs["a2a.task_id"] == "" || attrs["a2a.context_id"] == "" {
		t.Fatalf("exported a2a ids missing: %v", attrs)
	}
	if len(turnSpan.TraceId) != 16 {
		t.Fatalf("trace id length = %d", len(turnSpan.TraceId))
	}
}

func itoa(v int64) string {
	if v == 0 {
		return "0"
	}
	neg := v < 0
	if neg {
		v = -v
	}
	var buf [20]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
