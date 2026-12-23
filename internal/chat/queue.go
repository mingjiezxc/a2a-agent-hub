package chat

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/mingjiezxc/a2a-agent-hub/internal/apperr"
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
	"github.com/mingjiezxc/a2a-agent-hub/internal/httpx"
	"github.com/mingjiezxc/a2a-agent-hub/internal/telemetry"
	"github.com/mingjiezxc/a2a-agent-hub/internal/turn"
)

// liveHubRetention keeps a finished turn's event buffer reachable long enough
// for an HTTP handler that races with very fast turns to subscribe and replay.
const liveHubRetention = 30 * time.Second

const schedulerPollInterval = 500 * time.Millisecond

// liveTurn is an in-memory event bus for one queued/running turn. Events are
// buffered so a subscriber that attaches just after enqueue still sees the
// beginning of the stream.
type liveTurn struct {
	mu       sync.Mutex
	events   []sseEvent
	finished bool
	result   turn.Result
	err      error
	wait     chan struct{}
}

func newLiveTurn() *liveTurn {
	return &liveTurn{wait: make(chan struct{})}
}

func (l *liveTurn) publish(ev sseEvent) {
	if l == nil {
		return
	}
	l.mu.Lock()
	if l.finished {
		l.mu.Unlock()
		return
	}
	l.events = append(l.events, ev)
	close(l.wait)
	l.wait = make(chan struct{})
	l.mu.Unlock()
}

func (l *liveTurn) finish(res turn.Result, err error) {
	if l == nil {
		return
	}
	l.mu.Lock()
	if l.finished {
		l.mu.Unlock()
		return
	}
	l.finished = true
	l.result = res
	l.err = err
	close(l.wait)
	l.wait = make(chan struct{})
	l.mu.Unlock()
}

// poll returns events after cursor plus the terminal result when the turn has
// finished. wait is closed by the next publish/finish.
func (l *liveTurn) poll(cursor int) (pending []sseEvent, done bool, res turn.Result, err error, wait <-chan struct{}) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if cursor < len(l.events) {
		pending = append([]sseEvent(nil), l.events[cursor:]...)
	}
	return pending, l.finished, l.result, l.err, l.wait
}

// liveSink broadcasts sink callbacks to the liveTurn hub.
type liveSink struct {
	hub *liveTurn
}

var (
	_ turn.Sink             = (*liveSink)(nil)
	_ turn.ThoughtSink      = (*liveSink)(nil)
	_ turn.ToolProgressSink = (*liveSink)(nil)
)

func (s *liveSink) Status(_ context.Context, state turn.State, detail string) error {
	s.hub.publish(sseEvent{name: "status", data: map[string]any{"state": string(state), "detail": detail}})
	return nil
}

func (s *liveSink) Delta(_ context.Context, text string) error {
	s.hub.publish(sseEvent{name: "delta", data: map[string]any{"text": text}})
	return nil
}

func (s *liveSink) Thought(_ context.Context, text string) error {
	s.hub.publish(sseEvent{name: "thought", data: map[string]any{"text": text}})
	return nil
}

func (s *liveSink) Artifact(_ context.Context, a turn.Artifact) error {
	s.hub.publish(sseEvent{name: "artifact", data: a})
	return nil
}

func (s *liveSink) Tool(_ context.Context, t turn.ToolCall) error {
	s.hub.publish(sseEvent{name: "tool", data: t})
	return nil
}

func (s *liveSink) ToolStarted(_ context.Context, t turn.ToolCall) error {
	s.hub.publish(sseEvent{name: "tool", data: t})
	return nil
}

func (s *liveSink) Usage(_ context.Context, u turn.Usage) error {
	s.hub.publish(sseEvent{name: "usage", data: u})
	return nil
}

// queuedTrace carries the turn span created at enqueue so the trace id in the
// queued row matches the span that execute later ends.
type queuedTrace struct {
	span trace.Span
}

func (s *Service) putQueuedTrace(turnID string, qt *queuedTrace) {
	s.mu.Lock()
	s.queuedTraces[turnID] = qt
	s.mu.Unlock()
}

