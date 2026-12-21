package lark

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	larkcore "github.com/larksuite/oapi-sdk-go/v3/core"
	larkevent "github.com/larksuite/oapi-sdk-go/v3/event"
	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher"
	larkcallback "github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
	"github.com/larksuite/oapi-sdk-go/v3/ws"

	"github.com/mingjiezxc/a2a-agent-hub/internal/config"
	"github.com/mingjiezxc/a2a-agent-hub/internal/db"
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
	"github.com/mingjiezxc/a2a-agent-hub/internal/secrets"
)

// defaultAPITimeout bounds one OpenAPI call.
const defaultAPITimeout = 30 * time.Second

// defaultPruneInterval is how often expired de-duplication keys are removed.
const defaultPruneInterval = time.Hour

// WSFactory builds the SDK long-connect client. *SDKWSFactory is the default;
// tests inject a fake to drive the status machine without a network.
type WSFactory interface {
	New(appID, appSecret string, d *dispatcher.EventDispatcher) wsConn
}

// SDKWSFactory builds real Lark long-connect clients.
type SDKWSFactory struct {
	// Domain overrides the gateway domain (https://open.feishu.cn).
	Domain string
	// LogLevel controls SDK logging (default: errors only).
	LogLevel larkcore.LogLevel
}

// New builds a long-connect client with auto-reconnect enabled.
func (f SDKWSFactory) New(appID, appSecret string, d *dispatcher.EventDispatcher) wsConn {
	level := f.LogLevel
	if level == 0 {
		level = larkcore.LogLevelError
	}
	opts := []ws.ClientOption{
		ws.WithEventHandler(d),
		ws.WithAutoReconnect(true),
		ws.WithLogLevel(level),
	}
	if f.Domain != "" {
		opts = append(opts, ws.WithDomain(strings.TrimRight(f.Domain, "/")))
	}
	return ws.NewClient(appID, appSecret, opts...)
}

// ManagerOptions wires the bot manager.
type ManagerOptions struct {
	// Config supplies the OpenAPI base URL for clients.
	Config *config.Config
	// DB is used to build the default repositories when Store/Events are nil.
	DB *sql.DB
	// Store persists apps (default: PostgreSQL repository).
	Store AppStore
	// Events de-duplicates inbound events (default: PostgreSQL repository).
	Events EventStore
	// Box decrypts app secrets.
	Box *secrets.Box
	// Logger receives diagnostics (default: slog.Default()).
	Logger *slog.Logger
	// ClientFactory builds OpenAPI clients (default: SDKClientFactory).
	ClientFactory ClientFactory
	// WSFactory builds long-connect clients (default: SDKWSFactory).
	WSFactory WSFactory
	// Handler processes inbound messages; SetHandler can also wire it.
	Handler MessageHandler
	// DisableBot skips every long-connection/webhook client. OAuth login is
	// unaffected; a staged cutover uses it to keep two instances off the same
	// Lark app while the old one is still running.
	DisableBot bool
	// PruneInterval is the de-duplication cleanup period (default: 1h).
	PruneInterval time.Duration
}

type bot struct {
	app    domain.LarkApp
	secret string
	client *sdkClient
	disp   *dispatcher.EventDispatcher
	conn   wsConn
	cancel context.CancelFunc

	status   string
	detail   string
	stopping bool
}

// appTurnContext owns the context of one app's in-flight turns. It survives
// connection restarts (metadata updates) and is canceled only when the app is
// disabled/deleted or the manager closes.
type appTurnContext struct {
	ctx    context.Context
	cancel context.CancelFunc
}

// Manager owns one long-connection (or webhook dispatcher) per enabled app and
// tracks per-app status.
type Manager struct {
	log        *slog.Logger
	store      AppStore
	events     EventStore
	box        *secrets.Box
	factory    ClientFactory
	ws         WSFactory
	baseURL    string
	openBase   string
	pruneEvery time.Duration
	disableBot bool

	mu       sync.Mutex
	handler  MessageHandler
	bots     map[string]*bot
	turns    map[string]*appTurnContext
	started  bool
	closed   bool
	baseCtx  context.Context
	cancel   context.CancelFunc
	pruneCtx context.CancelFunc
	wg       sync.WaitGroup
}

