package lark

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"github.com/mingjiezxc/a2a-agent-hub/internal/audit"
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
	"github.com/mingjiezxc/a2a-agent-hub/internal/turn"
)

// historyElementID returns a CardKit-safe element id for one decision record.
// CardKit requires element ids to start with a letter, use only letters,
// digits and underscores, and stay within 20 characters.
func historyElementID(recordID string) string {
	recordID = strings.TrimSpace(recordID)
	if recordID == "" {
		return "hitl_history"
	}
	sum := sha256.Sum256([]byte(recordID))
	return "hitl_" + hex.EncodeToString(sum[:])[:15]
}

// resumeCardSpec builds the resume descriptor for an embedded HITL card. A
// legacy record without a CardKit card id keeps the old standalone-card path.
func resumeCardSpec(rec *turn.InputRecord, decision *turn.InputDecision) *CardResume {
	if rec == nil || strings.TrimSpace(rec.LarkCardID) == "" {
		return nil
	}
	return &CardResume{
		CardID:           strings.TrimSpace(rec.LarkCardID),
		MessageID:        strings.TrimSpace(rec.LarkMessageID),
		Seq:              rec.LarkCardSeq,
		HistoryMarkdown:  BuildInputHistoryMarkdown(&rec.Request, decision, false),
		HistoryElementID: historyElementID(rec.ID),
	}
}

// sinkOptionsForTurn builds the streaming sink for one reply. resume is nil
// for a fresh card and non-nil when continuing the original card in place.
func (h *Handler) sinkOptionsForTurn(ctx context.Context, rt *AppRuntime, target larkTurnTarget, agent domain.Agent, webURL string, resume *CardResume) SinkOptions {
	return SinkOptions{
		API:                       rt.Cards,
		Throttle:                  h.opts.Throttle(),
		Title:                     displayAgentName(agent),
		Subtitle:                  strings.TrimSpace(agent.Description),
		ChatID:                    target.ChatID,
		ReplyTo:                   target.ReplyTo,
		ThreadID:                  target.ThreadID,
		WebURL:                    webURL,
		Logger:                    h.opts.Logger,
		ActivityAnimationInterval: h.opts.ActivityAnimationInterval,
		Resume:                    resume,
		OnError: func(op string, cardErr error) {
			h.opts.Audit.Record(context.WithoutCancel(ctx), audit.Event{ //nolint:errcheck // best effort
				ActorType:  "system",
				Action:     audit.ActionLarkCardError,
				TargetType: "lark_app",
				TargetID:   rt.App.ID,
				Outcome:    domain.AuditOutcomeFailure,
				Reason:     truncateReason(cardErr.Error()),
				DetailJSON: mustJSON(map[string]string{"op": op, "chat_id": target.ChatID, "message_id": target.MessageID}),
			})
			if h.opts.OnCardError != nil {
				h.opts.OnCardError(rt.App, op, cardErr)
			}
		},
	}
}

// presentPendingInput embeds the HITL form into the turn's original card. It
// never sends a second confirmation card: a card that cannot host the form
// degrades to a text message with the Web console link.
func (h *Handler) presentPendingInput(ctx context.Context, rt *AppRuntime, sink *Sink, target larkTurnTarget, pending *turn.InputRequest, webURL string) {
	if h.opts.Inputs == nil || pending == nil || strings.TrimSpace(pending.RecordID) == "" {
		return
	}
	if err := sink.ShowInputForm(ctx, pending); err != nil {
		h.opts.Logger.Warn("lark hitl embed failed, falling back to web",
			"chat_id", target.ChatID, "record_id", pending.RecordID, "err", err)
		h.sendInputFallback(ctx, rt, target, pending, webURL)
		return
	}
	if err := h.opts.Inputs.AttachLarkCard(ctx, pending.RecordID, rt.App.ID, target.ChatID, target.ThreadID, sink.MessageID(), sink.CardID(), int64(sink.Seq())); err != nil {
		h.opts.Logger.Warn("lark hitl embed attach failed",
			"chat_id", target.ChatID, "record_id", pending.RecordID, "err", err)
		h.sendInputFallback(ctx, rt, target, pending, webURL)
	}
}

