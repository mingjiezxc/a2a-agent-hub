package a2a

import (
	"context"

	"go.opentelemetry.io/otel/trace"
)

// TraceparentFromContext renders the W3C traceparent header for the active
// span, or "" when there is no valid span context.
func TraceparentFromContext(ctx context.Context) string {
	sc := trace.SpanContextFromContext(ctx)
	if !sc.IsValid() {
		return ""
	}
	return "00-" + sc.TraceID().String() + "-" + sc.SpanID().String() + "-" + sc.TraceFlags().String()
}
