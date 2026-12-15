package kubeadmin

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/mingjiezxc/a2a-agent-hub/internal/audit"
	"github.com/mingjiezxc/a2a-agent-hub/internal/db"
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
	"github.com/mingjiezxc/a2a-agent-hub/internal/kagent"
	"github.com/mingjiezxc/a2a-agent-hub/internal/testutil"
)

func adminHTTP(t *testing.T, env *kubeTestEnv) http.Handler {
	t.Helper()
	admin := testutil.SeedUser(t, env.db, domain.RoleAdmin)
	mux := http.NewServeMux()
	env.svc.Register(mux)
	return testutil.WithPrincipal(mux, testutil.Principal(admin))
}

func TestClusterCRUDNeverReturnsCredentials(t *testing.T) {
	fake, apiServer, caPEM := newFakeKube(t)
	env := newKubeTestEnv(t, apiServer, caPEM, nil, nil)
	h := adminHTTP(t, env)
	_ = fake

	rec := testutil.DoJSON(t, h, http.MethodGet, "/api/kube/clusters", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list clusters status = %d: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "test-token") || strings.Contains(rec.Body.String(), "BEGIN CERTIFICATE") {
		t.Fatal("cluster list leaked credential material")
	}

	body := map[string]any{
		"name": "added", "auth_type": "api_token", "api_server": apiServer,
		"token": "created-token", "ca_pem": caPEM,
		"discovery_namespaces": []string{"kagent"}, "write_namespaces": []string{},
	}
	rec = testutil.DoJSON(t, h, http.MethodPost, "/api/kube/clusters", body, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create cluster status = %d: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "created-token") || strings.Contains(rec.Body.String(), "BEGIN CERTIFICATE") {
		t.Fatal("create response leaked credential material")
	}
	var created struct {
		Data ClusterDTO `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode created cluster: %v", err)
	}
	id := created.Data.ID
	if id == "" || created.Data.AuthType != domain.KubeClusterAuthAPIToken || !created.Data.CredentialConfigured {
		t.Fatalf("created cluster DTO = %+v", created.Data)
	}

	rec = testutil.DoJSON(t, h, http.MethodGet, "/api/kube/clusters/"+id, nil, nil)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "created-token") {
		t.Fatalf("get cluster status = %d body=%s", rec.Code, rec.Body.String())
	}
	rec = testutil.DoJSON(t, h, http.MethodPost, "/api/kube/clusters/"+id+"/test", nil, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"status":"ok"`) {
		t.Fatalf("test saved status = %d: %s", rec.Code, rec.Body.String())
	}
	rec = testutil.DoJSON(t, h, http.MethodPost, "/api/kube/clusters/test", map[string]any{
		"auth_type": "api_token", "api_server": apiServer, "token": "candidate-token", "ca_pem": caPEM,
	}, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"status":"ok"`) {
		t.Fatalf("test candidate status = %d: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "candidate-token") {
		t.Fatal("candidate test response leaked token")
	}
	rec = testutil.DoJSON(t, h, http.MethodPost, "/api/kube/clusters/test", map[string]any{
		"auth_type": "api_token", "cluster_id": id, "api_server": apiServer, "token": "rotated-candidate",
	}, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"status":"ok"`) {
		t.Fatalf("test rotation candidate status = %d: %s", rec.Code, rec.Body.String())
	}

	rec = testutil.DoJSON(t, h, http.MethodPatch, "/api/kube/clusters/"+id, map[string]any{
		"name": "renamed", "write_namespaces": []string{"team"},
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("update cluster status = %d: %s", rec.Code, rec.Body.String())
	}
	rec = testutil.DoJSON(t, h, http.MethodGet, "/api/kube/clusters/"+id+"/overview", nil, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"can_write":true`) ||
		!strings.Contains(rec.Body.String(), `"write_namespaces":["team"]`) {
		t.Fatalf("overview after update = %d %s", rec.Code, rec.Body.String())
	}
	rec = testutil.DoJSON(t, h, http.MethodDelete, "/api/kube/clusters/"+id, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete cluster status = %d: %s", rec.Code, rec.Body.String())
	}
	rec = testutil.DoJSON(t, h, http.MethodDelete, "/api/kube/clusters/"+domain.KubeClusterBuiltInID, nil, nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("delete builtin status = %d, want 409", rec.Code)
	}
}

func kubeconfigYAML(server, caPEM, token, context string) string {
	ca := base64.StdEncoding.EncodeToString([]byte(caPEM))
	return fmt.Sprintf(`apiVersion: v1
kind: Config
clusters:
- name: cluster
  cluster:
    server: %s
    certificate-authority-data: %s
users:
- name: user
  user:
    token: %s
contexts:
- name: %s
  context:
    cluster: cluster
    user: user
current-context: %s
`, server, ca, token, context, context)
}

func TestKubeconfigPreviewAndImportAPI(t *testing.T) {
	_, apiServer, caPEM := newFakeKube(t)
	env := newKubeTestEnv(t, apiServer, caPEM, nil, nil)
	h := adminHTTP(t, env)
	raw := kubeconfigYAML(apiServer, caPEM, "import-secret-token", "import-ctx")

	rec := testutil.DoJSON(t, h, http.MethodPost, "/api/kube/kubeconfig/preview", map[string]any{
		"kubeconfig": raw,
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("preview status = %d: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "import-secret-token") {
		t.Fatal("preview leaked token")
	}
	if !strings.Contains(rec.Body.String(), `"name":"import-ctx"`) || !strings.Contains(rec.Body.String(), `"auth_kind":"token"`) {
		t.Fatalf("preview body = %s", rec.Body.String())
	}

	rec = testutil.DoJSON(t, h, http.MethodPost, "/api/kube/clusters/import-kubeconfig", map[string]any{
		"kubeconfig": raw, "contexts": []map[string]string{{"context": "import-ctx", "name": "imported"}},
		"write_namespaces": []string{},
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("import status = %d: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "import-secret-token") {
		t.Fatal("import response leaked token")
	}
	if !strings.Contains(rec.Body.String(), `"name":"imported"`) {
		t.Fatalf("import body = %s", rec.Body.String())
	}

	// A second import under the same name is rejected without partial writes.
	rec = testutil.DoJSON(t, h, http.MethodPost, "/api/kube/clusters/import-kubeconfig", map[string]any{
		"kubeconfig": raw, "contexts": []map[string]string{{"context": "import-ctx", "name": "imported"}},
	}, nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("duplicate import status = %d, want 409: %s", rec.Code, rec.Body.String())
	}
}

func TestMultiClusterIsolationAndPageManagedNamespaces(t *testing.T) {
	fakeA, serverA, caA := newFakeKube(t)
	fakeB, serverB, caB := newFakeKube(t)
	env := newKubeTestEnv(t, serverA, caA, nil, []string{"team"})
	idB := env.addCluster(t, "secondary", serverB, caB, nil, nil)
	admin := testutil.SeedUser(t, env.db, domain.RoleAdmin)
	mux := http.NewServeMux()
	env.svc.Register(mux)
	h := testutil.WithPrincipal(mux, testutil.Principal(admin))

	for fake, value := range map[*fakeKube]string{fakeA: "alpha", fakeB: "beta"} {
		fake.seed("/api/v1/namespaces/team/configmaps/shared", object("v1", "ConfigMap", "team", "shared", map[string]any{
			"metadata": map[string]any{"resourceVersion": "1"},
			"data":     map[string]any{"cluster": value},
		}))
	}
	baseA := env.base
	baseB := "/api/kube/clusters/" + idB

	rec := testutil.DoJSON(t, h, http.MethodGet, baseA+"/configmaps/team/shared", nil, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "alpha") || strings.Contains(rec.Body.String(), "beta") {
		t.Fatalf("cluster A configmap = %d %s", rec.Code, rec.Body.String())
	}
	rec = testutil.DoJSON(t, h, http.MethodGet, baseB+"/configmaps/team/shared", nil, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("read-only cluster B configmap status = %d, want 403", rec.Code)
	}
	rec = testutil.DoJSON(t, h, http.MethodGet, baseB+"/overview", nil, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"can_write":false`) {
		t.Fatalf("cluster B overview = %d %s", rec.Code, rec.Body.String())
	}

	rec = testutil.DoJSON(t, h, http.MethodPatch, "/api/kube/clusters/"+idB, map[string]any{
		"write_namespaces": []string{"team"},
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("grant cluster B write namespace = %d: %s", rec.Code, rec.Body.String())
	}
	rec = testutil.DoJSON(t, h, http.MethodGet, baseB+"/configmaps/team/shared", nil, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "beta") || strings.Contains(rec.Body.String(), "alpha") {
		t.Fatalf("cluster B configmap = %d %s", rec.Code, rec.Body.String())
	}
	rec = testutil.DoJSON(t, h, http.MethodGet, baseA+"/configmaps/team/shared", nil, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "alpha") {
		t.Fatalf("cluster A configmap changed = %d %s", rec.Code, rec.Body.String())
	}

	rec = testutil.DoJSON(t, h, http.MethodPatch, "/api/kube/clusters/"+idB, map[string]any{
		"write_namespaces": []string{},
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("revoke cluster B write namespace = %d: %s", rec.Code, rec.Body.String())
	}
	rec = testutil.DoJSON(t, h, http.MethodGet, baseB+"/configmaps/team/shared", nil, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("cluster B after revoke status = %d, want 403", rec.Code)
	}

	// Associations are cluster-scoped: the same name is allowed in both
	// clusters, and an id from one cluster is not visible in the other.
	for _, fake := range []*fakeKube{fakeA, fakeB} {
		fake.seed("/apis/gateway.networking.k8s.io/v1/gatewayclasses/agentgateway", object("gateway.networking.k8s.io/v1", "GatewayClass", "", "agentgateway", map[string]any{
			"spec": map[string]any{"controllerName": "agentgateway.dev/agentgateway"},
		}))
		fake.seed("/apis/gateway.networking.k8s.io/v1/namespaces/agentgateway-system/gateways/agentgateway-proxy",
			object("gateway.networking.k8s.io/v1", "Gateway", "agentgateway-system", "agentgateway-proxy", map[string]any{
				"spec": map[string]any{"gatewayClassName": "agentgateway"},
			}))
	}
	createAssoc := func(base string) string {
		rec := testutil.DoJSON(t, h, http.MethodPost, base+"/associations", map[string]any{
			"kind": "agentgateway", "name": "shared-name", "namespace": "agentgateway-system",
			"gateway_name": "agentgateway-proxy",
		}, nil)
		if rec.Code != http.StatusCreated {
			t.Fatalf("create association on %s status = %d: %s", base, rec.Code, rec.Body.String())
		}
		var out struct {
			Data struct {
				ID        string `json:"id"`
				ClusterID string `json:"cluster_id"`
			} `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode association: %v", err)
		}
		return out.Data.ID
	}
	assocA := createAssoc(baseA)
	assocB := createAssoc(baseB)
	if assocA == assocB {
		t.Fatal("same-name associations in different clusters shared an id")
	}
	rec = testutil.DoJSON(t, h, http.MethodGet, baseB+"/associations/agentgateway/"+assocA, nil, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("cross-cluster association read status = %d, want 404", rec.Code)
	}
	rec = testutil.DoJSON(t, h, http.MethodGet, baseB+"/associations", nil, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), assocB) || strings.Contains(rec.Body.String(), assocA) {
		t.Fatalf("cluster B association list = %d %s", rec.Code, rec.Body.String())
	}

	rec = testutil.DoJSON(t, h, http.MethodDelete, "/api/kube/clusters/"+idB, nil, nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("delete cluster with association status = %d, want 409", rec.Code)
	}
	rec = testutil.DoJSON(t, h, http.MethodDelete, baseB+"/associations/agentgateway/"+assocB, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete cluster B association status = %d: %s", rec.Code, rec.Body.String())
	}
	rec = testutil.DoJSON(t, h, http.MethodDelete, "/api/kube/clusters/"+idB, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete cluster B status = %d: %s", rec.Code, rec.Body.String())
	}
	rec = testutil.DoJSON(t, h, http.MethodGet, baseB+"/overview", nil, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("deleted cluster overview status = %d, want 404", rec.Code)
	}
	if fakeA.get("/api/v1/namespaces/team/configmaps/shared") == nil || fakeB.get("/api/v1/namespaces/team/configmaps/shared") == nil {
		t.Fatal("cluster deletion changed in-cluster objects")
	}
}

func TestExternalKagentAssociationUsesConfiguredControllerURL(t *testing.T) {
	_, serverA, caA := newFakeKube(t)
	_, serverB, caB := newFakeKube(t)
	env := newKubeTestEnv(t, serverA, caA, nil, nil)
	idB := env.addCluster(t, "external", serverB, caB, nil, nil)
	env.svc.kagent = kagent.NewService(kagent.Deps{
		DB: env.db, Audit: audit.Noop{}, Config: env.svc.cfg, Logger: testutil.NewLogger(), Clusters: env.clusters,
	})
	admin := testutil.SeedUser(t, env.db, domain.RoleAdmin)
	mux := http.NewServeMux()
	env.svc.Register(mux)
	h := testutil.WithPrincipal(mux, testutil.Principal(admin))

	rec := testutil.DoJSON(t, h, http.MethodPost, "/api/kube/clusters/"+idB+"/associations", map[string]any{
		"kind": "kagent", "name": "external-kagent", "namespace": "kagent",
		"controller_url": "http://kagent.example.test:8083", "sync": false,
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create external kagent association status = %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"cluster_id":"`+idB+`"`) ||
		!strings.Contains(rec.Body.String(), "http://kagent.example.test:8083") {
		t.Fatalf("association body = %s", rec.Body.String())
	}
	rows, err := db.ListAgentSourcesByCluster(context.Background(), env.db, idB)
	if err != nil || len(rows) != 1 || rows[0].ControllerURL != "http://kagent.example.test:8083" {
		t.Fatalf("stored kagent sources = %+v err=%v", rows, err)
	}
}

func TestClusterCredentialsNeverReachAudit(t *testing.T) {
	_, apiServer, caPEM := newFakeKube(t)
	env := newKubeTestEnv(t, apiServer, caPEM, nil, nil)
	env.svc.audit = audit.NewService(env.db)
	admin := testutil.SeedUser(t, env.db, domain.RoleAdmin)
	mux := http.NewServeMux()
	env.svc.Register(mux)
	h := testutil.WithPrincipal(mux, testutil.Principal(admin))

	rec := testutil.DoJSON(t, h, http.MethodPost, "/api/kube/clusters", map[string]any{
		"name": "audited", "auth_type": "api_token", "api_server": apiServer,
		"token": "audit-secret-token", "ca_pem": caPEM,
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create cluster status = %d: %s", rec.Code, rec.Body.String())
	}
	var id string
	var out struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode created cluster: %v", err)
	}
	id = out.Data.ID
	rec = testutil.DoJSON(t, h, http.MethodPost, "/api/kube/clusters/"+id+"/test", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("test cluster status = %d: %s", rec.Code, rec.Body.String())
	}
	rec = testutil.DoJSON(t, h, http.MethodPost, "/api/kube/clusters/test", map[string]any{
		"auth_type": "api_token", "api_server": apiServer, "token": "candidate-audit-secret", "ca_pem": caPEM,
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("candidate test status = %d: %s", rec.Code, rec.Body.String())
	}

	rows, err := env.db.Query(`SELECT COALESCE(reason, '') || ' ' || COALESCE(detail_json, '') FROM audit_logs
		WHERE action LIKE 'kube.cluster.%'`)
	if err != nil {
		t.Fatalf("query audit logs: %v", err)
	}
	defer rows.Close()
	count := 0
	for rows.Next() {
		var text string
		if err := rows.Scan(&text); err != nil {
			t.Fatalf("scan audit log: %v", err)
		}
		count++
		if strings.Contains(text, "audit-secret-token") || strings.Contains(text, "candidate-audit-secret") ||
			strings.Contains(text, "BEGIN CERTIFICATE") {
			t.Fatalf("audit log leaked cluster credential: %s", text)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("audit rows: %v", err)
	}
	if count < 2 {
		t.Fatalf("expected cluster create and test audit rows, got %d", count)
	}
}

func TestLegacyUnscopedOverviewAliasBindsBuiltInCluster(t *testing.T) {
	_, apiServer, caPEM := newFakeKube(t)
	env := newKubeTestEnv(t, apiServer, caPEM, nil, nil)
	h := adminHTTP(t, env)
	rec := testutil.DoJSON(t, h, http.MethodGet, "/api/kube/overview", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("legacy overview status = %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"cluster_id":"incluster"`) ||
		!strings.Contains(rec.Body.String(), `"built_in":true`) {
		t.Fatalf("legacy overview not bound to builtin: %s", rec.Body.String())
	}
}