func (s *Service) takeQueuedTrace(turnID string) *queuedTrace {
	s.mu.Lock()
	qt := s.queuedTraces[turnID]
	delete(s.queuedTraces, turnID)
	s.mu.Unlock()
	return qt
}

func (s *Service) endQueuedTrace(turnID string, err error) {
	qt := s.takeQueuedTrace(turnID)
	if qt == nil || qt.span == nil {
		return
	}
	if err != nil {
		qt.span.RecordError(err)
		qt.span.SetStatus(codes.Error, err.Error())
	}
	qt.span.End()
}

// Start recovers turns interrupted by a previous process and starts the queue
// scheduler. It is idempotent. A TurnQueueEnabled=false service must be
// drained before shutdown for tests.
func (s *Service) Start(ctx context.Context) error {
	s.startOnce.Do(func() {
		s.mu.Lock()
		if s.shuttingDown {
			s.mu.Unlock()
			s.startErr = apperr.Conflict("服务正在关闭，请稍后重试")
			return
		}
		if ctx == nil {
			ctx = context.Background()
		}
		schedCtx, cancel := context.WithCancel(ctx)
		s.schedCtx = schedCtx
		s.schedCancel = cancel
		s.schedDone = make(chan struct{})
		s.mu.Unlock()

		recoverCtx, recoverCancel := context.WithTimeout(context.WithoutCancel(schedCtx), 30*time.Second)
		n, err := s.repo.recoverInterruptedTurns(recoverCtx, s.now())
		recoverCancel()
		if err != nil {
			cancel()
			close(s.schedDone)
			s.startErr = err
			return
		}
		if n > 0 {
			slog.Warn("chat: marked interrupted turns failed after restart", "count", n)
		}
		go s.runScheduler(schedCtx)
		s.wakeScheduler()
	})
	return s.startErr
}

// ensureStarted lazily starts the scheduler for embedders (tests, legacy
// callers) that construct the service without calling Start.
func (s *Service) ensureStarted() error {
	s.mu.Lock()
	started := s.schedCtx != nil
	closing := s.shuttingDown
	s.mu.Unlock()
	if closing {
		return apperr.Conflict("服务正在关闭，请稍后重试")
	}
	if started {
		return nil
	}
	return s.Start(context.Background())
}

func (s *Service) wakeScheduler() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *Service) runScheduler(ctx context.Context) {
	ticker := time.NewTicker(schedulerPollInterval)
	defer ticker.Stop()
	defer close(s.schedDone)
	for {
		s.scheduleQueued(ctx)
		select {
		case <-ctx.Done():
			return
		case <-s.wake:
		case <-ticker.C:
		}
	}
}

func (s *Service) scheduleQueued(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}
	conversations, err := s.repo.queuedConversations(ctx)
	if err != nil {
		slog.Warn("chat: list queued conversations failed", "error", err)
		return
	}
	for _, conversationID := range conversations {
		if ctx.Err() != nil {
			return
		}
		s.scheduleConversation(ctx, conversationID)
	}
}

// scheduleConversation attempts to promote the head of one conversation queue.
func (s *Service) scheduleConversation(ctx context.Context, conversationID string) {
	for {
		if ctx.Err() != nil {
			return
		}
		head, err := s.repo.peekQueueHead(ctx, conversationID)
		if err != nil {
			slog.Warn("chat: peek queue head failed", "conversation_id", conversationID, "error", err)
			return
		}
		if head == nil {
			return
		}
		if head.AfterTurnID != "" {
			proceed, discard := s.inspectFollowUp(ctx, head)
			if discard {
				s.discardQueuedTurn(ctx, head, "原确认回合已结束，自动备注跟进已取消")
				continue
			}
			if !proceed {
				return
			}
		}
		if running, err := s.repo.conversationHasRunningTurn(ctx, conversationID); err != nil {
			slog.Warn("chat: check running turn failed", "conversation_id", conversationID, "error", err)
			return
		} else if running {
			return
		}
		// A decision answering a pending HITL request has priority 0 and is
		// allowed even though the previous turn is input_required. Other heads
		// wait while an open request exists; promoteQueuedTurn re-checks this
		// atomically.
		if open, err := s.repo.openInputRequest(ctx, conversationID); err != nil {
			slog.Warn("chat: check open input failed", "conversation_id", conversationID, "error", err)
			return
		} else if open != nil && head.Priority > 0 {
			return
		}
		s.startQueuedTurn(ctx, head)
		return
	}
}

