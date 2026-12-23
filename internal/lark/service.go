package lark

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"

	larkevent "github.com/larksuite/oapi-sdk-go/v3/event"

	"github.com/mingjiezxc/a2a-agent-hub/internal/apperr"
	"github.com/mingjiezxc/a2a-agent-hub/internal/audit"
	"github.com/mingjiezxc/a2a-agent-hub/internal/auth"
	"github.com/mingjiezxc/a2a-agent-hub/internal/config"
	"github.com/mingjiezxc/a2a-agent-hub/internal/db"
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
	"github.com/mingjiezxc/a2a-agent-hub/internal/httpx"
	"github.com/mingjiezxc/a2a-agent-hub/internal/secrets"
	"github.com/mingjiezxc/a2a-agent-hub/internal/turn"
)

// maxWebhookBody bounds an inbound webhook envelope.
const maxWebhookBody = 8 << 20

// ServiceOptions wires the Lark service.
type ServiceOptions struct {
	// Config supplies the public base URL, redirect URL and Lark base URL.
	Config *config.Config
	// DB builds the default repositories when Store/Conversations/Events are
	// nil.
	DB *sql.DB
	// Store persists app records (default: PostgreSQL repository).
	Store AppStore
	// Conversations resolves chat bindings and conversations.
	Conversations ConversationStore
	// Events de-duplicates inbound events.
	Events EventStore
	// Box encrypts app secrets at rest (required).
	Box *secrets.Box
	// Audit records lark_app.* and lark.bot.message actions.
	Audit audit.Recorder
	// Users provisions bot users.
	Users UserProvider
	// Agents resolves agent routing.
	Agents AgentProvider
	// Access enforces per-agent user ACLs for bot messages (optional).
	Access AgentAccess
	// Runner executes turns.
	Runner turn.Runner
	// Inputs persists and claims structured HITL pauses (optional).
	Inputs InputService
	// Turns follows a turn started elsewhere (optional; Web-answered HITL).
	Turns TurnFollower
	// Canceler cancels a followed turn from the card stop button (optional).
	Canceler TurnCanceler
	// Manager runs the long-connection bots.
	Manager BotController
	// Logger receives diagnostics.
	Logger *slog.Logger
	// ClientFactory builds OpenAPI clients (default: SDKClientFactory).
	ClientFactory ClientFactory
	// Handler overrides the default message handler.
	Handler *Handler
	// Attachments saves inbound message attachments (optional; nil disables
	// attachment storage for bot messages).
	Attachments AttachmentSaver
	// Resources downloads message resources (optional; nil uses the default
	// streaming downloader).
	Resources ResourceDownloader
}

// Service owns Lark app CRUD, the bot manager lifecycle and the webhook route.
type Service struct {
	cfg     *config.Config
	store   AppStore
	convs   ConversationStore
	events  EventStore
	box     *secrets.Box
	audit   audit.Recorder
	agents  AgentProvider
	mgr     BotController
	log     *slog.Logger
	factory ClientFactory
	handler *Handler
}

