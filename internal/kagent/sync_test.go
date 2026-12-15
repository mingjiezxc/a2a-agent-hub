package kagent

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
	"github.com/mingjiezxc/a2a-agent-hub/internal/agents"
	"github.com/mingjiezxc/a2a-agent-hub/internal/audit"
	"github.com/mingjiezxc/a2a-agent-hub/internal/db"
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
	"github.com/mingjiezxc/a2a-agent-hub/internal/secrets"
	"github.com/mingjiezxc/a2a-agent-hub/internal/testutil"
)

type fakeLister struct {
	data map[string][]json.RawMessage
	err  error
}

func (f *fakeLister) List(_ context.Context, plural string) ([]json.RawMessage, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.data[plural], nil
}

type syncEnv struct {
	svc        *Service
	agents     *agents.Service
	db         *sql.DB
	lister     *fakeLister
	controller *httptest.Server
	actor      agents.Actor
}

func rawJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func kagentCatalog(t *testing.T) map[string][]json.RawMessage {
	t.Helper()
	agent := func(name, template string) map[string]any {
		return map[string]any{
			"metadata": map[string]any{"name": name, "namespace": "kagent"},
			"spec": map[string]any{
				"template":   map[string]any{"ref": map[string]any{"name": template}},
				"harnessRef": map[string]any{"name": "test-harness"},
			},
			"status": map[string]any{
				"conditions": []map[string]any{
					{"type": "Ready", "status": "True", "reason": "Ready"},
				},
				"desiredRevision": "rev-1",
			},
		}
	}
	template := map[string]any{
		"metadata": map[string]any{"name": "test-echo", "namespace": "kagent"},
		"spec": map[string]any{
			"description": "echo agent for tests",
			"modelConfig": map[string]any{"name": "default-model-config"},
			"skills": []map[string]any{
				{"name": "echo", "source": map[string]any{"oci": "localhost:5000/echo@sha256:abc"}},
			},
			"tools": []map[string]any{
				{"mcp": map[string]any{
					"server":          map[string]any{"kind": "RemoteMCPServer", "name": "echo-mcp"},
					"tools":           []string{"echo"},
					"requireApproval": false,
				}},
			},
		},
	}
	plainTemplate := map[string]any{
		"metadata": map[string]any{"name": "test-echo-2", "namespace": "kagent"},
		"spec": map[string]any{
			"description": "second echo agent",
			"modelConfig": map[string]any{"name": "default-model-config"},
		},
	}
	return map[string][]json.RawMessage{
		"agents": {
			rawJSON(t, agent("test-echo", "test-echo")),
			rawJSON(t, agent("test-echo-2", "test-echo-2")),
		},
		"agenttemplates": {
			rawJSON(t, template),
			rawJSON(t, plainTemplate),
		},
		"modelconfigs": {
			rawJSON(t, map[string]any{
				"metadata": map[string]any{"name": "default-model-config", "namespace": "kagent"},
				"spec":     map[string]any{"provider": "OpenAI", "model": "deepseek-flash"},
			}),
		},
		"remotemcpservers": {
			rawJSON(t, map[string]any{
				"metadata": map[string]any{"name": "echo-mcp", "namespace": "kagent"},
				"spec":     map[string]any{"url": "http://echo-mcp.kagent.svc:8080/mcp", "protocol": "STREAMABLE_HTTP"},
				"status": map[string]any{
					"conditions":      []map[string]any{{"type": "Accepted", "status": "True", "reason": "Accepted"}},
					"discoveredTools": []map[string]any{{"name": "echo"}},
				},
			}),
		},
	}
}