// inspectFollowUp decides whether an automatic decision-note follow-up may run.
// proceed=false waits while the conversation is paused for human input;
// discard=true removes the follow-up when the flow it belonged to failed or was
// canceled.
func (s *Service) inspectFollowUp(ctx context.Context, head *queuedHead) (proceed, discard bool) {
	parent, err := s.repo.getTurn(ctx, head.AfterTurnID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return false, true
		}
		slog.Warn("chat: load follow-up parent failed", "turn_id", head.TurnID, "error", err)
		return false, false
	}
	if parent.State == domain.TurnFailed || parent.State == domain.TurnCanceled {
		return false, true
	}
	latest, err := s.repo.latestTurnExcluding(ctx, head.ConversationID, head.TurnID)
	if err != nil {
		slog.Warn("chat: load latest turn for follow-up failed", "turn_id", head.TurnID, "error", err)
		return false, false
	}
	if latest == nil {
		return false, true
	}
	switch latest.State {
	case domain.TurnInputRequired:
		// Wait until human input resolves the pause; a new decision turn runs
		// first (priority 0) and then this follow-up sees a completed latest turn.
		return false, false
	case domain.TurnFailed, domain.TurnCanceled:
		return false, true
	default:
		return true, false
	}
}

// startQueuedTurn promotes one queue head and runs it in its own goroutine.
func (s *Service) startQueuedTurn(ctx context.Context, head *queuedHead) {
	in, err := head.input()
	if err != nil {
		s.failQueuedHead(head, err)
		return
	}
	conv, err := s.repo.getConversation(ctx, head.ConversationID)
	if err != nil {
		s.failQueuedHead(head, err)
		return
	}
	agent, err := s.agents.Get(ctx, conv.AgentID)
	if err != nil {
		s.failQueuedHead(head, err)
		return
	}
	auth, err := s.agents.Auth(ctx, agent)
	if err != nil {
		s.failQueuedHead(head, err)
		return
	}
	var request *turn.InputRequest
	if in.Decision != nil {
		rec, err := s.repo.getInputRequest(ctx, in.InputRequestID)
		if err != nil {
			s.failQueuedHead(head, err)
			return
		}
		if rec == nil {
			s.failQueuedHead(head, apperr.Invalid("确认请求不存在或已过期"))
			return
		}
		request = &rec.Request
	}
	taskID, contextID := s.promotionContinuation(ctx, in, conv, head.TurnID)
	traceID := head.TraceID

	s.queueMu.Lock()
	promoted, err := s.repo.promoteQueuedTurn(ctx, head.ConversationID, head.TurnID, taskID, contextID, traceID, head.Priority, s.now())
	if err != nil {
		s.queueMu.Unlock()
		slog.Warn("chat: promote queued turn failed", "turn_id", head.TurnID, "error", err)
		return
	}
	if !promoted {
		s.queueMu.Unlock()
		return
	}
	qt := s.takeQueuedTrace(head.TurnID)
	var span trace.Span
	if qt != nil {
		span = qt.span
	}
	// Running turns are owned by the service, not by the scheduler context: a
	// shutdown cancels them explicitly after the scheduler has stopped so a
	// promotion racing shutdown still starts a turn that Shutdown can wait for.
	turnCtx, cancel := context.WithCancel(context.Background())
	var otelCtx context.Context
	if span != nil {
		// A queued span was started for the request that enqueued the turn;
		// attach a fresh execution context so a closed HTTP request cannot
		// cancel the turn when it later starts.
		otelCtx = trace.ContextWithSpan(turnCtx, span)
	} else {
		otelCtx, span = s.tracer.Start(turnCtx, SpanChatTurn)
		if traceID == "" {
			traceID = newTraceID(httpx.TraceID(otelCtx))
		}
		attrs := []attribute.KeyValue{
			attribute.String(telemetry.AttrUserID, in.UserID),
			attribute.String(telemetry.AttrAgentID, agent.ID),
			attribute.String(telemetry.AttrChatSource, string(in.Source)),
			attribute.String("conversation.id", conv.ID),
			attribute.String("trace_id", traceID),
		}
		if in.LarkAppID != "" {
			attrs = append(attrs, attribute.String(telemetry.AttrLarkAppID, in.LarkAppID))
		}
		if in.LarkChatID != "" {
			attrs = append(attrs, attribute.String(telemetry.AttrLarkChatID, in.LarkChatID))
		}
		span.SetAttributes(attrs...)
	}
	rt := &runningTurn{
		TurnID:         head.TurnID,
		UserID:         in.UserID,
		AgentID:        agent.ID,
		ConversationID: conv.ID,
		cancel:         cancel,
		taskID:         taskID,
		contextID:      contextID,
	}
	// The scheduler is the only promoter. Registering while queueMu is held
	// closes the window where a cancel sees "queued" before it becomes running.
	s.register(rt)
	st := &turnState{
		input:        in,
		conversation: conv,
		agent:        agent,
		auth:         auth,
		request:      request,
		turnID:       head.TurnID,
		userMsgID:    head.UserMessageID,
		traceID:      traceID,
		startedAt:    s.now(),
		ctx:          turnCtx,
		otelCtx:      otelCtx,
		span:         span,
		cancel:       cancel,
		running:      rt,
	}
	s.queueMu.Unlock()

	hub := s.ensureHub(head.TurnID)
	hub.publish(sseEvent{name: "status", data: map[string]any{
		"state":  string(turn.StateWorking),
		"detail": "已开始处理",
	}})
	go s.runPromotedTurn(st, hub)
}

