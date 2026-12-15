package lark

import (
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	larkevent "github.com/larksuite/oapi-sdk-go/v3/event"

	"github.com/mingjiezxc/a2a-agent-hub/internal/db"
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
	"github.com/mingjiezxc/a2a-agent-hub/internal/secrets"
	"github.com/mingjiezxc/a2a-agent-hub/internal/testutil"
)

type recordingHandler struct {
	mu   sync.Mutex
	msgs []InboundMessage
	apps []string
	err  error
}

type blockingHandler struct {
	started  chan struct{}
	canceled chan struct{}
}

func (h *blockingHandler) HandleMessage(ctx context.Context, _ *AppRuntime, _ InboundMessage) error {
	close(h.started)
	<-ctx.Done()
	close(h.canceled)
	return ctx.Err()
}

func (h *recordingHandler) HandleMessage(_ context.Context, rt *AppRuntime, msg InboundMessage) error {
	h.mu.Lock()
	h.msgs = append(h.msgs, msg)
	h.apps = append(h.apps, rt.App.ID)
	h.mu.Unlock()
	return h.err
}

func (h *recordingHandler) received() []InboundMessage {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]InboundMessage(nil), h.msgs...)
}

type managerFixture struct {
	mgr     *Manager
	sqlDB   *sql.DB
	store   *db.LarkAppRepo
	events  *db.LarkEventRepo
	box     *secrets.Box
	ws      *fakeWSFactory
	server  *fakeLarkServer
	handler *recordingHandler
}

func testBox(t *testing.T) *secrets.Box {
	t.Helper()
	key, err := base64.StdEncoding.DecodeString(testutil.KeyB64)
	if err != nil {
		t.Fatal(err)
	}
	box, err := secrets.New(key)
	if err != nil {
		t.Fatal(err)
	}
	return box
}