// NewService validates options and builds the service.
func NewService(o ServiceOptions) (*Service, error) {
	if o.Config == nil {
		return nil, fmt.Errorf("%w: config", ErrNotConfigured)
	}
	if o.Store == nil {
		if o.DB == nil {
			return nil, fmt.Errorf("%w: app store", ErrNotConfigured)
		}
		o.Store = db.NewLarkAppRepo(o.DB)
	}
	if o.Conversations == nil && o.DB != nil {
		o.Conversations = db.NewLarkBindingRepo(o.DB)
	}
	if o.Events == nil && o.DB != nil {
		o.Events = db.NewLarkEventRepo(o.DB)
	}
	if o.Box == nil {
		return nil, fmt.Errorf("%w: secrets box", ErrNotConfigured)
	}
	if o.Audit == nil {
		o.Audit = audit.Noop{}
	}
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	if o.ClientFactory == nil {
		o.ClientFactory = SDKClientFactory{OpenBaseURL: o.Config.LarkOpenBaseURL}
	}
	if o.Handler == nil && o.Users != nil && o.Agents != nil && o.Runner != nil {
		h, err := NewHandler(HandlerOptions{
			Users:                     o.Users,
			Agents:                    o.Agents,
			Access:                    o.Access,
			Conversations:             o.Conversations,
			Events:                    o.Events,
			Runner:                    o.Runner,
			Inputs:                    o.Inputs,
			Turns:                     o.Turns,
			Canceler:                  o.Canceler,
			Attachments:               o.Attachments,
			Resources:                 o.Resources,
			Audit:                     o.Audit,
			Logger:                    o.Logger,
			BaseURL:                   o.Config.PublicBaseURL,
			ActivityAnimationInterval: defaultActivityAnimationInterval,
			OnCardError: func(app domain.LarkApp, op string, err error) {
				o.Logger.Warn("lark card rendering degraded", "app_id", app.AppID, "op", op, "err", err)
			},
		})
		if err != nil {
			return nil, err
		}
		o.Handler = h
	}
	return &Service{
		cfg:     o.Config,
		store:   o.Store,
		convs:   o.Conversations,
		events:  o.Events,
		box:     o.Box,
		audit:   o.Audit,
		agents:  o.Agents,
		mgr:     o.Manager,
		log:     o.Logger,
		factory: o.ClientFactory,
		handler: o.Handler,
	}, nil
}

// Start wires the message handler into the manager and connects enabled bots.
func (s *Service) Start(ctx context.Context) error {
	if s.mgr == nil {
		return nil
	}
	if s.handler != nil {
		if setter, ok := s.mgr.(interface{ SetHandler(MessageHandler) }); ok {
			setter.SetHandler(s)
		}
	}
	if err := s.mgr.Start(ctx); err != nil {
		return fmt.Errorf("lark: start bot manager: %w", err)
	}
	return nil
}

// Close stops all bots and waits for their goroutines.
func (s *Service) Close(ctx context.Context) error {
	if s.mgr == nil {
		return nil
	}
	return s.mgr.Close(ctx)
}

// HandleMessage implements MessageHandler by delegating to the configured
// handler.
func (s *Service) HandleMessage(ctx context.Context, rt *AppRuntime, msg InboundMessage) error {
	if s.handler == nil {
		return fmt.Errorf("%w: message handler", ErrNotConfigured)
	}
	return s.handler.HandleMessage(ctx, rt, msg)
}

// HandleCardAction implements CardActionHandler by delegating to the configured
// message handler. The manager keeps a MessageHandler, so without this
// delegation the card callback handler assertion in the manager fails and
// Feishu answers the click with a non-200 error (200671).
func (s *Service) HandleCardAction(ctx context.Context, rt *AppRuntime, action CardAction) (*CardActionResponse, error) {
	if s.handler == nil {
		return nil, fmt.Errorf("%w: card action handler", ErrNotConfigured)
	}
	return s.handler.HandleCardAction(ctx, rt, action)
}

var _ CardActionHandler = (*Service)(nil)

// LoginCredentials returns the app marked use_for_login with its decrypted
// secret for the OAuth flow. Callers must never serialize the secret.
func (s *Service) LoginCredentials(ctx context.Context) (LoginApp, error) {
	app, err := s.store.LoginApp(ctx)
	if err != nil {
		if errors.Is(err, db.ErrLarkAppNotFound) {
			return LoginApp{}, ErrAppNotFound
		}
		return LoginApp{}, err
	}
	secret, err := s.box.Decrypt(app.AppSecretEnc)
	if err != nil {
		return LoginApp{}, fmt.Errorf("lark: decrypt login app secret: %w", err)
	}
	brand := app.Brand
	if brand == "" {
		brand = "feishu"
	}
	return LoginApp{
		ID:          app.ID,
		Name:        app.Name,
		AppID:       app.AppID,
		AppSecret:   secret,
		Brand:       brand,
		UseForLogin: true,
	}, nil
}

