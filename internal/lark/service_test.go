package lark

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mingjiezxc/a2a-agent-hub/internal/audit"
	"github.com/mingjiezxc/a2a-agent-hub/internal/config"
	"github.com/mingjiezxc/a2a-agent-hub/internal/db"
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
	"github.com/mingjiezxc/a2a-agent-hub/internal/httpx"
	"github.com/mingjiezxc/a2a-agent-hub/internal/secrets"
	"github.com/mingjiezxc/a2a-agent-hub/internal/testutil"
	"github.com/mingjiezxc/a2a-agent-hub/internal/turn"
)

type serviceFixture struct {
	t      *testing.T
	cfg    *config.Config
	sqlDB  *sql.DB
	store  *db.LarkAppRepo
	convs  *db.LarkBindingRepo
	events *db.LarkEventRepo
	box    *secrets.Box
	mgr    *Manager
	ws     *fakeWSFactory
	server *fakeLarkServer
	audit  *fakeAudit
	users  *fakeUsers
	agents *fakeAgents
	runner *fakeRunner
	svc    *Service
	mux    *http.ServeMux
	admin  domain.User
	member domain.User
	user   domain.User
	agent1 domain.Agent
	agent2 domain.Agent
}

func newServiceFixture(t *testing.T) *serviceFixture {
	t.Helper()
	sqlDB := testutil.NewDB(t)
	cfg := testutil.NewConfig(t)
	server := newFakeLarkServer(t)
	cfg.LarkOpenBaseURL = server.URL
	box := testBox(t)

	store := db.NewLarkAppRepo(sqlDB)
	convs := db.NewLarkBindingRepo(sqlDB)
	events := db.NewLarkEventRepo(sqlDB)
	wsFactory := &fakeWSFactory{}
	auditRec := &fakeAudit{}

	agent1 := testutil.SeedAgent(t, sqlDB, "Research Agent")
	agent2 := testutil.SeedAgent(t, sqlDB, "Writer Bot")
	user := testutil.SeedUser(t, sqlDB, domain.RoleMember)
	admin := testutil.SeedUser(t, sqlDB, domain.RoleAdmin)
	member := testutil.SeedUser(t, sqlDB, domain.RoleMember)

	users := &fakeUsers{users: map[string]domain.User{"ou_user_1": user}}
	agents := &fakeAgents{agents: []domain.Agent{agent1, agent2}, def: agent1.ID}
	runner := &fakeRunner{result: turn.Result{
		Text: "好的，这是回答。", State: turn.StateCompleted, TraceID: "trace-e2e-1",
		Usage: turn.Usage{InputTokens: 3, OutputTokens: 4, TotalTokens: 7, Source: "reported"},
	}}

	mgr, err := NewManager(ManagerOptions{
		Config: cfg, Store: store, Events: events, Box: box, Logger: testLogger(),
		ClientFactory: SDKClientFactory{OpenBaseURL: server.URL},
		WSFactory:     wsFactory,
		TurnTimeout:   5 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	svc, err := NewService(ServiceOptions{
		Config: cfg, Store: store, Conversations: convs, Events: events, Box: box,
		Audit: auditRec, Users: users, Agents: agents, Runner: runner, Manager: mgr,
		Logger: testLogger(), TurnTimeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	if err := svc.Start(context.Background()); err != nil {
		t.Fatalf("Service.Start: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = svc.Close(ctx)
	})

	mux := http.NewServeMux()
	svc.Register(mux)

	return &serviceFixture{
		t: t, cfg: cfg, sqlDB: sqlDB, store: store, convs: convs, events: events, box: box,
		mgr: mgr, ws: wsFactory, server: server, audit: auditRec, users: users, agents: agents,
		runner: runner, svc: svc, mux: mux, admin: admin, member: member, user: user,
		agent1: agent1, agent2: agent2,
	}
}

func (f *serviceFixture) do(method, path string, body any) *httptest.ResponseRecorder {
	f.t.Helper()
	h := testutil.WithPrincipal(f.mux, testutil.Principal(f.admin))
	return testutil.DoJSON(f.t, h, method, path, body, nil)
}

func (f *serviceFixture) doAs(u domain.User, method, path string, body any) *httptest.ResponseRecorder {
	f.t.Helper()
	h := testutil.WithPrincipal(f.mux, testutil.Principal(u))
	return testutil.DoJSON(f.t, h, method, path, body, nil)
}

func decodeData[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var zero T
	env := testutil.ReadEnvelope(t, rec)
	raw, err := json.Marshal(env.Data)
	if err != nil {
		t.Fatalf("marshal envelope data: %v", err)
	}
	if err := json.Unmarshal(raw, &zero); err != nil {
		t.Fatalf("decode envelope data: %v (raw=%s)", err, raw)
	}
	return zero
}

type appListDTO struct {
	Items []AppDTO `json:"items"`
	Total int      `json:"total"`
}

func (f *serviceFixture) createApp(body map[string]any) AppDTO {
	f.t.Helper()
	// Apps must bind at least one agent to run. Tests that do not exercise
	// bindings get a default one so their intent stays unrelated to T5.
	if _, ok := body["agent_ids"]; !ok {
		if _, ok := body["default_agent_id"]; !ok {
			withAgent := make(map[string]any, len(body)+1)
			for k, v := range body {
				withAgent[k] = v
			}
			withAgent["agent_ids"] = []string{f.agent1.ID}
			body = withAgent
		}
	}
	rec := f.do(http.MethodPost, "/api/lark/apps", body)
	if rec.Code != http.StatusCreated {
		f.t.Fatalf("create app: status=%d body=%s", rec.Code, rec.Body.String())
	}
	return decodeData[AppDTO](f.t, rec)
}

func (f *serviceFixture) listApps() []AppDTO {
	f.t.Helper()
	rec := f.do(http.MethodGet, "/api/lark/apps", nil)
	if rec.Code != http.StatusOK {
		f.t.Fatalf("list apps: status=%d body=%s", rec.Code, rec.Body.String())
	}
	return decodeData[appListDTO](f.t, rec).Items
}

func findApp(items []AppDTO, id string) *AppDTO {
	for i := range items {
		if items[i].ID == id {
			return &items[i]
		}
	}
	return nil
}

// removeAgent makes the fake provider behave as if an agent was deleted.
func (f *serviceFixture) removeAgent(id string) {
	f.agents.mu.Lock()
	defer f.agents.mu.Unlock()
	kept := f.agents.agents[:0]
	for _, a := range f.agents.agents {
		if a.ID != id {
			kept = append(kept, a)
		}
	}
	f.agents.agents = kept
	if f.agents.def == id {
		f.agents.def = ""
	}
}

func TestServiceCreateAppEncryptsSecrets(t *testing.T) {
	f := newServiceFixture(t)
	app := f.createApp(map[string]any{
		"name":             "A2A Bot",
		"app_id":           "cli_create_1",
		"app_secret":       "super-secret-value",
		"mode":             "ws",
		"use_for_login":    true,
		"default_agent_id": f.agent1.ID,
	})

	if app.ID == "" || app.AppID != "cli_create_1" || app.Name != "A2A Bot" {
		t.Fatalf("created app = %+v", app)
	}
	if !app.HasAppSecret {
		t.Error("has_app_secret must be true")
	}
	if !app.UseForLogin || !app.Enabled {
		t.Errorf("use_for_login/enabled = %v/%v", app.UseForLogin, app.Enabled)
	}
	if app.DefaultAgentName != f.agent1.Name {
		t.Errorf("default_agent_name = %q", app.DefaultAgentName)
	}
	if app.RedirectURL != f.cfg.LarkRedirectURL() {
		t.Errorf("redirect_url = %q", app.RedirectURL)
	}
	if len(app.RequiredScopes) != len(RequiredScopes) || len(app.EventKeys) != 1 {
		t.Errorf("scopes/events = %v %v", app.RequiredScopes, app.EventKeys)
	}
	if app.Status != domain.LarkAppStatusConnecting && app.Status != domain.LarkAppStatusActive {
		t.Errorf("status = %q", app.Status)
	}

	// The plaintext secret never appears in the response and is encrypted at rest.
	if strings.Contains(f.do(http.MethodGet, "/api/lark/apps", nil).Body.String(), "super-secret-value") {
		t.Fatal("list response leaked the app secret")
	}
	stored, err := f.store.Get(context.Background(), app.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.AppSecretEnc == "" || strings.Contains(stored.AppSecretEnc, "super-secret-value") {
		t.Fatal("app secret must be stored encrypted")
	}
	plain, err := f.box.Decrypt(stored.AppSecretEnc)
	if err != nil || plain != "super-secret-value" {
		t.Fatalf("decrypt stored secret = %q err=%v", plain, err)
	}

	// Create is audited.
	if len(f.audit.actions(audit.ActionLarkAppCreate)) != 1 {
		t.Errorf("create audits = %d", len(f.audit.actions(audit.ActionLarkAppCreate)))
	}
}

func TestServiceCreateValidates(t *testing.T) {
	f := newServiceFixture(t)
	cases := []struct {
		name   string
		body   map[string]any
		status int
	}{
		{"missing name", map[string]any{"app_id": "cli_1", "app_secret": "s"}, http.StatusBadRequest},
		{"missing app id", map[string]any{"name": "n", "app_secret": "s"}, http.StatusBadRequest},
		{"missing secret", map[string]any{"name": "n", "app_id": "cli_1"}, http.StatusBadRequest},
		{"bad mode", map[string]any{"name": "n", "app_id": "cli_1", "app_secret": "s", "mode": "polling"}, http.StatusBadRequest},
		{"bad brand", map[string]any{"name": "n", "app_id": "cli_1", "app_secret": "s", "brand": "wechat"}, http.StatusBadRequest},
		{"webhook without token", map[string]any{"name": "n", "app_id": "cli_1", "app_secret": "s", "mode": "webhook"}, http.StatusBadRequest},
		{"unknown default agent", map[string]any{"name": "n", "app_id": "cli_1", "app_secret": "s", "default_agent_id": "ag_missing"}, http.StatusBadRequest},
		{"unknown field", map[string]any{"name": "n", "app_id": "cli_1", "app_secret": "s", "bogus": 1}, http.StatusBadRequest},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := f.do(http.MethodPost, "/api/lark/apps", tc.body)
			if rec.Code != tc.status {
				t.Fatalf("status = %d, want %d body=%s", rec.Code, tc.status, rec.Body.String())
			}
			if code := testutil.ErrorCode(t, rec); code != 1001 {
				t.Errorf("envelope code = %d, want 1001", code)
			}
		})
	}

	// Duplicate app_id is a conflict.
	f.createApp(map[string]any{"name": "A", "app_id": "cli_dup", "app_secret": "s"})
	rec := f.do(http.MethodPost, "/api/lark/apps", map[string]any{"name": "B", "app_id": "cli_dup", "app_secret": "s"})
	if rec.Code != http.StatusConflict {
		t.Fatalf("duplicate status = %d body=%s", rec.Code, rec.Body.String())
	}
	if code := testutil.ErrorCode(t, rec); code != 1005 {
		t.Errorf("envelope code = %d, want 1005", code)
	}
}

func TestServiceSingleUseForLogin(t *testing.T) {
	f := newServiceFixture(t)
	first := f.createApp(map[string]any{"name": "first", "app_id": "cli_login_1", "app_secret": "s1", "use_for_login": true})
	second := f.createApp(map[string]any{"name": "second", "app_id": "cli_login_2", "app_secret": "s2", "use_for_login": true})

	storedFirst, err := f.store.Get(context.Background(), first.ID)
	if err != nil {
		t.Fatal(err)
	}
	if storedFirst.UseForLogin {
		t.Error("only one app may be used for login")
	}
	storedSecond, err := f.store.Get(context.Background(), second.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !storedSecond.UseForLogin {
		t.Error("the newest app must own use_for_login")
	}

	login, err := f.svc.LoginCredentials(context.Background())
	if err != nil {
		t.Fatalf("LoginCredentials: %v", err)
	}
	if login.AppID != "cli_login_2" || login.AppSecret != "s2" || !login.UseForLogin {
		t.Errorf("login credentials = %+v", login)
	}
	if login.Brand != "feishu" {
		t.Errorf("brand = %q", login.Brand)
	}
}

func TestServiceUpdateKeepsSecretsAndAudits(t *testing.T) {
	f := newServiceFixture(t)
	app := f.createApp(map[string]any{"name": "before", "app_id": "cli_upd", "app_secret": "old-secret"})

	rec := f.do(http.MethodPatch, "/api/lark/apps/"+app.ID, map[string]any{
		"name": "after", "agent_ids": []string{f.agent2.ID},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("patch status = %d body=%s", rec.Code, rec.Body.String())
	}
	updated := decodeData[AppDTO](t, rec)
	if updated.Name != "after" || updated.DefaultAgent != f.agent2.ID {
		t.Errorf("updated = %+v", updated)
	}
	stored, err := f.store.Get(context.Background(), app.ID)
	if err != nil {
		t.Fatal(err)
	}
	if plain, err := f.box.Decrypt(stored.AppSecretEnc); err != nil || plain != "old-secret" {
		t.Fatalf("secret changed on unrelated patch: %q err=%v", plain, err)
	}

	// A new secret replaces the old ciphertext.
	rec = f.do(http.MethodPatch, "/api/lark/apps/"+app.ID, map[string]any{"app_secret": "new-secret"})
	if rec.Code != http.StatusOK {
		t.Fatalf("patch secret status = %d body=%s", rec.Code, rec.Body.String())
	}
	stored, err = f.store.Get(context.Background(), app.ID)
	if err != nil {
		t.Fatal(err)
	}
	if plain, err := f.box.Decrypt(stored.AppSecretEnc); err != nil || plain != "new-secret" {
		t.Fatalf("new secret not stored: %q err=%v", plain, err)
	}

	// Clearing both the binding and the default agent is possible.
	rec = f.do(http.MethodPatch, "/api/lark/apps/"+app.ID, map[string]any{
		"agent_ids": []string{}, "default_agent_id": "",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("patch clear agent status = %d body=%s", rec.Code, rec.Body.String())
	}
	stored, err = f.store.Get(context.Background(), app.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.DefaultAgentID != "" {
		t.Errorf("default agent = %q, want empty", stored.DefaultAgentID)
	}

	if len(f.audit.actions(audit.ActionLarkAppUpdate)) != 3 {
		t.Errorf("update audits = %d", len(f.audit.actions(audit.ActionLarkAppUpdate)))
	}
}

// TestUpdateAppAcceptsFrontendBody is the regression test for the console's
// "edit Lark app and save" flow. LarkAppDialog always sends app_id and omits
// app_secret when the operator leaves the field empty, so the PATCH DTO must
// accept app_id and ignore it when it did not change.
func TestUpdateAppAcceptsFrontendBody(t *testing.T) {
	f := newServiceFixture(t)
	app := f.createApp(map[string]any{
		"name": "before", "app_id": "cli_front_keep", "app_secret": "old-secret", "use_for_login": true,
	})

	// Exact body built by LarkAppDialog.handleSubmit when editing: agent_ids
	// is always sent and app_secret is omitted because the dialog left it blank.
	body := map[string]any{
		"name":             "A2A Bot",
		"app_id":           "cli_front_keep",
		"mode":             "ws",
		"use_for_login":    true,
		"agent_ids":        []string{f.agent2.ID},
		"default_agent_id": f.agent2.ID,
	}
	rec := f.do(http.MethodPatch, "/api/lark/apps/"+app.ID, body)
	if rec.Code != http.StatusOK {
		t.Fatalf("patch status = %d body=%s", rec.Code, rec.Body.String())
	}
	updated := decodeData[AppDTO](t, rec)
	if updated.AppID != "cli_front_keep" || updated.Name != "A2A Bot" {
		t.Errorf("updated = %+v", updated)
	}
	if updated.DefaultAgent != f.agent2.ID || !updated.UseForLogin {
		t.Errorf("updated bindings = %+v", updated)
	}

	stored, err := f.store.Get(context.Background(), app.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.AppID != "cli_front_keep" {
		t.Errorf("app_id = %q, want unchanged", stored.AppID)
	}
	if plain, err := f.box.Decrypt(stored.AppSecretEnc); err != nil || plain != "old-secret" {
		t.Fatalf("secret changed on unchanged-app_id patch: %q err=%v", plain, err)
	}

	// An unchanged app_id is not reported as a change.
	audits := f.audit.actions(audit.ActionLarkAppUpdate)
	if len(audits) != 1 {
		t.Fatalf("update audits = %d", len(audits))
	}
	detail := decodeAuditDetail(t, audits[0])
	if _, ok := detail["app_id_changed"]; ok {
		t.Errorf("app_id_changed must be absent for an unchanged app_id: %v", detail)
	}
}

// TestUpdateAppRequiresSecretWhenAppIDChanges covers the product rule: a new
// app_id is only accepted together with a fresh app_secret.
func TestUpdateAppRequiresSecretWhenAppIDChanges(t *testing.T) {
	f := newServiceFixture(t)
	app := f.createApp(map[string]any{"name": "keep", "app_id": "cli_orig", "app_secret": "old-secret"})

	for _, tc := range []struct {
		name string
		body map[string]any
	}{
		{"missing secret", map[string]any{"app_id": "cli_changed"}},
		{"blank secret", map[string]any{"app_id": "cli_changed", "app_secret": "   "}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := f.do(http.MethodPatch, "/api/lark/apps/"+app.ID, tc.body)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400 body=%s", rec.Code, rec.Body.String())
			}
			env := testutil.ReadEnvelope(t, rec)
			if env.Message != "修改 App ID 时需同时填写新的 App Secret" {
				t.Errorf("message = %q", env.Message)
			}
		})
	}

	stored, err := f.store.Get(context.Background(), app.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.AppID != "cli_orig" {
		t.Errorf("app_id = %q, want unchanged after rejected patches", stored.AppID)
	}
	if plain, err := f.box.Decrypt(stored.AppSecretEnc); err != nil || plain != "old-secret" {
		t.Fatalf("secret changed after rejected patches: %q err=%v", plain, err)
	}
	if audits := f.audit.actions(audit.ActionLarkAppUpdate); len(audits) != 0 {
		t.Errorf("update audits = %d, want 0", len(audits))
	}
}

// TestUpdateAppChangesAppIDWithSecret verifies the new app_id lands in the
// row, the new secret replaces the old ciphertext and the audit trail records
// old/new ids without ever storing a secret.
func TestUpdateAppChangesAppIDWithSecret(t *testing.T) {
	f := newServiceFixture(t)
	app := f.createApp(map[string]any{"name": "migrate", "app_id": "cli_old", "app_secret": "old-secret"})
	connsBefore := f.ws.count()

	rec := f.do(http.MethodPatch, "/api/lark/apps/"+app.ID, map[string]any{
		"name": "migrate", "app_id": "cli_new", "app_secret": "new-secret",
		"mode": "ws", "use_for_login": false, "default_agent_id": "",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("patch status = %d body=%s", rec.Code, rec.Body.String())
	}
	updated := decodeData[AppDTO](t, rec)
	if updated.AppID != "cli_new" {
		t.Errorf("response app_id = %q", updated.AppID)
	}

	// The bot connection is restarted against the new credentials.
	if got := f.ws.count(); got != connsBefore+1 {
		t.Errorf("bot connections = %d, want %d (restarted)", got, connsBefore+1)
	}
	if last := f.ws.last(); last == nil || last.appID != "cli_new" {
		t.Errorf("restarted connection app id = %+v, want cli_new", last)
	}

	stored, err := f.store.Get(context.Background(), app.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.AppID != "cli_new" {
		t.Errorf("stored app_id = %q", stored.AppID)
	}
	if plain, err := f.box.Decrypt(stored.AppSecretEnc); err != nil || plain != "new-secret" {
		t.Fatalf("stored secret = %q err=%v", plain, err)
	}
	if _, err := f.store.GetByAppID(context.Background(), "cli_new"); err != nil {
		t.Errorf("GetByAppID(cli_new): %v", err)
	}

	audits := f.audit.actions(audit.ActionLarkAppUpdate)
	if len(audits) != 1 {
		t.Fatalf("update audits = %d", len(audits))
	}
	detail := decodeAuditDetail(t, audits[0])
	if detail["app_id_changed"] != true {
		t.Errorf("app_id_changed = %v, want true", detail["app_id_changed"])
	}
	if detail["old_app_id"] != "cli_old" || detail["new_app_id"] != "cli_new" {
		t.Errorf("audit old/new = %v/%v", detail["old_app_id"], detail["new_app_id"])
	}
	for _, secret := range []string{"old-secret", "new-secret"} {
		if strings.Contains(audits[0].DetailJSON, secret) {
			t.Fatalf("audit detail leaked %q: %s", secret, audits[0].DetailJSON)
		}
	}
}

// TestUpdateAppDuplicateAppIDConflicts maps a unique violation on the new
// app_id to 409 and leaves the stored row untouched.
func TestUpdateAppDuplicateAppIDConflicts(t *testing.T) {
	f := newServiceFixture(t)
	f.createApp(map[string]any{"name": "taken", "app_id": "cli_taken", "app_secret": "s"})
	app := f.createApp(map[string]any{"name": "mine", "app_id": "cli_mine", "app_secret": "s"})

	rec := f.do(http.MethodPatch, "/api/lark/apps/"+app.ID, map[string]any{
		"app_id": "cli_taken", "app_secret": "new-secret",
	})
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409 body=%s", rec.Code, rec.Body.String())
	}
	if code := testutil.ErrorCode(t, rec); code != 1005 {
		t.Errorf("envelope code = %d, want 1005", code)
	}
	env := testutil.ReadEnvelope(t, rec)
	if env.Message != "该 App ID 已存在" {
		t.Errorf("message = %q", env.Message)
	}
	stored, err := f.store.Get(context.Background(), app.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.AppID != "cli_mine" {
		t.Errorf("app_id = %q, want unchanged after conflict", stored.AppID)
	}
}

func decodeAuditDetail(t *testing.T, e audit.Event) map[string]any {
	t.Helper()
	out := map[string]any{}
	if e.DetailJSON == "" {
		return out
	}
	if err := json.Unmarshal([]byte(e.DetailJSON), &out); err != nil {
		t.Fatalf("decode audit detail %q: %v", e.DetailJSON, err)
	}
	return out
}

func TestServiceDeleteApp(t *testing.T) {
	f := newServiceFixture(t)
	app := f.createApp(map[string]any{"name": "gone", "app_id": "cli_del", "app_secret": "s"})
	rec := f.do(http.MethodDelete, "/api/lark/apps/"+app.ID, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete status = %d body=%s", rec.Code, rec.Body.String())
	}
	if _, err := f.store.Get(context.Background(), app.ID); !errors.Is(err, db.ErrLarkAppNotFound) {
		t.Fatalf("app still present: %v", err)
	}
	if len(f.audit.actions(audit.ActionLarkAppDelete)) != 1 {
		t.Errorf("delete audits = %d", len(f.audit.actions(audit.ActionLarkAppDelete)))
	}
	// Deleting an unknown app is a 404.
	rec = f.do(http.MethodDelete, "/api/lark/apps/la_missing", nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("missing app status = %d", rec.Code)
	}
	if code := testutil.ErrorCode(t, rec); code != 1004 {
		t.Errorf("envelope code = %d, want 1004", code)
	}
}

func TestServiceListMasksSecrets(t *testing.T) {
	f := newServiceFixture(t)
	f.createApp(map[string]any{"name": "A", "app_id": "cli_list_1", "app_secret": "secret-one"})
	f.createApp(map[string]any{"name": "B", "app_id": "cli_list_2", "app_secret": "secret-two"})

	rec := f.do(http.MethodGet, "/api/lark/apps", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list status = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, secret := range []string{"secret-one", "secret-two", "app_secret_enc", "verification_token_enc", "encrypt_key_enc"} {
		if strings.Contains(body, secret) {
			t.Fatalf("list response leaked %q: %s", secret, body)
		}
	}
	list := decodeData[appListDTO](t, rec)
	if list.Total != 2 || len(list.Items) != 2 {
		t.Fatalf("list = %+v", list)
	}
	for _, item := range list.Items {
		if !item.HasAppSecret {
			t.Errorf("app %s missing has_app_secret", item.AppID)
		}
	}
}

func TestServiceTestEndpoint(t *testing.T) {
	f := newServiceFixture(t)
	app := f.createApp(map[string]any{"name": "testable", "app_id": "cli_test_ep", "app_secret": "s"})

	rec := f.do(http.MethodPost, "/api/lark/apps/"+app.ID+"/test", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("test status = %d body=%s", rec.Code, rec.Body.String())
	}
	result := decodeData[map[string]any](t, rec)
	if result["bot_name"] != "A2A Test Bot" || result["bot_open_id"] != "ou_bot_test" {
		t.Errorf("test result = %+v", result)
	}
	if strings.Contains(rec.Body.String(), "t-fake") {
		t.Error("test response must not include the tenant access token")
	}
	stored, err := f.store.Get(context.Background(), app.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.BotOpenID != "ou_bot_test" || stored.BotName != "A2A Test Bot" {
		t.Errorf("bot info not persisted: %+v", stored)
	}
	if len(f.audit.actions(audit.ActionLarkAppTest)) != 1 {
		t.Errorf("test audits = %d", len(f.audit.actions(audit.ActionLarkAppTest)))
	}

	// A failing upstream call maps to 1006 and records a failure audit.
	f.server.mu.Lock()
	f.server.failBotInfo = true
	f.server.mu.Unlock()
	rec = f.do(http.MethodPost, "/api/lark/apps/"+app.ID+"/test", nil)
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("failing test status = %d body=%s", rec.Code, rec.Body.String())
	}
	if code := testutil.ErrorCode(t, rec); code != 1006 {
		t.Errorf("envelope code = %d, want 1006", code)
	}
	audits := f.audit.actions(audit.ActionLarkAppTest)
	if len(audits) != 2 || audits[1].Outcome != domain.AuditOutcomeFailure {
		t.Errorf("audits = %+v", audits)
	}
}

func TestServiceTestMessage(t *testing.T) {
	f := newServiceFixture(t)
	app := f.createApp(map[string]any{"name": "msg", "app_id": "cli_msg", "app_secret": "s"})

	rec := f.do(http.MethodPost, "/api/lark/apps/"+app.ID+"/test-message", map[string]any{"chat_id": "oc_test_chat"})
	if rec.Code != http.StatusOK {
		t.Fatalf("test-message status = %d body=%s", rec.Code, rec.Body.String())
	}
	sent := f.server.sent()
	if len(sent) != 1 {
		t.Fatalf("sent messages = %d", len(sent))
	}
	if sent[0].ReceiveID != "oc_test_chat" || sent[0].ReceiveIDType != "chat_id" || sent[0].MsgType != "interactive" {
		t.Errorf("sent = %+v", sent[0])
	}
	if !strings.Contains(sent[0].Content, "card_fake_1") {
		t.Errorf("content = %q", sent[0].Content)
	}
	if _, _, cards := f.server.counts(); cards != 1 {
		t.Errorf("card creates = %d, want 1", cards)
	}

	rec = f.do(http.MethodPost, "/api/lark/apps/"+app.ID+"/test-message", map[string]any{})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("missing chat_id status = %d", rec.Code)
	}
}

func TestServiceEnableDisableRestart(t *testing.T) {
	f := newServiceFixture(t)
	disabled := false
	app := f.createApp(map[string]any{
		"name": "control", "app_id": "cli_ctl", "app_secret": "s", "enabled": disabled,
	})
	if f.mgr.Running(app.ID) {
		t.Fatal("disabled app must not run")
	}
	if app.Status != domain.LarkAppStatusInactive {
		t.Errorf("status = %q, want inactive", app.Status)
	}

	rec := f.do(http.MethodPost, "/api/lark/apps/"+app.ID+"/enable", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("enable status = %d body=%s", rec.Code, rec.Body.String())
	}
	if !f.mgr.Running(app.ID) {
		t.Fatal("bot must run after enable")
	}
	if got := f.ws.count(); got != 1 {
		t.Errorf("connections = %d, want 1", got)
	}

	rec = f.do(http.MethodPost, "/api/lark/apps/"+app.ID+"/restart", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("restart status = %d body=%s", rec.Code, rec.Body.String())
	}
	if got := f.ws.count(); got != 2 {
		t.Errorf("connections after restart = %d, want 2", got)
	}

	rec = f.do(http.MethodPost, "/api/lark/apps/"+app.ID+"/disable", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("disable status = %d body=%s", rec.Code, rec.Body.String())
	}
	if f.mgr.Running(app.ID) {
		t.Fatal("bot must stop after disable")
	}
	if len(f.audit.actions(audit.ActionLarkAppEnable)) != 1 || len(f.audit.actions(audit.ActionLarkAppDisable)) != 1 {
		t.Errorf("control audits = %d/%d",
			len(f.audit.actions(audit.ActionLarkAppEnable)), len(f.audit.actions(audit.ActionLarkAppDisable)))
	}
}

// TestBoundAgentIDs covers the JSON binding helpers, including the legacy
// fallback for rows written before multi-agent bindings existed.
func TestBoundAgentIDs(t *testing.T) {
	cases := []struct {
		name string
		app  domain.LarkApp
		want []string
	}{
		{"json list", domain.LarkApp{AgentIDsJSON: `["ag_a","ag_b"]`, DefaultAgentID: "ag_b"}, []string{"ag_a", "ag_b"}},
		{"trims entries", domain.LarkApp{AgentIDsJSON: `[" ag_a ",""," ag_a "]`}, []string{"ag_a"}},
		{"empty json falls back to default", domain.LarkApp{AgentIDsJSON: "[]", DefaultAgentID: "ag_a"}, []string{"ag_a"}},
		{"blank json falls back to default", domain.LarkApp{AgentIDsJSON: "", DefaultAgentID: "ag_a"}, []string{"ag_a"}},
		{"malformed json falls back to default", domain.LarkApp{AgentIDsJSON: "not-json", DefaultAgentID: "ag_a"}, []string{"ag_a"}},
		{"nothing bound", domain.LarkApp{AgentIDsJSON: "[]"}, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := BoundAgentIDs(tc.app)
			if len(got) != len(tc.want) {
				t.Fatalf("BoundAgentIDs = %v, want %v", got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Fatalf("BoundAgentIDs = %v, want %v", got, tc.want)
				}
			}
		})
	}

	var app domain.LarkApp
	SetBoundAgentIDs(&app, []string{" ag_a ", "", "ag_b", "ag_a"})
	if app.AgentIDsJSON != `["ag_a","ag_b"]` {
		t.Errorf("SetBoundAgentIDs = %q", app.AgentIDsJSON)
	}
	SetBoundAgentIDs(&app, nil)
	if app.AgentIDsJSON != "[]" {
		t.Errorf("SetBoundAgentIDs(empty) = %q", app.AgentIDsJSON)
	}
}

func TestServiceCreateMultipleAgentBindings(t *testing.T) {
	f := newServiceFixture(t)

	app := f.createApp(map[string]any{
		"name": "multi", "app_id": "cli_multi", "app_secret": "s",
		"agent_ids": []string{f.agent1.ID, f.agent2.ID},
	})
	if len(app.AgentIDs) != 2 || app.AgentIDs[0] != f.agent1.ID || app.AgentIDs[1] != f.agent2.ID {
		t.Errorf("agent_ids = %v", app.AgentIDs)
	}
	if app.DefaultAgent != f.agent1.ID {
		t.Errorf("default_agent_id = %q, want the first bound agent", app.DefaultAgent)
	}
	if len(app.Agents) != 2 {
		t.Fatalf("agents = %+v", app.Agents)
	}
	if app.Agents[0].ID != f.agent1.ID || app.Agents[0].Name != f.agent1.Name || app.Agents[0].Missing {
		t.Errorf("agents[0] = %+v", app.Agents[0])
	}
	if app.Agents[1].ID != f.agent2.ID || app.Agents[1].Name != f.agent2.Name {
		t.Errorf("agents[1] = %+v", app.Agents[1])
	}
	if want := f.cfg.PublicBaseURL + "/api/lark/events/cli_multi"; app.WebhookURL != want {
		t.Errorf("webhook_url = %q, want %q", app.WebhookURL, want)
	}

	stored, err := f.store.Get(context.Background(), app.ID)
	if err != nil {
		t.Fatal(err)
	}
	if want := `["` + f.agent1.ID + `","` + f.agent2.ID + `"]`; stored.AgentIDsJSON != want {
		t.Errorf("stored agent_ids_json = %q, want %q", stored.AgentIDsJSON, want)
	}
	if stored.DefaultAgentID != f.agent1.ID {
		t.Errorf("stored default_agent_id = %q", stored.DefaultAgentID)
	}

	// Legacy create that only sends default_agent_id still binds that agent.
	legacy := f.createApp(map[string]any{
		"name": "legacy", "app_id": "cli_legacy", "app_secret": "s",
		"default_agent_id": f.agent2.ID,
	})
	if len(legacy.AgentIDs) != 1 || legacy.AgentIDs[0] != f.agent2.ID || legacy.DefaultAgent != f.agent2.ID {
		t.Errorf("legacy create agent_ids/default = %v/%q", legacy.AgentIDs, legacy.DefaultAgent)
	}

	// Trim and de-duplicate the submitted ids.
	deduped := f.createApp(map[string]any{
		"name": "dedup", "app_id": "cli_dedup", "app_secret": "s",
		"agent_ids": []string{"  " + f.agent1.ID + "  ", f.agent1.ID, "", f.agent2.ID},
	})
	if len(deduped.AgentIDs) != 2 || deduped.AgentIDs[0] != f.agent1.ID || deduped.AgentIDs[1] != f.agent2.ID {
		t.Errorf("deduped agent_ids = %v", deduped.AgentIDs)
	}
}

func TestServiceCreateValidatesAgentBindings(t *testing.T) {
	f := newServiceFixture(t)
	tooMany := make([]string, 0, 51)
	for i := 0; i < 51; i++ {
		tooMany = append(tooMany, fmt.Sprintf("ag_many_%02d", i))
	}
	cases := []struct {
		name    string
		body    map[string]any
		message string
	}{
		{
			"unknown agent",
			map[string]any{"name": "n", "app_id": "cli_bad_1", "app_secret": "s", "agent_ids": []string{"ag_missing"}},
			"agent_ids 包含不存在的 Agent",
		},
		{
			"default outside the set",
			map[string]any{"name": "n", "app_id": "cli_bad_2", "app_secret": "s",
				"agent_ids": []string{f.agent1.ID}, "default_agent_id": f.agent2.ID},
			"default_agent_id 必须包含在 agent_ids 中",
		},
		{
			"enabled without agents",
			map[string]any{"name": "n", "app_id": "cli_bad_3", "app_secret": "s",
				"agent_ids": []string{}, "enabled": true},
			"启用前请先绑定至少一个 Agent",
		},
		{
			"default without agents",
			map[string]any{"name": "n", "app_id": "cli_bad_4", "app_secret": "s",
				"agent_ids": []string{}, "default_agent_id": f.agent1.ID},
			"default_agent_id 必须包含在 agent_ids 中",
		},
		{
			"too many agents",
			map[string]any{"name": "n", "app_id": "cli_bad_5", "app_secret": "s", "agent_ids": tooMany},
			"agent_ids 最多绑定 50 个 Agent",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := f.do(http.MethodPost, "/api/lark/apps", tc.body)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400 body=%s", rec.Code, rec.Body.String())
			}
			env := testutil.ReadEnvelope(t, rec)
			if env.Message != tc.message {
				t.Errorf("message = %q, want %q", env.Message, tc.message)
			}
		})
	}

	// A disabled draft may exist without bindings.
	draft := f.createApp(map[string]any{
		"name": "draft", "app_id": "cli_draft_ok", "app_secret": "s",
		"agent_ids": []string{}, "enabled": false,
	})
	if len(draft.AgentIDs) != 0 || draft.DefaultAgent != "" {
		t.Errorf("draft bindings = %v/%q", draft.AgentIDs, draft.DefaultAgent)
	}
	if draft.Enabled {
		t.Error("draft must stay disabled")
	}
}

func TestServiceUpdateAgentBindings(t *testing.T) {
	f := newServiceFixture(t)
	app := f.createApp(map[string]any{
		"name": "edit", "app_id": "cli_bind", "app_secret": "s",
		"agent_ids": []string{f.agent1.ID},
	})
	if app.DefaultAgent != f.agent1.ID {
		t.Fatalf("default = %q", app.DefaultAgent)
	}

	// Add a second agent; the existing default stays because it is still bound.
	rec := f.do(http.MethodPatch, "/api/lark/apps/"+app.ID, map[string]any{
		"agent_ids": []string{f.agent1.ID, f.agent2.ID},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("add agent status = %d body=%s", rec.Code, rec.Body.String())
	}
	updated := decodeData[AppDTO](t, rec)
	if len(updated.AgentIDs) != 2 || updated.DefaultAgent != f.agent1.ID {
		t.Errorf("after add agent_ids/default = %v/%q", updated.AgentIDs, updated.DefaultAgent)
	}

	// An explicit default that is still bound is honored without resending ids.
	rec = f.do(http.MethodPatch, "/api/lark/apps/"+app.ID, map[string]any{"default_agent_id": f.agent2.ID})
	if rec.Code != http.StatusOK {
		t.Fatalf("switch default status = %d body=%s", rec.Code, rec.Body.String())
	}
	updated = decodeData[AppDTO](t, rec)
	if len(updated.AgentIDs) != 2 || updated.DefaultAgent != f.agent2.ID {
		t.Errorf("after switch agent_ids/default = %v/%q", updated.AgentIDs, updated.DefaultAgent)
	}

	// Dropping the default agent with no explicit default promotes the first.
	rec = f.do(http.MethodPatch, "/api/lark/apps/"+app.ID, map[string]any{
		"agent_ids": []string{f.agent2.ID},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("drop default status = %d body=%s", rec.Code, rec.Body.String())
	}
	updated = decodeData[AppDTO](t, rec)
	if len(updated.AgentIDs) != 1 || updated.DefaultAgent != f.agent2.ID {
		t.Errorf("after drop agent_ids/default = %v/%q", updated.AgentIDs, updated.DefaultAgent)
	}

	// A default that is not bound is rejected.
	rec = f.do(http.MethodPatch, "/api/lark/apps/"+app.ID, map[string]any{"default_agent_id": f.agent1.ID})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("stale default status = %d body=%s", rec.Code, rec.Body.String())
	}
	if env := testutil.ReadEnvelope(t, rec); env.Message != "default_agent_id 必须包含在 agent_ids 中" {
		t.Errorf("message = %q", env.Message)
	}

	// Clearing every binding clears the default and parks the app in error.
	rec = f.do(http.MethodPatch, "/api/lark/apps/"+app.ID, map[string]any{"agent_ids": []string{}})
	if rec.Code != http.StatusOK {
		t.Fatalf("clear bindings status = %d body=%s", rec.Code, rec.Body.String())
	}
	cleared := decodeData[AppDTO](t, rec)
	if len(cleared.AgentIDs) != 0 || cleared.DefaultAgent != "" {
		t.Errorf("cleared agent_ids/default = %v/%q", cleared.AgentIDs, cleared.DefaultAgent)
	}
	if cleared.Status != domain.LarkAppStatusError || cleared.StatusDetail != "未绑定 Agent，机器人不会启动" {
		t.Errorf("cleared status = %q/%q", cleared.Status, cleared.StatusDetail)
	}
	stored, err := f.store.Get(context.Background(), app.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.AgentIDsJSON != "[]" || stored.DefaultAgentID != "" {
		t.Errorf("stored agent_ids_json/default = %q/%q", stored.AgentIDsJSON, stored.DefaultAgentID)
	}

	// Re-enabling an unbound app is rejected even on PATCH.
	rec = f.do(http.MethodPatch, "/api/lark/apps/"+app.ID, map[string]any{"enabled": true})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("enable unbound status = %d body=%s", rec.Code, rec.Body.String())
	}
	if env := testutil.ReadEnvelope(t, rec); env.Message != "启用前请先绑定至少一个 Agent" {
		t.Errorf("message = %q", env.Message)
	}

	// Binding again with enabled:true restarts the bot.
	rec = f.do(http.MethodPatch, "/api/lark/apps/"+app.ID, map[string]any{
		"agent_ids": []string{f.agent1.ID}, "enabled": true,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("rebind status = %d body=%s", rec.Code, rec.Body.String())
	}
	rebound := decodeData[AppDTO](t, rec)
	if !rebound.Enabled || rebound.DefaultAgent != f.agent1.ID {
		t.Errorf("rebound = %+v", rebound)
	}
	if !f.mgr.Running(app.ID) {
		t.Error("bot must run after rebinding and enabling")
	}
}

// TestUpdateAppClearBindingsWithoutDefault reproduces the console flow of
// removing every bound agent: the dialog sends agent_ids: [] and omits
// default_agent_id, so the server must clear the stored default as well.
// Otherwise BoundAgentIDs would resurrect the freshly cleared binding through
// its legacy default_agent_id fallback.
func TestUpdateAppClearBindingsWithoutDefault(t *testing.T) {
	f := newServiceFixture(t)
	app := f.createApp(map[string]any{
		"name": "clearme", "app_id": "cli_clear_me", "app_secret": "s",
		"agent_ids": []string{f.agent1.ID},
	})
	if app.DefaultAgent != f.agent1.ID {
		t.Fatalf("default before clear = %q", app.DefaultAgent)
	}

	rec := f.do(http.MethodPatch, "/api/lark/apps/"+app.ID, map[string]any{"agent_ids": []string{}})
	if rec.Code != http.StatusOK {
		t.Fatalf("clear status = %d body=%s", rec.Code, rec.Body.String())
	}
	cleared := decodeData[AppDTO](t, rec)
	if len(cleared.AgentIDs) != 0 || len(cleared.Agents) != 0 || cleared.DefaultAgent != "" {
		t.Errorf("cleared dto agent_ids/agents/default = %v/%v/%q",
			cleared.AgentIDs, cleared.Agents, cleared.DefaultAgent)
	}

	stored, err := f.store.Get(context.Background(), app.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.DefaultAgentID != "" {
		t.Errorf("stored default_agent_id = %q, want empty", stored.DefaultAgentID)
	}
	if stored.AgentIDsJSON != "[]" {
		t.Errorf("stored agent_ids_json = %q, want []", stored.AgentIDsJSON)
	}
	if got := BoundAgentIDs(stored); len(got) != 0 {
		t.Errorf("BoundAgentIDs after clear = %v, want empty", got)
	}

	items := f.listApps()
	listed := findApp(items, app.ID)
	if listed == nil {
		t.Fatal("cleared app missing from list")
	}
	if len(listed.AgentIDs) != 0 || len(listed.Agents) != 0 {
		t.Errorf("listed agent_ids/agents = %v/%v", listed.AgentIDs, listed.Agents)
	}
	if listed.Status != domain.LarkAppStatusError || listed.StatusDetail != "未绑定 Agent，机器人不会启动" {
		t.Errorf("listed status = %q/%q", listed.Status, listed.StatusDetail)
	}
	if f.mgr.Running(app.ID) {
		t.Error("bot must stop once its bindings are cleared")
	}
}

func TestServiceEnableRequiresBoundAgent(t *testing.T) {
	f := newServiceFixture(t)
	app := f.createApp(map[string]any{
		"name": "draft", "app_id": "cli_enable_draft", "app_secret": "s",
		"agent_ids": []string{}, "enabled": false,
	})

	rec := f.do(http.MethodPost, "/api/lark/apps/"+app.ID+"/enable", nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("enable status = %d, want 400 body=%s", rec.Code, rec.Body.String())
	}
	if env := testutil.ReadEnvelope(t, rec); env.Message != "启用前请先绑定至少一个 Agent" {
		t.Errorf("message = %q", env.Message)
	}
	if f.mgr.Running(app.ID) {
		t.Error("unbound app must not run")
	}

	rec = f.do(http.MethodPatch, "/api/lark/apps/"+app.ID, map[string]any{"agent_ids": []string{f.agent1.ID}})
	if rec.Code != http.StatusOK {
		t.Fatalf("bind status = %d body=%s", rec.Code, rec.Body.String())
	}
	rec = f.do(http.MethodPost, "/api/lark/apps/"+app.ID+"/enable", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("enable after bind status = %d body=%s", rec.Code, rec.Body.String())
	}
	if !f.mgr.Running(app.ID) {
		t.Error("bound app must run after enable")
	}
}

func TestServiceStatusReportsBindingProblems(t *testing.T) {
	f := newServiceFixture(t)

	draft := f.createApp(map[string]any{
		"name": "unbound", "app_id": "cli_unbound", "app_secret": "s",
		"agent_ids": []string{}, "enabled": false,
	})
	bound := f.createApp(map[string]any{
		"name": "bound", "app_id": "cli_bound", "app_secret": "s",
		"agent_ids": []string{f.agent1.ID},
	})

	items := f.listApps()
	unbound := findApp(items, draft.ID)
	if unbound == nil {
		t.Fatal("draft app missing from list")
	}
	if unbound.Status != domain.LarkAppStatusError || unbound.StatusDetail != "未绑定 Agent，机器人不会启动" {
		t.Errorf("unbound status = %q/%q", unbound.Status, unbound.StatusDetail)
	}

	f.removeAgent(f.agent1.ID)
	items = f.listApps()
	stale := findApp(items, bound.ID)
	if stale == nil {
		t.Fatal("bound app missing from list")
	}
	if stale.Status != domain.LarkAppStatusError || stale.StatusDetail != "绑定的 Agent 已不存在，请重新绑定 Agent" {
		t.Errorf("stale status = %q/%q", stale.Status, stale.StatusDetail)
	}
	if len(stale.Agents) != 1 || !stale.Agents[0].Missing {
		t.Errorf("stale agents = %+v", stale.Agents)
	}
}

func TestServiceRequiresAdmin(t *testing.T) {
	f := newServiceFixture(t)
	rec := f.doAs(f.member, http.MethodGet, "/api/lark/apps", nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("member list status = %d body=%s", rec.Code, rec.Body.String())
	}
	if code := testutil.ErrorCode(t, rec); code != 1003 {
		t.Errorf("envelope code = %d, want 1003", code)
	}
	rec = f.doAs(f.member, http.MethodPost, "/api/lark/apps", map[string]any{"name": "x", "app_id": "cli_x", "app_secret": "s"})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("member create status = %d", rec.Code)
	}
}

func TestServiceWebhookKeyErrors(t *testing.T) {
	f := newServiceFixture(t)
	rec := testutil.DoJSON(t, f.mux, http.MethodPost, "/api/lark/events/unknown-app", map[string]any{}, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown app status = %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestServiceWithoutManager(t *testing.T) {
	sqlDB := testutil.NewDB(t)
	cfg := testutil.NewConfig(t)
	box := testBox(t)
	svc, err := NewService(ServiceOptions{
		Config: cfg, Store: db.NewLarkAppRepo(sqlDB), Box: box,
		Users: &fakeUsers{}, Agents: &fakeAgents{}, Runner: &fakeRunner{},
		Logger: testLogger(),
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	if err := svc.Start(context.Background()); err != nil {
		t.Fatalf("Start without a manager must be a no-op: %v", err)
	}
	if err := svc.Close(context.Background()); err != nil {
		t.Fatalf("Close without a manager must be a no-op: %v", err)
	}
	mux := http.NewServeMux()
	svc.Register(mux)
	rec := testutil.DoJSON(t, mux, http.MethodPost, "/api/lark/events/x", map[string]any{}, nil)
	if rec.Code == 0 {
		t.Fatal("webhook must respond without a manager")
	}
}

func TestNewServiceRequiresConfigAndBox(t *testing.T) {
	if _, err := NewService(ServiceOptions{}); err == nil {
		t.Fatal("missing config must fail")
	}
	if _, err := NewService(ServiceOptions{Config: testutil.NewConfig(t)}); err == nil {
		t.Fatal("missing store/box must fail")
	}
	sqlDB := testutil.NewDB(t)
	if _, err := NewService(ServiceOptions{Config: testutil.NewConfig(t), Store: db.NewLarkAppRepo(sqlDB)}); err == nil {
		t.Fatal("missing box must fail")
	}
}

func TestHTTPEnvelopeShape(t *testing.T) {
	f := newServiceFixture(t)
	rec := f.do(http.MethodGet, "/api/lark/apps", nil)
	var env httpx.Envelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	if env.Code != 0 {
		t.Errorf("code = %d", env.Code)
	}
}
