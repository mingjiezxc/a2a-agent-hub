package agents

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

	"github.com/mingjiezxc/a2a-agent-hub/internal/a2a"
	"github.com/mingjiezxc/a2a-agent-hub/internal/apperr"
	"github.com/mingjiezxc/a2a-agent-hub/internal/audit"
	"github.com/mingjiezxc/a2a-agent-hub/internal/db"
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
	"github.com/mingjiezxc/a2a-agent-hub/internal/secrets"
	"github.com/mingjiezxc/a2a-agent-hub/internal/testutil"
)

type testEnv struct {
	svc      *Service
	box      *secrets.Box
	db       *sql.DB
	admin    domain.User
	member   domain.User
	recorder *recordingAudit
	mux      *http.ServeMux
}

type recordingAudit struct {
	events []audit.Event
}

func (r *recordingAudit) Record(_ context.Context, e audit.Event) error {
	r.events = append(r.events, e)
	return nil
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	sqlDB := testutil.NewDB(t)
	cfg := testutil.NewConfig(t)
	box, err := secrets.New(cfg.EncryptionKey)
	if err != nil {
		t.Fatalf("box: %v", err)
	}
	recorder := &recordingAudit{}
	svc := NewService(Deps{
		DB:     sqlDB,
		Box:    box,
		A2A:    a2a.NewFactory(a2a.Config{AllowPrivate: true, CardTimeout: 5 * time.Second, TurnTimeout: 10 * time.Second}),
		Audit:  recorder,
		Config: cfg,
	})
	mux := http.NewServeMux()
	svc.Register(mux)
	return &testEnv{
		svc:      svc,
		box:      box,
		db:       sqlDB,
		admin:    testutil.SeedUser(t, sqlDB, domain.RoleAdmin),
		member:   testutil.SeedUser(t, sqlDB, domain.RoleMember),
		recorder: recorder,
		mux:      mux,
	}
}

func (e *testEnv) actor(u domain.User) Actor {
	return Actor{User: u, ActorType: "user", IP: "127.0.0.1", UserAgent: "test", TraceID: "trace-1"}
}

// fakeCardServer serves a v1.0 agent card.
func fakeCardServer(t *testing.T, name string) *httptest.Server {
	t.Helper()
	card := `{
	  "name": "` + name + `",
	  "description": "card description",
	  "version": "1.0.0",
	  "supportedInterfaces": [{"url": "%s/a2a", "protocolBinding": "JSONRPC", "protocolVersion": "1.0"}],
	  "capabilities": {"streaming": true},
	  "defaultInputModes": ["text/plain"],
	  "defaultOutputModes": ["text/plain"],
	  "skills": [{"id": "web", "name": "Web search", "description": "search the web", "tags": ["web"]}]
	}`
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != a2a.WellKnownCardPath {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, card, srv.URL)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestCreateResolvesCard(t *testing.T) {
	env := newTestEnv(t)
	cardSrv := fakeCardServer(t, "Research Agent")

	agent, err := env.svc.Create(context.Background(), env.actor(env.admin), CreateInput{URL: cardSrv.URL})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if agent.Name != "Research Agent" {
		t.Fatalf("name = %q", agent.Name)
	}
	if agent.Status != domain.AgentStatusOnline {
		t.Fatalf("status = %q (%s)", agent.Status, agent.StatusDetail)
	}
	if agent.ProtocolVersion != "1.0" || agent.Transport != "JSONRPC" {
		t.Fatalf("protocol/transport = %q/%q", agent.ProtocolVersion, agent.Transport)
	}
	if agent.CardJSON == "" || agent.CardURL != cardSrv.URL+a2a.WellKnownCardPath {
		t.Fatalf("card not stored: url=%q json=%q", agent.CardURL, agent.CardJSON)
	}
	if agent.LastCheckedAt == nil {
		t.Fatal("last_checked_at not set")
	}
	dto := env.svc.ToDTO(context.Background(), *agent, true)
	if len(dto.Skills) != 1 || dto.Skills[0].ID != "web" {
		t.Fatalf("skills = %+v", dto.Skills)
	}
	if !dto.Capabilities.Streaming {
		t.Fatal("capabilities not parsed")
	}
	if len(dto.Interfaces) != 1 || dto.Interfaces[0].Transport != "JSONRPC" {
		t.Fatalf("interfaces = %+v", dto.Interfaces)
	}
	if _, ok := dto.Card["supportedInterfaces"]; !ok {
		t.Fatalf("raw card missing: %+v", dto.Card)
	}
	// Audit entry recorded, secret never present.
	if len(env.recorder.events) == 0 || env.recorder.events[0].Action != audit.ActionAgentCreate {
		t.Fatalf("audit events = %+v", env.recorder.events)
	}
}

func TestCreateStoresErrorOnCardFailure(t *testing.T) {
	env := newTestEnv(t)
	badSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "nope", http.StatusInternalServerError)
	}))
	defer badSrv.Close()

	agent, err := env.svc.Create(context.Background(), env.actor(env.admin), CreateInput{URL: badSrv.URL})
	if err != nil {
		t.Fatalf("create should succeed even when the card fails: %v", err)
	}
	if agent.Status != domain.AgentStatusError {
		t.Fatalf("status = %q", agent.Status)
	}
	if agent.StatusDetail == "" {
		t.Fatal("status_detail should record the failure")
	}
	if agent.Name == "" {
		t.Fatal("name should fall back to the host")
	}
}