// Register mounts the admin app routes and the optional webhook route using
// full paths.
func (s *Service) Register(mux *http.ServeMux) {
	admin := func(h http.HandlerFunc) http.Handler { return auth.RequireAdmin(h) }

	mux.Handle("GET /api/lark/apps", admin(s.handleList))
	mux.Handle("POST /api/lark/apps", admin(s.handleCreate))
	mux.Handle("PATCH /api/lark/apps/{id}", admin(s.handleUpdate))
	mux.Handle("DELETE /api/lark/apps/{id}", admin(s.handleDelete))
	mux.Handle("POST /api/lark/apps/{id}/test", admin(s.handleTest))
	mux.Handle("POST /api/lark/apps/{id}/enable", admin(s.handleEnable))
	mux.Handle("POST /api/lark/apps/{id}/disable", admin(s.handleDisable))
	mux.Handle("POST /api/lark/apps/{id}/restart", admin(s.handleRestart))
	mux.Handle("POST /api/lark/apps/{id}/test-message", admin(s.handleTestMessage))

	// Webhook intake is authenticated by the Lark signature/encrypt key, not by
	// a session cookie, so it is registered without auth middleware. The root
	// must exempt /api/lark/events/ from the CSRF middleware.
	mux.Handle("POST /api/lark/events/{appID}", http.HandlerFunc(s.handleWebhook))
}

func (s *Service) handleList(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	apps, err := s.store.List(ctx)
	if err != nil {
		httpx.WriteError(w, r, apperr.Internal(err))
		return
	}
	names := s.agentNames(ctx)
	items := make([]AppDTO, 0, len(apps))
	for _, app := range apps {
		status, detail := s.statusFor(app, names)
		items = append(items, s.dto(app, names, status, detail))
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)}, "ok", httpx.TraceID(ctx))
}

func (s *Service) handleCreate(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var req createAppRequest
	if err := httpx.DecodeJSON(w, r, &req, 1<<20); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		httpx.WriteError(w, r, apperr.Invalid("应用名称不能为空"))
		return
	}
	appID := strings.TrimSpace(req.AppID)
	if appID == "" {
		httpx.WriteError(w, r, apperr.Invalid("App ID 不能为空"))
		return
	}
	secret := strings.TrimSpace(req.AppSecret)
	if secret == "" {
		httpx.WriteError(w, r, apperr.Invalid("App Secret 不能为空"))
		return
	}
	mode, ok := normalizeMode(req.Mode)
	if !ok {
		httpx.WriteError(w, r, apperr.Invalid("mode 必须为 ws 或 webhook"))
		return
	}
	brand, ok := normalizeBrand(req.Brand)
	if !ok {
		httpx.WriteError(w, r, apperr.Invalid("brand 必须为 feishu 或 lark"))
		return
	}
	verificationToken := strings.TrimSpace(req.VerificationToken)
	if mode == domain.LarkAppModeWebhook && verificationToken == "" {
		httpx.WriteError(w, r, apperr.Invalid("webhook 模式需要填写 verification_token"))
		return
	}
	var (
		bound []string
		err   error
	)
	if req.AgentIDs != nil {
		bound, err = s.normalizeAgentIDs(ctx, *req.AgentIDs)
		if err != nil {
			httpx.WriteError(w, r, err)
			return
		}
	} else if legacyDefault := strings.TrimSpace(req.DefaultAgentID); legacyDefault != "" {
		// Legacy payload without agent_ids: bind the single default agent.
		bound, err = s.normalizeAgentIDs(ctx, []string{legacyDefault})
		if err != nil {
			httpx.WriteError(w, r, err)
			return
		}
	}
	requestedDefault := strings.TrimSpace(req.DefaultAgentID)
	defaultAgentID, err := resolveBindings(bound, "", &requestedDefault)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	if req.Enabled != nil && *req.Enabled && len(bound) == 0 {
		httpx.WriteError(w, r, apperr.Invalid("启用前请先绑定至少一个 Agent"))
		return
	}
	appSecretEnc, err := s.box.Encrypt(secret)
	if err != nil {
		httpx.WriteError(w, r, apperr.Internal(fmt.Errorf("encrypt app secret: %w", err)))
		return
	}
	verificationEnc, err := s.box.Encrypt(verificationToken)
	if err != nil {
		httpx.WriteError(w, r, apperr.Internal(fmt.Errorf("encrypt verification token: %w", err)))
		return
	}
	encryptKeyEnc, err := s.box.Encrypt(strings.TrimSpace(req.EncryptKey))
	if err != nil {
		httpx.WriteError(w, r, apperr.Internal(fmt.Errorf("encrypt key: %w", err)))
		return
	}

	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	now := domain.Now()
	app := domain.LarkApp{
		ID:                   domain.NewID("la"),
		Name:                 name,
		AppID:                appID,
		AppSecretEnc:         appSecretEnc,
		VerificationTokenEnc: verificationEnc,
		EncryptKeyEnc:        encryptKeyEnc,
		Mode:                 mode,
		Brand:                brand,
		UseForLogin:          req.UseForLogin,
		DefaultAgentID:       defaultAgentID,
		AgentIDsJSON:         agentIDsJSON(bound),
		Status:               domain.LarkAppStatusInactive,
		Enabled:              enabled,
		CreatedAt:            now,
		UpdatedAt:            now,
	}
	created, err := s.store.Create(ctx, app)
	if err != nil {
		httpx.WriteError(w, r, s.mapStoreError(err))
		return
	}
	if created.Enabled && s.mgr != nil {
		if err := s.mgr.Enable(ctx, created.ID); err != nil {
			s.log.Warn("lark bot enable failed", "app_id", created.AppID, "err", err)
		}
	}
	if fresh, err := s.store.Get(ctx, created.ID); err == nil {
		created = fresh
	}
	s.auditEvent(ctx, audit.ActionLarkAppCreate, created.ID, domain.AuditOutcomeSuccess, "", map[string]any{
		"app_id": created.AppID, "mode": created.Mode, "use_for_login": created.UseForLogin,
		"agent_ids": BoundAgentIDs(created),
	})
	names := s.agentNames(ctx)
	status, detail := s.statusFor(created, names)
	httpx.WriteJSON(w, http.StatusCreated, s.dto(created, names, status, detail), "ok", httpx.TraceID(ctx))
}

