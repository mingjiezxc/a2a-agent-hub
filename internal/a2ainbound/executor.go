package a2ainbound

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"log/slog"
	"strings"
	"sync"

	sdka2a "github.com/a2aproject/a2a-go/v2/a2a"
	asrv "github.com/a2aproject/a2a-go/v2/a2asrv"

	"github.com/mingjiezxc/a2a-agent-hub/internal/auth"
	"github.com/mingjiezxc/a2a-agent-hub/internal/turn"
)

type activeExecution struct {
	cancel context.CancelFunc

	mu        sync.Mutex
	hubTurnID string
}

func (a *activeExecution) setHubTurn(turnID string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.hubTurnID = turnID
}

func (a *activeExecution) hubTurn() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.hubTurnID
}

type executor struct {
	chat   ChatProvider
	store  *taskStore
	logger *slog.Logger

	mu      sync.Mutex
	active  map[sdka2a.TaskID]*activeExecution
	started map[*asrv.ExecutorContext]*activeExecution
	closing bool
	wg      sync.WaitGroup
}

var _ asrv.AgentExecutor = (*executor)(nil)

func (e *executor) register(taskID sdka2a.TaskID, ec *asrv.ExecutorContext, run *activeExecution) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closing {
		return fmt.Errorf("%w: inbound a2a service is shutting down", sdka2a.ErrServerError)
	}
	if e.active == nil {
		e.active = make(map[sdka2a.TaskID]*activeExecution)
	}
	if e.started == nil {
		e.started = make(map[*asrv.ExecutorContext]*activeExecution)
	}
	if _, exists := e.active[taskID]; exists {
		return fmt.Errorf("%w: task is already executing", sdka2a.ErrInvalidRequest)
	}
	e.active[taskID] = run
	e.started[ec] = run
	e.wg.Add(1)
	return nil
}

func (e *executor) lookup(taskID sdka2a.TaskID) *activeExecution {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.active[taskID]
}

// Cleanup runs after the A2A stack has finished processing an execution,
// including its final task-store update. It removes only the execution
// registered for this ExecutorContext, so cancellation cleanups (which use a
// different context) and rejected duplicate attempts cannot disturb a live
// execution's tracking entry.
func (e *executor) Cleanup(_ context.Context, ec *asrv.ExecutorContext, _ sdka2a.SendMessageResult, _ error) {
	if ec == nil {
		return
	}
	e.mu.Lock()
	if run, ok := e.started[ec]; ok {
		delete(e.started, ec)
		if e.active[ec.TaskID] == run {
			delete(e.active, ec.TaskID)
		}
		e.wg.Done()
	}
	e.mu.Unlock()
}

