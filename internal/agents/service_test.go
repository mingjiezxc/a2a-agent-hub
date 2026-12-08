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
