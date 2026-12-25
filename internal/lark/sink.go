package lark

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/mingjiezxc/a2a-agent-hub/internal/turn"
)

// defaultActivityAnimationInterval is the production cadence for the running
// activity header animation.
const defaultActivityAnimationInterval = 700 * time.Millisecond

// activityAnimationCallTimeout bounds one best-effort header frame update so a
// stuck request cannot hold the sink lock until the turn finalizes.
const activityAnimationCallTimeout = 5 * time.Second

// toolDetailLimit keeps the previous retention budget for full tool arguments
// and results. Calls past it are still tracked and counted (the panel header
// and plain-text footer keep growing), but their payload is dropped because
// the Lark card only renders the tool name, status and duration.
const toolDetailLimit = 50

// SinkOptions configures one assistant reply for one Lark message.
type SinkOptions struct {
	// API renders the card and plain-text fallback.
	API CardAPI
	// Throttle rate limits card updates; nil uses a no-op throttle.
	Throttle *Throttle
	// Title is the card header title (usually the agent name).
	Title string
	// Subtitle is the optional header subtitle.
	Subtitle string
	// ChatID receives the answer for direct messages.
	ChatID string
	// ReplyTo replies to this message when set (group chats).
	ReplyTo string
	// ThreadID replies inside the topic when set.
	ThreadID string
	// WebURL links back to the conversation in the web console.
	WebURL string
	// TraceID is shown in the footer.
	TraceID string
	// Logger receives degraded-mode diagnostics.
	Logger *slog.Logger
	// Now is injectable for tests.
	Now func() time.Time
	// OnError is called once when the card path degrades.
	OnError func(op string, err error)
	// ActivityAnimationInterval animates the running activity header when > 0.
	// Zero disables the animation.
	ActivityAnimationInterval time.Duration
	// Resume continues an existing CardKit card in place instead of creating a
	// new message. The card keeps its message id; the history block records
	// the question and decision before the resumed answer streams in.
	Resume *CardResume
}

// CardResume identifies one existing streaming card and the persistent
// question/decision record to place above the resumed answer.
type CardResume struct {
	CardID           string
	MessageID        string
	Seq              int64
	HistoryMarkdown  string
	HistoryElementID string
}

// Sink streams one turn into a CardKit card and falls back to a plain text
// message when the card cannot be created or updated (for example when
// cardkit:card:write is missing).
type Sink struct {
	opts SinkOptions

	mu       sync.Mutex
	cardID   string
	msgID    string
	opened   bool
	closed   bool
	degraded bool
	seq      int

	text        strings.Builder
	pushedText  string
	artifacts   []string
	state       turn.State
	detail      string
	queuedShown bool
	usage       turn.Usage
	tools       []turn.ToolCall
	// toolIndex maps a tool call id to its entry in tools so completions merge
	// with their running record in O(1) even past the detail cap.
	toolIndex map[string]int
	thoughts  strings.Builder
	notes     []ActivityNote
	// pushedActivityBody is the last body content sent to the card's inner
	// markdown element. The initial card carries activityPlaceholder.
	pushedActivityBody string
	// activityBodyDisabled stops body updates after an API rejection without
	// stopping the header animation.
	activityBodyDisabled bool
	// lastTickWasBody alternates body and header writes when the body keeps
	// changing, so both stay live under the shared card-write throttle.
	lastTickWasBody bool
	traceID         string
	elapsed         time.Duration
	startedAt       time.Time
	degradeOp       string

	animMu     sync.Mutex
	animCancel context.CancelFunc
	animDone   chan struct{}
}

// Sink renders reasoning separately from the answer.
var (
	_ turn.ThoughtSink      = (*Sink)(nil)
	_ turn.ToolProgressSink = (*Sink)(nil)
)

