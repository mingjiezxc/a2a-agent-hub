package wiring

import (
	"context"
	"testing"

	"github.com/mingjiezxc/a2a-agent-hub/internal/audit"
	"github.com/mingjiezxc/a2a-agent-hub/internal/db"
	"github.com/mingjiezxc/a2a-agent-hub/internal/secrets"
	"github.com/mingjiezxc/a2a-agent-hub/internal/testutil"
)

func TestEnsureBootstrapLarkApp(t *testing.T) {
	cfg := testutil.NewConfig(t)
	cfg.BootstrapLarkAppID = "cli_test_bootstrap"
	cfg.BootstrapLarkAppSecret = "secret-value"
	cfg.BootstrapLarkAppName = "Bootstrap Bot"
	cfg.BootstrapLarkUseForLogin = true
	sqlDB := testutil.NewDB(t)
	box, err := secrets.New(cfg.EncryptionKey)
	if err != nil {
		t.Fatal(err)
	}
	repo := db.NewLarkAppRepo(sqlDB)
	ctx := context.Background()
	if err := EnsureBootstrapLarkApp(ctx, cfg, repo, box, audit.Noop{}, testutil.NewLogger()); err != nil {
		t.Fatal(err)
	}
	app, err := repo.LoginApp(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if app.AppID != cfg.BootstrapLarkAppID || !app.UseForLogin || app.BotName != "" {
		t.Fatalf("unexpected app: %+v", app)
	}
	plain, err := box.Decrypt(app.AppSecretEnc)
	if err != nil || plain != cfg.BootstrapLarkAppSecret {
		t.Fatalf("secret round-trip failed: %q %v", plain, err)
	}
	// Idempotent: a second call must not create another app.
	if err := EnsureBootstrapLarkApp(ctx, cfg, repo, box, audit.Noop{}, testutil.NewLogger()); err != nil {
		t.Fatal(err)
	}
	apps, err := repo.List(ctx)
	if err != nil || len(apps) != 1 {
		t.Fatalf("apps=%d err=%v", len(apps), err)
	}
}

func TestEnsureBootstrapLarkAppRotatesApp(t *testing.T) {
	cfg := testutil.NewConfig(t)
	cfg.BootstrapLarkAppID = "cli_old_app"
	cfg.BootstrapLarkAppSecret = "old-secret"
	cfg.BootstrapLarkAppName = "Old Bot"
	cfg.BootstrapLarkUseForLogin = true
	sqlDB := testutil.NewDB(t)
	box, _ := secrets.New(cfg.EncryptionKey)
	repo := db.NewLarkAppRepo(sqlDB)
	ctx := context.Background()
	if err := EnsureBootstrapLarkApp(ctx, cfg, repo, box, audit.Noop{}, testutil.NewLogger()); err != nil {
		t.Fatal(err)
	}
	old, err := repo.LoginApp(ctx)
	if err != nil {
		t.Fatal(err)
	}

	cfg.BootstrapLarkAppID = "cli_new_app"
	cfg.BootstrapLarkAppSecret = "new-secret"
	cfg.BootstrapLarkAppName = "New Bot"
	if err := EnsureBootstrapLarkApp(ctx, cfg, repo, box, audit.Noop{}, testutil.NewLogger()); err != nil {
		t.Fatal(err)
	}
	updated, err := repo.LoginApp(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if updated.ID != old.ID || updated.AppID != "cli_new_app" || updated.Name != "New Bot" {
		t.Fatalf("rotation = %+v, want same row id %q with new app", updated, old.ID)
	}
	plain, err := box.Decrypt(updated.AppSecretEnc)
	if err != nil || plain != "new-secret" {
		t.Fatalf("new secret round-trip = %q err=%v", plain, err)
	}
}