func (s *Service) handleUpdate(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	app, err := s.getApp(r)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	var req updateAppRequest
	if err := httpx.DecodeJSON(w, r, &req, 1<<20); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	changed := map[string]any{}
	if req.Name != nil {
		name := strings.TrimSpace(*req.Name)
		if name == "" {
			httpx.WriteError(w, r, apperr.Invalid("应用名称不能为空"))
			return
		}
		app.Name = name
		changed["name"] = true
	}
	if req.AppID != nil {
		appID := strings.TrimSpace(*req.AppID)
		// The console always sends app_id on edit; an unchanged value is a
		// no-op, while a new value needs matching credentials.
		if appID != "" && appID != app.AppID {
			secret := ""
			if req.AppSecret != nil {
				secret = strings.TrimSpace(*req.AppSecret)
			}
			if secret == "" {
				httpx.WriteError(w, r, apperr.Invalid("修改 App ID 时需同时填写新的 App Secret"))
				return
			}
			changed["app_id_changed"] = true
			changed["old_app_id"] = app.AppID
			changed["new_app_id"] = appID
			app.AppID = appID
		}
	}
	if req.Mode != nil {
		mode, ok := normalizeMode(*req.Mode)
		if !ok {
			httpx.WriteError(w, r, apperr.Invalid("mode 必须为 ws 或 webhook"))
			return
		}
		app.Mode = mode
		changed["mode"] = mode
	}
	if req.Brand != nil {
		brand, ok := normalizeBrand(*req.Brand)
		if !ok {
			httpx.WriteError(w, r, apperr.Invalid("brand 必须为 feishu 或 lark"))
			return
		}
		app.Brand = brand
		changed["brand"] = brand
	}
	if req.AppSecret != nil && strings.TrimSpace(*req.AppSecret) != "" {
		enc, err := s.box.Encrypt(strings.TrimSpace(*req.AppSecret))
		if err != nil {
			httpx.WriteError(w, r, apperr.Internal(fmt.Errorf("encrypt app secret: %w", err)))
			return
		}
		app.AppSecretEnc = enc
		changed["app_secret"] = true
	}
	if req.VerificationToken != nil && strings.TrimSpace(*req.VerificationToken) != "" {
		enc, err := s.box.Encrypt(strings.TrimSpace(*req.VerificationToken))
		if err != nil {
			httpx.WriteError(w, r, apperr.Internal(fmt.Errorf("encrypt verification token: %w", err)))
			return
		}
		app.VerificationTokenEnc = enc
		changed["verification_token"] = true
	}
	if req.EncryptKey != nil && strings.TrimSpace(*req.EncryptKey) != "" {
		enc, err := s.box.Encrypt(strings.TrimSpace(*req.EncryptKey))
		if err != nil {
			httpx.WriteError(w, r, apperr.Internal(fmt.Errorf("encrypt key: %w", err)))
			return
		}
		app.EncryptKeyEnc = enc
		changed["encrypt_key"] = true
	}
	if req.UseForLogin != nil {
		app.UseForLogin = *req.UseForLogin
		changed["use_for_login"] = *req.UseForLogin
	}
	if req.AgentIDs != nil || req.DefaultAgentID != nil {
		bound := BoundAgentIDs(app)
		if req.AgentIDs != nil {
			normalized, nerr := s.normalizeAgentIDs(ctx, *req.AgentIDs)
			if nerr != nil {
				httpx.WriteError(w, r, nerr)
				return
			}
			bound = normalized
		}
		defaultAgentID, rerr := resolveBindings(bound, app.DefaultAgentID, req.DefaultAgentID)
		if rerr != nil {
			httpx.WriteError(w, r, rerr)
			return
		}
		// Persist both sides together: an explicit empty set also clears the
		// default so the legacy fallback cannot resurrect a cleared binding.
		SetBoundAgentIDs(&app, bound)
		app.DefaultAgentID = defaultAgentID
		changed["agent_ids"] = BoundAgentIDs(app)
		changed["default_agent_id"] = defaultAgentID
	}
	if req.Enabled != nil {
		if *req.Enabled && len(BoundAgentIDs(app)) == 0 {
			httpx.WriteError(w, r, apperr.Invalid("启用前请先绑定至少一个 Agent"))
			return
		}
		app.Enabled = *req.Enabled
		changed["enabled"] = *req.Enabled
	}
	if app.Mode == domain.LarkAppModeWebhook && app.VerificationTokenEnc == "" {
		httpx.WriteError(w, r, apperr.Invalid("webhook 模式需要填写 verification_token"))
		return
	}
	updated, err := s.store.Update(ctx, app)
	if err != nil {
		httpx.WriteError(w, r, s.mapStoreError(err))
		return
	}
	if s.mgr != nil {
		switch {
		case !updated.Enabled:
			if err := s.mgr.Disable(ctx, updated.ID); err != nil {
				s.log.Warn("lark bot disable failed", "app_id", updated.AppID, "err", err)
			}
		default:
			if err := s.mgr.Restart(ctx, updated.ID); err != nil {
				s.log.Warn("lark bot restart failed", "app_id", updated.AppID, "err", err)
			}
		}
	}
	if fresh, err := s.store.Get(ctx, updated.ID); err == nil {
		updated = fresh
	}
	s.auditEvent(ctx, audit.ActionLarkAppUpdate, updated.ID, domain.AuditOutcomeSuccess, "", changed)
	names := s.agentNames(ctx)
	status, detail := s.statusFor(updated, names)
	httpx.WriteJSON(w, http.StatusOK, s.dto(updated, names, status, detail), "ok", httpx.TraceID(ctx))
}