// NewSink builds a sink for one reply.
func NewSink(opts SinkOptions) *Sink {
	if opts.Throttle == nil {
		opts.Throttle = NoopThrottle()
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	return &Sink{
		opts:               opts,
		traceID:            opts.TraceID,
		startedAt:          opts.Now(),
		pushedActivityBody: activityPlaceholder,
	}
}

// Open creates the card entity and sends it into the chat. Operational failures
// degrade the sink to plain text instead of failing the turn.
func (s *Sink) Open(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.opened || s.closed {
		return nil
	}
	s.opened = true
	s.startedAt = s.opts.Now()
	if s.opts.Resume != nil && strings.TrimSpace(s.opts.Resume.CardID) != "" {
		return s.resumeLocked(ctx, *s.opts.Resume)
	}
	if s.opts.API == nil {
		s.degradeLocked("open", fmt.Errorf("no card api"))
		return nil
	}
	cardJSON, err := BuildCard(CardSpec{
		Title:     s.opts.Title,
		Subtitle:  s.opts.Subtitle,
		Streaming: true,
		Actions: &ActionBarSpec{
			Stop:   true,
			WebURL: s.opts.WebURL,
		},
		Activity: &ActivitySpec{
			Summary: activityRunningSummary,
			Body:    activityPlaceholder,
		},
	})
	if err != nil {
		s.degradeLocked("build", err)
		return err
	}
	cardID, err := s.opts.API.CreateCard(ctx, cardJSON)
	if err != nil {
		s.degradeLocked("create", err)
		return err
	}
	s.cardID = cardID
	msgID, err := s.opts.API.SendCard(ctx, s.opts.ChatID, s.opts.ReplyTo, s.opts.ThreadID, cardID)
	if err != nil {
		s.degradeLocked("send", err)
		return err
	}
	s.msgID = msgID
	s.startActivityAnimationLocked(ctx)
	return nil
}

// resumeLocked continues an existing card after a HITL decision: it enables
// streaming again, inserts the finished question/decision record above the
// answer, removes the old form and resets the answer/activity/status for the
// resumed turn. The original message is never replaced by a new card.
func (s *Sink) resumeLocked(ctx context.Context, resume CardResume) error {
	s.cardID = strings.TrimSpace(resume.CardID)
	s.msgID = strings.TrimSpace(resume.MessageID)
	s.seq = int(resume.Seq)
	if s.opts.API == nil {
		s.degradeLocked("resume", fmt.Errorf("no card api"))
		return nil
	}
	settings, err := CardSettings(true, s.summary())
	if err != nil {
		s.degradeLocked("resume.settings", err)
		return err
	}
	s.seq++
	if err := s.opts.API.UpdateSettings(ctx, s.cardID, settings, s.seq); err != nil {
		s.degradeLocked("resume.settings", err)
		return err
	}
	actions := make([]any, 0, 5)
	if history := strings.TrimSpace(resume.HistoryMarkdown); history != "" {
		historyID := strings.TrimSpace(resume.HistoryElementID)
		if historyID == "" {
			historyID = "hitl_history"
		}
		actions = append(actions, map[string]any{
			"action": "add_elements",
			"params": map[string]any{
				"type":              "insert_before",
				"target_element_id": CardElementAnswer,
				"elements": []any{cardMarkdown{
					Tag:       "markdown",
					ElementID: historyID,
					Content:   history,
				}},
			},
		})
	}
	actions = append(actions, map[string]any{
		"action": "delete_elements",
		"params": map[string]any{"element_ids": []string{hitlFormElementID}},
	})
	panel := buildActivityPanel(ActivitySpec{
		Summary: activityRunningSummary,
		Body:    activityPlaceholder,
	})
	actions = append(actions,
		map[string]any{
			"action": "update_element",
			"params": map[string]any{
				"element_id": CardElementAnswer,
				"element": cardMarkdown{
					Tag:       "markdown",
					ElementID: CardElementAnswer,
					Content:   " ",
				},
			},
		},
		map[string]any{
			"action": "update_element",
			"params": map[string]any{
				"element_id": CardElementActivity,
				"element":    panel,
			},
		},
		map[string]any{
			"action": "update_element",
			"params": map[string]any{
				"element_id": CardElementStatus,
				"element": cardMarkdown{
					Tag:       "markdown",
					ElementID: CardElementStatus,
					Content:   StatusMarkdown(turn.StateWorking, "", turn.Usage{}, "", 0),
					TextSize:  "notation",
				},
			},
		},
	)
	raw, err := json.Marshal(actions)
	if err != nil {
		s.degradeLocked("resume.actions", err)
		return err
	}
	s.seq++
	if err := s.opts.API.BatchUpdateCard(ctx, s.cardID, string(raw), s.seq); err != nil {
		s.degradeLocked("resume.prepare", err)
		return err
	}
	s.state = turn.StateWorking
	s.startActivityAnimationLocked(ctx)
	return nil
}

// startActivityAnimationLocked starts the running-header ticker. It must be
// called with s.mu held after the card has been sent.
func (s *Sink) startActivityAnimationLocked(ctx context.Context) {
	if s.opts.ActivityAnimationInterval <= 0 || s.opts.API == nil || s.cardID == "" {
		return
	}
	animCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	s.animMu.Lock()
	s.animCancel = cancel
	s.animDone = done
	s.animMu.Unlock()
	go s.runActivityAnimation(animCtx, done)
}

// stopActivityAnimation cancels the ticker and waits for it to finish. It must
// be called before finalizing the card so no update can land after Finish/Fail.
func (s *Sink) stopActivityAnimation() {
	s.animMu.Lock()
	cancel := s.animCancel
	done := s.animDone
	s.animCancel = nil
	s.animMu.Unlock()
	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
}

func (s *Sink) runActivityAnimation(ctx context.Context, done chan struct{}) {
	defer close(done)
	ticker := time.NewTicker(s.opts.ActivityAnimationInterval)
	defer ticker.Stop()
	for frame := 1; ; frame++ {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		if !s.pushActivityAnimation(ctx, frame) {
			return
		}
	}
}

// pushActivityAnimation pushes one header frame. It returns false when the
// loop should stop (closed/degraded card, cancellation or an API error). A
// failed animation update is best-effort and never degrades the card.
func (s *Sink) pushActivityAnimation(ctx context.Context, frame int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ctx.Err() != nil || s.closed || s.degraded || s.cardID == "" || s.opts.API == nil {
		return false
	}
	if !s.opts.Throttle.Allow() {
		return true
	}
	thoughts := s.thoughts.String()
	body := activityLiveBody(thoughts, s.notes, s.tools)
	if !s.activityBodyDisabled && body != s.pushedActivityBody && !s.lastTickWasBody {
		s.lastTickWasBody = true
		s.pushActivityBodyLocked(ctx, body)
		return true
	}
	s.lastTickWasBody = false
	raw, err := json.Marshal([]any{activityAnimationAction(ActivityLiveSummary(frame, thoughts, s.notes, s.tools))})
	if err != nil {
		if s.opts.Logger != nil {
			s.opts.Logger.Warn("lark activity animation build failed", "err", err)
		}
		return false
	}
	callCtx, cancel := context.WithTimeout(ctx, activityAnimationCallTimeout)
	defer cancel()
	err = s.callCardWithStreamingRetry(callCtx, func() error {
		s.seq++
		return s.opts.API.BatchUpdateCard(callCtx, s.cardID, string(raw), s.seq)
	})
	if err != nil {
		if ctx.Err() == nil && s.opts.Logger != nil {
			s.opts.Logger.Warn("lark activity animation update failed", "err", err)
		}
		return false
	}
	return true
}

// pushActivityBodyLocked streams the live activity body into the panel's inner
// markdown element. It updates only that element's content, never the panel
// itself, so a panel the user expanded stays expanded. It must be called with
// s.mu held and a throttle slot already reserved.
func (s *Sink) pushActivityBodyLocked(ctx context.Context, body string) {
	callCtx, cancel := context.WithTimeout(ctx, activityAnimationCallTimeout)
	defer cancel()
	err := s.callCardWithStreamingRetry(callCtx, func() error {
		s.seq++
		return s.opts.API.UpdateElement(callCtx, s.cardID, CardElementActivityBody, body, s.seq)
	})
	if err != nil {
		// A rejected body update must not take the header animation down with
		// it; stop trying body updates until the final full-panel update.
		s.activityBodyDisabled = true
		if ctx.Err() == nil && s.opts.Logger != nil {
			s.opts.Logger.Warn("lark activity body update failed", "err", err)
		}
		return
	}
	s.pushedActivityBody = body
}

// Status records a turn state transition. Intermediate states are not pushed on
// their own so the card update budget stays available for answer text, except
// the initial queued notice: a message accepted behind another turn of the
// same chat should show that it is waiting rather than look stuck.
func (s *Sink) Status(ctx context.Context, state turn.State, detail string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if state != "" {
		s.state = state
	}
	detail = strings.TrimSpace(detail)
	if detail != "" {
		s.detail = detail
	}
	s.recordNoteLocked(state, detail)
	if s.closed || s.degraded || s.cardID == "" || s.opts.API == nil {
		return nil
	}
	if state == turn.StateQueued {
		content := StatusMarkdown(turn.StateQueued, s.detail, turn.Usage{}, s.traceID, 0)
		s.seq++
		if err := s.opts.API.UpdateElement(ctx, s.cardID, CardElementStatus, content, s.seq); err != nil && s.opts.Logger != nil {
			s.opts.Logger.Warn("lark queued status update failed", "err", err)
		}
		s.queuedShown = true
		return nil
	}
	if s.queuedShown {
		// The turn left the queue; replace the "排队中" footer so a long
		// running answer is not mislabeled until Finish.
		s.queuedShown = false
		content := StatusMarkdown(s.state, s.detail, s.usage, s.traceID, 0)
		s.seq++
		if err := s.opts.API.UpdateElement(ctx, s.cardID, CardElementStatus, content, s.seq); err != nil && s.opts.Logger != nil {
			s.opts.Logger.Warn("lark status transition update failed", "err", err)
		}
	}
	return nil
}

// recordNoteLocked appends one progress line for the activity panel, skipping
// consecutive duplicates so repeated state updates do not flood the panel.
func (s *Sink) recordNoteLocked(state turn.State, detail string) {
	if state == "" {
		state = s.state
	}
	if state == "" && detail == "" {
		return
	}
	if n := len(s.notes); n > 0 {
		last := s.notes[n-1]
		if last.State == state && last.Detail == TruncateText(oneLine(detail), ActivityMaxNoteBytes) {
			return
		}
	}
	if len(s.notes) >= ActivityMaxNotes {
		return
	}
	s.notes = append(s.notes, ActivityNote{
		At:     s.opts.Now().Sub(s.startedAt),
		State:  state,
		Detail: TruncateText(oneLine(detail), ActivityMaxNoteBytes),
	})
}

// Thought implements turn.ThoughtSink: agent reasoning is rendered in the
// activity panel instead of the answer.
func (s *Sink) Thought(_ context.Context, text string) error {
	if text == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	remaining := ActivityMaxThoughtBytes - s.thoughts.Len()
	if remaining <= 0 {
		return nil
	}
	if len(text) > remaining {
		text = TruncateText(text, remaining)
	}
	s.thoughts.WriteString(text)
	return nil
}

// Delta appends streamed text and pushes a card update when the throttle
// allows; skipped frames are included in the next update or the final one.
func (s *Sink) Delta(ctx context.Context, text string) error {
	if text == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.appendTextLocked(text)
	if s.degraded || s.cardID == "" {
		return nil
	}
	if !s.opts.Throttle.Allow() {
		return nil
	}
	s.pushAnswerLocked(ctx)
	return nil
}

// Artifact records a URL-bearing artifact. Text artifacts are skipped because
// agents normally stream the same content through Delta.
func (s *Sink) Artifact(_ context.Context, a turn.Artifact) error {
	if a.URL == "" {
		return nil
	}
	name := strings.TrimSpace(a.Name)
	if name == "" {
		name = "附件"
	}
	line := fmt.Sprintf("[%s](%s)", name, a.URL)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	if len(s.artifacts) < 20 {
		s.artifacts = append(s.artifacts, line)
	}
	s.appendTextLocked("\n\n" + line)
	return nil
}

// ToolStarted records a running tool call as soon as the agent starts it, so
// the running header count and the panel body reflect it before the call
// finishes.
func (s *Sink) ToolStarted(_ context.Context, t turn.ToolCall) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.upsertToolLocked(t)
	return nil
}

