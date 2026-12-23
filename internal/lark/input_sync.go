package lark

import (
	"context"
	"fmt"
	"strings"

	"github.com/mingjiezxc/a2a-agent-hub/internal/turn"
)

// runtimeForInputRecord builds an AppRuntime for ticker-free card updates
// triggered outside an inbound Lark event (for example a Web HITL answer).
func (s *Service) runtimeForInputRecord(ctx context.Context, rec *turn.InputRecord) (*AppRuntime, error) {
	if rec == nil {
		return nil, fmt.Errorf("lark: nil input record")
	}
	appRecordID := strings.TrimSpace(rec.LarkAppID)
	if appRecordID == "" {
		return nil, fmt.Errorf("lark: input record has no app id")
	}
	app, err := s.store.Get(ctx, appRecordID)
	if err != nil {
		return nil, fmt.Errorf("lark: load app for input record: %w", err)
	}
	client, err := s.clientFor(app)
	if err != nil {
		return nil, err
	}
	return &AppRuntime{
		App:         app,
		Cards:       NewOpenAPI(client),
		Client:      client,
		OpenBaseURL: s.cfg.LarkOpenBaseURL,
	}, nil
}

// SyncInputAnswered mirrors a Web-submitted HITL decision into the original
// Lark card and follows the already running resumed turn. It implements the
// chat service's input-card sync hook.
func (s *Service) SyncInputAnswered(ctx context.Context, rec *turn.InputRecord, decision turn.InputDecision, turnID string) {
	if rec == nil || s.handler == nil || strings.TrimSpace(rec.LarkCardID) == "" {
		return
	}
	rt, err := s.runtimeForInputRecord(ctx, rec)
	if err != nil {
		s.log.Warn("lark: cannot resolve app for web hitl answer sync",
			"record_id", rec.ID, "turn_id", turnID, "err", err)
		return
	}
	s.handler.SyncInputAnswered(ctx, rt, rec, decision, turnID)
}

// SyncInputCanceled updates the original Lark card when the Web console
// cancels a pending confirmation request.
func (s *Service) SyncInputCanceled(ctx context.Context, rec *turn.InputRecord) {
	if rec == nil || s.handler == nil || strings.TrimSpace(rec.LarkCardID) == "" {
		return
	}
	rt, err := s.runtimeForInputRecord(ctx, rec)
	if err != nil {
		s.log.Warn("lark: cannot resolve app for web hitl cancel sync",
			"record_id", rec.ID, "err", err)
		return
	}
	s.handler.SyncInputCanceled(ctx, rt, rec)
}
