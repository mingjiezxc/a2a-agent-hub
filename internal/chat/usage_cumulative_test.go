package chat

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
	"github.com/mingjiezxc/a2a-agent-hub/internal/testutil"
	"github.com/mingjiezxc/a2a-agent-hub/internal/turn"
	"github.com/mingjiezxc/a2a-agent-hub/internal/usage"
)

type usageSink struct {
	turn.NoopSink
	usages []turn.Usage
}

func (s *usageSink) Usage(_ context.Context, u turn.Usage) error {
	s.usages = append(s.usages, u)
	return nil
}

func TestCumulativeUsageSinkSuppressesTaskLifetimeReports(t *testing.T) {
	inner := &usageSink{}
	sink := newCumulativeUsageSink(inner)
	ctx := context.Background()

	if err := sink.Usage(ctx, turn.Usage{TotalTokens: 240, Source: "reported", Cumulative: true}); err != nil {
		t.Fatalf("suppressed usage: %v", err)
	}
	if len(inner.usages) != 0 {
		t.Fatalf("cumulative usage reached the sink: %+v", inner.usages)
	}
	if err := sink.Usage(ctx, turn.Usage{TotalTokens: 90, Source: "reported"}); err != nil {
		t.Fatalf("per-turn usage: %v", err)
	}
	if len(inner.usages) != 1 || inner.usages[0].TotalTokens != 90 {
		t.Fatalf("per-turn usage = %+v; want one report of 90", inner.usages)
	}
}

// TestPersistNormalizesCumulativeTaskUsage drives one resumed kagent turn and
// checks that the single normalized value feeds the returned result, the stored
// message and the usage row.
func TestPersistNormalizesCumulativeTaskUsage(t *testing.T) {
	sqlDB := testutil.NewDB(t)
	user := testutil.SeedUser(t, sqlDB, domain.RoleMember)
	agent := testutil.SeedAgent(t, sqlDB, "Kagent Agent")
	svc := NewService(Deps{DB: sqlDB, Usage: usage.New(sqlDB)})
	ctx := context.Background()
	now := domain.Now()

	for _, id := range []string{"cv_a", "cv_b"} {
		if err := svc.repo.createConversation(ctx, domain.Conversation{
			ID: id, UserID: user.ID, AgentID: agent.ID, Title: "task",
			Source: domain.SourceWeb, State: "active", CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			t.Fatalf("create conversation %s: %v", id, err)
		}
	}
	insertTurn := func(id, convID string) {
		t.Helper()
		if err := svc.repo.insertTurn(ctx, domain.Turn{
			ID: id, ConversationID: convID, UserID: user.ID, AgentID: agent.ID,
			State: domain.TurnInputRequired, TaskID: "task_1", StartedAt: now, EndedAt: &now,
		}); err != nil {
			t.Fatalf("insert turn %s: %v", id, err)
		}
	}
	insertTurn("tn_1", "cv_a")
	insertTurn("tn_2", "cv_b")

	// The first turn of the task already recorded its share in conversation A.
	if err := usage.New(sqlDB).RecordTurn(ctx, usage.TurnUsage{
		UserID: user.ID, AgentID: agent.ID, ConversationID: "cv_a", TurnID: "tn_1",
		Source: domain.SourceWeb, InputTokens: 100, OutputTokens: 50, TotalTokens: 150,
		UsageSource: domain.UsageSourceReported,
	}); err != nil {
		t.Fatalf("record prior usage: %v", err)
	}

	conv := &conversationRow{Conversation: domain.Conversation{
		ID: "cv_b", UserID: user.ID, AgentID: agent.ID, Title: "task",
		Source: domain.SourceWeb, State: "active", CreatedAt: now, UpdatedAt: now,
	}}
	st := &turnState{
		input:        turn.Input{UserID: user.ID, AgentID: agent.ID, ConversationID: "cv_b", Text: "again", Source: turn.SourceWeb},
		conversation: conv,
		agent:        &agent,
		turnID:       "tn_2",
		ctx:          ctx,
		startedAt:    now,
	}
	res := &turn.Result{
		ConversationID: "cv_b",
		TaskID:         "task_1",
		State:          turn.StateCompleted,
		Text:           "答案",
		StartedAt:      now,
		FinishedAt:     now,
		Usage: turn.Usage{
			InputTokens: 160, OutputTokens: 80, TotalTokens: 240, Source: "reported", Cumulative: true,
		},
	}
	svc.persist(st, res, nil)

	if res.Usage != (turn.Usage{InputTokens: 60, OutputTokens: 30, TotalTokens: 90, Source: "reported"}) {
		t.Fatalf("result usage = %+v; want the turn delta", res.Usage)
	}

	var usageJSON string
	if err := sqlDB.QueryRowContext(ctx, `SELECT usage_json FROM messages
		WHERE conversation_id = ? ORDER BY created_at DESC, id DESC LIMIT 1`, "cv_b").Scan(&usageJSON); err != nil {
		t.Fatalf("read message usage: %v", err)
	}
	var stored turn.Usage
	if err := json.Unmarshal([]byte(usageJSON), &stored); err != nil {
		t.Fatalf("unmarshal message usage %q: %v", usageJSON, err)
	}
	if stored.TotalTokens != 90 || stored.Source != "reported" {
		t.Fatalf("stored message usage = %+v; want total 90 reported", stored)
	}

	var input, output, total int64
	if err := sqlDB.QueryRowContext(ctx, `SELECT input_tokens, output_tokens, total_tokens
		FROM usage_events WHERE turn_id = ?`, "tn_2").Scan(&input, &output, &total); err != nil {
		t.Fatalf("read usage event: %v", err)
	}
	if input != 60 || output != 30 || total != 90 {
		t.Fatalf("usage event = %d/%d/%d; want 60/30/90", input, output, total)
	}
}

func TestSubtractTokens(t *testing.T) {
	tests := []struct {
		name    string
		current int
		prior   int64
		want    int
	}{
		{"no prior", 100, 0, 100},
		{"delta", 240, 150, 90},
		{"same", 150, 150, 0},
		{"shrank", 10, 150, 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := subtractTokens(tc.current, tc.prior); got != tc.want {
				t.Fatalf("subtractTokens(%d, %d) = %d; want %d", tc.current, tc.prior, got, tc.want)
			}
		})
	}
}

func TestNormalizeCumulativeUsageDegradesOnLookupError(t *testing.T) {
	sqlDB := testutil.NewDB(t)
	svc := NewService(Deps{DB: sqlDB})
	st := &turnState{
		agent:  &domain.Agent{ID: "ag_test"},
		turnID: "tn_test",
		ctx:    context.Background(),
	}
	res := &turn.Result{TaskID: "task_test", Usage: turn.Usage{
		InputTokens: 100, OutputTokens: 50, TotalTokens: 150, Source: "reported", Cumulative: true,
	}}
	if err := sqlDB.Close(); err != nil {
		t.Fatalf("close test db: %v", err)
	}
	svc.normalizeCumulativeUsage(context.Background(), st, res)
	if res.Usage.Source != "unknown" || res.Usage.TotalTokens != 0 || res.Usage.Cumulative {
		t.Fatalf("usage after lookup error = %+v; want unknown with zero tokens", res.Usage)
	}
}
