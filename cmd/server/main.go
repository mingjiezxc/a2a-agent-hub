package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/mingjiezxc/a2a-agent-hub/internal/a2a"
	"github.com/mingjiezxc/a2a-agent-hub/internal/a2ainbound"
	"github.com/mingjiezxc/a2a-agent-hub/internal/agents"
	"github.com/mingjiezxc/a2a-agent-hub/internal/apperr"
	"github.com/mingjiezxc/a2a-agent-hub/internal/attachments"
	"github.com/mingjiezxc/a2a-agent-hub/internal/audit"
	"github.com/mingjiezxc/a2a-agent-hub/internal/auth"
	"github.com/mingjiezxc/a2a-agent-hub/internal/chat"
	"github.com/mingjiezxc/a2a-agent-hub/internal/config"
	"github.com/mingjiezxc/a2a-agent-hub/internal/credentials"
	"github.com/mingjiezxc/a2a-agent-hub/internal/db"
	"github.com/mingjiezxc/a2a-agent-hub/internal/groups"
	"github.com/mingjiezxc/a2a-agent-hub/internal/httpx"
	"github.com/mingjiezxc/a2a-agent-hub/internal/kagent"
	"github.com/mingjiezxc/a2a-agent-hub/internal/kubeadmin"
	"github.com/mingjiezxc/a2a-agent-hub/internal/kubecluster"
	"github.com/mingjiezxc/a2a-agent-hub/internal/lark"
	"github.com/mingjiezxc/a2a-agent-hub/internal/mcp"
	"github.com/mingjiezxc/a2a-agent-hub/internal/secrets"
	"github.com/mingjiezxc/a2a-agent-hub/internal/telemetry"
	"github.com/mingjiezxc/a2a-agent-hub/internal/usage"
	"github.com/mingjiezxc/a2a-agent-hub/internal/virtualtokens"
	"github.com/mingjiezxc/a2a-agent-hub/internal/webui"
	"github.com/mingjiezxc/a2a-agent-hub/internal/wiring"
)

var version = "dev"