// Tool records a completed tool call for the footer and panel. A completion
// with the same id as an earlier ToolStarted replaces that entry so the count
// stays one per invocation.
func (s *Sink) Tool(_ context.Context, t turn.ToolCall) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.upsertToolLocked(t)
	return nil
}

func (s *Sink) upsertToolLocked(t turn.ToolCall) {
	if t.ID != "" {
		if s.toolIndex == nil {
			s.toolIndex = make(map[string]int, len(s.tools))
			for i := range s.tools {
				if id := s.tools[i].ID; id != "" {
					s.toolIndex[id] = i
				}
			}
		}
		if i, ok := s.toolIndex[t.ID]; ok {
			s.tools[i] = t
			s.dropToolPayloadLocked(i)
			return
		}
		s.toolIndex[t.ID] = len(s.tools)
	}
	s.tools = append(s.tools, t)
	s.dropToolPayloadLocked(len(s.tools) - 1)
}

// dropToolPayloadLocked keeps the tracked tool list compact when a turn
// invokes more tools than the detail cap: the entry stays available for
// counting and header/footer statistics, while its heavy arguments and
// results are released immediately.
func (s *Sink) dropToolPayloadLocked(index int) {
	if index < toolDetailLimit {
		return
	}
	s.tools[index].Args = nil
	s.tools[index].Result = nil
	s.tools[index].Error = ""
}

