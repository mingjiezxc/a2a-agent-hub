package lark

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/mingjiezxc/a2a-agent-hub/internal/turn"
)

// TestSinkToolCountContinuesPastDetailCap guards the card statistics: tool
// counts in the panel header and footer must keep growing no matter how many
// invoked tools are stored with their full details, while the rendered list
// and retained payloads stay bounded.
func TestSinkToolCountContinuesPastDetailCap(t *testing.T) {
	card := &fakeCard{cardID: "card_tool_count"}
	sink := newTestSink(card)
	ctx := context.Background()
	if err := sink.Open(ctx); err != nil {
		t.Fatalf("Open: %v", err)
	}

	const total = 60
	for i := 0; i < total; i++ {
		tool := turn.ToolCall{
			ID:     fmt.Sprintf("call-%d", i),
			Name:   fmt.Sprintf("t%d", i),
			Status: "running",
			Source: "agent",
			Args:   json.RawMessage(`{"step":"running"}`),
		}
		if err := sink.ToolStarted(ctx, tool); err != nil {
			t.Fatalf("ToolStarted(%d): %v", i, err)
		}
		tool.Status = "ok"
		tool.DurationMS = i
		tool.Result = json.RawMessage(`{"step":"done"}`)
		if err := sink.Tool(ctx, tool); err != nil {
			t.Fatalf("Tool(%d): %v", i, err)
		}
	}
	if err := sink.Delta(ctx, "完成"); err != nil {
		t.Fatal(err)
	}
	if err := sink.Finish(ctx, turn.Result{Text: "完成", State: turn.StateCompleted}); err != nil {
		t.Fatalf("Finish: %v", err)
	}

	var panel string
	for _, call := range card.callsOf("update_card_element") {
		if call.ElementID == CardElementActivity {
			panel = call.Content
		}
	}
	if panel == "" {
		t.Fatal("final activity panel was not written")
	}
	if !strings.Contains(panel, fmt.Sprintf("工具 %d 次", total)) {
		t.Errorf("activity header stopped counting tools:\n%s", panel)
	}
	if !strings.Contains(panel, fmt.Sprintf("还有 %d 个工具已省略", total-ActivityMaxTools)) {
		t.Errorf("activity body lost the omitted-tool count:\n%s", panel)
	}

	sink.mu.Lock()
	defer sink.mu.Unlock()
	if len(sink.tools) != total {
		t.Fatalf("tracked tools = %d, want %d", len(sink.tools), total)
	}
	if last := sink.tools[total-1]; last.Status != "ok" || last.DurationMS != total-1 {
		t.Errorf("completion past the detail cap was not merged: %+v", last)
	}
	if last := sink.tools[total-1]; len(last.Args) != 0 || len(last.Result) != 0 {
		t.Errorf("tool payload beyond the detail cap was retained: args=%d result=%d", len(last.Args), len(last.Result))
	}
	if first := sink.tools[0]; len(first.Args) == 0 || len(first.Result) == 0 {
		t.Errorf("tool payload within the detail cap was dropped: args=%d result=%d", len(first.Args), len(first.Result))
	}
}

// TestSinkToolCountContinuesPastCapFromResult verifies the fallback path where
// the sink receives the completed tool list only at Finish.
func TestSinkToolCountContinuesPastCapFromResult(t *testing.T) {
	card := &fakeCard{cardID: "card_tool_result"}
	sink := newTestSink(card)
	ctx := context.Background()
	if err := sink.Open(ctx); err != nil {
		t.Fatalf("Open: %v", err)
	}
	const total = 60
	tools := make([]turn.ToolCall, total)
	for i := range tools {
		tools[i] = turn.ToolCall{
			ID:     fmt.Sprintf("call-%d", i),
			Name:   fmt.Sprintf("t%d", i),
			Status: "ok",
			Args:   json.RawMessage(`{"step":"done"}`),
			Result: json.RawMessage(`{"step":"done"}`),
		}
	}
	if err := sink.Finish(ctx, turn.Result{Text: "完成", State: turn.StateCompleted, Tools: tools}); err != nil {
		t.Fatalf("Finish: %v", err)
	}

	var panel string
	for _, call := range card.callsOf("update_card_element") {
		if call.ElementID == CardElementActivity {
			panel = call.Content
		}
	}
	if !strings.Contains(panel, fmt.Sprintf("工具 %d 次", total)) {
		t.Errorf("activity header stopped counting result tools:\n%s", panel)
	}
	if !strings.Contains(panel, fmt.Sprintf("还有 %d 个工具已省略", total-ActivityMaxTools)) {
		t.Errorf("activity body lost the omitted-tool count:\n%s", panel)
	}
	sink.mu.Lock()
	defer sink.mu.Unlock()
	if len(sink.tools) != total {
		t.Fatalf("tracked tools = %d, want %d", len(sink.tools), total)
	}
	if last := sink.tools[total-1]; len(last.Args) != 0 || len(last.Result) != 0 {
		t.Errorf("result tool payload beyond the detail cap was retained: args=%d result=%d", len(last.Args), len(last.Result))
	}
}