// NewManager validates options and builds a manager.
func NewManager(o ManagerOptions) (*Manager, error) {
	if o.Store == nil {
		if o.DB == nil {
			return nil, fmt.Errorf("%w: app store", ErrNotConfigured)
		}
		o.Store = db.NewLarkAppRepo(o.DB)
	}
	if o.Events == nil && o.DB != nil {
		o.Events = db.NewLarkEventRepo(o.DB)
	}
	if o.Box == nil {
		return nil, fmt.Errorf("%w: secrets box", ErrNotConfigured)
	}
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	baseURL := ""
	if o.Config != nil {
		baseURL = o.Config.LarkOpenBaseURL
	}
	if o.ClientFactory == nil {
		o.ClientFactory = SDKClientFactory{OpenBaseURL: baseURL}
	}
	if o.WSFactory == nil {
		o.WSFactory = SDKWSFactory{Domain: baseURL}
	}
	if o.PruneInterval <= 0 {
		o.PruneInterval = defaultPruneInterval
	}
	return &Manager{
		log:        o.Logger,
		store:      o.Store,
		events:     o.Events,
		box:        o.Box,
		factory:    o.ClientFactory,
		ws:         o.WSFactory,
		baseURL:    baseURL,
		openBase:   baseURL,
		pruneEvery: o.PruneInterval,
		handler:    o.Handler,
		disableBot: o.DisableBot,
		bots:       make(map[string]*bot),
		turns:      make(map[string]*appTurnContext),
	}, nil
}

// SetHandler wires the message handler after construction (Service does this).
func (m *Manager) SetHandler(h MessageHandler) {
	m.mu.Lock()
	m.handler = h
	m.mu.Unlock()
}

// Start connects every enabled app. Individual app failures are recorded on the
// app status instead of aborting startup.
func (m *Manager) Start(ctx context.Context) error {
	m.mu.Lock()
	if m.started {
		m.mu.Unlock()
		return nil
	}
	m.started = true
	m.closed = false
	m.baseCtx, m.cancel = context.WithCancel(context.Background())
	m.mu.Unlock()

	if m.disableBot {
		m.log.Info("lark bot disabled by config")
		return nil
	}

	apps, err := m.store.List(ctx)
	if err != nil {
		return fmt.Errorf("lark: list apps: %w", err)
	}
	for _, app := range apps {
		if !app.Enabled {
			continue
		}
		if err := m.startApp(ctx, app); err != nil {
			m.log.Warn("lark bot start failed", "app_id", app.AppID, "err", err)
		}
	}
	if m.events != nil {
		m.startPruneLoop()
	}
	return nil
}

func (m *Manager) startPruneLoop() {
	m.mu.Lock()
	if m.pruneCtx != nil || m.baseCtx == nil {
		m.mu.Unlock()
		return
	}
	pruneCtx, cancel := context.WithCancel(m.baseCtx)
	m.pruneCtx = cancel
	m.mu.Unlock()

	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		ticker := time.NewTicker(m.pruneEvery)
		defer ticker.Stop()
		for {
			select {
			case <-pruneCtx.Done():
				return
			case <-ticker.C:
				pruneCtx2, cancel2 := context.WithTimeout(pruneCtx, 10*time.Second)
				if _, err := m.events.Prune(pruneCtx2); err != nil {
					m.log.Warn("lark event prune failed", "err", err)
				}
				cancel2()
			}
		}
	}()
}