func newManagerFixture(t *testing.T) *managerFixture {
	t.Helper()
	sqlDB := testutil.NewDB(t)
	box := testBox(t)
	server := newFakeLarkServer(t)
	store := db.NewLarkAppRepo(sqlDB)
	events := db.NewLarkEventRepo(sqlDB)
	wsFactory := &fakeWSFactory{}
	handler := &recordingHandler{}
	cfg := testutil.NewConfig(t)
	mgr, err := NewManager(ManagerOptions{
		Config:        cfg,
		Store:         store,
		Events:        events,
		Box:           box,
		Logger:        testLogger(),
		ClientFactory: SDKClientFactory{OpenBaseURL: server.URL},
		WSFactory:     wsFactory,
		Handler:       handler,
		PruneInterval: time.Hour,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	return &managerFixture{
		mgr: mgr, sqlDB: sqlDB, store: store, events: events, box: box,
		ws: wsFactory, server: server, handler: handler,
	}
}

// setVerificationToken stores an encrypted webhook verification token.
func (f *managerFixture) setVerificationToken(t *testing.T, app domain.LarkApp, token string) domain.LarkApp {
	t.Helper()
	enc, err := f.box.Encrypt(token)
	if err != nil {
		t.Fatal(err)
	}
	app.VerificationTokenEnc = enc
	updated, err := f.store.Update(context.Background(), app)
	if err != nil {
		t.Fatal(err)
	}
	return updated
}

func (f *managerFixture) createApp(t *testing.T, app domain.LarkApp) domain.LarkApp {
	t.Helper()
	if app.ID == "" {
		app.ID = domain.NewID("la")
	}
	if app.AppID == "" {
		app.AppID = "cli_" + app.ID[len(app.ID)-8:]
	}
	if app.Mode == "" {
		app.Mode = domain.LarkAppModeWS
	}
	if app.Brand == "" {
		app.Brand = "feishu"
	}
	if app.Status == "" {
		app.Status = domain.LarkAppStatusInactive
	}
	// Apps need a bound agent to start; tests that exercise the unbound path
	// pass AgentIDsJSON explicitly (including "[]").
	if app.AgentIDsJSON == "" && app.DefaultAgentID == "" {
		app.AgentIDsJSON = `["ag_manager_default"]`
	}
	secretEnc, err := f.box.Encrypt("secret-" + app.AppID)
	if err != nil {
		t.Fatal(err)
	}
	app.AppSecretEnc = secretEnc
	created, err := f.store.Create(context.Background(), app)
	if err != nil {
		t.Fatalf("create app: %v", err)
	}
	return created
}

func TestManagerStartsEnabledAppsOnly(t *testing.T) {
	f := newManagerFixture(t)
	ctx := context.Background()

	enabled := f.createApp(t, domain.LarkApp{Name: "enabled", Enabled: true})
	disabled := f.createApp(t, domain.LarkApp{Name: "disabled", Enabled: false})

	if err := f.mgr.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { _ = f.mgr.Close(context.Background()) })

	if got := f.ws.count(); got != 1 {
		t.Fatalf("websocket clients = %d, want 1", got)
	}
	if status, _ := f.mgr.Status(enabled.ID); status != domain.LarkAppStatusConnecting {
		t.Errorf("status before ready = %q, want connecting", status)
	}
	if status, _ := f.mgr.Status(disabled.ID); status != "" {
		t.Errorf("disabled app status = %q, want empty", status)
	}
	if f.mgr.Running(disabled.ID) {
		t.Error("disabled app must not run")
	}

	conn := f.ws.last()
	waitFor(t, time.Second, func() bool {
		select {
		case <-conn.started:
			return true
		default:
			return false
		}
	})
	conn.fireReady()
	if status, _ := f.mgr.Status(enabled.ID); status != domain.LarkAppStatusActive {
		t.Fatalf("status after ready = %q, want active", status)
	}

	// The bot identity is refreshed in the background and persisted.
	waitFor(t, 2*time.Second, func() bool {
		app, err := f.store.Get(ctx, enabled.ID)
		return err == nil && app.BotOpenID == "ou_bot_test" && app.BotName == "A2A Test Bot"
	})
}

func TestManagerDisableBotSkipsConnections(t *testing.T) {
	f := newManagerFixture(t)
	app := f.createApp(t, domain.LarkApp{Name: "enabled", Enabled: true})

	mgr, err := NewManager(ManagerOptions{
		Config:        testutil.NewConfig(t),
		Store:         f.store,
		Events:        f.events,
		Box:           f.box,
		Logger:        testLogger(),
		ClientFactory: SDKClientFactory{OpenBaseURL: f.server.URL},
		WSFactory:     f.ws,
		Handler:       f.handler,
		DisableBot:    true,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	if err := mgr.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { _ = mgr.Close(context.Background()) })

	if got := f.ws.count(); got != 0 {
		t.Fatalf("websocket clients = %d, want 0", got)
	}
	if err := mgr.Enable(context.Background(), app.ID); !errors.Is(err, ErrBotDisabled) {
		t.Fatalf("Enable = %v, want ErrBotDisabled", err)
	}
	if err := mgr.Restart(context.Background(), app.ID); !errors.Is(err, ErrBotDisabled) {
		t.Fatalf("Restart = %v, want ErrBotDisabled", err)
	}
}

func TestManagerStatusTransitions(t *testing.T) {
	f := newManagerFixture(t)
	ctx := context.Background()
	app := f.createApp(t, domain.LarkApp{Name: "app", Enabled: true})
	if err := f.mgr.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.mgr.Close(context.Background()) })

	conn := f.ws.last()
	conn.fireError(errors.New("connection reset"))
	status, detail := f.mgr.Status(app.ID)
	if status != domain.LarkAppStatusError || !strings.Contains(detail, "connection reset") {
		t.Fatalf("status = %q detail = %q", status, detail)
	}
	conn.fireReady()
	if status, _ := f.mgr.Status(app.ID); status != domain.LarkAppStatusActive {
		t.Fatalf("status after reconnect = %q", status)
	}
	// Persisted status follows the live state.
	waitFor(t, time.Second, func() bool {
		stored, err := f.store.Get(ctx, app.ID)
		return err == nil && stored.Status == domain.LarkAppStatusActive
	})
}

