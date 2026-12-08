package chat_test

import (
	"context"
	"strings"
	"testing"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/mingjiezxc/a2a-agent-hub/internal/chat"
	"github.com/mingjiezxc/a2a-agent-hub/internal/telemetry"
	"github.com/mingjiezxc/a2a-agent-hub/internal/turn"
)

func spanByName(spans []sdktrace.ReadOnlySpan, name string) sdktrace.ReadOnlySpan {
	for _, span := range spans {
		if span.Name() == name {
			return span
		}
	}
	return nil
}

func attrValue(span sdktrace.ReadOnlySpan, key string) (any, bool) {
	for _, kv := range span.Attributes() {
		if string(kv.Key) == key {
			return kv.Value.AsInterface(), true
		}
	}
	return nil, false
}

func TestRunEmitsTurnSpanAndMetrics(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))

	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	metrics := telemetry.NewMetrics(mp.Meter(telemetry.InstrumentationName), true)

	agentSrv := newFakeAgentServer(t, true)
	env := newTestEnvWithOptions(t, agentSrv.url, envOptions{tracerProvider: tp, metrics: metrics})
	conv := env.createConversation()

	result, err := env.svc.Run(context.Background(), turn.Input{
		UserID:         env.user.ID,
		AgentID:        env.agentID,
		ConversationID: conv.ID,
		Text:           "你好",
		Source:         turn.SourceWeb,
	}, turn.NoopSink{})
	if err != nil {
		t.Fatalf("run: %v", err)
	}

	spans := recorder.Ended()
	turnSpan := spanByName(spans, chat.SpanChatTurn)
	if turnSpan == nil {
		t.Fatalf("chat.turn span missing; spans=%v", spanNames(spans))
	}
	if turnSpan.Parent().IsValid() {
		t.Fatalf("chat.turn should be the root span for a direct Run")
	}
	if got, _ := attrValue(turnSpan, telemetry.AttrUserID); got != env.user.ID {
		t.Fatalf("user_id = %v", got)
	}
	if got, _ := attrValue(turnSpan, telemetry.AttrAgentID); got != env.agentID {
		t.Fatalf("agent_id = %v", got)
	}
	if got, _ := attrValue(turnSpan, telemetry.AttrChatSource); got != "web" {
		t.Fatalf("chat.source = %v", got)
	}
	if got, _ := attrValue(turnSpan, "conversation.id"); got != conv.ID {
		t.Fatalf("conversation.id = %v", got)
	}
	if got, _ := attrValue(turnSpan, "a2a.task_id"); got == "" {
		t.Fatalf("a2a.task_id missing: %v", got)
	}
	if got, _ := attrValue(turnSpan, "a2a.context_id"); got == "" {
		t.Fatalf("a2a.context_id missing: %v", got)
	}
	if got, _ := attrValue(turnSpan, telemetry.AttrUsageSource); got != "reported" {
		t.Fatalf("gen_ai.usage.source = %v", got)
	}
	if got, _ := attrValue(turnSpan, telemetry.AttrUsageTotal); got != int64(192) {
		t.Fatalf("gen_ai.usage.total_tokens = %v (%T)", got, got)
	}
	if got, _ := attrValue(turnSpan, "tool.names"); got != "web_search" {
		t.Fatalf("tool.names = %v", got)
	}
	if turnSpan.Status().Code.String() != "Ok" {
		t.Fatalf("span status = %v", turnSpan.Status())
	}

	sendSpan := spanByName(spans, chat.SpanA2ASend)
	if sendSpan == nil {
		t.Fatalf("a2a.send_streaming_message span missing; spans=%v", spanNames(spans))
	}
	if sendSpan.Parent().SpanID() != turnSpan.SpanContext().SpanID() {
		t.Fatalf("send span is not a child of chat.turn")
	}
	if got, _ := attrValue(sendSpan, telemetry.AttrA2ATransport); got != "JSONRPC" {
		t.Fatalf("a2a.transport = %v", got)
	}
	if got, _ := attrValue(sendSpan, telemetry.AttrAgentURL); got != agentSrv.url {
		t.Fatalf("agent.url = %v", got)
	}

	toolSpan := spanByName(spans, chat.SpanAgentTool)
	if toolSpan == nil {
		t.Fatalf("agent.tool span missing; spans=%v", spanNames(spans))
	}
	if got, _ := attrValue(toolSpan, telemetry.AttrToolName); got != "web_search" {
		t.Fatalf("tool.name = %v", got)
	}
	if got, _ := attrValue(toolSpan, telemetry.AttrToolSource); got != "agent" {
		t.Fatalf("tool.source = %v", got)
	}

	// The outbound call must carry the trace context so an instrumented agent
	// joins the same trace.
	traceparent := agentSrv.lastHeader("traceparent")
	if !strings.HasPrefix(traceparent, "00-") {
		t.Fatalf("outbound traceparent = %q", traceparent)
	}
	if !strings.Contains(traceparent, turnSpan.SpanContext().TraceID().String()) {
		t.Fatalf("traceparent %q does not carry trace %s", traceparent, turnSpan.SpanContext().TraceID())
	}

	// The DB row and result use the OTel trace id.
	if result.TraceID != turnSpan.SpanContext().TraceID().String() {
		t.Fatalf("result trace id = %q, want %q", result.TraceID, turnSpan.SpanContext().TraceID())
	}

	// Metrics: one turn, token counter with 128/64/192.
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collect metrics: %v", err)
	}
	var turnsSum, tokensTotal int64
	var tokenTypes map[string]int64
	for _, scope := range rm.ScopeMetrics {
		for _, metric := range scope.Metrics {
			switch metric.Name {
			case "chat_turns_total":
				sum, ok := metric.Data.(metricdata.Sum[int64])
				if !ok {
					t.Fatalf("chat_turns_total type = %T", metric.Data)
				}
				for _, dp := range sum.DataPoints {
					turnsSum += dp.Value
					if v, ok := dp.Attributes.Value(telemetry.AttrAgentID); !ok || v.AsString() != env.agentID {
						t.Fatalf("chat_turns_total agent attr = %v", dp.Attributes)
					}
				}
			case "gen_ai_tokens_total":
				sum, ok := metric.Data.(metricdata.Sum[int64])
				if !ok {
					t.Fatalf("gen_ai_tokens_total type = %T", metric.Data)
				}
				tokenTypes = make(map[string]int64)
				for _, dp := range sum.DataPoints {
					tokensTotal += dp.Value
					if v, ok := dp.Attributes.Value("type"); ok {
						tokenTypes[v.AsString()] = dp.Value
					}
				}
			}
		}
	}
	if turnsSum != 1 {
		t.Fatalf("chat_turns_total = %d", turnsSum)
	}
	if tokensTotal != 128+64+192 {
		t.Fatalf("gen_ai_tokens_total = %d (types=%v)", tokensTotal, tokenTypes)
	}
	if tokenTypes["input"] != 128 || tokenTypes["output"] != 64 || tokenTypes["total"] != 192 {
		t.Fatalf("token breakdown = %v", tokenTypes)
	}
}