func (s *Service) runPromotedTurn(st *turnState, hub *liveTurn) {
	sink := &liveSink{hub: hub}
	res, runErr := s.executeSafely(st, sink)
	if runErr == nil && (res.State == turn.StateCompleted || res.State == turn.StateInputRequired) {
		if note, ok := decisionNoteFollowUp(st, res); ok {
			s.enqueueNoteFollowUp(st, note)
		}
	}
	s.finishHub(st.turnID, hub, res, runErr)
	s.wakeScheduler()
}

// executeSafely guards the scheduler goroutine against a panic in a custom
// sink so the conversation queue can never become permanently stuck.
func (s *Service) executeSafely(st *turnState, sink turn.Sink) (res turn.Result, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			slog.Error("chat: turn panic recovered", "turn_id", st.turnID, "panic", recovered)
			err = fmt.Errorf("turn execution panic: %v", recovered)
			res = turn.Result{
				ConversationID: st.conversation.ID,
				State:          turn.StateFailed,
				TraceID:        st.traceID,
				StartedAt:      st.startedAt,
				FinishedAt:     s.now(),
				Usage:          turn.Usage{Source: domain.UsageSourceUnknown},
			}
			_ = sink.Status(context.Background(), turn.StateFailed, "内部错误")
			s.persist(st, &res, err)
			s.endTurnSpan(st, res, err)
		}
	}()
	return s.execute(st, sink)
}

func (s *Service) promotionContinuation(ctx context.Context, in turn.Input, conv *conversationRow, turnID string) (taskID, contextID string) {
	contextID = strings.TrimSpace(in.ContextID)
	taskID = strings.TrimSpace(in.TaskID)
	if in.Decision != nil {
		return taskID, contextID
	}
	if contextID == "" {
		contextID = conv.ContextID
	}
	if taskID == "" && conv.TaskID != "" && !in.ForceNewTask {
		latest, err := s.repo.latestTurnExcluding(ctx, conv.ID, turnID)
		if err == nil && latest != nil && latest.State == domain.TurnInputRequired {
			taskID = latest.TaskID
			if contextID == "" {
				contextID = latest.ContextID
			}
		}
	}
	return taskID, contextID
}