func main() {
	if err := run(); err != nil {
		slog.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	cfg.Version = version
	log := newLogger(cfg.LogLevel)
	slog.SetDefault(log)

	rootCtx, rootCancel := context.WithCancel(context.Background())
	defer rootCancel()

	sqlDB, err := db.Open(cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer sqlDB.Close()
	go runMaintenance(rootCtx, sqlDB, log)

	migrateCtx, migrateCancel := context.WithTimeout(rootCtx, 30*time.Second)
	defer migrateCancel()
	if err := db.Migrate(migrateCtx, sqlDB); err != nil {
		return fmt.Errorf("migrate: %w", err)
	}

	box, err := secrets.New(cfg.EncryptionKey)
	if err != nil {
		return fmt.Errorf("encryption key: %w", err)
	}
	clusterSvc := kubecluster.NewService(kubecluster.Deps{
		DB: sqlDB, Box: box, Config: cfg, Logger: log,
	})
	if err := clusterSvc.EnsureBuiltin(rootCtx); err != nil {
		return fmt.Errorf("kube clusters: %w", err)
	}

	auditSvc := audit.NewService(sqlDB, audit.WithLogger(log))
	larkRepo := db.NewLarkAppRepo(sqlDB)
	if err := wiring.EnsureBootstrapLarkApp(rootCtx, cfg, larkRepo, box, auditSvc, log); err != nil {
		return fmt.Errorf("bootstrap Lark app: %w", err)
	}

	authSvc, err := auth.NewService(cfg, sqlDB, auditSvc,
		auth.LarkAppProviderFunc(func(ctx context.Context) (*auth.LarkApp, error) {
			app, err := larkRepo.LoginApp(ctx)
			if err != nil {
				return nil, err
			}
			secret, err := box.Decrypt(app.AppSecretEnc)
			if err != nil {
				return nil, err
			}
			return &auth.LarkApp{
				ID: app.ID, AppID: app.AppID, AppSecret: secret,
				Brand: app.Brand, UseForLogin: app.UseForLogin,
			}, nil
		}),
		auth.WithLogger(log),
	)
	if err != nil {
		return fmt.Errorf("auth service: %w", err)
	}

	tel, err := telemetry.Setup(rootCtx, cfg)
	if err != nil {
		return fmt.Errorf("telemetry: %w", err)
	}
	defer func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = tel.Shutdown(shutdownCtx)
	}()

	a2aFactory := a2a.NewFactory(a2a.Config{
		AllowPrivate: cfg.A2AAllowPrivate,
		CardTimeout:  cfg.A2ACardTimeout,
		CacheTTL:     5 * time.Minute,
	})

	usageSvc := usage.New(sqlDB)
	groupsSvc := groups.NewService(groups.Deps{DB: sqlDB, Audit: auditSvc, Config: cfg})
	agentSvc := agents.NewService(agents.Deps{
		DB: sqlDB, Box: box, A2A: a2aFactory, Audit: auditSvc, Config: cfg,
	})
	attachmentSvc, err := attachments.New(attachments.Deps{
		DB: sqlDB, Config: cfg, Audit: auditSvc, Logger: log,
	})
	if err != nil {
		return fmt.Errorf("attachments: %w", err)
	}
	if cfg.AttachmentsConfigured() {
		log.Info("attachment storage configured",
			"endpoint", cfg.AttachmentsS3Endpoint, "bucket", cfg.AttachmentsS3Bucket,
			"max_bytes", cfg.AttachmentsMaxBytes)
	} else {
		log.Info("attachment storage disabled; set ATTACHMENTS_S3_ENDPOINT to enable")
	}
	kagentSvc := kagent.NewService(kagent.Deps{
		DB: sqlDB, Agents: agentSvc, Audit: auditSvc, Config: cfg, Logger: log, Clusters: clusterSvc,
	})
	kubeSvc := kubeadmin.NewService(kubeadmin.Deps{
		DB: sqlDB, Clusters: clusterSvc, Kagent: kagentSvc, Audit: auditSvc, Config: cfg, Logger: log,
	})
	chatSvc := chat.NewService(chat.Deps{
		DB: sqlDB, Agents: agentSvc, Access: agentSvc,
		Attachments:                attachmentServiceOrNil(attachmentSvc),
		AttachmentInlineMaxBytes:   cfg.AttachmentsInlineMaxBytes,
		AttachmentInlineTotalBytes: cfg.AttachmentsInlineTotalSize,
		A2A:                        a2aFactory, Usage: usageSvc, Audit: auditSvc,
		TracerProvider: tel.TracerProvider(), Metrics: tel.Metrics(),
	})
	if err := chatSvc.Start(rootCtx); err != nil {
		return fmt.Errorf("chat queue: %w", err)
	}
	credSvc := credentials.New(sqlDB, authSvc, auditSvc)
	virtualTokenSvc := virtualtokens.New(sqlDB, agentSvc, auditSvc)
	agentCatalog := wiring.AgentCatalog{Agents: agentSvc}
	a2aInbound := a2ainbound.New(a2ainbound.Deps{
		DB: sqlDB, Agents: agentSvc, Chat: chatSvc, Credentials: credSvc, VirtualTokens: virtualTokenSvc,
		PublicBaseURL: cfg.PublicBaseURL, Logger: log,
	})

	upstreamSvc := mcp.NewUpstreamService(mcp.UpstreamOptions{
		DB: sqlDB, Box: box, Cfg: cfg, Agents: agentSvc, Logger: log, Version: version,
	})
	mcpGateway := mcp.NewGateway(mcp.Options{
		DB: sqlDB, Credentials: credSvc, Agents: agentSvc, Access: agentSvc, Runner: chatSvc,
		Tasks:    chat.TaskBridge{Chat: chatSvc},
		Recorder: usageSvc, Audit: auditSvc, Box: box, Cfg: cfg,
		TracerProvider: tel.TracerProvider(), Metrics: tel.Metrics(),
		Logger: log, Version: version, Upstream: upstreamSvc,
	})

	larkEvents := db.NewLarkEventRepo(sqlDB)
	larkConvs := db.NewLarkBindingRepo(sqlDB)
	larkManager, err := lark.NewManager(lark.ManagerOptions{
		Config: cfg, DB: sqlDB, Store: larkRepo, Events: larkEvents,
		Box: box, Logger: log,
		DisableBot: !cfg.LarkBotEnabled,
	})
	if err != nil {
		return fmt.Errorf("lark manager: %w", err)
	}
	larkSvc, err := lark.NewService(lark.ServiceOptions{
		Config: cfg, DB: sqlDB, Store: larkRepo, Conversations: larkConvs, Events: larkEvents,
		Box: box, Audit: auditSvc, Users: authSvc, Agents: agentCatalog, Access: agentSvc,
		Runner: chatSvc, Inputs: chatSvc, Turns: chatSvc, Canceler: chatSvc,
		Manager: larkManager, Logger: log,
		Attachments: attachmentSaverOrNil(attachmentSvc),
	})
	if err != nil {
		return fmt.Errorf("lark service: %w", err)
	}
	chatSvc.SetInputCardSync(larkSvc)
	if err := larkSvc.Start(rootCtx); err != nil {
		log.Warn("lark bot manager did not start", "err", err)
	}
	defer func() {
		closeCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = larkSvc.Close(closeCtx)
	}()

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		httpx.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"}, "ok", httpx.TraceID(r.Context()))
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		pingCtx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if err := sqlDB.PingContext(pingCtx); err != nil {
			httpx.WriteError(w, r, apperr.Wrap(apperr.CodeUpstream, http.StatusServiceUnavailable, "数据库未就绪", err))
			return
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]string{"status": "ready"}, "ready", httpx.TraceID(r.Context()))
	})

	authSvc.Register(mux)
	auditSvc.Register(mux, auth.RequireAdmin)
	groupsSvc.Register(mux)
	agentSvc.Register(mux)
	kagentSvc.Register(mux)
	kubeSvc.Register(mux)
	chatSvc.Register(mux)
	attachmentSvc.Register(mux)
	larkSvc.Register(mux)
	credSvc.Register(mux)
	virtualTokenSvc.Register(mux)
	usageSvc.Register(mux)
	mcpGateway.Register(mux)
	mux.Handle("/mcp", mcpGateway.Handler())
	a2aInbound.Register(mux)
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		httpx.WriteError(w, r, apperr.NotFound("接口不存在"))
	})
	mux.HandleFunc("/api", func(w http.ResponseWriter, r *http.Request) {
		httpx.WriteError(w, r, apperr.NotFound("接口不存在"))
	})
	mux.Handle("/", webui.Handler())

	if err := kagentSvc.EnsureBootstrapSource(rootCtx); err != nil {
		log.Warn("bootstrap kagent source failed", "err", err)
	}
	kagentSvc.StartScheduler(rootCtx)

	limiter := httpx.NewPathRateLimiter(cfg.TrustProxy,
		httpx.RateRule{Method: http.MethodPost, Prefix: "/api/auth/dev-login", PerMinute: 10, Burst: 5},
		httpx.RateRule{Method: http.MethodGet, Prefix: "/api/auth/lark/start", PerMinute: 20, Burst: 10},
		httpx.RateRule{Method: http.MethodGet, Prefix: "/api/auth/lark/callback", PerMinute: 30, Burst: 10},
		httpx.RateRule{Method: http.MethodPost, Prefix: "/mcp", PerMinute: 120, Burst: 30},
		httpx.RateRule{Method: http.MethodPost, Prefix: "/a2a/", PerMinute: 120, Burst: 30},
		httpx.RateRule{Method: http.MethodGet, Prefix: "/a2a/", PerMinute: 120, Burst: 30},
	)

	handler := httpx.Chain(mux,
		httpx.RequestID,
		httpx.Recover(log),
		httpx.Logging(log),
		httpx.SecurityHeaders,
		limiter.Middleware,
		authSvc.Middleware,
		authSvc.CSRFMiddleware,
	)

	srv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		log.Info("listening", "addr", cfg.Addr, "env", cfg.Env, "version", version)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	select {
	case err := <-errCh:
		return err
	case sig := <-stop:
		log.Info("shutting down", "signal", sig.String())
	}

	rootCancel()
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer shutdownCancel()
	shutdownDone := make(chan error, 1)
	go func() {
		shutdownDone <- srv.Shutdown(shutdownCtx)
	}()
	cancelCtx, cancelCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancelCancel()
	if err := chatSvc.Shutdown(cancelCtx); err != nil {
		log.Warn("cancel running turns during shutdown failed", "err", err)
	}
	srvErr := <-shutdownDone
	a2aShutdownCtx, a2aShutdownCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer a2aShutdownCancel()
	if err := a2aInbound.Shutdown(a2aShutdownCtx); err != nil {
		log.Warn("drain inbound a2a executions during shutdown failed", "err", err)
	}
	return srvErr
}