// Usage records token usage for the footer.
func (s *Sink) Usage(_ context.Context, u turn.Usage) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if u.Source == "" && u.InputTokens == 0 && u.OutputTokens == 0 && u.TotalTokens == 0 {
		return nil
	}
	s.usage = u
	return nil
}

// SetTraceID updates the trace id shown in the footer.
func (s *Sink) SetTraceID(id string) {
	if id == "" {
		return
	}
	s.mu.Lock()
	s.traceID = id
	s.mu.Unlock()
}

// Degraded reports whether the sink fell back to plain text.
func (s *Sink) Degraded() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.degraded
}

// Seq reports the last card sequence used (diagnostics/tests).
func (s *Sink) Seq() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.seq
}

// CardID returns the CardKit card entity id (diagnostics/HITL embedding).
func (s *Sink) CardID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cardID
}

// MessageID returns the sent Lark message id (diagnostics/HITL embedding).
func (s *Sink) MessageID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.msgID
}

// ShowInputForm inserts the HITL confirmation form into the already-finished
// card, before the status footer. It is called after Finish, so it does not
// check s.closed; a card without an entity (degraded) returns an error and
// lets the caller degrade to the Web-link fallback text.
func (s *Sink) ShowInputForm(ctx context.Context, req *turn.InputRequest) error {
	if req == nil {
		return fmt.Errorf("lark input form: nil request")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.degraded || s.cardID == "" || s.opts.API == nil {
		return fmt.Errorf("lark input form: card unavailable")
	}
	form, err := buildInputForm(req, s.text.String())
	if err != nil {
		return err
	}
	actions, err := json.Marshal([]any{map[string]any{
		"action": "add_elements",
		"params": map[string]any{
			"type":              "insert_before",
			"target_element_id": CardElementStatus,
			"elements":          []any{form},
		},
	}})
	if err != nil {
		return fmt.Errorf("lark input form: build actions: %w", err)
	}
	err = s.callCardWithStreamingRetry(ctx, func() error {
		s.seq++
		return s.opts.API.BatchUpdateCard(ctx, s.cardID, string(actions), s.seq)
	})
	if err != nil {
		if s.opts.Logger != nil {
			s.opts.Logger.Warn("lark input form embed failed", "err", err)
		}
		return err
	}
	return nil
}

// questionRepeatedInBody reports whether the card body already contains the
// exact question markdown text. The A2A status message and the first ask_user
// question are often identical, so the form omits the duplicate.
func questionRepeatedInBody(body, question string) bool {
	normalizedBody := normalizeCardText(body)
	if normalizedBody == "" {
		return false
	}
	return normalizeCardText(question) == normalizedBody
}

func normalizeCardText(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// Text returns the accumulated answer text (diagnostics/tests).
func (s *Sink) Text() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.text.String()
}

// Finish finalizes the card: full answer, status/usage/trace footer, then
// streaming_mode=false. It falls back to a plain text message on failure.
func (s *Sink) Finish(ctx context.Context, res turn.Result) error {
	s.stopActivityAnimation()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	s.absorbResultLocked(res)
	if s.state == "" {
		s.state = turn.StateCompleted
	}
	if s.degraded || s.cardID == "" {
		return s.sendPlainLocked(ctx)
	}
	return s.finalizeCardLocked(ctx)
}

// Fail finalizes the card as failed and falls back to plain text on error.
func (s *Sink) Fail(ctx context.Context, runErr error) error {
	s.stopActivityAnimation()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	s.state = turn.StateFailed
	if runErr != nil {
		s.detail = runErr.Error()
	}
	if s.degraded || s.cardID == "" {
		return s.sendPlainLocked(ctx)
	}
	return s.finalizeCardLocked(ctx)
}

func (s *Sink) absorbResultLocked(res turn.Result) {
	if res.State != "" {
		s.state = res.State
	}
	if res.Text != "" {
		s.text.Reset()
		s.appendTextLocked(res.Text)
		for _, line := range s.artifacts {
			s.appendTextLocked("\n\n" + line)
		}
	}
	if res.Usage.Source != "" || res.Usage.TotalTokens > 0 || res.Usage.InputTokens > 0 || res.Usage.OutputTokens > 0 {
		s.usage = res.Usage
	}
	if len(res.Tools) > 0 && len(s.tools) == 0 {
		for _, t := range res.Tools {
			s.upsertToolLocked(t)
		}
	}
	if res.TraceID != "" {
		s.traceID = res.TraceID
	}
	if !res.StartedAt.IsZero() && !res.FinishedAt.IsZero() && res.FinishedAt.After(res.StartedAt) {
		s.elapsed = res.FinishedAt.Sub(res.StartedAt)
	}
}

func (s *Sink) appendTextLocked(text string) {
	if text == "" {
		return
	}
	if s.text.Len()+len(text) > MaxAnswerBytes+len(truncationNotice) {
		remaining := MaxAnswerBytes + len(truncationNotice) - s.text.Len()
		if remaining > 0 {
			s.text.WriteString(trimToRuneBoundary(text, remaining))
		}
		return
	}
	s.text.WriteString(text)
}

func (s *Sink) pushAnswerLocked(ctx context.Context) {
	if s.cardID == "" || s.degraded {
		return
	}
	content := TruncateText(s.text.String(), MaxAnswerBytes)
	if content == "" {
		content = " "
	}
	if content == s.pushedText {
		return
	}
	err := s.callCardWithStreamingRetry(ctx, func() error {
		s.seq++
		return s.opts.API.UpdateElement(ctx, s.cardID, CardElementAnswer, content, s.seq)
	})
	if err != nil {
		s.degradeLocked("content", err)
		return
	}
	s.pushedText = content
}

const (
	larkStreamingTimeoutCode = "code=200850"
	larkStreamingClosedCode  = "code=300309"
)

// isStreamingClosedError reports whether Feishu rejected a card update because
// streaming mode is no longer active. Feishu hard-closes streaming mode ten
// minutes after it was last enabled; long turns otherwise lose their final
// content update and degrade to a duplicate plain-text reply.
func isStreamingClosedError(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, larkStreamingClosedCode) ||
		strings.Contains(msg, larkStreamingTimeoutCode)
}