func (s *Service) hub(turnID string) *liveTurn {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.live[turnID]
}

func (s *Service) ensureHub(turnID string) *liveTurn {
	s.mu.Lock()
	defer s.mu.Unlock()
	if hub := s.live[turnID]; hub != nil {
		return hub
	}
	hub := newLiveTurn()
	s.live[turnID] = hub
	return hub
}

func (s *Service) finishHub(turnID string, hub *liveTurn, res turn.Result, err error) {
	if hub == nil {
		hub = s.hub(turnID)
	}
	hub.finish(res, err)
	time.AfterFunc(liveHubRetention, func() {
		s.mu.Lock()
		if s.live[turnID] == hub {
			delete(s.live, turnID)
		}
		s.mu.Unlock()
	})
}

// waitTurn forwards one turn's events to sink and waits for its terminal
// result. Canceling ctx cancels the turn (caller-cancel semantics for MCP/A2A
// and Run callers); Web SSE does not use this method and keeps the turn alive
// across disconnects.
func (s *Service) waitTurn(ctx context.Context, turnID, userID string, sink turn.Sink) (turn.Result, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	hub := s.hub(turnID)
	if hub == nil {
		return turn.Result{}, apperr.Internal(errors.New("turn event hub missing"))
	}
	cursor := 0
	cancelSent := false
	var callerErr error
	for {
		pending, done, res, runErr, wait := hub.poll(cursor)
		for _, ev := range pending {
			cursor++
			if callerErr != nil {
				continue
			}
			if err := deliverLiveEvent(ctx, sink, ev); err != nil {
				callerErr = err
				if !cancelSent {
					cancelSent = true
					_, _ = s.CancelTurn(context.Background(), userID, turnID)
				}
			}
		}
		if done {
			if callerErr != nil && runErr == nil {
				// A canceled/timed-out caller is an error for synchronous
				// callers; an explicit CancelTurn leaves ctx intact and returns
				// the persisted canceled result without an error.
				return res, callerErr
			}
			return res, runErr
		}
		if cancelSent {
			<-wait
			continue
		}
		select {
		case <-wait:
		case <-ctx.Done():
			cancelSent = true
			callerErr = ctx.Err()
			_, _ = s.CancelTurn(context.Background(), userID, turnID)
		}
	}
}