func TestCreateRejectsMetadataURL(t *testing.T) {
	env := newTestEnv(t)
	_, err := env.svc.Create(context.Background(), env.actor(env.admin), CreateInput{URL: "http://169.254.169.254/latest/meta-data/"})
	if err == nil {
		t.Fatal("expected the metadata URL to be rejected")
	}
	var ae *apperr.Error
	if !errors.As(err, &ae) || ae.Code != apperr.CodeInvalidRequest {
		t.Fatalf("error = %v", err)
	}
}

func TestCreateDuplicateURLConflict(t *testing.T) {
	env := newTestEnv(t)
	cardSrv := fakeCardServer(t, "Dup Agent")
	in := CreateInput{URL: cardSrv.URL}
	if _, err := env.svc.Create(context.Background(), env.actor(env.admin), in); err != nil {
		t.Fatalf("create: %v", err)
	}
	_, err := env.svc.Create(context.Background(), env.actor(env.admin), in)
	if err == nil {
		t.Fatal("expected a conflict")
	}
	var ae *apperr.Error
	if !errors.As(err, &ae) || ae.Code != apperr.CodeConflict {
		t.Fatalf("error = %v", err)
	}
}

func TestAuthSecretIsEncryptedAndNeverExposed(t *testing.T) {
	env := newTestEnv(t)
	cardSrv := fakeCardServer(t, "Auth Agent")
	agent, err := env.svc.Create(context.Background(), env.actor(env.admin), CreateInput{
		URL:  cardSrv.URL,
		Auth: &AuthInput{Type: "bearer", Token: "super-secret"},
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if agent.AuthSecretEnc == "" || agent.AuthSecretEnc == "super-secret" {
		t.Fatalf("secret not encrypted: %q", agent.AuthSecretEnc)
	}
	if agent.AuthType != domain.AuthTypeBearer {
		t.Fatalf("auth type = %q", agent.AuthType)
	}
	plain, err := env.svc.Auth(context.Background(), agent)
	if err != nil {
		t.Fatalf("auth: %v", err)
	}
	if plain.Token != "super-secret" || plain.Type != "bearer" {
		t.Fatalf("decrypted auth = %+v", plain)
	}
	// The DTO must expose only has_auth.
	rec := doJSON(t, env.mux, env.admin, http.MethodGet, "/api/agents/"+agent.ID, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get status = %d", rec.Code)
	}
	dto := decodeDTO(t, rec)
	if dto.AuthType != "bearer" || !dto.HasAuth {
		t.Fatalf("dto auth = %+v", dto)
	}
	if containsSecret(rec.Body.Bytes()) {
		t.Fatalf("response leaked the secret: %s", rec.Body.String())
	}
}

func containsSecret(body []byte) bool {
	return strings.Contains(string(body), "super-secret")
}

func TestUpdateKeepsSecretWhenTokenOmitted(t *testing.T) {
	env := newTestEnv(t)
	cardSrv := fakeCardServer(t, "Keep Secret")
	agent, err := env.svc.Create(context.Background(), env.actor(env.admin), CreateInput{
		URL:  cardSrv.URL,
		Auth: &AuthInput{Type: "bearer", Token: "keep-me"},
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	newName := "Renamed Agent"
	updated, err := env.svc.Update(context.Background(), env.actor(env.admin), agent.ID, UpdateInput{
		Name: &newName,
		Auth: &AuthInput{Type: "bearer"},
	})
	if err != nil {
		t.Fatalf("update: %v", err)
	}
	if updated.Name != newName {
		t.Fatalf("name = %q", updated.Name)
	}
	plain, err := env.svc.Auth(context.Background(), updated)
	if err != nil || plain.Token != "keep-me" {
		t.Fatalf("secret should be preserved: %+v %v", plain, err)
	}
}

func TestUpdateAuthToNoneClearsSecret(t *testing.T) {
	env := newTestEnv(t)
	cardSrv := fakeCardServer(t, "Clear Secret")
	agent, err := env.svc.Create(context.Background(), env.actor(env.admin), CreateInput{
		URL:  cardSrv.URL,
		Auth: &AuthInput{Type: "header", HeaderName: "X-Api-Key", Token: "abc"},
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	updated, err := env.svc.Update(context.Background(), env.actor(env.admin), agent.ID, UpdateInput{
		Auth: &AuthInput{Type: "none"},
	})
	if err != nil {
		t.Fatalf("update: %v", err)
	}
	if updated.AuthSecretEnc != "" || updated.AuthHeaderName != "" || updated.AuthType != "none" {
		t.Fatalf("auth not cleared: %+v", updated)
	}
}

func TestRefreshUpdatesCardAndStatus(t *testing.T) {
	env := newTestEnv(t)
	cardSrv := fakeCardServer(t, "Refresh Agent")
	agent, err := env.svc.Create(context.Background(), env.actor(env.admin), CreateInput{URL: cardSrv.URL})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	refreshed, err := env.svc.Refresh(context.Background(), env.actor(env.admin), agent.ID)
	if err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if refreshed.Status != domain.AgentStatusOnline {
		t.Fatalf("status = %q", refreshed.Status)
	}
	found := false
	for _, e := range env.recorder.events {
		if e.Action == audit.ActionAgentRefresh {
			found = true
		}
	}
	if !found {
		t.Fatal("refresh audit missing")
	}
}

func TestDeleteBlocksOnConversationsUnlessCascade(t *testing.T) {
	env := newTestEnv(t)
	cardSrv := fakeCardServer(t, "Delete Agent")
	agent, err := env.svc.Create(context.Background(), env.actor(env.admin), CreateInput{URL: cardSrv.URL})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	now := domain.Now()
	if _, err := env.db.ExecContext(context.Background(), `INSERT INTO conversations
		(id, user_id, agent_id, title, source, created_at, updated_at) VALUES (?,?,?,?,?,?,?)`,
		"cv_1", env.member.ID, agent.ID, "t", "web", domain.MS(now), domain.MS(now)); err != nil {
		t.Fatalf("seed conversation: %v", err)
	}
	err = env.svc.Delete(context.Background(), env.actor(env.admin), agent.ID, false)
	var ae *apperr.Error
	if !errors.As(err, &ae) || ae.Code != apperr.CodeConflict {
		t.Fatalf("error = %v", err)
	}
	if err := env.svc.Delete(context.Background(), env.actor(env.admin), agent.ID, true); err != nil {
		t.Fatalf("cascade delete: %v", err)
	}
	if _, err := env.svc.Get(context.Background(), agent.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("agent should be gone: %v", err)
	}
}

func TestDefaultAgentPrefersOnline(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()
	if _, err := env.svc.DefaultAgent(ctx); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound on empty table, got %v", err)
	}
	seedAgentWithStatus(t, env.db, "ag_offline", "Offline", domain.AgentStatusError)
	seedAgentWithStatus(t, env.db, "ag_online", "Online", domain.AgentStatusOnline)
	agent, err := env.svc.DefaultAgent(ctx)
	if err != nil {
		t.Fatalf("default agent: %v", err)
	}
	if agent.ID != "ag_online" {
		t.Fatalf("default agent = %q", agent.ID)
	}
	byName, err := env.svc.GetByName(ctx, "ONLINE")
	if err != nil || byName.ID != "ag_online" {
		t.Fatalf("get by name = %+v, %v", byName, err)
	}
}

func TestHandlerAuthz(t *testing.T) {
	env := newTestEnv(t)
	// Members may read but not mutate.
	rec := doJSON(t, env.mux, env.member, http.MethodGet, "/api/agents", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("member list status = %d", rec.Code)
	}
	rec = doJSON(t, env.mux, env.member, http.MethodPost, "/api/agents", map[string]any{"url": "http://127.0.0.1:1"})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("member create status = %d", rec.Code)
	}
	// Anonymous is rejected.
	rec = testutil.DoJSON(t, env.mux, http.MethodGet, "/api/agents", nil, nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous status = %d", rec.Code)
	}
}

func TestHandlerCRUD(t *testing.T) {
	env := newTestEnv(t)
	cardSrv := fakeCardServer(t, "HTTP Agent")

	rec := doJSON(t, env.mux, env.admin, http.MethodPost, "/api/agents", map[string]any{"url": cardSrv.URL})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create status = %d body=%s", rec.Code, rec.Body.String())
	}
	created := decodeDTO(t, rec)
	if created.Name != "HTTP Agent" {
		t.Fatalf("name = %q", created.Name)
	}

	rec = doJSON(t, env.mux, env.admin, http.MethodGet, "/api/agents/"+created.ID, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get status = %d", rec.Code)
	}
	if got := decodeDTO(t, rec); got.Card == nil {
		t.Fatal("detail response must include the raw card")
	}

	rec = doJSON(t, env.mux, env.admin, http.MethodGet, "/api/agents", nil)
	var list []AgentDTO
	decodeEnvelopeData(t, rec, &list)
	if len(list) != 1 || list[0].ID != created.ID {
		t.Fatalf("list = %+v", list)
	}
	if list[0].Card != nil {
		t.Fatal("list must not inline raw cards")
	}

	rec = doJSON(t, env.mux, env.admin, http.MethodPatch, "/api/agents/"+created.ID, map[string]any{"description": "updated"})
	if rec.Code != http.StatusOK {
		t.Fatalf("patch status = %d body=%s", rec.Code, rec.Body.String())
	}
	if got := decodeDTO(t, rec); got.Description != "updated" {
		t.Fatalf("description = %q", got.Description)
	}

	rec = doJSON(t, env.mux, env.admin, http.MethodPost, "/api/agents/"+created.ID+"/refresh", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("refresh status = %d", rec.Code)
	}

	rec = doJSON(t, env.mux, env.admin, http.MethodDelete, "/api/agents/"+created.ID, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete status = %d body=%s", rec.Code, rec.Body.String())
	}

	rec = doJSON(t, env.mux, env.admin, http.MethodGet, "/api/agents/"+created.ID, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("get after delete = %d", rec.Code)
	}
}

func TestHandlerValidation(t *testing.T) {
	env := newTestEnv(t)
	rec := doJSON(t, env.mux, env.admin, http.MethodPost, "/api/agents", map[string]any{"url": ""})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("empty url status = %d", rec.Code)
	}
	rec = doJSON(t, env.mux, env.admin, http.MethodPost, "/api/agents", map[string]any{
		"url": "http://127.0.0.1:9", "auth": map[string]any{"type": "bogus"},
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad auth type status = %d body=%s", rec.Code, rec.Body.String())
	}
	rec = doJSON(t, env.mux, env.admin, http.MethodPost, "/api/agents", map[string]any{
		"url": "http://169.254.169.254/",
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("metadata url status = %d", rec.Code)
	}
}

func seedAgentWithStatus(t *testing.T, db *sql.DB, id, name, status string) {
	t.Helper()
	now := domain.Now()
	_, err := db.ExecContext(context.Background(), `INSERT INTO agents
		(id, name, description, url, status, auth_type, created_at, updated_at)
		VALUES (?,?,?,?,?,?,?,?)`,
		id, name, "", "https://"+id+".example.com", status, "none", domain.MS(now), domain.MS(now))
	if err != nil {
		t.Fatalf("seed agent: %v", err)
	}
}

func doJSON(t *testing.T, mux *http.ServeMux, user domain.User, method, target string, body any) *httptest.ResponseRecorder {
	t.Helper()
	h := testutil.WithPrincipal(mux, testutil.Principal(user))
	return testutil.DoJSON(t, h, method, target, body, nil)
}

func decodeEnvelopeData(t *testing.T, rec *httptest.ResponseRecorder, dst any) {
	t.Helper()
	env := testutil.ReadEnvelope(t, rec)
	raw, err := json.Marshal(env.Data)
	if err != nil {
		t.Fatalf("marshal envelope data: %v", err)
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		t.Fatalf("decode envelope data: %v body=%s", err, rec.Body.String())
	}
}

func decodeDTO(t *testing.T, rec *httptest.ResponseRecorder) AgentDTO {
	t.Helper()
	var dto AgentDTO
	decodeEnvelopeData(t, rec, &dto)
	return dto
}

func TestCreateLegacyCardAgent(t *testing.T) {
	env := newTestEnv(t)
	legacy := `{
	  "protocolVersion": "0.3",
	  "name": "Legacy Agent",
	  "description": "old protocol",
	  "url": "%s/a2a",
	  "preferredTransport": "JSONRPC",
	  "version": "0.3.0",
	  "capabilities": {"streaming": true},
	  "defaultInputModes": ["text/plain"],
	  "defaultOutputModes": ["text/plain"],
	  "skills": [{"id": "echo", "name": "Echo", "description": "echo", "tags": ["echo"]}]
	}`
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != a2a.WellKnownCardPath {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, legacy, srv.URL)
	}))
	defer srv.Close()

	agent, err := env.svc.Create(context.Background(), env.actor(env.admin), CreateInput{URL: srv.URL})
	if err != nil {
		t.Fatalf("create legacy agent: %v", err)
	}
	if agent.ProtocolVersion != "0.3" {
		t.Fatalf("protocol = %q", agent.ProtocolVersion)
	}
	if agent.Transport != "JSONRPC" {
		t.Fatalf("transport = %q", agent.Transport)
	}
	dto := env.svc.ToDTO(context.Background(), *agent, true)
	if len(dto.Interfaces) != 1 {
		t.Fatalf("interfaces = %+v", dto.Interfaces)
	}
	if dto.Interfaces[0].URL != srv.URL+"/a2a" || dto.Interfaces[0].ProtocolVersion != "0.3" {
		t.Fatalf("interface = %+v", dto.Interfaces[0])
	}
	if len(dto.Skills) != 1 || dto.Skills[0].ID != "echo" {
		t.Fatalf("skills = %+v", dto.Skills)
	}
}

// accessFixtures prepares the users and agents used by the ACL tests.
type accessFixtures struct {
	env           *testEnv
	member        domain.User
	bob           domain.User
	disabled      domain.User
	disabledAdmin domain.User
}

func newAccessFixtures(t *testing.T) *accessFixtures {
	t.Helper()
	env := newTestEnv(t)
	f := &accessFixtures{
		env:           env,
		member:        env.member,
		bob:           testutil.SeedUser(t, env.db, domain.RoleMember),
		disabled:      testutil.SeedUser(t, env.db, domain.RoleMember),
		disabledAdmin: testutil.SeedUser(t, env.db, domain.RoleAdmin),
	}
	for _, u := range []domain.User{f.disabled, f.disabledAdmin} {
		if _, err := env.db.ExecContext(context.Background(),
			`UPDATE users SET status = 'disabled' WHERE id = ?`, u.ID); err != nil {
			t.Fatalf("disable user: %v", err)
		}
	}
	return f
}

func (f *accessFixtures) seedAgent(t *testing.T, id string) {
	t.Helper()
	seedAgentWithStatus(t, f.env.db, id, id, domain.AgentStatusOnline)
}

// grant seeds an ACL directly through the persistence layer so tests can build
// states the service layer rejects (for example the same user in both lists).
func (f *accessFixtures) grant(t *testing.T, agentID, mode string, allow, deny []domain.User) {
	t.Helper()
	entries := make([]domain.AgentAccessEntry, 0, len(allow)+len(deny))
	for _, u := range allow {
		entries = append(entries, domain.AgentAccessEntry{AgentID: agentID, UserID: u.ID, Effect: domain.AgentAccessAllow})
	}
	for _, u := range deny {
		entries = append(entries, domain.AgentAccessEntry{AgentID: agentID, UserID: u.ID, Effect: domain.AgentAccessDeny})
	}
	if err := db.ReplaceAgentAccess(context.Background(), f.env.db, agentID, mode, entries); err != nil {
		t.Fatalf("seed agent access: %v", err)
	}
}

func agentIDSet(agents []domain.Agent) map[string]bool {
	out := make(map[string]bool, len(agents))
	for _, a := range agents {
		out[a.ID] = true
	}
	return out
}

func TestCanUseAgentSemantics(t *testing.T) {
	type testCase struct {
		name    string
		mode    string
		allow   []string
		deny    []string
		userKey string
		want    bool
	}
	cases := []testCase{
		{name: "open allows active member", mode: domain.AgentAccessOpen, userKey: "member", want: true},
		{name: "open denies blacklisted member", mode: domain.AgentAccessOpen, deny: []string{"member"}, userKey: "member", want: false},
		{name: "open ignores other users allow", mode: domain.AgentAccessOpen, allow: []string{"bob"}, userKey: "member", want: true},
		{name: "restricted allows whitelisted member", mode: domain.AgentAccessRestricted, allow: []string{"member"}, userKey: "member", want: true},
		{name: "restricted denies member without entry", mode: domain.AgentAccessRestricted, userKey: "member", want: false},
		{name: "restricted denies other whitelisted only", mode: domain.AgentAccessRestricted, allow: []string{"bob"}, userKey: "member", want: false},
		{name: "deny wins over allow", mode: domain.AgentAccessRestricted, allow: []string{"member"}, deny: []string{"member"}, userKey: "member", want: false},
		{name: "admin bypasses restricted deny", mode: domain.AgentAccessRestricted, deny: []string{"admin"}, userKey: "admin", want: true},
		{name: "admin bypasses empty restricted", mode: domain.AgentAccessRestricted, userKey: "admin", want: true},
		{name: "disabled member denied", mode: domain.AgentAccessOpen, userKey: "disabled", want: false},
		{name: "disabled admin denied", mode: domain.AgentAccessOpen, userKey: "disabled_admin", want: false},
		{name: "unknown user denied", mode: domain.AgentAccessOpen, userKey: "ghost", want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newAccessFixtures(t)
			const agentID = "ag_acl_case"
			f.seedAgent(t, agentID)
			users := map[string]domain.User{
				"member":         f.member,
				"bob":            f.bob,
				"admin":          f.env.admin,
				"disabled":       f.disabled,
				"disabled_admin": f.disabledAdmin,
			}
			resolve := func(keys []string) []domain.User {
				out := make([]domain.User, 0, len(keys))
				for _, key := range keys {
					out = append(out, users[key])
				}
				return out
			}
			f.grant(t, agentID, tc.mode, resolve(tc.allow), resolve(tc.deny))

			userID := "u_ghost"
			if u, ok := users[tc.userKey]; ok {
				userID = u.ID
			}
			got, err := f.env.svc.CanUseAgent(context.Background(), userID, agentID)
			if err != nil {
				t.Fatalf("CanUseAgent: %v", err)
			}
			if got != tc.want {
				t.Fatalf("CanUseAgent(%s) = %v, want %v", tc.userKey, got, tc.want)
			}
		})
	}

	t.Run("unknown agent denies", func(t *testing.T) {
		f := newAccessFixtures(t)
		got, err := f.env.svc.CanUseAgent(context.Background(), f.member.ID, "ag_missing")
		if err != nil {
			t.Fatalf("CanUseAgent: %v", err)
		}
		if got {
			t.Fatal("unknown agent must not be usable")
		}
	})
}