func TestManagerRestartRebuildsConnection(t *testing.T) {
	f := newManagerFixture(t)
	ctx := context.Background()
	app := f.createApp(t, domain.LarkApp{Name: "app", Enabled: true})
	if err := f.mgr.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.mgr.Close(context.Background()) })

	first := f.ws.last()
	if err := f.mgr.Restart(ctx, app.ID); err != nil {
		t.Fatalf("Restart: %v", err)
	}
	if got := f.ws.count(); got != 2 {
		t.Fatalf("websocket clients = %d, want 2", got)
	}
	if !first.isClosed() {
		t.Error("the previous connection must be closed on restart")
	}
	second := f.ws.last()
	second.fireReady()
	if status, _ := f.mgr.Status(app.ID); status != domain.LarkAppStatusActive {
		t.Fatalf("status after restart = %q", status)
	}
}

func TestManagerDisableAndEnable(t *testing.T) {
	f := newManagerFixture(t)
	ctx := context.Background()
	app := f.createApp(t, domain.LarkApp{Name: "app", Enabled: true})
	if err := f.mgr.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.mgr.Close(context.Background()) })
	conn := f.ws.last()

	if err := f.mgr.Disable(ctx, app.ID); err != nil {
		t.Fatalf("Disable: %v", err)
	}
	if f.mgr.Running(app.ID) {
		t.Error("bot must stop when disabled")
	}
	if !conn.isClosed() {
		t.Error("connection must be closed when disabled")
	}
	stored, err := f.store.Get(ctx, app.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Enabled {
		t.Error("disabled flag must be persisted")
	}
	if stored.Status != domain.LarkAppStatusInactive {
		t.Errorf("status = %q, want inactive", stored.Status)
	}

	if err := f.mgr.Enable(ctx, app.ID); err != nil {
		t.Fatalf("Enable: %v", err)
	}
	if !f.mgr.Running(app.ID) {
		t.Error("bot must run after enable")
	}
	if got := f.ws.count(); got != 2 {
		t.Errorf("websocket clients = %d, want 2", got)
	}
}

func TestManagerWebhookModeNeedsNoLongConnection(t *testing.T) {
	f := newManagerFixture(t)
	ctx := context.Background()
	app := f.createApp(t, domain.LarkApp{Name: "webhook", Enabled: true, Mode: domain.LarkAppModeWebhook})
	if err := f.mgr.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.mgr.Close(context.Background()) })

	if got := f.ws.count(); got != 0 {
		t.Fatalf("webhook apps must not open a long connection, got %d", got)
	}
	if status, _ := f.mgr.Status(app.ID); status != domain.LarkAppStatusActive {
		t.Fatalf("status = %q, want active", status)
	}
}

func TestManagerDispatchesMessageEvent(t *testing.T) {
	f := newManagerFixture(t)
	ctx := context.Background()
	app := f.createApp(t, domain.LarkApp{Name: "app", Enabled: true})
	if err := f.mgr.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.mgr.Close(context.Background()) })

	conn := f.ws.last()
	payload := []byte(`{
	  "schema": "2.0",
	  "header": {"event_id": "ev_ws_1", "event_type": "im.message.receive_v1", "app_id": "` + app.AppID + `"},
	  "event": {
	    "sender": {"sender_id": {"open_id": "ou_user_1"}, "sender_type": "user"},
	    "message": {"message_id": "om_ws_1", "chat_id": "oc_ws_1", "chat_type": "p2p",
	                "message_type": "text", "content": "{\"text\":\"你好\"}"}
	  }
	}`)
	if _, err := conn.disp.Do(ctx, payload); err != nil {
		t.Fatalf("dispatch: %v", err)
	}
	msgs := f.handler.received()
	if len(msgs) != 1 {
		t.Fatalf("handler received %d messages", len(msgs))
	}
	if msgs[0].MessageID != "om_ws_1" || msgs[0].Text != "你好" || msgs[0].SenderOpenID != "ou_user_1" {
		t.Errorf("message = %+v", msgs[0])
	}
}