func (s *Service) handleDelete(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	app, err := s.getApp(r)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	if s.mgr != nil {
		if err := s.mgr.Disable(ctx, app.ID); err != nil {
			s.log.Warn("lark bot disable failed", "app_id", app.AppID, "err", err)
		}
	}
	if err := s.store.Delete(ctx, app.ID); err != nil {
		httpx.WriteError(w, r, s.mapStoreError(err))
		return
	}
	s.auditEvent(ctx, audit.ActionLarkAppDelete, app.ID, domain.AuditOutcomeSuccess, "", map[string]any{"app_id": app.AppID})
	httpx.WriteJSON(w, http.StatusOK, map[string]string{"id": app.ID}, "ok", httpx.TraceID(ctx))
}

func (s *Service) handleTest(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	app, err := s.getApp(r)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	client, err := s.clientFor(app)
	if err != nil {
		s.auditEvent(ctx, audit.ActionLarkAppTest, app.ID, domain.AuditOutcomeFailure, "创建客户端失败", nil)
		httpx.WriteError(w, r, err)
		return
	}
	info, err := NewOpenAPI(client).BotInfo(ctx)
	if err != nil {
		s.auditEvent(ctx, audit.ActionLarkAppTest, app.ID, domain.AuditOutcomeFailure, err.Error(), nil)
		httpx.WriteError(w, r, apperr.Wrap(apperr.CodeUpstream, http.StatusBadGateway, "Lark API 调用失败，请检查 App ID / Secret 与权限", err))
		return
	}
	if err := s.store.SetBotInfo(ctx, app.ID, info.Name, info.OpenID); err != nil {
		s.log.Warn("lark bot info persist failed", "app_id", app.AppID, "err", err)
	}
	s.auditEvent(ctx, audit.ActionLarkAppTest, app.ID, domain.AuditOutcomeSuccess, "", map[string]any{"bot_name": info.Name})
	status, detail := s.statusFor(app, s.agentNames(ctx))
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"ok":              true,
		"bot_name":        info.Name,
		"bot_open_id":     info.OpenID,
		"activate_status": info.ActivateStatus,
		"status":          status,
		"status_detail":   detail,
	}, "ok", httpx.TraceID(ctx))
}