func (m *Manager) startApp(ctx context.Context, app domain.LarkApp) error {
	m.mu.Lock()
	if existing, ok := m.bots[app.ID]; ok && existing != nil {
		m.mu.Unlock()
		return nil
	}
	m.mu.Unlock()

	// An app without a bound agent has nowhere to route messages, so it must
	// not open a connection. Other apps still start.
	if len(BoundAgentIDs(app)) == 0 {
		m.persistStatus(app.ID, domain.LarkAppStatusError, "未绑定 Agent，机器人不会启动")
		return ErrNoBoundAgent
	}

	if app.Mode == "" {
		app.Mode = domain.LarkAppModeWS
	}
	if app.Mode != domain.LarkAppModeWS && app.Mode != domain.LarkAppModeWebhook {
		return fmt.Errorf("lark: unsupported app mode %q", app.Mode)
	}
	secret, err := m.box.Decrypt(app.AppSecretEnc)
	if err != nil {
		m.persistStatus(app.ID, domain.LarkAppStatusError, "应用密钥解密失败")
		return fmt.Errorf("lark: decrypt app secret: %w", err)
	}
	client, err := m.factory.New(app.AppID, secret)
	if err != nil {
		m.persistStatus(app.ID, domain.LarkAppStatusError, "无法创建 API 客户端")
		return fmt.Errorf("lark: build client: %w", err)
	}
	verificationToken, err := m.box.Decrypt(app.VerificationTokenEnc)
	if err != nil {
		m.persistStatus(app.ID, domain.LarkAppStatusError, "Verification Token 解密失败")
		return fmt.Errorf("lark: decrypt verification token: %w", err)
	}
	encryptKey, err := m.box.Decrypt(app.EncryptKeyEnc)
	if err != nil {
		m.persistStatus(app.ID, domain.LarkAppStatusError, "Encrypt Key 解密失败")
		return fmt.Errorf("lark: decrypt encrypt key: %w", err)
	}

	disp := dispatcher.NewEventDispatcher(verificationToken, encryptKey)
	recordID := app.ID
	disp.OnP2MessageReceiveV1(func(c context.Context, ev *larkim.P2MessageReceiveV1) error {
		m.dispatchEvent(recordID, ev)
		return nil
	})
	disp.OnP2CardActionTrigger(func(c context.Context, ev *larkcallback.CardActionTriggerEvent) (*larkcallback.CardActionTriggerResponse, error) {
		return m.dispatchCardAction(c, recordID, ev)
	})

	baseCtx := m.baseCtx
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	connCtx, connCancel := context.WithCancel(baseCtx)
	b := &bot{
		app: app, secret: secret, client: client, disp: disp,
		cancel: connCancel, status: domain.LarkAppStatusConnecting,
	}
	m.mu.Lock()
	if m.turns[app.ID] == nil {
		turnCtx, turnCancel := context.WithCancel(baseCtx)
		m.turns[app.ID] = &appTurnContext{ctx: turnCtx, cancel: turnCancel}
	}
	m.bots[app.ID] = b
	m.mu.Unlock()

	m.log.Info("lark bot starting", "app_id", app.AppID, "mode", app.Mode)
	go m.refreshBotInfo(app.ID, client)

	if app.Mode == domain.LarkAppModeWebhook {
		m.setStatus(app.ID, domain.LarkAppStatusActive, "webhook 模式")
		return nil
	}

	conn := m.ws.New(app.AppID, secret, disp)
	conn.SetOnReady(func() {
		m.setStatus(app.ID, domain.LarkAppStatusActive, "")
	})
	conn.SetOnError(func(err error) {
		m.setStatus(app.ID, domain.LarkAppStatusError, errText(err))
	})
	conn.SetOnReconnecting(func() {
		m.setStatus(app.ID, domain.LarkAppStatusConnecting, "正在重连")
	})
	conn.SetOnReconnected(func() {
		m.setStatus(app.ID, domain.LarkAppStatusActive, "")
	})
	conn.SetOnDisconnected(func() {
		m.mu.Lock()
		cur := m.bots[app.ID]
		stopping := cur == nil || cur.stopping
		m.mu.Unlock()
		if !stopping {
			m.setStatus(app.ID, domain.LarkAppStatusError, "长连接已断开")
		}
	})

	m.mu.Lock()
	cur, ok := m.bots[app.ID]
	if ok && cur == b {
		cur.conn = conn
	} else {
		ok = false
	}
	m.mu.Unlock()
	if !ok {
		// The app was stopped while the client was being built.
		connCancel()
		return ErrAppDisabled
	}

	m.setStatus(app.ID, domain.LarkAppStatusConnecting, "")
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		err := conn.Start(connCtx)
		if err != nil && connCtx.Err() == nil {
			m.setStatus(app.ID, domain.LarkAppStatusError, errText(err))
			m.log.Warn("lark long connection stopped", "app_id", app.AppID, "err", err)
		}
	}()
	return nil
}

