// Command seed-agents registers the agents of a manifest and binds them to the
// configured Lark app.
//
// It runs once as a Kubernetes Job before the hub starts, because a fresh
// database has no administrator (the first one appears on the first OAuth
// login) and the bot refuses to start for an app without bound agents. Running
// it again is safe: agents are matched by URL and only differences are written.
//
// Environment shares the server's configuration (APP_ENCRYPTION_KEY, DATABASE_URL,
// BOOTSTRAP_LARK_APP_*), and the bearer tokens are read from files, never from
// the command line.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/mingjiezxc/a2a-agent-hub/internal/a2a"
	"github.com/mingjiezxc/a2a-agent-hub/internal/agents"
	"github.com/mingjiezxc/a2a-agent-hub/internal/audit"
	"github.com/mingjiezxc/a2a-agent-hub/internal/config"
	"github.com/mingjiezxc/a2a-agent-hub/internal/db"
	"github.com/mingjiezxc/a2a-agent-hub/internal/secrets"
	"github.com/mingjiezxc/a2a-agent-hub/internal/seed"
	"github.com/mingjiezxc/a2a-agent-hub/internal/wiring"
)

// version is stamped by the image build (see Dockerfile); it tells which image
// performed a bootstrap run, since the JSON summary otherwise has no version.
var version = "dev"

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "seed-agents: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	var (
		manifestPath = flag.String("manifest", "/seed/agents.json", "manifest describing the agents to register")
		keysDir      = flag.String("keys-dir", "/seed/keys", "directory holding one bearer-token file per agent, named after the agent")
		appID        = flag.String("app-id", "", "Lark app id to bind (default: BOOTSTRAP_LARK_APP_ID)")
		defaultAgent = flag.String("default-agent", "", "agent that handles new bot chats (default: manifest default_agent)")
		refresh      = flag.Bool("refresh", false, "re-resolve every agent card even when nothing changed")
		requireApp   = flag.Bool("require-app", false, "fail when the Lark app row is missing")
		dryRun       = flag.Bool("dry-run", false, "report the actions without writing anything")
		timeout      = flag.Duration("timeout", 10*time.Minute, "overall deadline")
	)
	flag.Parse()

	log := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	log.Info("seed-agents starting", "version", version, "dry_run", *dryRun)
	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()

	cfg, err := config.Load()
	if err != nil {
		return err
	}
	manifest, err := seed.LoadManifest(*manifestPath)
	if err != nil {
		return err
	}
	if *defaultAgent != "" && !manifest.HasAgent(*defaultAgent) {
		return fmt.Errorf("-default-agent %q matches no manifest agent (accepts the kagent name or its title)", *defaultAgent)
	}
	names := make([]string, 0, len(manifest.Agents))
	for _, spec := range manifest.Agents {
		names = append(names, spec.Name)
	}
	keys, err := seed.LoadKeys(*keysDir, names)
	if err != nil {
		return err
	}

	sqlDB, err := db.Open(cfg.DBDSN())
	if err != nil {
		return err
	}
	defer sqlDB.Close()
	// A dry run must not write. Migrating on an empty database would create the
	// schema, and a read-only DB user would fail on it, so the schema is only
	// ensured for a real run (which then owns the migrations).
	if !*dryRun {
		if err := db.Migrate(ctx, sqlDB); err != nil {
			return fmt.Errorf("migrate: %w", err)
		}
	}

	box, err := secrets.New(cfg.EncryptionKey)
	if err != nil {
		return fmt.Errorf("encryption key: %w", err)
	}
	auditSvc := audit.NewService(sqlDB, audit.WithLogger(log))
	larkRepo := db.NewLarkAppRepo(sqlDB)

	// A dry run must not write, so the bootstrap app row is only ensured when
	// the job is meant to apply; without it the binding step reports a warning.
	if !*dryRun {
		if err := wiring.EnsureBootstrapLarkApp(ctx, cfg, larkRepo, box, auditSvc, log); err != nil {
			return fmt.Errorf("bootstrap Lark app: %w", err)
		}
	}

	factory := a2a.NewFactory(a2a.Config{
		AllowPrivate: cfg.A2AAllowPrivate,
		CardTimeout:  cfg.A2ACardTimeout,
		TurnTimeout:  cfg.A2ATurnTimeout,
	})
	agentSvc := agents.NewService(agents.Deps{
		DB: sqlDB, Box: box, A2A: factory, Audit: auditSvc, Config: cfg,
	})

	target := *appID
	if target == "" {
		target = cfg.BootstrapLarkAppID
	}
	// -require-app promises a binding; without an app id there is nothing to
	// bind, and reporting Complete would hide it.
	if *requireApp && !*dryRun && strings.TrimSpace(target) == "" {
		return errors.New("-require-app needs BOOTSTRAP_LARK_APP_ID or -app-id")
	}
	res, err := seed.Run(ctx, seed.Deps{
		Agents: agentSvc,
		Lark:   larkRepo,
		Actor:  agents.Actor{ActorType: "system", UserAgent: "seed-agents"},
		Logger: log,
	}, seed.Options{
		Manifest:     manifest,
		Keys:         keys,
		AppID:        target,
		DefaultAgent: *defaultAgent,
		RequireApp:   *requireApp,
		Refresh:      *refresh,
		DryRun:       *dryRun,
	})
	if err != nil {
		// A dry run skips migrations, so an empty database fails on the first
		// query; only that case gets the hint, other errors must not be
		// dressed up as a schema problem.
		if *dryRun && strings.Contains(err.Error(), "list agents") {
			return fmt.Errorf("%w (a dry run does not migrate: run once without -dry-run first)", err)
		}
		return err
	}

	out, err := json.MarshalIndent(res, "", "  ")
	if err != nil {
		return fmt.Errorf("encode summary: %w", err)
	}
	fmt.Println(string(out))
	for _, w := range res.Warnings {
		log.Warn("seed warning", "detail", w)
	}
	return nil
}