func (s *Service) handleTestMessage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	app, err := s.getApp(r)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	var req testMessageRequest
	if err := httpx.DecodeJSON(w, r, &req, 64<<10); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	chatID := strings.TrimSpace(req.ChatID)
	if chatID == "" {
		httpx.WriteError(w, r, apperr.Invalid("chat_id 不能为空"))
		return
	}
	client, err := s.clientFor(app)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	api := NewOpenAPI(client)
	cardJSON, err := BuildCard(CardSpec{
		Title:   commandCardTitle(app),
		Summary: "连接测试",
		Answer: "机器人连接正常 ✅\n\n" +
			"这条测试消息以交互卡片发送：如果你看到的是卡片（而不是纯文本），说明 `cardkit:card:write` 权限正常。",
	})
	if err != nil {
		httpx.WriteError(w, r, apperr.Internal(err))
		return
	}
	cardID, err := api.CreateCard(ctx, cardJSON)
	if err != nil {
		s.auditEvent(ctx, audit.ActionLarkAppTest, app.ID, domain.AuditOutcomeFailure, err.Error(), map[string]any{"chat_id": chatID})
		httpx.WriteError(w, r, apperr.Wrap(apperr.CodeUpstream, http.StatusBadGateway, "发送测试卡片失败，请检查 cardkit:card:write 权限与应用版本发布", err))
		return
	}
	messageID, err := api.SendCard(ctx, chatID, "", "", cardID)
	if err != nil {
		s.auditEvent(ctx, audit.ActionLarkAppTest, app.ID, domain.AuditOutcomeFailure, err.Error(), map[string]any{"chat_id": chatID})
		httpx.WriteError(w, r, apperr.Wrap(apperr.CodeUpstream, http.StatusBadGateway, "发送测试卡片失败，请检查 im:message:send_as_bot 权限与 chat_id", err))
		return
	}
	s.auditEvent(ctx, audit.ActionLarkAppTest, app.ID, domain.AuditOutcomeSuccess, "test-message", map[string]any{"chat_id": chatID})
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "message_id": messageID}, "ok", httpx.TraceID(ctx))
}

func (s *Service) handleEnable(w http.ResponseWriter, r *http.Request) {
	app, err := s.getApp(r)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	if len(BoundAgentIDs(app)) == 0 {
		httpx.WriteError(w, r, apperr.Invalid("启用前请先绑定至少一个 Agent"))
		return
	}
	s.controlBot(w, r, audit.ActionLarkAppEnable, "enable")
}

func (s *Service) handleDisable(w http.ResponseWriter, r *http.Request) {
	s.controlBot(w, r, audit.ActionLarkAppDisable, "disable")
}

func (s *Service) handleRestart(w http.ResponseWriter, r *http.Request) {
	s.controlBot(w, r, audit.ActionLarkAppUpdate, "restart")
}