// FollowTurn attaches a sink to an already running turn and replays its
// buffered events before following it live. Unlike waitTurn it never cancels
// the turn when the sink fails: it mirrors a Web-answered turn into the
// original Lark card without owning the turn.
func (s *Service) FollowTurn(ctx context.Context, turnID string, sink turn.Sink) (turn.Result, error) {
	if sink == nil {
		sink = turn.NoopSink{}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	turnID = strings.TrimSpace(turnID)
	if turnID == "" {
		return turn.Result{}, apperr.NotFound("回合不存在")
	}
	hub := s.hub(turnID)
	if hub == nil {
		return turn.Result{}, apperr.NotFound("回合不存在或已结束")
	}
	cursor := 0
	for {
		pending, done, res, runErr, wait := hub.poll(cursor)
		for _, ev := range pending {
			cursor++
			if err := deliverLiveEvent(ctx, sink, ev); err != nil {
				slog.Warn("chat: follow turn sink error", "turn_id", turnID, "error", err)
			}
		}
		if done {
			return res, runErr
		}
		select {
		case <-wait:
		case <-ctx.Done():
			return turn.Result{}, ctx.Err()
		}
	}
}

func deliverLiveEvent(ctx context.Context, sink turn.Sink, ev sseEvent) error {
	switch ev.name {
	case "status":
		data, _ := ev.data.(map[string]any)
		state, _ := data["state"].(string)
		detail, _ := data["detail"].(string)
		return sink.Status(ctx, turn.State(state), detail)
	case "delta":
		data, _ := ev.data.(map[string]any)
		text, _ := data["text"].(string)
		return sink.Delta(ctx, text)
	case "thought":
		data, _ := ev.data.(map[string]any)
		text, _ := data["text"].(string)
		if thought, ok := turn.ResolveThoughtSink(sink); ok {
			return thought.Thought(ctx, text)
		}
		// Preserve the historical fallback for sinks that cannot render
		// reasoning separately.
		return sink.Delta(ctx, text)
	case "artifact":
		if a, ok := ev.data.(turn.Artifact); ok {
			return sink.Artifact(ctx, a)
		}
	case "tool":
		t, ok := ev.data.(turn.ToolCall)
		if !ok {
			return nil
		}
		if t.Status == "running" {
			if progress, ok := turn.ResolveToolProgressSink(sink); ok {
				return progress.ToolStarted(ctx, t)
			}
			return nil
		}
		return sink.Tool(ctx, t)
	case "usage":
		if u, ok := ev.data.(turn.Usage); ok {
			return sink.Usage(ctx, u)
		}
	}
	return nil
}

// failQueuedHead terminates a queued turn that cannot even be promoted. User
// access or agent resolution failures are recorded as a failed assistant reply.
func (s *Service) failQueuedHead(head *queuedHead, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s.queueMu.Lock()
	taken, ok, takeErr := s.repo.takeQueuedTurn(ctx, head.TurnID, domain.TurnFailed, s.now())
	if takeErr != nil || !ok {
		s.queueMu.Unlock()
		if takeErr != nil {
			slog.Warn("chat: fail queued turn failed", "turn_id", head.TurnID, "error", takeErr)
		}
		return
	}
	s.queueMu.Unlock()
	now := s.now()
	res := turn.Result{
		ConversationID: taken.ConversationID,
		State:          turn.StateFailed,
		Usage:          turn.Usage{Source: domain.UsageSourceUnknown},
		StartedAt:      domain.Time(taken.CreatedAt),
		FinishedAt:     now,
	}
	s.endQueuedTrace(taken.TurnID, err)
	s.persistFailedQueuedTurn(ctx, taken, res, err)
	if hub := s.hub(taken.TurnID); hub != nil {
		s.finishHub(taken.TurnID, hub, res, asUpstream(err))
	}
	s.wakeScheduler()
}

func (s *Service) persistFailedQueuedTurn(ctx context.Context, head *queuedHead, res turn.Result, err error) {
	code, message := failureDetails(asUpstream(err), turn.StateFailed)
	assistant := domain.Message{
		ID:             domain.NewID("msg"),
		ConversationID: head.ConversationID,
		Role:           "assistant",
		Content:        "",
		PartsJSON:      "[]",
		TraceID:        head.TraceID,
		UsageJSON:      marshalUsage(res.Usage),
		ToolsJSON:      "[]",
		ErrorCode:      intString(code),
		ErrorMessage:   message,
		CreatedAt:      s.now(),
	}
	_ = s.repo.insertMessage(ctx, assistant)
	res.MessageID = assistant.ID
	res.FinishedAt = s.now()
	_ = s.repo.touchConversation(ctx, head.ConversationID, res.FinishedAt)
}

func intString(code int) string {
	if code == 0 {
		code = 1008
	}
	return strconv.Itoa(code)
}

// discardQueuedTurn removes a queued turn that should no longer run (an orphan
// automatic follow-up).
func (s *Service) discardQueuedTurn(ctx context.Context, head *queuedHead, reason string) {
	s.queueMu.Lock()
	taken, ok, err := s.repo.takeQueuedTurn(ctx, head.TurnID, domain.TurnCanceled, s.now())
	s.queueMu.Unlock()
	if err != nil {
		slog.Warn("chat: discard queued turn failed", "turn_id", head.TurnID, "error", err)
		return
	}
	if !ok {
		return
	}
	now := s.now()
	res := turn.Result{
		ConversationID: taken.ConversationID,
		State:          turn.StateCanceled,
		TraceID:        taken.TraceID,
		Usage:          turn.Usage{Source: domain.UsageSourceUnknown},
		StartedAt:      domain.Time(taken.CreatedAt),
		FinishedAt:     now,
	}
	s.endQueuedTrace(taken.TurnID, nil)
	if hub := s.hub(taken.TurnID); hub != nil {
		s.finishHub(taken.TurnID, hub, res, nil)
	}
	slog.Info("chat: discarded queued turn", "turn_id", taken.TurnID, "reason", reason)
}

// cancelQueuedTurn executes the queued branch of CancelTurn. queueMu is held by
// the caller so a promotion cannot move the row between the two branches.
func (s *Service) cancelQueuedTurnLocked(ctx context.Context, head *queuedHead) (bool, error) {
	taken, ok, err := s.repo.takeQueuedTurn(ctx, head.TurnID, domain.TurnCanceled, s.now())
	if err != nil {
		return false, apperr.Internal(err)
	}
	if !ok {
		return false, nil
	}
	now := s.now()
	res := turn.Result{
		ConversationID: taken.ConversationID,
		State:          turn.StateCanceled,
		TraceID:        taken.TraceID,
		Usage:          turn.Usage{Source: domain.UsageSourceUnknown},
		StartedAt:      domain.Time(taken.CreatedAt),
		FinishedAt:     now,
	}
	s.endQueuedTrace(taken.TurnID, nil)
	if hub := s.hub(taken.TurnID); hub != nil {
		s.finishHub(taken.TurnID, hub, res, nil)
	}
	return true, nil
}

// decisionNoteFollowUp reports the remark that still has to be delivered as a
// plain follow-up message after an all-approved tool decision (kagent HITL v1
// has no note field on an approved response). Rejected approvals carry the note
// in rejection_reason and ask_user carries it in the first answer.
func decisionNoteFollowUp(st *turnState, res turn.Result) (string, bool) {
	if st == nil || st.input.Decision == nil || st.request == nil {
		return "", false
	}
	if st.request.Kind != turn.InputRequestToolApproval {
		return "", false
	}
	note := strings.TrimSpace(st.input.Decision.Note)
	if note == "" || len(st.input.Decision.Approvals) == 0 {
		return "", false
	}
	for _, approval := range st.input.Decision.Approvals {
		if !approval.Approved {
			return "", false
		}
	}
	return note, true
}

// enqueueNoteFollowUp records a priority-1 follow-up carrying the remark of an
// all-approved tool decision. kagent HITL v1 has no note field on an approved
// response, so the remark reaches the model as the next user turn once the
// decision turn (and any later pause) finishes.
func (s *Service) enqueueNoteFollowUp(st *turnState, note string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	now := s.now()
	text := "确认备注：" + note
	userMsg := domain.Message{
		ID:             domain.NewID("msg"),
		ConversationID: st.conversation.ID,
		Role:           "user",
		Content:        text,
		PartsJSON:      "[]",
		CreatedAt:      now,
	}
	if err := s.repo.insertMessage(ctx, userMsg); err != nil {
		slog.Warn("chat: insert note follow-up message failed", "turn_id", st.turnID, "error", err)
		return
	}
	in := turn.Input{
		UserID:         st.input.UserID,
		AgentID:        st.agent.ID,
		ConversationID: st.conversation.ID,
		Text:           text,
		Source:         st.input.Source,
		LarkAppID:      st.input.LarkAppID,
		LarkChatID:     st.input.LarkChatID,
		LarkThreadID:   st.input.LarkThreadID,
	}
	payload, err := marshalQueuedInput(in)
	if err != nil {
		slog.Warn("chat: marshal note follow-up failed", "turn_id", st.turnID, "error", err)
		return
	}
	turnID := domain.NewID("tr")
	record := domain.Turn{
		ID:             turnID,
		ConversationID: st.conversation.ID,
		UserID:         st.input.UserID,
		AgentID:        st.agent.ID,
		State:          domain.TurnQueued,
		UserMessageID:  userMsg.ID,
		StartedAt:      now,
	}
	if err := s.repo.insertQueuedTurn(ctx, record, payload, 1, st.turnID, now); err != nil {
		slog.Warn("chat: enqueue note follow-up failed", "turn_id", st.turnID, "error", err)
		return
	}
	s.ensureHub(turnID)
	s.wakeScheduler()
}

// cancelFollowUpsForTurn removes automatic follow-ups tied to a paused turn when
// the user cancels that pause instead of answering it.
func (s *Service) cancelFollowUpsForTurn(ctx context.Context, pausedTurnID string) {
	if strings.TrimSpace(pausedTurnID) == "" {
		return
	}
	ids, err := s.repo.queuedFollowUpIDs(ctx, pausedTurnID)
	if err != nil {
		slog.Warn("chat: list follow-ups for canceled turn failed", "turn_id", pausedTurnID, "error", err)
		return
	}
	for _, id := range ids {
		s.queueMu.Lock()
		taken, ok, err := s.repo.takeQueuedTurn(ctx, id, domain.TurnCanceled, s.now())
		s.queueMu.Unlock()
		if err != nil || !ok || taken == nil {
			continue
		}
		res := turn.Result{
			ConversationID: taken.ConversationID,
			State:          turn.StateCanceled,
			Usage:          turn.Usage{Source: domain.UsageSourceUnknown},
			FinishedAt:     s.now(),
		}
		s.endQueuedTrace(id, nil)
		if hub := s.hub(id); hub != nil {
			s.finishHub(id, hub, res, nil)
		}
	}
}

// Shutdown rejects new turns, stops the scheduler, cancels running turns and
// waits for them to persist. Queued rows stay in the database for the next
// process to resume. The scheduler is stopped and awaited before running turns
// are canceled so a promotion already in flight is registered and canceled too.
func (s *Service) Shutdown(ctx context.Context) error {
	// Reject new turns first, then stop the scheduler and wait for it: it may
	// be promoting a queued turn, and that turn must be registered before
	// running turns are canceled and awaited.
	s.mu.Lock()
	s.shuttingDown = true
	cancelSched := s.schedCancel
	done := s.schedDone
	s.mu.Unlock()
	if cancelSched != nil {
		cancelSched()
	}
	if done != nil {
		select {
		case <-done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}

	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		s.mu.Lock()
		for _, rt := range s.running {
			if rt.cancel != nil {
				rt.cancel()
			}
		}
		remaining := len(s.running)
		s.mu.Unlock()
		if remaining == 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

// CancelTurn cancels a running or queued turn owned by userID. A finished turn
// reports canceled=false.
func (s *Service) CancelTurn(ctx context.Context, userID, turnID string) (bool, error) {
	if strings.TrimSpace(turnID) == "" {
		return false, ErrNotFound
	}
	s.queueMu.Lock()
	if rt, ok := s.lookup(turnID); ok {
		s.queueMu.Unlock()
		if rt.UserID != userID {
			return false, ErrNotFound
		}
		rt.cancel()
		return true, nil
	}
	record, err := s.repo.getTurn(ctx, turnID)
	if err != nil {
		s.queueMu.Unlock()
		return false, err
	}
	if record.UserID != userID {
		s.queueMu.Unlock()
		return false, ErrNotFound
	}
	switch record.State {
	case domain.TurnQueued:
		head, err := s.repo.getQueuedTurn(ctx, turnID)
		if err != nil {
			s.queueMu.Unlock()
			return false, apperr.Internal(err)
		}
		if head == nil {
			s.queueMu.Unlock()
			return false, nil
		}
		canceled, err := s.cancelQueuedTurnLocked(ctx, head)
		s.queueMu.Unlock()
		if err != nil {
			return false, err
		}
		if canceled {
			s.wakeScheduler()
		}
		return canceled, nil
	case domain.TurnRunning:
		s.queueMu.Unlock()
		return false, apperr.Conflict("该回合不在当前实例运行，无法取消")
	default:
		s.queueMu.Unlock()
		return false, nil
	}
}

// conversationBusy reports whether a conversation still has a running or
// queued turn.
func (s *Service) conversationBusy(ctx context.Context, conversationID string) (bool, error) {
	running, err := s.repo.conversationHasRunningTurn(ctx, conversationID)
	if err != nil {
		return false, err
	}
	if running {
		return true, nil
	}
	return s.repo.conversationHasQueuedTurns(ctx, conversationID)
}