func TestManagerStopCancelsInFlightTurn(t *testing.T) {
	f := newManagerFixture(t)
	handler := &blockingHandler{
		started:  make(chan struct{}),
		canceled: make(chan struct{}),
	}
	f.mgr.SetHandler(handler)
	app := f.createApp(t, domain.LarkApp{Name: "app", Enabled: true})
	if err := f.mgr.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.mgr.Close(context.Background()) })

	conn := f.ws.last()
	payload := []byte(`{
	  "schema": "2.0",
	  "header": {"event_id": "ev_block_1", "event_type": "im.message.receive_v1", "app_id": "` + app.AppID + `"},
	  "event": {
	    "sender": {"sender_id": {"open_id": "ou_user_1"}, "sender_type": "user"},
	    "message": {"message_id": "om_block_1", "chat_id": "oc_block_1", "chat_type": "p2p",
	                "message_type": "text", "content": "{\"text\":\"你好\"}"}
	  }
	}`)
	go func() {
		_, _ = conn.disp.Do(context.Background(), payload)
	}()
	select {
	case <-handler.started:
	case <-time.After(2 * time.Second):
		t.Fatal("handler never started")
	}

	if err := f.mgr.Restart(context.Background(), app.ID); err != nil {
		t.Fatalf("Restart: %v", err)
	}
	select {
	case <-handler.canceled:
		t.Fatal("restarting the connection must not cancel an in-flight turn")
	case <-time.After(100 * time.Millisecond):
	}

	if err := f.mgr.Disable(context.Background(), app.ID); err != nil {
		t.Fatalf("Disable: %v", err)
	}
	select {
	case <-handler.canceled:
	case <-time.After(2 * time.Second):
		t.Fatal("disabling the app did not cancel the in-flight turn")
	}
}

func TestManagerCloseStopsEverything(t *testing.T) {
	f := newManagerFixture(t)
	ctx := context.Background()
	app := f.createApp(t, domain.LarkApp{Name: "app", Enabled: true})
	if err := f.mgr.Start(ctx); err != nil {
		t.Fatal(err)
	}
	conn := f.ws.last()

	closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := f.mgr.Close(closeCtx); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if !conn.isClosed() {
		t.Error("connection must be closed on shutdown")
	}
	if f.mgr.Running(app.ID) {
		t.Error("no bot may remain running after Close")
	}
	stored, err := f.store.Get(ctx, app.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Status != domain.LarkAppStatusInactive {
		t.Errorf("status after close = %q, want inactive", stored.Status)
	}
	// Close is idempotent.
	if err := f.mgr.Close(context.Background()); err != nil {
		t.Fatalf("second Close: %v", err)
	}
}

func TestManagerWebhookChallenge(t *testing.T) {
	f := newManagerFixture(t)
	ctx := context.Background()
	app := f.createApp(t, domain.LarkApp{Name: "webhook", Enabled: true, Mode: domain.LarkAppModeWebhook})
	app = f.setVerificationToken(t, app, "vt_123")
	if err := f.mgr.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.mgr.Close(context.Background()) })

	body := []byte(`{"challenge":"challenge-abc","token":"vt_123","type":"url_verification"}`)
	resp, err := f.mgr.DispatchWebhook(ctx, app.AppID, &larkevent.EventReq{
		Header: map[string][]string{"Content-Type": {"application/json"}},
		Body:   body, RequestURI: "/api/lark/events/" + app.AppID,
	})
	if err != nil {
		t.Fatalf("DispatchWebhook: %v", err)
	}
	if resp.StatusCode != 200 {
		t.Fatalf("status = %d body=%s", resp.StatusCode, resp.Body)
	}
	if !strings.Contains(string(resp.Body), "challenge-abc") {
		t.Errorf("challenge response = %s", resp.Body)
	}

	// A wrong verification token is rejected.
	bad := []byte(`{"challenge":"x","token":"wrong","type":"url_verification"}`)
	resp, err = f.mgr.DispatchWebhook(ctx, app.AppID, &larkevent.EventReq{Body: bad, RequestURI: "/"})
	if err != nil {
		t.Fatalf("DispatchWebhook: %v", err)
	}
	if resp.StatusCode == 200 {
		t.Errorf("wrong verification token must not return 200: %s", resp.Body)
	}
}

