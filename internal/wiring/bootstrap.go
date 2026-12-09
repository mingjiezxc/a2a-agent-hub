// Package wiring contains the small adapters that connect the feature
// packages to each other. It is assembled by cmd/server.
package wiring

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/mingjiezxc/a2a-agent-hub/internal/audit"
	"github.com/mingjiezxc/a2a-agent-hub/internal/config"
	"github.com/mingjiezxc/a2a-agent-hub/internal/db"
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
	"github.com/mingjiezxc/a2a-agent-hub/internal/secrets"
)

// EnsureBootstrapLarkApp creates the login/bot app from environment variables
// when the database has no login app yet. An existing app is never overwritten,
// so console/UI edits survive restarts.
func EnsureBootstrapLarkApp(ctx context.Context, cfg *config.Config, repo *db.LarkAppRepo, box *secrets.Box, recorder audit.Recorder, log *slog.Logger) error {
	if cfg == nil || repo == nil {
		return nil
	}
	if log == nil {
		log = slog.Default()
	}
	appID := strings.TrimSpace(cfg.BootstrapLarkAppID)
	secret := strings.TrimSpace(cfg.BootstrapLarkAppSecret)

	// If the configured app id differs from the current login app, rotate the
	// existing row in place so conversations/bindings keep their references.
	if login, err := repo.LoginApp(ctx); err == nil {
		if appID == "" || login.AppID == appID {
			return nil
		}
		if secret == "" {
			return fmt.Errorf("wiring: BOOTSTRAP_LARK_APP_SECRET is required to rotate %s -> %s", login.AppID, appID)
		}
		if box == nil {
			return errors.New("wiring: secret box is required to rotate a Lark app")
		}
		enc, err := box.Encrypt(secret)
		if err != nil {
			return err
		}
		oldAppID := login.AppID
		updated, err := repo.RotateCredentials(ctx, login.ID, appID, enc,
			strings.TrimSpace(cfg.BootstrapLarkAppName), cfg.BootstrapLarkUseForLogin)
		if err != nil {
			return err
		}
		record(ctx, recorder, audit.Event{
			ActorType: "system", Action: audit.ActionLarkAppUpdate,
			TargetType: "lark_app", TargetID: updated.ID,
			Outcome: domain.AuditOutcomeSuccess, Reason: "bootstrap_rotate",
		})
		log.Info("rotated Lark app credentials", "old_app_id", oldAppID, "app_id", appID)
		return nil
	} else if !errors.Is(err, db.ErrLarkAppNotFound) {
		return err
	}
	if appID == "" || secret == "" {
		log.Warn("no Lark login app configured; web OAuth stays disabled until an app is added from the console")
		return nil
	}
	if box == nil {
		return errors.New("wiring: secret box is required to bootstrap a Lark app")
	}
	enc, err := box.Encrypt(secret)
	if err != nil {
		return err
	}

	// If the app record exists but is not the login app, promote it without
	// touching its secret or bot metadata.
	if existing, err := repo.GetByAppID(ctx, appID); err == nil {
		if existing.UseForLogin {
			return nil
		}
		existing.UseForLogin = true
		existing.UpdatedAt = domain.Now()
		if _, err := repo.Update(ctx, existing); err != nil {
			return err
		}
		record(ctx, recorder, audit.Event{
			ActorType: "system", Action: audit.ActionLarkAppUpdate,
			TargetType: "lark_app", TargetID: existing.ID,
			Outcome: domain.AuditOutcomeSuccess, Reason: "bootstrap_login_app",
		})
		return nil
	} else if !errors.Is(err, db.ErrLarkAppNotFound) {
		return err
	}

	now := domain.Now()
	name := strings.TrimSpace(cfg.BootstrapLarkAppName)
	if name == "" {
		name = "A2A Agent Hub"
	}
	app := domain.LarkApp{
		ID:           domain.NewID("la"),
		Name:         name,
		AppID:        appID,
		AppSecretEnc: enc,
		Mode:         domain.LarkAppModeWS,
		Brand:        cfg.LarkBrand,
		UseForLogin:  cfg.BootstrapLarkUseForLogin,
		Status:       domain.LarkAppStatusInactive,
		Enabled:      true,
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	created, err := repo.Create(ctx, app)
	if err != nil {
		return err
	}
	record(ctx, recorder, audit.Event{
		ActorType: "system", Action: audit.ActionLarkAppCreate,
		TargetType: "lark_app", TargetID: created.ID,
		Outcome: domain.AuditOutcomeSuccess, Reason: "bootstrap",
	})
	log.Info("bootstrapped Lark app", "app_id", appID, "use_for_login", app.UseForLogin)
	return nil
}

func record(ctx context.Context, recorder audit.Recorder, e audit.Event) {
	if recorder == nil {
		return
	}
	if err := recorder.Record(ctx, e); err != nil {
		slog.ErrorContext(ctx, "audit record failed", "action", e.Action, "err", err)
	}
}