func TestRunSpanRecordsFailure(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	agentSrv := newFakeAgentServer(t, true)
	env := newTestEnvWithOptions(t, agentSrv.url, envOptions{tracerProvider: tp})
	conv := env.createConversation()

	if _, err := env.svc.Run(context.Background(), turn.Input{
		UserID:         env.user.ID,
		AgentID:        env.agentID,
		ConversationID: conv.ID,
		Text:           "fail",
		Source:         turn.SourceWeb,
	}, turn.NoopSink{}); err == nil {
		t.Fatal("expected an upstream error")
	}

	turnSpan := spanByName(recorder.Ended(), chat.SpanChatTurn)
	if turnSpan == nil {
		t.Fatal("chat.turn span missing for a failed turn")
	}
	if turnSpan.Status().Code.String() != "Error" {
		t.Fatalf("failed span status = %v", turnSpan.Status())
	}
	if len(turnSpan.Events()) == 0 {
		t.Fatal("failed span should record the error event")
	}
	if got, _ := attrValue(turnSpan, telemetry.AttrUsageSource); got != "unknown" {
		t.Fatalf("usage source = %v", got)
	}
}

func spanNames(spans []sdktrace.ReadOnlySpan) []string {
	names := make([]string, len(spans))
	for i, span := range spans {
		names[i] = span.Name()
	}
	return names
}