// callCardWithStreamingRetry runs one CardKit update. If the card's streaming
// window has expired, it reopens streaming mode once and retries the update.
// Callers hold the Sink mutex.
func (s *Sink) callCardWithStreamingRetry(ctx context.Context, call func() error) error {
	err := call()
	if err == nil || !isStreamingClosedError(err) {
		return err
	}
	if reopenErr := s.reopenStreamingLocked(ctx); reopenErr != nil {
		return fmt.Errorf("%w; reopen streaming mode: %v", err, reopenErr)
	}
	return call()
}

// reopenStreamingLocked turns streaming mode back on using the next sequence
// number so the retried element update is accepted by CardKit.
func (s *Sink) reopenStreamingLocked(ctx context.Context) error {
	if s.cardID == "" || s.opts.API == nil {
		return fmt.Errorf("card unavailable")
	}
	settings, err := CardSettings(true, s.summary())
	if err != nil {
		return err
	}
	s.seq++
	if err := s.opts.API.UpdateSettings(ctx, s.cardID, settings, s.seq); err != nil {
		return err
	}
	return nil
}

func (s *Sink) finalizeCardLocked(ctx context.Context) error {
	if err := s.opts.Throttle.Wait(ctx); err != nil {
		// Rate-limit wait failed (usually ctx deadline); still try the final
		// answer without the throttle so the user sees the result.
		if ctxErr := s.pushFinalLocked(ctx); ctxErr != nil {
			return ctxErr
		}
	} else if err := s.pushFinalLocked(ctx); err != nil {
		return err
	}
	return nil
}