func TestManagerDispatchWebhookUnknownAndDisabled(t *testing.T) {
	f := newManagerFixture(t)
	ctx := context.Background()
	disabled := f.createApp(t, domain.LarkApp{Name: "disabled", Enabled: false, Mode: domain.LarkAppModeWebhook})
	if err := f.mgr.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.mgr.Close(context.Background()) })

	elsewhere := &larkevent.EventReq{Body: []byte(`{}`)}
	if _, err := f.mgr.DispatchWebhook(ctx, "la_missing", elsewhere); !errors.Is(err, ErrAppNotFound) {
		t.Fatalf("err = %v, want ErrAppNotFound", err)
	}
	if _, err := f.mgr.DispatchWebhook(ctx, disabled.AppID, elsewhere); !errors.Is(err, ErrAppDisabled) {
		t.Fatalf("err = %v, want ErrAppDisabled", err)
	}
}

func TestManagerPruneLoop(t *testing.T) {
	sqlDB := testutil.NewDB(t)
	box := testBox(t)
	server := newFakeLarkServer(t)
	events := &fakeEvents{}
	mgr, err := NewManager(ManagerOptions{
		Config:        testutil.NewConfig(t),
		Store:         db.NewLarkAppRepo(sqlDB),
		Events:        events,
		Box:           box,
		Logger:        testLogger(),
		ClientFactory: SDKClientFactory{OpenBaseURL: server.URL},
		WSFactory:     &fakeWSFactory{},
	})
	if err != nil {
		t.Fatal(err)
	}
	mgr.pruneEvery = 10 * time.Millisecond
	if err := mgr.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = mgr.Close(context.Background()) })
	waitFor(t, 2*time.Second, func() bool { return events.pruneCount() > 0 })
}