func (s *Service) controlBot(w http.ResponseWriter, r *http.Request, action, op string) {
	ctx := r.Context()
	app, err := s.getApp(r)
	if err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	if s.mgr == nil {
		httpx.WriteError(w, r, apperr.New(apperr.CodeInternal, http.StatusInternalServerError, "机器人管理器未启用"))
		return
	}
	switch op {
	case "enable":
		err = s.mgr.Enable(ctx, app.ID)
	case "disable":
		err = s.mgr.Disable(ctx, app.ID)
	case "restart":
		err = s.mgr.Restart(ctx, app.ID)
	}
	if err != nil {
		if errors.Is(err, ErrBotDisabled) {
			httpx.WriteError(w, r, apperr.Invalid(err.Error()))
			return
		}
		httpx.WriteError(w, r, apperr.Internal(err))
		return
	}
	if fresh, err := s.store.Get(ctx, app.ID); err == nil {
		app = fresh
	}
	s.auditEvent(ctx, action, app.ID, domain.AuditOutcomeSuccess, op, map[string]any{"app_id": app.AppID})
	names := s.agentNames(ctx)
	status, detail := s.statusFor(app, names)
	httpx.WriteJSON(w, http.StatusOK, s.dto(app, names, status, detail), "ok", httpx.TraceID(ctx))
}

// handleWebhook feeds a Lark webhook envelope to the app dispatcher, which
// performs challenge handling, signature verification and AES decryption.
func (s *Service) handleWebhook(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if s.mgr == nil {
		httpx.WriteError(w, r, apperr.New(apperr.CodeInternal, http.StatusServiceUnavailable, "机器人管理器未启用"))
		return
	}
	appRef := strings.TrimSpace(r.PathValue("appID"))
	if appRef == "" {
		httpx.WriteError(w, r, apperr.Invalid("缺少 appID"))
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxWebhookBody))
	if err != nil {
		httpx.WriteError(w, r, apperr.Invalid("读取请求体失败"))
		return
	}
	req := &larkevent.EventReq{Header: r.Header, Body: body, RequestURI: r.URL.Path}
	whCtx, cancel := context.WithTimeout(ctx, defaultAPITimeout)
	defer cancel()
	resp, err := s.mgr.DispatchWebhook(whCtx, appRef, req)
	if err != nil {
		switch {
		case errors.Is(err, ErrAppNotFound):
			httpx.WriteError(w, r, apperr.NotFound("未知的 Lark 应用"))
		case errors.Is(err, ErrAppDisabled):
			httpx.WriteError(w, r, apperr.Conflict("该 Lark 应用未启用"))
		default:
			httpx.WriteError(w, r, apperr.Internal(err))
		}
		return
	}
	for k, vs := range resp.Header {
		for _, v := range vs {
			w.Header().Add(k, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	if _, err := w.Write(resp.Body); err != nil {
		s.log.Debug("lark webhook response write failed", "err", err)
	}
}

func (s *Service) getApp(r *http.Request) (domain.LarkApp, error) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		return domain.LarkApp{}, apperr.Invalid("缺少应用 ID")
	}
	app, err := s.store.Get(r.Context(), id)
	if err != nil {
		return domain.LarkApp{}, s.mapStoreError(err)
	}
	return app, nil
}

func (s *Service) mapStoreError(err error) error {
	switch {
	case errors.Is(err, db.ErrLarkAppNotFound):
		return apperr.NotFound("Lark 应用不存在")
	case errors.Is(err, db.ErrLarkAppDuplicate):
		return apperr.Conflict("该 App ID 已存在")
	default:
		return apperr.Internal(err)
	}
}

// maxBoundAgents caps how many agents one app may bind.
const maxBoundAgents = 50

