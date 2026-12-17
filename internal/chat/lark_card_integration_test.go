package chat_test

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mingjiezxc/a2a-agent-hub/internal/lark"
	"github.com/mingjiezxc/a2a-agent-hub/internal/turn"
)

// recordingCardAPI captures the CardKit calls made by a lark.Sink.
type recordingCardAPI struct {
	mu       sync.Mutex
	answers  []string
	statuses []string
	panels   []string
	settings []string
	texts    []string
}

func (r *recordingCardAPI) CreateCard(context.Context, string) (string, error) {
	return "card_integration", nil
}

func (r *recordingCardAPI) SendCard(context.Context, string, string, string, string) (string, error) {
	return "om_integration", nil
}

func (r *recordingCardAPI) UpdateElement(_ context.Context, _, elementID, content string, _ int) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	switch elementID {
	case lark.CardElementAnswer:
		r.answers = append(r.answers, content)
	case lark.CardElementStatus:
		r.statuses = append(r.statuses, content)
	}
	return nil
}

func (r *recordingCardAPI) UpdateCardElement(_ context.Context, _, elementID, elementJSON string, _ int) error {
	if elementID == lark.CardElementActivity {
		r.mu.Lock()
		r.panels = append(r.panels, elementJSON)
		r.mu.Unlock()
	}
	return nil
}

func (r *recordingCardAPI) BatchUpdateCard(_ context.Context, _, _ string, _ int) error {
	return nil
}

func (r *recordingCardAPI) UpdateSettings(_ context.Context, _, settings string, _ int) error {
	r.mu.Lock()
	r.settings = append(r.settings, settings)
	r.mu.Unlock()
	return nil
}

func (r *recordingCardAPI) SendText(_ context.Context, _, _, _, text string) (string, error) {
	r.mu.Lock()
	r.texts = append(r.texts, text)
	r.mu.Unlock()
	return "om_text", nil
}

// TestChatRunnerDeliversThoughtsToLarkSink exercises the composition used in
// production: chat.Service.Run decorates the Lark sink with instrumentation and
// task tracking before the A2A caller sees it. The reasoning must still reach
// the card panel and stay out of the answer.
func TestChatRunnerDeliversThoughtsToLarkSink(t *testing.T) {
	agent := newFakeAgentServer(t, true)
	env := newTestEnv(t, agent.url)
	conv := env.createConversation()

	cards := &recordingCardAPI{}
	sink := lark.NewSink(lark.SinkOptions{
		API:      cards,
		Throttle: lark.NoopThrottle(),
		Title:    "Fixture Agent",
		ChatID:   "oc_integration",
		Logger:   slog.New(slog.NewTextHandler(io.Discard, nil)),
		Now:      time.Now,
	})
	ctx := context.Background()
	if err := sink.Open(ctx); err != nil {
		t.Fatalf("open sink: %v", err)
	}
	res, err := env.svc.Run(ctx, turn.Input{
		UserID:         env.user.ID,
		AgentID:        env.agentID,
		ConversationID: conv.ID,
		Text:           "thought please",
		Source:         turn.SourceLark,
	}, sink)
	if err != nil {
		t.Fatalf("run turn: %v", err)
	}
	if err := sink.Finish(ctx, res); err != nil {
		t.Fatalf("finish sink: %v", err)
	}
	if res.Text != "最终答案" {
		t.Fatalf("result text = %q, want the final answer only", res.Text)
	}

	cards.mu.Lock()
	defer cards.mu.Unlock()
	if len(cards.texts) != 0 {
		t.Fatalf("sink degraded to plain text: %+v", cards.texts)
	}
	if len(cards.answers) == 0 {
		t.Fatal("no answer element updates")
	}
	answer := cards.answers[len(cards.answers)-1]
	if strings.Contains(answer, "内部推理") {
		t.Errorf("reasoning leaked into the answer: %q", answer)
	}
	if !strings.Contains(answer, "最终答案") {
		t.Errorf("answer missing the final reply: %q", answer)
	}
	if len(cards.panels) != 1 {
		t.Fatalf("activity panel updates = %d, want 1", len(cards.panels))
	}
	panel := cards.panels[0]
	if !strings.Contains(panel, "内部推理") || !strings.Contains(panel, "思考") {
		t.Errorf("activity panel missing reasoning: %s", panel)
	}
	if len(cards.settings) != 1 || !strings.Contains(cards.settings[0], `"streaming_mode":false`) {
		t.Errorf("settings = %+v", cards.settings)
	}
}