// stopApp closes one bot's connection. When cancelTurns is set it also cancels
// the app's in-flight turns (disable/delete/shutdown), whereas a connection
// restart keeps running turns alive.
func (m *Manager) stopApp(appRecordID string, persistInactive, cancelTurns bool) {
	m.mu.Lock()
	b, ok := m.bots[appRecordID]
	if ok {
		b.stopping = true
		delete(m.bots, appRecordID)
	}
	var turnCancel context.CancelFunc
	if cancelTurns {
		if turns := m.turns[appRecordID]; turns != nil {
			turnCancel = turns.cancel
			delete(m.turns, appRecordID)
		}
	}
	m.mu.Unlock()
	if turnCancel != nil {
		turnCancel()
	}
	if !ok {
		return
	}
	if b.cancel != nil {
		b.cancel()
	}
	if b.conn != nil {
		b.conn.Close()
	}
	if persistInactive {
		m.persistStatus(appRecordID, domain.LarkAppStatusInactive, "")
	}
}

// Enable starts an app's bot and marks it enabled.
func (m *Manager) Enable(ctx context.Context, appRecordID string) error {
	if m.disableBot {
		return ErrBotDisabled
	}
	app, err := m.store.Get(ctx, appRecordID)
	if err != nil {
		return err
	}
	if err := m.store.SetEnabled(ctx, appRecordID, true); err != nil {
		return err
	}
	app.Enabled = true
	m.mu.Lock()
	running := m.bots[appRecordID] != nil
	started := m.started
	m.mu.Unlock()
	if running || !started {
		if !running {
			m.persistStatus(appRecordID, domain.LarkAppStatusInactive, "等待服务启动")
		}
		return nil
	}
	return m.startApp(ctx, app)
}

// Disable stops an app's bot and marks it disabled.
func (m *Manager) Disable(ctx context.Context, appRecordID string) error {
	m.stopApp(appRecordID, false, true)
	if err := m.store.SetEnabled(ctx, appRecordID, false); err != nil {
		return err
	}
	m.persistStatus(appRecordID, domain.LarkAppStatusInactive, "")
	return nil
}

// Restart rebuilds one bot (used after config changes).
func (m *Manager) Restart(ctx context.Context, appRecordID string) error {
	if m.disableBot {
		return ErrBotDisabled
	}
	app, err := m.store.Get(ctx, appRecordID)
	if err != nil {
		return err
	}
	m.stopApp(appRecordID, false, !app.Enabled)
	if !app.Enabled {
		m.persistStatus(appRecordID, domain.LarkAppStatusInactive, "")
		return nil
	}
	m.mu.Lock()
	started := m.started
	m.mu.Unlock()
	if !started {
		return nil
	}
	return m.startApp(ctx, app)
}

// Status reports the in-memory status for one app (empty when not running).
func (m *Manager) Status(appRecordID string) (status, detail string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if b, ok := m.bots[appRecordID]; ok {
		return b.status, b.detail
	}
	return "", ""
}

// Running reports whether a bot is currently owned for an app.
func (m *Manager) Running(appRecordID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.bots[appRecordID] != nil
}

