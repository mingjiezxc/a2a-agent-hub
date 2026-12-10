package turn

import (
	"context"
	"testing"
)

type thoughtCapableSink struct {
	NoopSink
}

func (thoughtCapableSink) Thought(context.Context, string) error { return nil }

type sinkWrapper struct {
	Sink
}

func (w sinkWrapper) Unwrap() Sink { return w.Sink }

func TestResolveThoughtSinkDirect(t *testing.T) {
	sink := thoughtCapableSink{}
	if _, ok := ResolveThoughtSink(sink); !ok {
		t.Fatal("a direct ThoughtSink must resolve")
	}
}

func TestResolveThoughtSinkThroughWrappers(t *testing.T) {
	sink := sinkWrapper{Sink: sinkWrapper{Sink: thoughtCapableSink{}}}
	resolved, ok := ResolveThoughtSink(sink)
	if !ok {
		t.Fatal("wrapped ThoughtSink must resolve")
	}
	if _, isThought := resolved.(thoughtCapableSink); !isThought {
		t.Fatalf("resolved %T, want the inner thought sink", resolved)
	}
}

func TestResolveThoughtSinkPlainChain(t *testing.T) {
	sink := sinkWrapper{Sink: sinkWrapper{Sink: NoopSink{}}}
	if _, ok := ResolveThoughtSink(sink); ok {
		t.Fatal("a chain without ThoughtSink must not resolve")
	}
}

func TestResolveThoughtSinkNil(t *testing.T) {
	if _, ok := ResolveThoughtSink(nil); ok {
		t.Fatal("nil sink must not resolve")
	}
}