func TestFilterAllowed(t *testing.T) {
	f := newAccessFixtures(t)
	ctx := context.Background()
	f.seedAgent(t, "ag_open")
	f.seedAgent(t, "ag_restricted_member")
	f.seedAgent(t, "ag_restricted_bob")
	f.grant(t, "ag_restricted_member", domain.AgentAccessRestricted, []domain.User{f.member}, nil)
	f.grant(t, "ag_restricted_bob", domain.AgentAccessRestricted, []domain.User{f.bob}, nil)

	all, err := f.env.svc.List(ctx)
	if err != nil {
		t.Fatalf("list agents: %v", err)
	}
	if len(all) != 3 {
		t.Fatalf("seeded agents = %d, want 3", len(all))
	}

	memberAgents, err := f.env.svc.FilterAllowed(ctx, f.member.ID, all)
	if err != nil {
		t.Fatalf("filter member: %v", err)
	}
	if got := agentIDSet(memberAgents); len(got) != 2 || !got["ag_open"] || !got["ag_restricted_member"] {
		t.Fatalf("member agents = %v, want open + restricted_member", got)
	}

	adminAgents, err := f.env.svc.FilterAllowed(ctx, f.env.admin.ID, all)
	if err != nil {
		t.Fatalf("filter admin: %v", err)
	}
	if len(adminAgents) != 3 {
		t.Fatalf("admin agents = %d, want all 3", len(adminAgents))
	}

	for _, tc := range []struct {
		name   string
		userID string
	}{
		{name: "disabled user", userID: f.disabled.ID},
		{name: "unknown user", userID: "u_ghost"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			agents, err := f.env.svc.FilterAllowed(ctx, tc.userID, all)
			if err != nil {
				t.Fatalf("filter: %v", err)
			}
			if len(agents) != 0 {
				t.Fatalf("agents = %v, want none", agentIDSet(agents))
			}
		})
	}

	// A deny entry hides an open agent from the list as well.
	f.grant(t, "ag_open", domain.AgentAccessOpen, nil, []domain.User{f.member})
	memberAgents, err = f.env.svc.FilterAllowed(ctx, f.member.ID, all)
	if err != nil {
		t.Fatalf("filter after deny: %v", err)
	}
	if got := agentIDSet(memberAgents); len(got) != 1 || !got["ag_restricted_member"] {
		t.Fatalf("member agents after deny = %v, want restricted_member only", got)
	}
}