func (s *Sink) pushFinalLocked(ctx context.Context) error {
	content := TruncateText(s.text.String(), MaxAnswerBytes)
	if strings.TrimSpace(content) == "" {
		content = "（没有返回内容）"
	}
	if content != s.pushedText {
		err := s.callCardWithStreamingRetry(ctx, func() error {
			s.seq++
			return s.opts.API.UpdateElement(ctx, s.cardID, CardElementAnswer, content, s.seq)
		})
		if err != nil {
			s.degradeLocked("content.final", err)
			return s.sendPlainLocked(ctx)
		}
		s.pushedText = content
	}

	s.pushActivityLocked(ctx)

	status := StatusMarkdown(s.state, s.detail, s.usage, s.traceID, s.elapsed)
	// The platform counts the whole card, so the footer is kept compact.
	status = TruncateText(status, 2000)
	err := s.callCardWithStreamingRetry(ctx, func() error {
		s.seq++
		return s.opts.API.UpdateElement(ctx, s.cardID, CardElementStatus, status, s.seq)
	})
	if err != nil {
		s.degradeLocked("status", err)
		return s.sendPlainLocked(ctx)
	}
	s.pushActionBarLocked(ctx)

	settings, err := CardSettings(false, s.summary())
	if err != nil {
		s.degradeLocked("settings", err)
		return s.sendPlainLocked(ctx)
	}
	s.seq++
	if err := s.opts.API.UpdateSettings(ctx, s.cardID, settings, s.seq); err != nil && !isStreamingClosedError(err) {
		s.degradeLocked("settings", err)
		return s.sendPlainLocked(ctx)
	}
	return nil
}

