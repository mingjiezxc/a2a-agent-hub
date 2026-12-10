package chat

import (
	"context"
	"sync"
	"testing"

	"github.com/mingjiezxc/a2a-agent-hub/internal/turn"
)

type capturingThoughtSink struct {
	turn.NoopSink

	mu       sync.Mutex
	thoughts []string
}

func (s *capturingThoughtSink) Thought(_ context.Context, text string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.thoughts = append(s.thoughts, text)
	return nil
}

// The production runner wraps the Lark sink in instrumentation and task
// tracking; thinking must still resolve through that chain.
func TestSinkWrappersExposeThoughtSink(t *testing.T) {
	inner := &capturingThoughtSink{}
	chain := instrumentSink(inner, nil, "", "", nil)
	resolved, ok := turn.ResolveThoughtSink(chain)
	if !ok || resolved != inner {
		t.Fatalf("resolved %T/%v, want the wrapped capturing sink", resolved, ok)
	}
	if err := resolved.Thought(context.Background(), "想"); err != nil {
		t.Fatal(err)
	}
	if len(inner.thoughts) != 1 || inner.thoughts[0] != "想" {
		t.Fatalf("thoughts = %+v", inner.thoughts)
	}
}