func TestSetAccessAndAccessPolicy(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()
	bob := testutil.SeedUser(t, env.db, domain.RoleMember)
	const agentID = "ag_access_roundtrip"
	seedAgentWithStatus(t, env.db, agentID, "ACL Agent", domain.AgentStatusOnline)

	view, err := env.svc.AccessPolicy(ctx, agentID)
	if err != nil {
		t.Fatalf("access policy: %v", err)
	}
	if view.Mode != domain.AgentAccessOpen {
		t.Fatalf("default mode = %q, want open", view.Mode)
	}
	if view.Allow == nil || view.Deny == nil || len(view.Allow) != 0 || len(view.Deny) != 0 {
		t.Fatalf("default view = %+v, want empty non-nil lists", view)
	}

	// Whitespace and duplicates are normalized away.
	if err := env.svc.SetAccess(ctx, env.actor(env.admin), agentID, AccessInput{
		Mode:  domain.AgentAccessRestricted,
		Allow: []string{"  " + env.member.ID + " ", env.member.ID, ""},
		Deny:  []string{bob.ID},
	}); err != nil {
		t.Fatalf("set access: %v", err)
	}

	view, err = env.svc.AccessPolicy(ctx, agentID)
	if err != nil {
		t.Fatalf("access policy after set: %v", err)
	}
	if view.Mode != domain.AgentAccessRestricted {
		t.Fatalf("mode = %q, want restricted", view.Mode)
	}
	if len(view.Allow) != 1 || view.Allow[0].ID != env.member.ID {
		t.Fatalf("allow = %+v, want only member", view.Allow)
	}
	if got := view.Allow[0]; got.Name != env.member.Name || got.Role != env.member.Role ||
		got.LarkOpenID != env.member.LarkOpenID || got.Status != env.member.Status {
		t.Fatalf("allow brief = %+v, want the member labels", got)
	}
	if len(view.Deny) != 1 || view.Deny[0].ID != bob.ID {
		t.Fatalf("deny = %+v, want only bob", view.Deny)
	}

	agent, err := env.svc.Get(ctx, agentID)
	if err != nil {
		t.Fatalf("get agent: %v", err)
	}
	if agent.AccessMode != domain.AgentAccessRestricted {
		t.Fatalf("agent access_mode = %q, want restricted", agent.AccessMode)
	}
	if dto := env.svc.ToDTO(ctx, *agent, false); dto.AccessMode != domain.AgentAccessRestricted {
		t.Fatalf("dto access_mode = %q, want restricted", dto.AccessMode)
	}
	// An agent with no mode value renders as open for clients.
	if dto := env.svc.ToDTO(ctx, domain.Agent{}, false); dto.AccessMode != domain.AgentAccessOpen {
		t.Fatalf("empty access_mode dto = %q, want open", dto.AccessMode)
	}

	// Setting the policy again replaces it completely.
	if err := env.svc.SetAccess(ctx, env.actor(env.admin), agentID, AccessInput{Mode: domain.AgentAccessOpen}); err != nil {
		t.Fatalf("reset access: %v", err)
	}
	view, err = env.svc.AccessPolicy(ctx, agentID)
	if err != nil {
		t.Fatalf("access policy after reset: %v", err)
	}
	if view.Mode != domain.AgentAccessOpen || len(view.Allow) != 0 || len(view.Deny) != 0 {
		t.Fatalf("view after reset = %+v, want open without entries", view)
	}

	if _, err := env.svc.AccessPolicy(ctx, "ag_missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("AccessPolicy missing agent error = %v, want ErrNotFound", err)
	}
	if err := env.svc.SetAccess(ctx, env.actor(env.admin), "ag_missing", AccessInput{Mode: domain.AgentAccessOpen}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("SetAccess missing agent error = %v, want ErrNotFound", err)
	}
}