// pushActionBarLocked removes the stop button once a turn is terminal. The
// initial card already carries stop + web link; input_required keeps both so
// the user can cancel the paused request from the same place.
func (s *Sink) pushActionBarLocked(ctx context.Context) {
	if s.state == turn.StateInputRequired || s.cardID == "" || s.opts.API == nil {
		return
	}
	action, err := StopDeactivateAction(s.opts.WebURL)
	if err != nil {
		if s.opts.Logger != nil {
			s.opts.Logger.Warn("lark action bar build failed", "err", err)
		}
		return
	}
	actions, err := json.Marshal([]any{action})
	if err != nil {
		return
	}
	err = s.callCardWithStreamingRetry(ctx, func() error {
		s.seq++
		return s.opts.API.BatchUpdateCard(ctx, s.cardID, string(actions), s.seq)
	})
	if err != nil && s.opts.Logger != nil {
		s.opts.Logger.Warn("lark action bar update failed", "err", err)
	}
}

// pushActivityLocked renders the final "thinking and tools" panel. Failures
// are non-fatal: the turn keeps the streamed answer and footer, and the footer
// still carries the tool count.
func (s *Sink) pushActivityLocked(ctx context.Context) {
	panel, err := BuildActivityPanel(s.thoughts.String(), s.notes, s.tools)
	if err != nil {
		if s.opts.Logger != nil {
			s.opts.Logger.Warn("lark activity panel build failed", "err", err)
		}
		return
	}
	err = s.callCardWithStreamingRetry(ctx, func() error {
		s.seq++
		return s.opts.API.UpdateCardElement(ctx, s.cardID, CardElementActivity, panel, s.seq)
	})
	if err != nil {
		if s.opts.Logger != nil {
			s.opts.Logger.Warn("lark activity panel update failed", "err", err)
		}
	}
}