// normalizeAgentIDs trims and de-duplicates ids, enforces the cap and checks
// that every agent still exists.
func (s *Service) normalizeAgentIDs(ctx context.Context, ids []string) ([]string, error) {
	out := make([]string, 0, len(ids))
	seen := make(map[string]struct{}, len(ids))
	for _, raw := range ids {
		id := strings.TrimSpace(raw)
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	if len(out) > maxBoundAgents {
		return nil, apperr.Invalid("agent_ids 最多绑定 50 个 Agent")
	}
	if s.agents != nil {
		for _, id := range out {
			if _, err := s.agents.Get(ctx, id); err != nil {
				return nil, apperr.Invalid("agent_ids 包含不存在的 Agent")
			}
		}
	}
	return out, nil
}

// resolveBindings picks the default agent for a binding set. An explicitly
// requested default must be part of the set; otherwise the current default is
// kept when still bound and the first agent is promoted when it is not.
func resolveBindings(bound []string, currentDefault string, requested *string) (string, error) {
	explicit := ""
	if requested != nil {
		explicit = strings.TrimSpace(*requested)
		if explicit != "" && !containsAgentID(bound, explicit) {
			return "", apperr.Invalid("default_agent_id 必须包含在 agent_ids 中")
		}
	}
	if explicit != "" {
		return explicit, nil
	}
	if cur := strings.TrimSpace(currentDefault); cur != "" && containsAgentID(bound, cur) {
		return cur, nil
	}
	if len(bound) > 0 {
		return bound[0], nil
	}
	return "", nil
}

func containsAgentID(ids []string, want string) bool {
	for _, id := range ids {
		if id == want {
			return true
		}
	}
	return false
}

// agentIDsJSON renders a binding set for storage without touching an app.
func agentIDsJSON(ids []string) string {
	var app domain.LarkApp
	SetBoundAgentIDs(&app, ids)
	return app.AgentIDsJSON
}

func (s *Service) agentNames(ctx context.Context) map[string]string {
	if s.agents == nil {
		return nil
	}
	agents, err := s.agents.List(ctx)
	if err != nil {
		s.log.Debug("lark: list agents failed", "err", err)
		return nil
	}
	names := make(map[string]string, len(agents))
	for _, a := range agents {
		names[a.ID] = a.Name
	}
	return names
}

// statusFor prefers the live manager status over the persisted one, but a
// binding problem always wins: an app without a usable agent cannot serve.
func (s *Service) statusFor(app domain.LarkApp, names map[string]string) (status, detail string) {
	bound := BoundAgentIDs(app)
	if len(bound) == 0 {
		return domain.LarkAppStatusError, "未绑定 Agent，机器人不会启动"
	}
	if names != nil {
		allMissing := true
		for _, id := range bound {
			if _, ok := names[id]; ok {
				allMissing = false
				break
			}
		}
		if allMissing {
			return domain.LarkAppStatusError, "绑定的 Agent 已不存在，请重新绑定 Agent"
		}
	}
	if s.mgr != nil {
		if live, liveDetail := s.mgr.Status(app.ID); live != "" {
			return live, liveDetail
		}
	}
	status, detail = app.Status, app.StatusDetail
	if status == "" {
		status = domain.LarkAppStatusInactive
	}
	return status, detail
}

func (s *Service) clientFor(app domain.LarkApp) (*sdkClient, error) {
	secret, err := s.box.Decrypt(app.AppSecretEnc)
	if err != nil {
		return nil, apperr.Internal(fmt.Errorf("解密 App Secret 失败: %w", err))
	}
	client, err := s.factory.New(app.AppID, secret)
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeInternal, http.StatusInternalServerError, "创建 Lark 客户端失败", err)
	}
	return client, nil
}

func (s *Service) auditEvent(ctx context.Context, action, targetID, outcome, reason string, extra map[string]any) {
	if s.audit == nil {
		return
	}
	detail := map[string]any{}
	for k, v := range extra {
		detail[k] = v
	}
	actorID := ""
	if p, ok := auth.PrincipalFrom(ctx); ok {
		actorID = p.User.ID
		if p.User.Name != "" {
			detail["actor_name"] = p.User.Name
		}
	}
	_ = s.audit.Record(ctx, audit.Event{
		ActorUserID: actorID,
		ActorType:   "user",
		Action:      action,
		TargetType:  "lark_app",
		TargetID:    targetID,
		Outcome:     outcome,
		Reason:      truncateReason(reason),
		TraceID:     httpx.TraceID(ctx),
		DetailJSON:  mustJSON(detail),
	})
}