func TestSetAccessAudit(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()
	bob := testutil.SeedUser(t, env.db, domain.RoleMember)
	const agentID = "ag_access_audit"
	seedAgentWithStatus(t, env.db, agentID, "Audit Agent", domain.AgentStatusOnline)

	if err := env.svc.SetAccess(ctx, env.actor(env.admin), agentID, AccessInput{
		Mode:  domain.AgentAccessRestricted,
		Allow: []string{env.member.ID},
		Deny:  []string{bob.ID},
	}); err != nil {
		t.Fatalf("set access: %v", err)
	}

	var event *audit.Event
	for i := range env.recorder.events {
		if env.recorder.events[i].Action == audit.ActionAgentAccessUpdate {
			event = &env.recorder.events[i]
		}
	}
	if event == nil {
		t.Fatalf("agent.access.update audit event missing: %+v", env.recorder.events)
	}
	if event.TargetType != "agent" || event.TargetID != agentID {
		t.Fatalf("audit target = %s/%s, want agent/%s", event.TargetType, event.TargetID, agentID)
	}
	if event.ActorUserID != env.admin.ID || event.Outcome != domain.AuditOutcomeSuccess {
		t.Fatalf("audit actor/outcome = %s/%s", event.ActorUserID, event.Outcome)
	}
	var detail struct {
		Mode         string   `json:"mode"`
		AllowCount   int      `json:"allow_count"`
		DenyCount    int      `json:"deny_count"`
		AllowUserIDs []string `json:"allow_user_ids"`
		DenyUserIDs  []string `json:"deny_user_ids"`
	}
	if err := json.Unmarshal([]byte(event.DetailJSON), &detail); err != nil {
		t.Fatalf("decode audit detail %q: %v", event.DetailJSON, err)
	}
	if detail.Mode != domain.AgentAccessRestricted || detail.AllowCount != 1 || detail.DenyCount != 1 {
		t.Fatalf("audit detail = %+v", detail)
	}
	if len(detail.AllowUserIDs) != 1 || detail.AllowUserIDs[0] != env.member.ID {
		t.Fatalf("audit allow ids = %v", detail.AllowUserIDs)
	}
	if len(detail.DenyUserIDs) != 1 || detail.DenyUserIDs[0] != bob.ID {
		t.Fatalf("audit deny ids = %v", detail.DenyUserIDs)
	}
}