func TestManagerInvalidAppSecret(t *testing.T) {
	f := newManagerFixture(t)
	ctx := context.Background()
	app := f.createApp(t, domain.LarkApp{Name: "broken", Enabled: true})
	// Point the ciphertext at a value the box cannot decrypt.
	app.AppSecretEnc = "v1:not-valid-ciphertext"
	if _, err := f.store.Update(ctx, app); err != nil {
		t.Fatal(err)
	}
	if err := f.mgr.Start(ctx); err != nil {
		t.Fatalf("Start must not abort on a single broken app: %v", err)
	}
	t.Cleanup(func() { _ = f.mgr.Close(context.Background()) })
	if f.mgr.Running(app.ID) {
		t.Error("an app with an undecryptable secret must not run")
	}
	stored, err := f.store.Get(ctx, app.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Status != domain.LarkAppStatusError {
		t.Errorf("status = %q, want error", stored.Status)
	}
	if !strings.Contains(stored.StatusDetail, "解密失败") {
		t.Errorf("status detail = %q", stored.StatusDetail)
	}
}

// TestManagerSkipsAppsWithoutBoundAgents verifies that an enabled app with no
// binding records an error status instead of opening a pointless connection,
// and that other apps still start.
func TestManagerSkipsAppsWithoutBoundAgents(t *testing.T) {
	f := newManagerFixture(t)
	ctx := context.Background()
	bound := f.createApp(t, domain.LarkApp{Name: "bound", Enabled: true})
	unbound := f.createApp(t, domain.LarkApp{Name: "unbound", Enabled: true, AgentIDsJSON: "[]"})

	if err := f.mgr.Start(ctx); err != nil {
		t.Fatalf("Start must continue past an unbound app: %v", err)
	}
	t.Cleanup(func() { _ = f.mgr.Close(context.Background()) })

	if !f.mgr.Running(bound.ID) {
		t.Error("bound app must run")
	}
	if f.mgr.Running(unbound.ID) {
		t.Error("unbound app must not run")
	}
	if got := f.ws.count(); got != 1 {
		t.Errorf("connections = %d, want 1 (only the bound app)", got)
	}
	stored, err := f.store.Get(ctx, unbound.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Status != domain.LarkAppStatusError {
		t.Errorf("status = %q, want error", stored.Status)
	}
	if stored.StatusDetail != "未绑定 Agent，机器人不会启动" {
		t.Errorf("status detail = %q", stored.StatusDetail)
	}

	// Restart keeps refusing the unbound app.
	if err := f.mgr.Restart(ctx, unbound.ID); !errors.Is(err, ErrNoBoundAgent) {
		t.Fatalf("Restart error = %v, want ErrNoBoundAgent", err)
	}
	if f.mgr.Running(unbound.ID) {
		t.Error("unbound app must stay stopped after restart")
	}
	if got := f.ws.count(); got != 1 {
		t.Errorf("connections after restart = %d, want 1", got)
	}
}

// TestManagerLegacyDefaultAgentFallback keeps rows created before multi-agent
// bindings working through the single default_agent_id.
func TestManagerLegacyDefaultAgentFallback(t *testing.T) {
	f := newManagerFixture(t)
	ctx := context.Background()
	legacyAgent := testutil.SeedAgent(t, f.sqlDB, "Legacy Agent")
	app := f.createApp(t, domain.LarkApp{
		Name: "legacy", Enabled: true, AgentIDsJSON: "[]", DefaultAgentID: legacyAgent.ID,
	})
	if err := f.mgr.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { _ = f.mgr.Close(context.Background()) })
	if !f.mgr.Running(app.ID) {
		t.Error("legacy app with default_agent_id must still run")
	}
	if got := f.ws.count(); got != 1 {
		t.Errorf("connections = %d, want 1", got)
	}
}

// TestManagerRestartStopsClearedBindings covers clearing the bindings of a
// running app: the restart tears the connection down and records the error.
func TestManagerRestartStopsClearedBindings(t *testing.T) {
	f := newManagerFixture(t)
	ctx := context.Background()
	app := f.createApp(t, domain.LarkApp{Name: "clear", Enabled: true})
	if err := f.mgr.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { _ = f.mgr.Close(context.Background()) })
	if !f.mgr.Running(app.ID) {
		t.Fatal("app must run before clearing bindings")
	}

	app.AgentIDsJSON = "[]"
	app.DefaultAgentID = ""
	if _, err := f.store.Update(ctx, app); err != nil {
		t.Fatal(err)
	}
	if err := f.mgr.Restart(ctx, app.ID); !errors.Is(err, ErrNoBoundAgent) {
		t.Fatalf("Restart error = %v, want ErrNoBoundAgent", err)
	}
	if f.mgr.Running(app.ID) {
		t.Error("cleared app must not run")
	}
	stored, err := f.store.Get(ctx, app.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Status != domain.LarkAppStatusError || stored.StatusDetail != "未绑定 Agent，机器人不会启动" {
		t.Errorf("status = %q/%q", stored.Status, stored.StatusDetail)
	}
}
