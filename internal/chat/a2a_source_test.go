package chat_test

import (
	"context"
	"testing"

	sdka2a "github.com/a2aproject/a2a-go/v2/a2a"

	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
	"github.com/mingjiezxc/a2a-agent-hub/internal/turn"
)

func TestRunA2ASourceAndContextBinding(t *testing.T) {
	agentSrv := newFakeAgentServer(t, true)
	env := newTestEnv(t, agentSrv.url)

	convID, err := env.svc.ResolveA2AContext(context.Background(), env.user.ID, env.agentID, "")
	if err != nil {
		t.Fatalf("ResolveA2AContext: %v", err)
	}
	if convID == "" {
		t.Fatal("empty conversation id")
	}
	same, err := env.svc.ResolveA2AContext(context.Background(), env.user.ID, env.agentID, convID)
	if err != nil || same != convID {
		t.Fatalf("reuse context = %q, %v", same, err)
	}
	if _, err := env.svc.ResolveA2AContext(context.Background(), env.other.ID, env.agentID, convID); err == nil {
		t.Fatal("another user reused the context")
	}
	otherConv, err := env.svc.ResolveA2AContext(context.Background(), env.user.ID, env.agentID, "")
	if err != nil {
		t.Fatalf("second context: %v", err)
	}
	if otherConv == convID {
		t.Fatal("empty context did not create a fresh conversation")
	}

	result, err := env.svc.Run(context.Background(), turn.Input{
		UserID:         env.user.ID,
		AgentID:        env.agentID,
		ConversationID: convID,
		Text:           "你好",
		Source:         turn.SourceA2A,
		ForceNewTask:   true,
	}, turn.NoopSink{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if result.State != turn.StateCompleted || result.Text != "Hello, 你好" {
		t.Fatalf("result = %+v", result)
	}
	dto, _, err := env.svc.GetConversation(context.Background(), env.user.ID, convID)
	if err != nil {
		t.Fatalf("GetConversation: %v", err)
	}
	if dto.Source != domain.SourceA2A {
		t.Fatalf("conversation source = %q", dto.Source)
	}
	turns, _ := env.usage.snapshot()
	if len(turns) != 1 || turns[0].Source != domain.SourceA2A || turns[0].ConversationID != convID {
		t.Fatalf("usage = %+v", turns)
	}
}

func TestCancelA2APendingTaskCancelsSpecificTaskAfterBindingMoved(t *testing.T) {
	agentSrv := newFakeAgentServer(t, true)
	env := newTestEnv(t, agentSrv.url)
	ctx := context.Background()
	convID, err := env.svc.ResolveA2AContext(ctx, env.user.ID, env.agentID, "")
	if err != nil {
		t.Fatal(err)
	}
	waiting, err := env.svc.Run(ctx, turn.Input{
		UserID: env.user.ID, AgentID: env.agentID, ConversationID: convID,
		Text: "input_required", Source: turn.SourceA2A, ForceNewTask: true,
	}, turn.NoopSink{})
	if err != nil || waiting.State != turn.StateInputRequired || waiting.TaskID == "" {
		t.Fatalf("waiting result = %+v, err=%v", waiting, err)
	}
	// A new task in the same context completes and clears the resumable
	// binding; the older upstream task is still parked.
	if res, err := env.svc.Run(ctx, turn.Input{
		UserID: env.user.ID, AgentID: env.agentID, ConversationID: convID,
		Text: "你好", Source: turn.SourceA2A, ForceNewTask: true,
	}, turn.NoopSink{}); err != nil || res.State != turn.StateCompleted {
		t.Fatalf("follow-up result = %+v, err=%v", res, err)
	}
	var binding string
	if err := env.db.QueryRow(`SELECT task_id FROM conversations WHERE id = ?`, convID).Scan(&binding); err != nil {
		t.Fatal(err)
	}
	if binding != "" {
		t.Fatalf("conversation binding = %q, want cleared", binding)
	}
	if err := env.svc.CancelA2APendingTask(ctx, env.user.ID, env.agentID, convID, waiting.TaskID); err != nil {
		t.Fatalf("CancelA2APendingTask: %v", err)
	}
	got, err := env.svc.GetAgentTask(ctx, env.agentID, waiting.TaskID)
	if err != nil {
		t.Fatalf("GetAgentTask: %v", err)
	}
	if got.Status.State != sdka2a.TaskStateCanceled {
		t.Fatalf("upstream state = %s, want canceled", got.Status.State)
	}
}