// runTurnForInput executes one Lark turn and, when resume is set, streams it
// into the original card instead of creating a new message.
func (h *Handler) runTurnForInput(ctx context.Context, rt *AppRuntime, target larkTurnTarget, user domain.User, agent domain.Agent, in turn.Input, webURL string, resume *CardResume) error {
	sink := NewSink(h.sinkOptionsForTurn(ctx, rt, target, agent, webURL, resume))

	runCtx, cancel := context.WithCancel(ctx)
	key := rt.App.ID + ":" + target.ChatID
	token := h.register(key, cancel)
	defer func() {
		h.unregister(key, token)
		cancel()
	}()

	if err := sink.Open(runCtx); err != nil {
		h.opts.Logger.Debug("lark card open failed, will use plain text", "err", err)
	}

	started := time.Now()
	res, runErr := h.opts.Runner.Run(runCtx, in, sink)
	if res.StartedAt.IsZero() {
		res.StartedAt = started
	}
	if res.FinishedAt.IsZero() {
		res.FinishedAt = time.Now()
	}
	sink.SetTraceID(res.TraceID)

	finalCtx, finalCancel := context.WithTimeout(context.WithoutCancel(ctx), finalizeTimeout)
	defer finalCancel()
	if runErr != nil {
		_ = sink.Fail(finalCtx, runErr)
	} else {
		_ = sink.Finish(finalCtx, res)
	}

	convID := in.ConversationID
	if res.ConversationID != "" {
		convID = res.ConversationID
	}
	// Only an interrupted task is resumable; persisting a completed/failed task
	// id would make the next message try to continue a finished A2A task.
	nextTaskID := ""
	if res.State == turn.StateInputRequired {
		nextTaskID = res.TaskID
	}
	if h.opts.Conversations != nil && convID != "" {
		stateCtx, stateCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		_ = h.opts.Conversations.UpdateA2AState(stateCtx, convID, res.ContextID, nextTaskID)
		stateCancel()
	}
	auditMsg := InboundMessage{
		ChatID:    target.ChatID,
		ChatType:  target.ChatType,
		ThreadID:  target.ThreadID,
		MessageID: target.MessageID,
		EventID:   target.EventID,
	}
	h.recordTurn(ctx, rt, auditMsg, user, agent, convID, res, runErr)
	if res.Pending != nil && res.Pending.RecordID != "" {
		h.presentPendingInput(finalCtx, rt, sink, target, res.Pending, webURL)
	}
	return nil
}

// SyncInputAnswered mirrors a Web-submitted HITL decision into the original
// Lark card and streams the already running resumed turn (turnID) into it.
// It is called by the chat service after the Web answer endpoint claimed the
// request and started the turn; the Lark card must not stay frozen.
func (h *Handler) SyncInputAnswered(ctx context.Context, rt *AppRuntime, rec *turn.InputRecord, decision turn.InputDecision, turnID string) {
	if h.opts.Inputs == nil || rt == nil || rt.Cards == nil || rec == nil {
		return
	}
	turnID = strings.TrimSpace(turnID)
	if strings.TrimSpace(rec.LarkCardID) == "" || turnID == "" {
		return
	}
	if h.opts.Turns == nil {
		h.opts.Logger.Warn("lark: cannot sync web hitl answer without turn follower",
			"record_id", rec.ID, "turn_id", turnID)
		return
	}
	agent := domain.Agent{ID: rec.AgentID}
	if got, err := h.opts.Agents.Get(ctx, rec.AgentID); err == nil {
		agent = got
	} else {
		h.opts.Logger.Warn("lark: load agent for web hitl sync failed",
			"agent_id", rec.AgentID, "record_id", rec.ID, "err", err)
	}
	target := larkTurnTarget{
		ChatID:    rec.LarkChatID,
		ThreadID:  rec.LarkThreadID,
		MessageID: rec.LarkMessageID,
	}
	webURL := h.cardConversationURL(rec.ConversationID)
	resume := resumeCardSpec(rec, &decision)
	sink := NewSink(h.sinkOptionsForTurn(ctx, rt, target, agent, webURL, resume))
	if err := sink.Open(ctx); err != nil {
		h.opts.Logger.Warn("lark: resume card for web hitl answer failed",
			"record_id", rec.ID, "turn_id", turnID, "err", err)
	}

	key := rt.App.ID + ":" + rec.LarkChatID
	var token uint64
	if h.opts.Canceler != nil {
		token = h.register(key, func() {
			cancelCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if _, err := h.opts.Canceler.CancelTurn(cancelCtx, rec.UserID, turnID); err != nil {
				h.opts.Logger.Warn("lark: cancel followed web turn failed",
					"turn_id", turnID, "err", err)
			}
		})
		defer h.unregister(key, token)
	}

	res, runErr := h.opts.Turns.FollowTurn(ctx, turnID, sink)
	if runErr != nil && errors.Is(runErr, context.Canceled) && ctx.Err() != nil {
		return
	}
	sink.SetTraceID(res.TraceID)
	finalCtx, finalCancel := context.WithTimeout(context.WithoutCancel(ctx), finalizeTimeout)
	defer finalCancel()
	if runErr != nil {
		_ = sink.Fail(finalCtx, runErr)
		return
	}
	_ = sink.Finish(finalCtx, res)
	if res.Pending != nil && res.Pending.RecordID != "" {
		h.presentPendingInput(finalCtx, rt, sink, target, res.Pending, webURL)
	}
}

// SyncInputCanceled updates the original Lark card when a pending request was
// canceled from the Web console.
func (h *Handler) SyncInputCanceled(ctx context.Context, rt *AppRuntime, rec *turn.InputRecord) {
	if rt == nil || rt.Cards == nil || rec == nil || strings.TrimSpace(rec.LarkCardID) == "" {
		return
	}
	result := "**已取消等待**\n\n已关闭这次确认，Agent 任务不会继续执行。"
	status := "**已取消等待**"
	if err := h.updateEmbeddedInputCard(ctx, rt, rec, result, status); err != nil {
		h.opts.Logger.Warn("lark: update card for web hitl cancel failed",
			"record_id", rec.ID, "err", err)
	}
}