func (s *Sink) summary() string {
	first := summaryLine(s.text.String())
	if first == "" {
		return s.opts.Title
	}
	return first
}

func (s *Sink) sendPlainLocked(ctx context.Context) error {
	if s.opts.API == nil {
		return nil
	}
	body := strings.TrimSpace(s.text.String())
	if body == "" {
		body = "（没有返回内容）"
	}
	if thoughts := strings.TrimSpace(s.thoughts.String()); thoughts != "" {
		// A degraded turn has no panel, so keep the reasoning visible instead
		// of silently dropping it.
		body += "\n\n思考过程：\n" + thoughts
	}
	footer := plainStatusText(s.state, s.detail, s.usage, s.tools, s.traceID, s.opts.WebURL, s.elapsed)
	text := TruncateText(body+"\n\n"+footer, 60*1024)
	_, err := s.opts.API.SendText(ctx, s.opts.ChatID, s.opts.ReplyTo, s.opts.ThreadID, text)
	if err != nil && s.opts.Logger != nil {
		s.opts.Logger.Warn("lark plain text reply failed", "err", err)
	}
	return err
}

func (s *Sink) degradeLocked(op string, err error) {
	if s.degraded {
		return
	}
	s.degraded = true
	s.degradeOp = op
	if s.opts.Logger != nil {
		s.opts.Logger.Warn("lark card degraded to plain text", "op", op, "err", err)
	}
	if s.opts.OnError != nil {
		s.opts.OnError(op, err)
	}
}

// plainStatusText renders a footer for plain text messages, which do not render
// markdown links.
func plainStatusText(state turn.State, detail string, usage turn.Usage, tools []turn.ToolCall, traceID, webURL string, elapsed time.Duration) string {
	label := stateLabel(state)
	if state == "" {
		label = "已完成"
	}
	line := "状态：" + label
	if elapsed > 0 {
		line = fmt.Sprintf("%s · %.1fs", line, elapsed.Seconds())
	}
	var parts []string
	if usage.TotalTokens > 0 || usage.InputTokens > 0 || usage.OutputTokens > 0 {
		parts = append(parts, fmt.Sprintf("Tokens：%d / %d / %d", usage.InputTokens, usage.OutputTokens, usage.TotalTokens))
	}
	if n := countTools(tools); n > 0 {
		parts = append(parts, fmt.Sprintf("工具：%d 次", n))
	}
	if state == turn.StateFailed && detail != "" {
		parts = append(parts, "说明："+oneLine(detail))
	}
	if traceID != "" {
		parts = append(parts, "Trace："+traceID)
	}
	if webURL != "" {
		parts = append(parts, "网页："+webURL)
	}
	out := line
	if len(parts) > 0 {
		out += "\n" + strings.Join(parts, "\n")
	}
	return out
}