// Shutdown cancels active inbound executions and waits until their final task
// updates have been processed by the A2A stack.
func (e *executor) Shutdown(ctx context.Context) error {
	e.mu.Lock()
	e.closing = true
	for _, run := range e.active {
		run.cancel()
	}
	e.mu.Unlock()
	done := make(chan struct{})
	go func() {
		e.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (e *executor) Execute(ctx context.Context, ec *asrv.ExecutorContext) iter.Seq2[sdka2a.Event, error] {
	return func(yield func(sdka2a.Event, error) bool) {
		p, ok := auth.PrincipalFrom(ctx)
		if !ok {
			yield(nil, sdka2a.ErrUnauthenticated)
			return
		}
		agentID, ok := agentIDFrom(ctx)
		if !ok {
			yield(nil, sdka2a.ErrUnauthenticated)
			return
		}
		text, err := messageText(ec.Message)
		if err != nil {
			yield(nil, err)
			return
		}

		runCtx, cancel := context.WithCancel(ctx)
		run := &activeExecution{cancel: cancel}
		if err := e.register(ec.TaskID, ec, run); err != nil {
			cancel()
			yield(nil, err)
			return
		}
		emitCtx, cancelEmit := context.WithCancel(context.WithoutCancel(ctx))
		defer cancel()
		defer cancelEmit()

		if ec.StoredTask == nil {
			if !yield(sdka2a.NewSubmittedTask(ec, ec.Message), nil) {
				return
			}
		}
		if !yield(sdka2a.NewStatusUpdateEvent(ec, sdka2a.TaskStateWorking, nil), nil) {
			return
		}
		if runCtx.Err() != nil {
			return
		}

		upstreamTaskID, upstreamContextID := "", ""
		if ec.StoredTask != nil {
			upstreamTaskID, upstreamContextID, err = e.store.upstreamIDs(ctx, string(ec.TaskID))
			if err != nil && !errors.Is(err, sdka2a.ErrTaskNotFound) {
				e.logger.WarnContext(ctx, "load upstream a2a task", "task_id", ec.TaskID, "err", err)
			}
			if ec.StoredTask.Status.State != sdka2a.TaskStateInputRequired || upstreamTaskID == "" {
				ev := sdka2a.NewStatusUpdateEvent(ec, sdka2a.TaskStateFailed,
					statusMessage(ec, "任务已中断，无法继续，请重新发起请求"))
				yield(ev, nil)
				return
			}
		}

		out := make(chan sdka2a.Event, 32)
		sink := newExecutionSink(emitCtx, ec, out, run)
		go func() {
			defer close(out)
			res, runErr := e.chat.Run(runCtx, turn.Input{
				UserID:         p.User.ID,
				AgentID:        agentID,
				ConversationID: ec.ContextID,
				Text:           text,
				Source:         turn.SourceA2A,
				ContextID:      upstreamContextID,
				TaskID:         upstreamTaskID,
				ForceNewTask:   upstreamTaskID == "",
			}, sink)
			sink.finish(res, runErr)
		}()

		for ev := range out {
			if !yield(ev, nil) {
				return
			}
		}
	}
}

func (e *executor) Cancel(ctx context.Context, ec *asrv.ExecutorContext) iter.Seq2[sdka2a.Event, error] {
	return func(yield func(sdka2a.Event, error) bool) {
		p, ok := auth.PrincipalFrom(ctx)
		if !ok {
			yield(nil, sdka2a.ErrUnauthenticated)
			return
		}
		agentID, ok := agentIDFrom(ctx)
		if !ok {
			yield(nil, sdka2a.ErrUnauthenticated)
			return
		}
		run := e.lookup(ec.TaskID)
		if run != nil {
			if turnID := run.hubTurn(); turnID != "" {
				if _, err := e.chat.CancelTurn(ctx, p.User.ID, turnID); err != nil {
					e.logger.WarnContext(ctx, "cancel a2a hub turn", "task_id", ec.TaskID, "turn_id", turnID, "err", err)
				}
			}
			run.cancel()
		}
		if ec.StoredTask != nil && ec.StoredTask.Status.State == sdka2a.TaskStateInputRequired {
			upstreamTaskID, _, err := e.store.upstreamIDs(ctx, string(ec.TaskID))
			if err != nil && !errors.Is(err, sdka2a.ErrTaskNotFound) {
				e.logger.WarnContext(ctx, "load upstream a2a task for cancel", "task_id", ec.TaskID, "err", err)
			}
			if upstreamTaskID != "" {
				if err := e.chat.CancelA2APendingTask(ctx, p.User.ID, agentID, ec.ContextID, upstreamTaskID); err != nil {
					e.logger.WarnContext(ctx, "cancel pending upstream a2a task", "task_id", ec.TaskID, "err", err)
					yield(nil, fmt.Errorf("取消上游任务失败: %w", err))
					return
				}
			}
		}
		yield(sdka2a.NewStatusUpdateEvent(ec, sdka2a.TaskStateCanceled, nil), nil)
	}
}

type executionSink struct {
	ctx context.Context
	ec  *asrv.ExecutorContext
	out chan<- sdka2a.Event
	run *activeExecution

	answer         strings.Builder
	textArtifactID sdka2a.ArtifactID
	lastDetail     string
}

func newExecutionSink(ctx context.Context, ec *asrv.ExecutorContext, out chan<- sdka2a.Event, run *activeExecution) *executionSink {
	return &executionSink{ctx: ctx, ec: ec, out: out, run: run}
}

func (s *executionSink) emit(ev sdka2a.Event) error {
	select {
	case s.out <- ev:
		return nil
	case <-s.ctx.Done():
		return s.ctx.Err()
	}
}

func (s *executionSink) TurnStarted(turnID, _ string) {
	s.run.setHubTurn(turnID)
}

func (s *executionSink) Status(_ context.Context, _ turn.State, detail string) error {
	if detail != "" {
		s.lastDetail = detail
	}
	return nil
}

func (s *executionSink) Delta(_ context.Context, text string) error {
	if text == "" {
		return nil
	}
	s.answer.WriteString(text)
	return s.emitText(text)
}

func (s *executionSink) emitText(text string) error {
	if text == "" {
		return nil
	}
	if s.textArtifactID == "" {
		ev := sdka2a.NewArtifactEvent(s.ec, sdka2a.NewTextPart(text))
		ev.Artifact.ID = sdka2a.ArtifactID("hub-answer")
		s.textArtifactID = ev.Artifact.ID
		return s.emit(ev)
	}
	ev := sdka2a.NewArtifactUpdateEvent(s.ec, s.textArtifactID, sdka2a.NewTextPart(text))
	return s.emit(ev)
}

func (s *executionSink) Artifact(_ context.Context, artifact turn.Artifact) error {
	parts := make([]*sdka2a.Part, 0, 2)
	if artifact.Text != "" {
		parts = append(parts, sdka2a.NewTextPart(artifact.Text))
	}
	if artifact.URL != "" {
		parts = append(parts, sdka2a.NewFileURLPart(sdka2a.URL(artifact.URL), artifact.MIME))
	}
	if len(parts) == 0 {
		return nil
	}
	ev := sdka2a.NewArtifactEvent(s.ec, parts...)
	ev.Artifact.Name = artifact.Name
	if artifact.MIME != "" && artifact.Text != "" {
		ev.Artifact.Metadata = map[string]any{"mediaType": artifact.MIME}
	}
	return s.emit(ev)
}

func (s *executionSink) Tool(context.Context, turn.ToolCall) error { return nil }
func (s *executionSink) Usage(context.Context, turn.Usage) error   { return nil }

func (s *executionSink) finish(res turn.Result, runErr error) {
	answer := s.answer.String()
	if res.Text != "" && res.Text != answer {
		if strings.HasPrefix(res.Text, answer) {
			_ = s.emitText(res.Text[len(answer):])
		} else if answer == "" {
			_ = s.emitText(res.Text)
		}
	}

	state := finalState(res.State, runErr)
	detail := s.lastDetail
	switch state {
	case sdka2a.TaskStateInputRequired:
		if res.Text != "" {
			detail = res.Text
		}
		if detail == "" {
			detail = "请补充输入"
		}
	case sdka2a.TaskStateFailed:
		if runErr != nil && runErr.Error() != "" {
			detail = runErr.Error()
		}
		if detail == "" {
			detail = "Agent 执行失败"
		}
	}
	var msg *sdka2a.Message
	if state == sdka2a.TaskStateInputRequired || state == sdka2a.TaskStateFailed {
		msg = statusMessage(s.ec, detail)
	}
	ev := sdka2a.NewStatusUpdateEvent(s.ec, state, msg)
	withTaskMeta(ev, res.TaskID, res.ContextID)
	_ = s.emit(ev)
}

func finalState(state turn.State, runErr error) sdka2a.TaskState {
	if runErr != nil && state != turn.StateCanceled && state != turn.StateFailed && state != turn.StateInputRequired {
		return sdka2a.TaskStateFailed
	}
	switch state {
	case turn.StateCompleted:
		return sdka2a.TaskStateCompleted
	case turn.StateInputRequired:
		return sdka2a.TaskStateInputRequired
	case turn.StateCanceled:
		return sdka2a.TaskStateCanceled
	default:
		return sdka2a.TaskStateFailed
	}
}

func statusMessage(ec *asrv.ExecutorContext, text string) *sdka2a.Message {
	if text == "" {
		return nil
	}
	return sdka2a.NewMessageForTask(sdka2a.MessageRoleAgent, ec, sdka2a.NewTextPart(text))
}