func TestHandlerAccessValidation(t *testing.T) {
	env := newTestEnv(t)
	const agentID = "ag_validation"
	seedAgentWithStatus(t, env.db, agentID, "Validation Agent", domain.AgentStatusOnline)

	tooMany := make([]string, 501)
	for i := range tooMany {
		tooMany[i] = fmt.Sprintf("u_bulk_%03d", i)
	}
	cases := []struct {
		name        string
		body        map[string]any
		wantStatus  int
		wantMessage string
	}{
		{
			name:       "invalid mode",
			body:       map[string]any{"mode": "everyone"},
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "missing mode",
			body:       map[string]any{"allow_user_ids": []string{env.member.ID}},
			wantStatus: http.StatusBadRequest,
		},
		{
			name:        "same user in both lists",
			body:        map[string]any{"mode": "restricted", "allow_user_ids": []string{env.member.ID}, "deny_user_ids": []string{env.member.ID}},
			wantStatus:  http.StatusBadRequest,
			wantMessage: "同一用户不能同时出现在白名单和黑名单中",
		},
		{
			name:       "unknown user",
			body:       map[string]any{"mode": "restricted", "allow_user_ids": []string{"u_missing"}},
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "too many allow entries",
			body:       map[string]any{"mode": "restricted", "allow_user_ids": tooMany},
			wantStatus: http.StatusBadRequest,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := doJSON(t, env.mux, env.admin, http.MethodPut, "/api/agents/"+agentID+"/access", tc.body)
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d body=%s", rec.Code, tc.wantStatus, rec.Body.String())
			}
			if tc.wantMessage != "" {
				if got := testutil.ReadEnvelope(t, rec).Message; got != tc.wantMessage {
					t.Fatalf("message = %q, want %q", got, tc.wantMessage)
				}
			}
		})
	}

	// Every rejected request must leave the stored policy untouched.
	view, err := env.svc.AccessPolicy(context.Background(), agentID)
	if err != nil {
		t.Fatalf("access policy: %v", err)
	}
	if view.Mode != domain.AgentAccessOpen || len(view.Allow) != 0 || len(view.Deny) != 0 {
		t.Fatalf("policy after rejected writes = %+v, want open/none", view)
	}

	rec := doJSON(t, env.mux, env.admin, http.MethodPut, "/api/agents/ag_missing/access", map[string]any{"mode": "open"})
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown agent status = %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestHandlerListAndGetRespectACL(t *testing.T) {
	f := newAccessFixtures(t)
	f.seedAgent(t, "ag_member_ok")
	f.seedAgent(t, "ag_bob_only")
	f.seedAgent(t, "ag_member_denied")
	f.grant(t, "ag_bob_only", domain.AgentAccessRestricted, []domain.User{f.bob}, nil)
	f.grant(t, "ag_member_denied", domain.AgentAccessOpen, nil, []domain.User{f.member})

	t.Run("member list is filtered", func(t *testing.T) {
		rec := doJSON(t, f.env.mux, f.member, http.MethodGet, "/api/agents", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
		}
		var list []AgentDTO
		decodeEnvelopeData(t, rec, &list)
		got := make(map[string]string, len(list))
		for _, dto := range list {
			got[dto.ID] = dto.AccessMode
		}
		if len(got) != 1 || got["ag_member_ok"] != domain.AgentAccessOpen {
			t.Fatalf("member list = %v, want only ag_member_ok/open", got)
		}
	})

	t.Run("admin list sees every agent with mode", func(t *testing.T) {
		rec := doJSON(t, f.env.mux, f.env.admin, http.MethodGet, "/api/agents", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
		}
		var list []AgentDTO
		decodeEnvelopeData(t, rec, &list)
		got := make(map[string]string, len(list))
		for _, dto := range list {
			got[dto.ID] = dto.AccessMode
		}
		if len(got) != 3 {
			t.Fatalf("admin list = %v, want 3 agents", got)
		}
		if got["ag_bob_only"] != domain.AgentAccessRestricted || got["ag_member_ok"] != domain.AgentAccessOpen {
			t.Fatalf("access_mode values = %v", got)
		}
	})

	t.Run("member get restricted agent is forbidden", func(t *testing.T) {
		rec := doJSON(t, f.env.mux, f.member, http.MethodGet, "/api/agents/ag_bob_only", nil)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
		}
		if msg := testutil.ReadEnvelope(t, rec).Message; msg != "无权访问该 Agent" {
			t.Fatalf("message = %q", msg)
		}
	})

	t.Run("member get denied open agent is forbidden", func(t *testing.T) {
		rec := doJSON(t, f.env.mux, f.member, http.MethodGet, "/api/agents/ag_member_denied", nil)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
		}
	})

	t.Run("member get allowed agent succeeds", func(t *testing.T) {
		rec := doJSON(t, f.env.mux, f.member, http.MethodGet, "/api/agents/ag_member_ok", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
		}
	})

	t.Run("admin get restricted agent succeeds", func(t *testing.T) {
		rec := doJSON(t, f.env.mux, f.env.admin, http.MethodGet, "/api/agents/ag_bob_only", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
		}
	})
}

