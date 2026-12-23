package chat

import (
	"context"
	"log/slog"
	"strings"
	"time"

	"github.com/mingjiezxc/a2a-agent-hub/internal/turn"
)

// notifyInputCardAnswered tells the optional card mirror that a Web answer
// started a resumed turn, so the original Lark card can stream the same turn
// instead of remaining frozen on the old form.
func (s *Service) notifyInputCardAnswered(recordID string, decision turn.InputDecision, turnID string) {
	sync := s.inputCardSyncHook()
	if sync == nil || strings.TrimSpace(recordID) == "" || strings.TrimSpace(turnID) == "" {
		return
	}
	go func() {
		loadCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		rec, err := s.repo.getInputRequest(loadCtx, recordID)
		cancel()
		if err != nil {
			slog.Warn("chat: load input request for card sync failed",
				"record_id", recordID, "error", err)
			return
		}
		if rec == nil || strings.TrimSpace(rec.LarkAppID) == "" || strings.TrimSpace(rec.LarkCardID) == "" {
			return
		}
		sync.SyncInputAnswered(context.Background(), rec, decision, turnID)
	}()
}

// notifyInputCardCanceled tells the optional card mirror that a Web cancel
// closed a Lark-backed confirmation, so the old card does not keep live
// controls.
func (s *Service) notifyInputCardCanceled(recordID string) {
	sync := s.inputCardSyncHook()
	if sync == nil || strings.TrimSpace(recordID) == "" {
		return
	}
	go func() {
		loadCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		rec, err := s.repo.getInputRequest(loadCtx, recordID)
		cancel()
		if err != nil {
			slog.Warn("chat: load canceled input request for card sync failed",
				"record_id", recordID, "error", err)
			return
		}
		if rec == nil || strings.TrimSpace(rec.LarkAppID) == "" || strings.TrimSpace(rec.LarkCardID) == "" {
			return
		}
		sync.SyncInputCanceled(context.Background(), rec)
	}()
}