func newSyncEnv(t *testing.T) *syncEnv {
	t.Helper()
	sqlDB := testutil.NewDB(t)
	cfg := testutil.NewConfig(t)
	box, err := secrets.New(cfg.EncryptionKey)
	if err != nil {
		t.Fatalf("box: %v", err)
	}
	agentSvc := agents.NewService(agents.Deps{
		DB: sqlDB, Box: box, Config: cfg, Audit: audit.Noop{},
		A2A: a2a.NewFactory(a2a.Config{AllowPrivate: true, CardTimeout: 3 * time.Second}),
	})
	svc := NewService(Deps{DB: sqlDB, Agents: agentSvc, Audit: audit.Noop{}, Config: cfg, Logger: testutil.NewLogger()})
	svc.inCluster = true
	lister := &fakeLister{data: kagentCatalog(t)}
	svc.newClient = func(context.Context, string, string) (Lister, error) { return lister, nil }

	controller := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{
		  "name": "Echo Agent",
		  "description": "card from controller",
		  "version": "1.0.0",
		  "supportedInterfaces": [{"url": "https://gateway.invalid%s", "protocolBinding": "JSONRPC", "protocolVersion": "1.0"}],
		  "capabilities": {"streaming": true},
		  "defaultInputModes": ["text/plain"],
		  "defaultOutputModes": ["text/plain"],
		  "skills": []
		}`, r.URL.Path)
	}))
	t.Cleanup(controller.Close)

	admin := testutil.SeedUser(t, sqlDB, domain.RoleAdmin)
	return &syncEnv{
		svc: svc, agents: agentSvc, db: sqlDB, lister: lister, controller: controller,
		actor: agents.Actor{User: admin, ActorType: "user", TraceID: "test"},
	}
}

func (e *syncEnv) createSource(t *testing.T) SourceDTO {
	t.Helper()
	source, _, err := e.svc.Create(context.Background(), e.actor, CreateInput{
		Name: "kagent test", Namespace: "kagent", ControllerURL: e.controller.URL, Sync: true,
	})
	if err != nil {
		t.Fatalf("create source: %v", err)
	}
	return source
}

func TestSyncCreatesAgentsAndPinsInterfaces(t *testing.T) {
	env := newSyncEnv(t)
	source := env.createSource(t)
	if source.AgentCount != 2 {
		t.Fatalf("agent count = %d, want 2", source.AgentCount)
	}

	list, err := env.agents.List(context.Background())
	if err != nil {
		t.Fatalf("list agents: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("agents = %d, want 2", len(list))
	}
	for _, agent := range list {
		if agent.SourceID != source.ID {
			t.Fatalf("%s source = %q", agent.Name, agent.SourceID)
		}
		if agent.AuthType != domain.AuthTypeNone {
			t.Fatalf("%s auth = %q", agent.Name, agent.AuthType)
		}
		if agent.AccessMode != domain.AgentAccessRestricted {
			t.Fatalf("%s access mode = %q, want restricted", agent.Name, agent.AccessMode)
		}
		if !strings.HasPrefix(agent.URL, env.controller.URL+"/agents/kagent/") {
			t.Fatalf("%s url = %q", agent.Name, agent.URL)
		}
		if strings.Contains(agent.CardJSON, "gateway.invalid") {
			t.Fatalf("%s card was not pinned: %s", agent.Name, agent.CardJSON)
		}
		if !strings.Contains(agent.CardJSON, env.controller.URL) {
			t.Fatalf("%s card does not point at the controller: %s", agent.Name, agent.CardJSON)
		}
		if agent.Status != domain.AgentStatusOnline {
			t.Fatalf("%s status = %q (%s)", agent.Name, agent.Status, agent.StatusDetail)
		}
	}

	byName := map[string]domain.Agent{}
	for _, agent := range list {
		byName[agent.Name] = agent
	}
	echo := byName["test-echo"]
	meta := agents.ParseKagentMeta(echo.SourceMeta)
	if meta == nil {
		t.Fatal("missing kagent meta")
	}
	if !meta.Ready || meta.Model == nil || meta.Model.Model != "deepseek-flash" {
		t.Fatalf("meta = %+v", meta)
	}
	if len(meta.Skills) != 1 || len(meta.Tools) != 1 || meta.Tools[0].Server != "echo-mcp" {
		t.Fatalf("meta skills/tools = %+v / %+v", meta.Skills, meta.Tools)
	}
	if meta.Tools[0].DiscoveredCount != 1 || !meta.Tools[0].Accepted {
		t.Fatalf("tool server = %+v", meta.Tools[0])
	}
	if echo.Description != "echo agent for tests" {
		t.Fatalf("description = %q", echo.Description)
	}
}

func TestSyncIsIdempotent(t *testing.T) {
	env := newSyncEnv(t)
	source := env.createSource(t)
	res, err := env.svc.SyncNow(context.Background(), env.actor, source.ID)
	if err != nil {
		t.Fatalf("second sync: %v", err)
	}
	if res.Created != 0 || res.Adopted != 0 || res.Updated != 0 || res.Missing != 0 {
		t.Fatalf("unexpected changes: %+v", res)
	}
}

func TestSyncAdoptsSeededAgentAndClearsAuth(t *testing.T) {
	env := newSyncEnv(t)
	now := domain.Now()
	const seededID = "ag_seeded_echo"
	if _, err := env.db.ExecContext(context.Background(), `INSERT INTO agents
		(id, name, description, url, status, auth_type, auth_secret_enc, created_at, updated_at)
		VALUES (?,?,?,?,?,?,?,?,?)`,
		seededID, "seeded echo", "kept description",
		"http://agentgateway-proxy.agentgateway-system.svc.cluster.local:9001/agents/kagent/test-echo",
		domain.AgentStatusOnline, domain.AuthTypeBearer, "encrypted-token", domain.MS(now), domain.MS(now)); err != nil {
		t.Fatalf("seed agent: %v", err)
	}

	source, _, err := env.svc.Create(context.Background(), env.actor, CreateInput{
		Name: "kagent test", Namespace: "kagent", ControllerURL: env.controller.URL, Sync: true,
	})
	if err != nil {
		t.Fatalf("create source: %v", err)
	}
	adopted, err := env.agents.Get(context.Background(), seededID)
	if err != nil {
		t.Fatalf("get adopted: %v", err)
	}
	if adopted.SourceID != source.ID || adopted.SourceRef != "kagent/kagent/test-echo" {
		t.Fatalf("source link = %q %q", adopted.SourceID, adopted.SourceRef)
	}
	if adopted.URL != env.controller.URL+"/agents/kagent/test-echo" {
		t.Fatalf("url = %q", adopted.URL)
	}
	if adopted.AuthType != domain.AuthTypeNone || adopted.AuthSecretEnc != "" {
		t.Fatalf("auth was not cleared: %q %q", adopted.AuthType, adopted.AuthSecretEnc)
	}
	if adopted.Name != "seeded echo" || adopted.Description != "kept description" {
		t.Fatalf("manual fields overwritten: %q %q", adopted.Name, adopted.Description)
	}
}

func TestSyncMarksMissingWithoutDeleting(t *testing.T) {
	env := newSyncEnv(t)
	source := env.createSource(t)
	env.lister.data["agents"] = env.lister.data["agents"][:1]

	res, err := env.svc.SyncNow(context.Background(), env.actor, source.ID)
	if err != nil {
		t.Fatalf("sync missing: %v", err)
	}
	if res.Missing != 1 {
		t.Fatalf("missing = %d, want 1", res.Missing)
	}
	list, err := env.agents.List(context.Background())
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("agents = %d, want 2 (missing rows stay)", len(list))
	}
	var missing domain.Agent
	for _, agent := range list {
		if agent.SourceRef == "kagent/kagent/test-echo-2" {
			missing = agent
		}
	}
	if missing.SourceState != domain.AgentSourceStateMissing || missing.Status != domain.AgentStatusOffline {
		t.Fatalf("missing row = %q/%q", missing.SourceState, missing.Status)
	}

	// It comes back: the row is reactivated, not duplicated.
	env.lister.data = kagentCatalog(t)
	if _, err := env.svc.SyncNow(context.Background(), env.actor, source.ID); err != nil {
		t.Fatalf("sync restore: %v", err)
	}
	restored, err := env.agents.Get(context.Background(), missing.ID)
	if err != nil {
		t.Fatalf("get restored: %v", err)
	}
	if restored.SourceState != domain.AgentSourceStateActive || restored.Status != domain.AgentStatusOnline {
		t.Fatalf("restored = %q/%q", restored.SourceState, restored.Status)
	}
}

func TestSyncListFailureKeepsAgentsAndMarksSource(t *testing.T) {
	env := newSyncEnv(t)
	source := env.createSource(t)
	env.lister.err = errors.New("kube api down")
	if _, err := env.svc.SyncNow(context.Background(), env.actor, source.ID); err == nil {
		t.Fatal("expected a sync error")
	}
	reloaded, err := env.svc.Get(context.Background(), source.ID)
	if err != nil {
		t.Fatalf("get source: %v", err)
	}
	if reloaded.Source.Status != domain.AgentSourceStatusError {
		t.Fatalf("source status = %q", reloaded.Source.Status)
	}
	if len(reloaded.Items) != 2 {
		t.Fatalf("items = %d, want 2 (unchanged)", len(reloaded.Items))
	}
}

func TestSyncUsesOwningClusterClient(t *testing.T) {
	env := newSyncEnv(t)
	ctx := context.Background()
	now := time.Now().UTC()
	const clusterID = "kcl_other"
	if err := db.CreateKubeCluster(ctx, env.db, domain.KubeCluster{
		ID: clusterID, Name: "other", AuthType: domain.KubeClusterAuthAPIToken,
		APIServer: "https://other.example", NamespacesInitialized: true,
		LastTestStatus: domain.KubeTestStatusUnknown, CreatedAt: now, UpdatedAt: now,
	}, ""); err != nil {
		t.Fatalf("seed cluster: %v", err)
	}
	var gotCluster, gotNamespace string
	env.svc.newClient = func(_ context.Context, cluster, namespace string) (Lister, error) {
		gotCluster, gotNamespace = cluster, namespace
		return env.lister, nil
	}
	source, _, err := env.svc.Create(ctx, env.actor, CreateInput{
		Name: "cluster scoped", ClusterID: clusterID, Namespace: "kagent",
		ControllerURL: env.controller.URL, Sync: true,
	})
	if err != nil {
		t.Fatalf("create source: %v", err)
	}
	if source.ClusterID != clusterID {
		t.Fatalf("source cluster = %q, want %q", source.ClusterID, clusterID)
	}
	if gotCluster != clusterID || gotNamespace != "kagent" {
		t.Fatalf("sync resolved cluster=%q namespace=%q", gotCluster, gotNamespace)
	}
	if source.AgentCount != 2 {
		t.Fatalf("agent count = %d, want 2", source.AgentCount)
	}
}

func TestExternalClusterDoesNotAdoptBuiltInServiceDNSCandidate(t *testing.T) {
	env := newSyncEnv(t)
	ctx := context.Background()
	now := time.Now().UTC()
	const clusterID = "kcl_external"
	if err := db.CreateKubeCluster(ctx, env.db, domain.KubeCluster{
		ID: clusterID, Name: "external", AuthType: domain.KubeClusterAuthAPIToken,
		APIServer: "https://external.example", NamespacesInitialized: true,
		LastTestStatus: domain.KubeTestStatusUnknown, CreatedAt: now, UpdatedAt: now,
	}, ""); err != nil {
		t.Fatalf("seed cluster: %v", err)
	}
	const seededID = "ag_builtin_seed"
	seedURL := "http://agentgateway-proxy.agentgateway-system.svc.cluster.local:9001/agents/kagent/test-echo"
	if _, err := env.db.ExecContext(ctx, `INSERT INTO agents
		(id, name, url, status, auth_type, created_at, updated_at)
		VALUES (?,?,?,?,?,?,?)`,
		seededID, "builtin seed", seedURL, domain.AgentStatusOnline, domain.AuthTypeNone,
		domain.MS(now), domain.MS(now)); err != nil {
		t.Fatalf("seed agent: %v", err)
	}
	if _, _, err := env.svc.Create(ctx, env.actor, CreateInput{
		Name: "external kagent", ClusterID: clusterID, Namespace: "kagent",
		ControllerURL: env.controller.URL, Sync: true,
	}); err != nil {
		t.Fatalf("create external source: %v", err)
	}
	seeded, err := env.agents.Get(ctx, seededID)
	if err != nil {
		t.Fatalf("get seeded agent: %v", err)
	}
	if seeded.SourceID != "" || seeded.URL != seedURL {
		t.Fatalf("built-in seed was adopted by external cluster: source=%q url=%q", seeded.SourceID, seeded.URL)
	}
	all, err := env.agents.List(ctx)
	if err != nil {
		t.Fatalf("list agents: %v", err)
	}
	foundExternal := false
	for _, agent := range all {
		if agent.ID != seededID && agent.URL == env.controller.URL+"/agents/kagent/test-echo" {
			foundExternal = true
		}
	}
	if !foundExternal {
		t.Fatal("external agent was not created separately")
	}
}

func TestLinkSourceRefusesAgentOwnedByAnotherSource(t *testing.T) {
	env := newSyncEnv(t)
	source := env.createSource(t)
	agentsList, err := env.agents.List(context.Background())
	if err != nil || len(agentsList) == 0 {
		t.Fatalf("list agents: %v (n=%d)", err, len(agentsList))
	}
	target := agentsList[0]
	otherURL := "https://other.example/agents/kagent/other"
	_, _, err = env.agents.LinkSource(context.Background(), env.actor, target.ID, agents.LinkPatch{
		SourceID: "src_other", SourceRef: "kagent/kagent/other", URL: otherURL,
	})
	if !errors.Is(err, agents.ErrSourceConflict) {
		t.Fatalf("link conflict error = %v, want ErrSourceConflict", err)
	}
	after, err := env.agents.Get(context.Background(), target.ID)
	if err != nil {
		t.Fatalf("get agent: %v", err)
	}
	if after.SourceID != source.ID || after.URL != target.URL {
		t.Fatalf("agent ownership changed after refused link: %+v", after)
	}
}