// runMaintenance prunes expired OAuth state and revoked/expired sessions once
// an hour; the rows are otherwise only read on login/cookie validation.
func runMaintenance(ctx context.Context, sqlDB *sql.DB, log *slog.Logger) {
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	run := func() {
		now := time.Now().UTC()
		pruneCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		if n, err := db.DeleteExpiredOAuthStates(pruneCtx, sqlDB, now.Add(-time.Hour)); err != nil {
			log.Warn("prune oauth states failed", "err", err)
		} else if n > 0 {
			log.Info("pruned expired oauth states", "rows", n)
		}
		if n, err := db.DeleteExpiredSessions(pruneCtx, sqlDB, now.Add(-30*24*time.Hour)); err != nil {
			log.Warn("prune sessions failed", "err", err)
		} else if n > 0 {
			log.Info("pruned expired sessions", "rows", n)
		}
	}
	run()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			run()
		}
	}
}

func newLogger(level string) *slog.Logger {
	var lv slog.Level
	switch level {
	case "debug":
		lv = slog.LevelDebug
	case "warn":
		lv = slog.LevelWarn
	case "error":
		lv = slog.LevelError
	default:
		lv = slog.LevelInfo
	}
	return slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: lv}))
}

// attachmentServiceOrNil returns the attachment service only when storage is
// configured, so a typed nil never reaches the chat service interface.
func attachmentServiceOrNil(svc *attachments.Service) chat.AttachmentService {
	if svc == nil || !svc.Configured() {
		return nil
	}
	return svc
}

// attachmentSaverOrNil returns the attachment saver only when storage is
// configured; an unconfigured hub replies with a clear message instead of
// failing on a missing bucket.
func attachmentSaverOrNil(svc *attachments.Service) lark.AttachmentSaver {
	if svc == nil || !svc.Configured() {
		return nil
	}
	return svc
}