// DispatchWebhook feeds one webhook envelope to an app's dispatcher, which
// handles challenge verification, signature verification and AES decryption.
func (m *Manager) DispatchWebhook(ctx context.Context, appRef string, req *larkevent.EventReq) (*larkevent.EventResp, error) {
	m.mu.Lock()
	var b *bot
	if found, ok := m.bots[appRef]; ok {
		b = found
	} else {
		for _, cand := range m.bots {
			if cand != nil && cand.app.AppID == appRef {
				b = cand
				break
			}
		}
	}
	m.mu.Unlock()
	if b == nil {
		if _, err := m.store.GetByAppID(ctx, appRef); err == nil {
			return nil, ErrAppDisabled
		}
		if _, err := m.store.Get(ctx, appRef); err == nil {
			return nil, ErrAppDisabled
		}
		return nil, ErrAppNotFound
	}
	resp := b.disp.Handle(ctx, req)
	if resp == nil {
		return nil, fmt.Errorf("lark: webhook produced no response")
	}
	return resp, nil
}

// Close stops all bots and the cleanup loop, waiting for goroutines until ctx is
// done.
func (m *Manager) Close(ctx context.Context) error {
	m.mu.Lock()
	if !m.started {
		m.mu.Unlock()
		return nil
	}
	m.started = false
	m.closed = true
	ids := make([]string, 0, len(m.bots))
	for id := range m.bots {
		ids = append(ids, id)
	}
	pruneCancel := m.pruneCtx
	m.pruneCtx = nil
	baseCancel := m.cancel
	m.mu.Unlock()

	for _, id := range ids {
		m.stopApp(id, true, true)
	}
	m.mu.Lock()
	leftoverTurns := m.turns
	m.turns = make(map[string]*appTurnContext)
	m.mu.Unlock()
	for _, turns := range leftoverTurns {
		if turns != nil && turns.cancel != nil {
			turns.cancel()
		}
	}
	if pruneCancel != nil {
		pruneCancel()
	}
	if baseCancel != nil {
		baseCancel()
	}

	done := make(chan struct{})
	go func() {
		m.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (m *Manager) dispatchEvent(appRecordID string, ev *larkim.P2MessageReceiveV1) {
	m.mu.Lock()
	b := m.bots[appRecordID]
	h := m.handler
	var app domain.LarkApp
	var client *sdkClient
	var secret string
	var turnCtx context.Context
	if b != nil {
		app = b.app
		client = b.client
		secret = b.secret
	}
	if turns := m.turns[appRecordID]; turns != nil {
		turnCtx = turns.ctx
	}
	m.mu.Unlock()
	if b == nil || h == nil {
		return
	}
	msg, err := ParseEvent(ev)
	if err != nil {
		m.log.Warn("lark event parse failed", "err", err)
		return
	}
	rt := &AppRuntime{App: app, Cards: NewOpenAPI(client), Client: client, Secret: secret, OpenBaseURL: m.openBase}
	if turnCtx == nil {
		turnCtx = context.Background()
	}
	ctx, cancel := context.WithCancel(turnCtx)
	defer cancel()
	if err := h.HandleMessage(ctx, rt, msg); err != nil {
		m.log.Warn("lark message handling failed",
			"app_id", app.AppID, "message_id", msg.MessageID, "err", err)
	}
}

// dispatchCardAction turns one card button callback into a handler call and a
// Feishu response. Feishu expects an answer within 3 seconds, so the handler
// gets a 2.5s budget; DB-only work leaves plenty of room.
func (m *Manager) dispatchCardAction(ctx context.Context, appRecordID string, ev *larkcallback.CardActionTriggerEvent) (*larkcallback.CardActionTriggerResponse, error) {
	m.mu.Lock()
	b := m.bots[appRecordID]
	h := m.handler
	m.mu.Unlock()
	if b == nil || h == nil {
		return nil, fmt.Errorf("lark: card action for unknown app")
	}
	handler, ok := h.(CardActionHandler)
	if !ok {
		return nil, fmt.Errorf("lark: card actions are not supported")
	}
	if ev == nil || ev.Event == nil {
		return nil, fmt.Errorf("lark: empty card action")
	}
	if ev.EventV2Base != nil && ev.EventV2Base.Header != nil &&
		ev.EventV2Base.Header.AppID != "" && b.app.AppID != "" &&
		ev.EventV2Base.Header.AppID != b.app.AppID {
		return nil, fmt.Errorf("lark: card action app mismatch")
	}

	action := CardAction{
		Action:    cardActionValue(ev.Event.Action, "action"),
		AgentID:   cardActionValue(ev.Event.Action, "agent_id"),
		SessionID: cardActionValue(ev.Event.Action, "session_id"),
	}
	if ev.Event.Action != nil {
		action.Tag = strings.TrimSpace(ev.Event.Action.Tag)
		action.Name = strings.TrimSpace(ev.Event.Action.Name)
		action.FormValue = ev.Event.Action.FormValue
	}
	if op := ev.Event.Operator; op != nil {
		action.OpenID = op.OpenID
		if op.UserID != nil {
			action.UserID = *op.UserID
		}
	}
	if c := ev.Event.Context; c != nil {
		action.ChatID = c.OpenChatID
		action.MessageID = c.OpenMessageID
	}

	rt := &AppRuntime{App: b.app, Cards: NewOpenAPI(b.client), Client: b.client, Secret: b.secret, OpenBaseURL: m.openBase}
	actionCtx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
	defer cancel()
	out, err := handler.HandleCardAction(actionCtx, rt, action)
	if err != nil {
		m.log.Warn("lark card action failed",
			"app_id", b.app.AppID, "chat_id", action.ChatID, "agent_id", action.AgentID, "err", err)
		return &larkcallback.CardActionTriggerResponse{
			Toast: &larkcallback.Toast{Type: "error", Content: "操作失败，请稍后重试"},
		}, nil
	}
	if out == nil {
		return &larkcallback.CardActionTriggerResponse{}, nil
	}
	resp := &larkcallback.CardActionTriggerResponse{}
	if out.Toast != "" {
		toastType := out.ToastType
		if toastType == "" {
			toastType = "info"
		}
		resp.Toast = &larkcallback.Toast{Type: toastType, Content: out.Toast}
	}
	if out.CardJSON != "" {
		resp.Card = &larkcallback.Card{Type: "raw", Data: json.RawMessage(out.CardJSON)}
	}
	return resp, nil
}

// cardActionValue reads one string value from a card callback action.
func cardActionValue(action *larkcallback.CallBackAction, key string) string {
	if action == nil || action.Value == nil {
		return ""
	}
	value, _ := action.Value[key].(string)
	return strings.TrimSpace(value)
}

// refreshBotInfo records the bot identity when the app credentials work. It is
// best effort and never blocks message flow.
func (m *Manager) refreshBotInfo(appRecordID string, client *sdkClient) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	info, err := NewOpenAPI(client).BotInfo(ctx)
	if err != nil {
		m.log.Debug("lark bot info refresh failed", "err", err)
		return
	}
	m.mu.Lock()
	if b, ok := m.bots[appRecordID]; ok && b != nil {
		b.app.BotName = info.Name
		b.app.BotOpenID = info.OpenID
	}
	m.mu.Unlock()
	if err := m.store.SetBotInfo(ctx, appRecordID, info.Name, info.OpenID); err != nil {
		m.log.Debug("lark bot info persist failed", "err", err)
	}
}

func (m *Manager) setStatus(appRecordID, status, detail string) {
	m.mu.Lock()
	if b, ok := m.bots[appRecordID]; ok && b != nil {
		b.status = status
		b.detail = detail
	}
	m.mu.Unlock()
	m.persistStatus(appRecordID, status, detail)
}

// persistStatus writes the status to the app record without touching memory.
func (m *Manager) persistStatus(appRecordID, status, detail string) {
	if m.store == nil || appRecordID == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := m.store.SetStatus(ctx, appRecordID, status, truncateReason(detail)); err != nil {
		m.log.Debug("lark app status persist failed", "err", err)
	}
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return truncateReason(err.Error())
}