func TestHandlerAccessEndpoints(t *testing.T) {
	env := newTestEnv(t)
	bob := testutil.SeedUser(t, env.db, domain.RoleMember)
	const agentID = "ag_handler_acl"
	seedAgentWithStatus(t, env.db, agentID, "Handler ACL", domain.AgentStatusOnline)
	path := "/api/agents/" + agentID + "/access"

	t.Run("members cannot read or write the policy", func(t *testing.T) {
		for _, method := range []string{http.MethodGet, http.MethodPut} {
			var body any
			if method == http.MethodPut {
				body = map[string]any{"mode": "restricted"}
			}
			rec := doJSON(t, env.mux, env.member, method, path, body)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("%s status = %d, want 403", method, rec.Code)
			}
		}
	})

	t.Run("admin reads the default policy", func(t *testing.T) {
		rec := doJSON(t, env.mux, env.admin, http.MethodGet, path, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
		}
		var view AccessView
		decodeEnvelopeData(t, rec, &view)
		if view.Mode != domain.AgentAccessOpen || len(view.Allow) != 0 || len(view.Deny) != 0 {
			t.Fatalf("default view = %+v", view)
		}
	})

	t.Run("admin updates the policy and it takes effect", func(t *testing.T) {
		rec := doJSON(t, env.mux, env.admin, http.MethodPut, path, map[string]any{
			"mode":           "restricted",
			"allow_user_ids": []string{" " + env.member.ID + " ", env.member.ID},
			"deny_user_ids":  []string{bob.ID},
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
		}
		var view AccessView
		decodeEnvelopeData(t, rec, &view)
		if view.Mode != domain.AgentAccessRestricted {
			t.Fatalf("mode = %q", view.Mode)
		}
		if len(view.Allow) != 1 || view.Allow[0].ID != env.member.ID || view.Allow[0].Name != env.member.Name {
			t.Fatalf("allow = %+v", view.Allow)
		}
		if len(view.Deny) != 1 || view.Deny[0].ID != bob.ID {
			t.Fatalf("deny = %+v", view.Deny)
		}

		if rec := doJSON(t, env.mux, env.member, http.MethodGet, "/api/agents/"+agentID, nil); rec.Code != http.StatusOK {
			t.Fatalf("allowed member get status = %d body=%s", rec.Code, rec.Body.String())
		}
		if rec := doJSON(t, env.mux, bob, http.MethodGet, "/api/agents/"+agentID, nil); rec.Code != http.StatusForbidden {
			t.Fatalf("denied member get status = %d", rec.Code)
		}
	})

	t.Run("switching back to open honours deny entries", func(t *testing.T) {
		rec := doJSON(t, env.mux, env.admin, http.MethodPut, path, map[string]any{
			"mode":          "open",
			"deny_user_ids": []string{env.member.ID},
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
		}
		if rec := doJSON(t, env.mux, env.member, http.MethodGet, "/api/agents/"+agentID, nil); rec.Code != http.StatusForbidden {
			t.Fatalf("denied member get status = %d", rec.Code)
		}
		rec = doJSON(t, env.mux, env.member, http.MethodGet, "/api/agents", nil)
		var list []AgentDTO
		decodeEnvelopeData(t, rec, &list)
		if len(list) != 0 {
			t.Fatalf("member list = %+v, want empty", list)
		}
		if rec := doJSON(t, env.mux, bob, http.MethodGet, "/api/agents/"+agentID, nil); rec.Code != http.StatusOK {
			t.Fatalf("other member get status = %d", rec.Code)
		}
	})
}
