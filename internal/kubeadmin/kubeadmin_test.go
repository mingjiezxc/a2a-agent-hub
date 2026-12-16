package kubeadmin

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/mingjiezxc/a2a-agent-hub/internal/agents"
	"github.com/mingjiezxc/a2a-agent-hub/internal/db"
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
	"github.com/mingjiezxc/a2a-agent-hub/internal/testutil"
)

func TestSecretAPIExposesOnlyKeysAndNeverValues(t *testing.T) {
	fake, apiServer, caPEM := newFakeKube(t)
	env := newKubeTestEnv(t, apiServer, caPEM, nil, []string{"team"})
	mux := http.NewServeMux()
	env.svc.Register(mux)
	admin := domain.User{ID: "u_admin", Name: "Admin", Role: domain.RoleAdmin, Status: "active"}
	h := testutil.WithPrincipal(mux, testutil.Principal(admin))

	value := "unit-test-only-value"
	other := "unit-test-only-other"
	path := "/api/v1/namespaces/team/secrets/app-secret"
	fake.seed(path, secretObject("team", "app-secret", "Opaque", map[string]string{
		"API_KEY": value, "OTHER_KEY": other,
	}, map[string]any{
		"resourceVersion": "7",
		"labels": map[string]any{
			"app.kubernetes.io/managed-by": "a2a-agent-hub",
		},
		"annotations": map[string]any{"a2a-agent-hub/origin": "created"},
	}))

	rec := testutil.DoJSON(t, h, http.MethodGet, env.base+"/secrets?namespace=team", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list secrets status = %d: %s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", rec.Header().Get("Cache-Control"))
	}
	if strings.Contains(rec.Body.String(), value) || strings.Contains(rec.Body.String(), other) ||
		strings.Contains(rec.Body.String(), base64.StdEncoding.EncodeToString([]byte(value))) {
		t.Fatal("secret list response leaked a secret value")
	}
	if strings.Contains(rec.Body.String(), "API_KEY") || strings.Contains(rec.Body.String(), "OTHER_KEY") {
		t.Fatal("secret list response included key names")
	}
	var listReq *recordedRequest
	for _, req := range fake.recorded() {
		if req.Method == http.MethodGet && req.Path == "/api/v1/namespaces/team/secrets" {
			reqCopy := req
			listReq = &reqCopy
		}
	}
	if listReq == nil || !strings.Contains(listReq.Accept, "PartialObjectMetadataList") {
		t.Fatal("secret list did not request metadata-only objects")
	}

	rec = testutil.DoJSON(t, h, http.MethodGet, env.base+"/secrets/team/app-secret/keys", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("secret keys status = %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "API_KEY") || !strings.Contains(rec.Body.String(), "OTHER_KEY") {
		t.Fatalf("keys missing: %s", rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), value) || strings.Contains(rec.Body.String(), other) {
		t.Fatal("secret keys response leaked a value")
	}
	var keysResp struct {
		Data struct {
			Type string   `json:"type"`
			Keys []string `json:"keys"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &keysResp); err != nil {
		t.Fatalf("decode keys response: %v", err)
	}
	if keysResp.Data.Type != "Opaque" || len(keysResp.Data.Keys) != 2 {
		t.Fatalf("keys response = %+v", keysResp.Data)
	}

	newValue := "unit-test-only-rotated"
	rec = testutil.DoJSON(t, h, http.MethodPatch, env.base+"/secrets/team/app-secret", map[string]any{
		"set":              map[string]string{"API_KEY": newValue},
		"remove":           []string{},
		"resource_version": "7",
		"adopt":            false,
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("secret patch status = %d: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), newValue) || strings.Contains(rec.Body.String(), value) {
		t.Fatal("secret patch response leaked a value")
	}
	stored := fake.get(path)
	data, _ := stored["data"].(map[string]any)
	decodedOther, _ := base64.StdEncoding.DecodeString(data["OTHER_KEY"].(string))
	decodedNew, _ := base64.StdEncoding.DecodeString(data["API_KEY"].(string))
	if string(decodedOther) != other {
		t.Fatalf("untouched key changed: %q", decodedOther)
	}
	if string(decodedNew) != newValue {
		t.Fatalf("rotated key = %q", decodedNew)
	}
	var patchReq *recordedRequest
	for _, req := range fake.recorded() {
		if req.Method == http.MethodPatch && req.Path == path && req.ContentType == "application/merge-patch+json" {
			reqCopy := req
			patchReq = &reqCopy
		}
	}
	if patchReq == nil {
		t.Fatal("secret update did not use merge patch")
	}
	if strings.Contains(patchReq.Body, "OTHER_KEY") {
		t.Fatal("merge patch included an untouched key")
	}
}

func TestKubeAdminRequiresAdministrator(t *testing.T) {
	svc := NewService(Deps{Config: testutil.NewConfig(t)})
	mux := http.NewServeMux()
	svc.Register(mux)
	member := domain.User{ID: "u_member", Name: "Member", Role: domain.RoleMember, Status: "active"}
	h := testutil.WithPrincipal(mux, testutil.Principal(member))
	rec := testutil.DoJSON(t, h, http.MethodGet, "/api/kube/overview", nil, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("member Kube Admin status = %d, want 403", rec.Code)
	}
}

func TestConfigMapCRUDAdoptAndDeleteProtection(t *testing.T) {
	fake, apiServer, caPEM := newFakeKube(t)
	env := newKubeTestEnv(t, apiServer, caPEM, nil, []string{"team"})
	mux := http.NewServeMux()
	env.svc.Register(mux)
	admin := domain.User{ID: "u_admin", Name: "Admin", Role: domain.RoleAdmin, Status: "active"}
	h := testutil.WithPrincipal(mux, testutil.Principal(admin))

	external := "/api/v1/namespaces/team/configmaps/external-cm"
	fake.seed(external, object("v1", "ConfigMap", "team", "external-cm", map[string]any{
		"metadata": map[string]any{
			"resourceVersion": "3",
		},
		"binaryData": map[string]any{"blob": "AA=="},
		"data":       map[string]any{"old": "value"},
	}))

	rec := testutil.DoJSON(t, h, http.MethodPut, env.base+"/configmaps/team/external-cm", map[string]any{
		"data": map[string]string{"new": "value"}, "resource_version": "3", "adopt": false,
	}, nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("update unowned ConfigMap status = %d, want 409", rec.Code)
	}
	rec = testutil.DoJSON(t, h, http.MethodPut, env.base+"/configmaps/team/external-cm", map[string]any{
		"data": map[string]string{"new": "value"}, "resource_version": "3", "adopt": true,
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("adopt ConfigMap status = %d: %s", rec.Code, rec.Body.String())
	}
	stored := fake.get(external)
	meta := stored["metadata"].(map[string]any)
	if meta["labels"].(map[string]any)["app.kubernetes.io/managed-by"] != "a2a-agent-hub" {
		t.Fatal("adopted ConfigMap missing ownership label")
	}
	if meta["annotations"].(map[string]any)["a2a-agent-hub/origin"] != "adopted" {
		t.Fatal("adopted ConfigMap missing origin annotation")
	}
	if _, ok := stored["binaryData"]; !ok {
		t.Fatal("ConfigMap binaryData was not preserved")
	}
	rec = testutil.DoJSON(t, h, http.MethodDelete, env.base+"/configmaps/team/external-cm?association=", nil, nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("delete adopted ConfigMap status = %d, want 409", rec.Code)
	}

	rec = testutil.DoJSON(t, h, http.MethodPost, env.base+"/configmaps", map[string]any{
		"namespace": "team", "name": "new-cm", "data": map[string]string{"k": "v"},
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create ConfigMap status = %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"binary_keys":[]`) {
		t.Fatalf("created ConfigMap must return an empty binary_keys array: %s", rec.Body.String())
	}
	rec = testutil.DoJSON(t, h, http.MethodDelete, env.base+"/configmaps/team/new-cm", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete created ConfigMap status = %d: %s", rec.Code, rec.Body.String())
	}
	if fake.get("/api/v1/namespaces/team/configmaps/new-cm") != nil {
		t.Fatal("created ConfigMap still exists after delete")
	}
}

func TestConfigMapKeysAPIExposesOnlyDataKeyNames(t *testing.T) {
	fake, apiServer, caPEM := newFakeKube(t)
	env := newKubeTestEnv(t, apiServer, caPEM, nil, []string{"team"})
	mux := http.NewServeMux()
	env.svc.Register(mux)
	admin := domain.User{ID: "u_admin", Name: "Admin", Role: domain.RoleAdmin, Status: "active"}
	h := testutil.WithPrincipal(mux, testutil.Principal(admin))

	fake.seed("/api/v1/namespaces/team/configmaps/mcp-cfg", object("v1", "ConfigMap", "team", "mcp-cfg", map[string]any{
		"metadata":   map[string]any{"resourceVersion": "4"},
		"data":       map[string]any{"Z_KEY": "unit-test-only-config-value", "A_KEY": "unit-test-only-other"},
		"binaryData": map[string]any{"BLOB": "AA=="},
	}))

	rec := testutil.DoJSON(t, h, http.MethodGet, env.base+"/configmaps/team/mcp-cfg/keys", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("configmap keys status = %d: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "unit-test-only-config-value") ||
		strings.Contains(rec.Body.String(), "unit-test-only-other") ||
		strings.Contains(rec.Body.String(), "BLOB") {
		t.Fatal("configmap keys response leaked a value or binary key")
	}
	var out struct {
		Data struct {
			Name      string   `json:"name"`
			Namespace string   `json:"namespace"`
			Keys      []string `json:"keys"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode configmap keys response: %v", err)
	}
	if out.Data.Name != "mcp-cfg" || out.Data.Namespace != "team" {
		t.Fatalf("configmap keys identity = %+v", out.Data)
	}
	if len(out.Data.Keys) != 2 || out.Data.Keys[0] != "A_KEY" || out.Data.Keys[1] != "Z_KEY" {
		t.Fatalf("configmap keys = %#v, want sorted data-only keys", out.Data.Keys)
	}

	rec = testutil.DoJSON(t, h, http.MethodGet, env.base+"/configmaps/team/missing/keys", nil, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("missing configmap keys status = %d, want 404: %s", rec.Code, rec.Body.String())
	}
	rec = testutil.DoJSON(t, h, http.MethodGet, env.base+"/configmaps/other/mcp-cfg/keys", nil, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("non-write namespace configmap keys status = %d, want 403: %s", rec.Code, rec.Body.String())
	}

	fake.seed("/api/v1/namespaces/team/configmaps/kube-root-ca.crt", object("v1", "ConfigMap", "team", "kube-root-ca.crt", map[string]any{
		"data": map[string]any{"ca.crt": "unit-test-ca"},
	}))
	rec = testutil.DoJSON(t, h, http.MethodGet, env.base+"/configmaps/team/kube-root-ca.crt/keys", nil, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "ca.crt") {
		t.Fatalf("dotted configmap keys status = %d: %s", rec.Code, rec.Body.String())
	}
}

func TestMCPAllowsDNSSubdomainReferenceNames(t *testing.T) {
	fake, apiServer, caPEM := newFakeKube(t)
	env := newKubeTestEnv(t, apiServer, caPEM, nil, []string{"team"})
	svc := env.scoped(t)
	ctx := context.Background()

	fake.seed("/api/v1/namespaces/team/configmaps/kube-root-ca.crt", object("v1", "ConfigMap", "team", "kube-root-ca.crt", map[string]any{
		"data": map[string]any{"ca.crt": "unit-test-ca"},
	}))
	fake.seed("/api/v1/namespaces/team/secrets/app.config", secretObject("team", "app.config", "Opaque",
		map[string]string{"API_KEY": "unit-test-only-token"}, map[string]any{"resourceVersion": "1"}))

	input := MCPDeployInput{
		Namespace: "team", Name: "demo-mcp", Template: "streamable-http",
		Image: "registry.example.com/mcp:1.0.0", Replicas: 1,
		Env: []MCPEnvVar{
			{Name: "CA", ConfigMapName: "kube-root-ca.crt", ConfigMapKey: "ca.crt"},
			{Name: "API", SecretName: "app.config", SecretKey: "API_KEY"},
		},
		FileMounts: []MCPFileMount{
			{Kind: "secret", Name: "app.config", Key: "API_KEY", MountPath: "/etc/app/key"},
		},
		ImagePullSecrets: []string{"app.config"},
	}
	if _, err := svc.previewMCPDeployment(ctx, input); err != nil {
		t.Fatalf("preview dotted MCP references: %v", err)
	}
	if _, err := svc.createMCPDeployment(ctx, agents.Actor{User: domain.User{ID: "u_admin", Name: "Admin", Role: domain.RoleAdmin}, ActorType: "user"}, input); err != nil {
		t.Fatalf("create MCP with dotted references: %v", err)
	}

	badName := input
	badName.Name = "demo.mcp"
	if _, err := svc.previewMCPDeployment(ctx, badName); err == nil {
		t.Fatal("MCP service name with a dot must remain rejected")
	}
}

func TestMCPPreviewAndDeployBuildRestrictedWorkload(t *testing.T) {
	fake, apiServer, caPEM := newFakeKube(t)
	env := newKubeTestEnv(t, apiServer, caPEM, nil, []string{"team"})
	svc := env.scoped(t)
	admin := domain.User{ID: "u_admin", Name: "Admin", Role: domain.RoleAdmin, Status: "active"}
	ctx := context.Background()

	fake.seed("/api/v1/namespaces/team/configmaps/mcp-cfg", object("v1", "ConfigMap", "team", "mcp-cfg", map[string]any{
		"data": map[string]any{"CONFIG_FILE": "{}"},
	}))
	fake.seed("/api/v1/namespaces/team/secrets/mcp-secret", secretObject("team", "mcp-secret", "Opaque",
		map[string]string{"TOKEN": "unit-test-only-token"}, map[string]any{"resourceVersion": "1"}))

	input := MCPDeployInput{
		Namespace: "team", Name: "demo-mcp", Template: "streamable-http",
		Image: "registry.example.com/mcp:1.0.0", Replicas: 2,
		Env: []MCPEnvVar{
			{Name: "TOKEN", SecretName: "mcp-secret", SecretKey: "TOKEN"},
			{Name: "PLAIN", Value: "hello"},
		},
		FileMounts: []MCPFileMount{
			{Kind: "configmap", Name: "mcp-cfg", Key: "CONFIG_FILE", MountPath: "/etc/mcp/config.json"},
		},
	}
	manifests, err := svc.previewMCPDeployment(ctx, input)
	if err != nil {
		t.Fatalf("preview MCP: %v", err)
	}
	if len(manifests) != 2 {
		t.Fatalf("preview manifests = %d, want 2", len(manifests))
	}
	raw, _ := json.Marshal(manifests)
	if strings.Contains(string(raw), "unit-test-only-token") {
		t.Fatal("MCP preview leaked a secret value")
	}
	detail, err := svc.createMCPDeployment(ctx, agents.Actor{User: admin, ActorType: "user"}, input)
	if err != nil {
		t.Fatalf("create MCP: %v", err)
	}
	if detail.Name != "demo-mcp" || detail.DesiredReplicas != 2 {
		t.Fatalf("created detail = %+v", detail)
	}
	deployment := fake.get("/apis/apps/v1/namespaces/team/deployments/demo-mcp")
	if deployment == nil {
		t.Fatal("deployment not stored")
	}
	service := fake.get("/api/v1/namespaces/team/services/demo-mcp")
	if service == nil {
		t.Fatal("service not stored")
	}
	spec := service["spec"].(map[string]any)
	port := spec["ports"].([]any)[0].(map[string]any)
	if port["appProtocol"] != "agentgateway.dev/mcp" {
		t.Fatalf("service appProtocol = %v", port["appProtocol"])
	}
	depSpec := deployment["spec"].(map[string]any)
	if depSpec["replicas"].(float64) != 2 {
		t.Fatalf("deployment replicas = %v", depSpec["replicas"])
	}
	templateSpec := depSpec["template"].(map[string]any)["spec"].(map[string]any)
	if templateSpec["securityContext"].(map[string]any)["runAsNonRoot"] != true {
		t.Fatal("deployment lacks runAsNonRoot")
	}
	input.Replicas = 3
	input.Image = "registry.example.com/mcp:2.0.0"
	input.ResourceVersion = detail.ResourceVersion
	updated, err := svc.updateMCPDeployment(ctx, agents.Actor{User: admin, ActorType: "user"}, "team", "demo-mcp", input)
	if err != nil {
		t.Fatalf("update MCP: %v", err)
	}
	if updated.DesiredReplicas != 3 || updated.Image != input.Image {
		t.Fatalf("updated MCP = %+v", updated)
	}
	updatedDeployment := fake.get("/apis/apps/v1/namespaces/team/deployments/demo-mcp")
	updatedSpec := updatedDeployment["spec"].(map[string]any)
	if updatedSpec["replicas"].(float64) != 3 {
		t.Fatalf("updated deployment replicas = %v", updatedSpec["replicas"])
	}
	image := updatedSpec["template"].(map[string]any)["spec"].(map[string]any)["containers"].([]any)[0].(map[string]any)["image"]
	if image != input.Image {
		t.Fatalf("updated deployment image = %v", image)
	}
	if err := svc.deleteMCPDeployment(ctx, agents.Actor{User: admin, ActorType: "user"}, "team", "demo-mcp"); err != nil {
		t.Fatalf("delete MCP: %v", err)
	}
	if fake.get("/apis/apps/v1/namespaces/team/deployments/demo-mcp") != nil ||
		fake.get("/api/v1/namespaces/team/services/demo-mcp") != nil {
		t.Fatal("MCP objects remain after delete")
	}
}

func TestDiscoveryAndGatewayAssociation(t *testing.T) {
	fake, apiServer, caPEM := newFakeKube(t)
	env := newKubeTestEnv(t, apiServer, caPEM,
		[]string{"kagent", "agentgateway-system"}, []string{"team"})
	svc := env.scoped(t)
	sqlDB := env.db
	admin := testutil.SeedUser(t, sqlDB, domain.RoleAdmin)
	ctx := context.Background()

	fake.seed("/api/v1/namespaces/kagent/services/kagent-controller", object("v1", "Service", "kagent", "kagent-controller", map[string]any{
		"spec": map[string]any{"ports": []any{map[string]any{"name": "http", "port": 8083}}},
	}))
	fake.seed("/api/v1/namespaces/kagent/services/kagent-ui", object("v1", "Service", "kagent", "kagent-ui", map[string]any{
		"spec": map[string]any{"ports": []any{map[string]any{"name": "http", "port": 8080}}},
	}))
	fake.seed("/apis/api.kagent.dev/v1alpha3/namespaces/kagent/agents/demo", object("api.kagent.dev/v1alpha3", "Agent", "kagent", "demo", nil))
	// Objects outside the cluster's discovery allowlist must never be listed.
	fake.seed("/api/v1/namespaces/other/services/kagent-controller", object("v1", "Service", "other", "kagent-controller", map[string]any{
		"spec": map[string]any{"ports": []any{map[string]any{"name": "http", "port": 8083}}},
	}))
	fake.seed("/apis/gateway.networking.k8s.io/v1/gatewayclasses/agentgateway", object("gateway.networking.k8s.io/v1", "GatewayClass", "", "agentgateway", map[string]any{
		"spec": map[string]any{"controllerName": "agentgateway.dev/agentgateway"},
	}))
	fake.seed("/apis/gateway.networking.k8s.io/v1/namespaces/agentgateway-system/gateways/agentgateway-proxy",
		object("gateway.networking.k8s.io/v1", "Gateway", "agentgateway-system", "agentgateway-proxy", map[string]any{
			"spec": map[string]any{"gatewayClassName": "agentgateway"},
		}))

	view, err := svc.Discovery(ctx)
	if err != nil {
		t.Fatalf("discovery: %v", err)
	}
	if len(view.Kagent) != 1 || !view.Kagent[0].Associable ||
		!strings.Contains(view.Kagent[0].ControllerURL, "kagent-controller.kagent.svc.cluster.local:8083") {
		t.Fatalf("kagent candidates = %+v", view.Kagent)
	}
	if view.Kagent[0].AgentCount != 1 {
		t.Fatalf("kagent agent count = %d", view.Kagent[0].AgentCount)
	}
	if len(view.Agentgateway) != 1 || view.Agentgateway[0].GatewayName != "agentgateway-proxy" {
		t.Fatalf("gateway candidates = %+v", view.Agentgateway)
	}

	created, err := svc.CreateAssociation(ctx, agents.Actor{User: admin, ActorType: "user"}, AssociationInput{
		Kind: "agentgateway", Namespace: "agentgateway-system", GatewayName: "agentgateway-proxy",
	})
	if err != nil {
		t.Fatalf("create gateway association: %v", err)
	}
	if created.ID == "" || created.Kind != "agentgateway" || created.GatewayClass != "agentgateway" {
		t.Fatalf("created association = %+v", created)
	}
	rows, err := db.ListAgentgatewaySourcesByCluster(ctx, sqlDB, env.clusterID)
	if err != nil || len(rows) != 1 {
		t.Fatalf("gateway sources = %v, err=%v", rows, err)
	}
	if _, err := svc.CreateAssociation(ctx, agents.Actor{User: admin, ActorType: "user"}, AssociationInput{
		Kind: "agentgateway", Namespace: "agentgateway-system", GatewayName: "agentgateway-proxy",
	}); err == nil {
		t.Fatal("duplicate gateway association was accepted")
	}
	if _, err := svc.SyncAssociation(ctx, agents.Actor{User: admin, ActorType: "user"}, "agentgateway", created.ID); err != nil {
		t.Fatalf("sync gateway association: %v", err)
	}
	if _, err := svc.DeleteAssociation(ctx, agents.Actor{User: admin, ActorType: "user"}, "agentgateway", created.ID); err != nil {
		t.Fatalf("delete gateway association: %v", err)
	}
	if fake.get("/apis/gateway.networking.k8s.io/v1/namespaces/agentgateway-system/gateways/agentgateway-proxy") == nil {
		t.Fatal("deleting association removed the cluster Gateway")
	}
}

func TestRouterResourcePinsGatewayAndEnforcesOwnership(t *testing.T) {
	fake, apiServer, caPEM := newFakeKube(t)
	env := newKubeTestEnv(t, apiServer, caPEM, nil, []string{"agentgateway-system"})
	svc := env.scoped(t)
	sqlDB := env.db
	admin := domain.User{ID: "u_admin", Name: "Admin", Role: domain.RoleAdmin, Status: "active"}
	ctx := context.Background()
	now := domain.Now()
	if err := db.CreateAgentgatewaySource(ctx, sqlDB, domain.AgentgatewaySource{
		ID: "gws_1", Name: "gw", ClusterID: env.clusterID, Namespace: "agentgateway-system", GatewayName: "agentgateway-proxy",
		GatewayClass: "agentgateway", Enabled: true, Status: "ok", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed gateway source: %v", err)
	}
	in := ResourceApply{
		Association: "gws_1",
		Spec: map[string]any{
			"hostnames": []any{"demo.example.com"},
			"rules":     []any{map[string]any{"backendRefs": []any{map[string]any{"name": "demo", "port": 8080}}}},
		},
	}
	detail, err := svc.applyResource(ctx, agents.Actor{User: admin, ActorType: "user"},
		"gateway.routers", "agentgateway-system", "demo-route", in)
	if err != nil {
		t.Fatalf("apply router: %v", err)
	}
	if !detail.Managed || detail.Origin != originCreated {
		t.Fatalf("router detail ownership = %+v", detail)
	}
	stored := fake.get("/apis/gateway.networking.k8s.io/v1/namespaces/agentgateway-system/httproutes/demo-route")
	parentRefs := stored["spec"].(map[string]any)["parentRefs"].([]any)
	parent := parentRefs[0].(map[string]any)
	if parent["name"] != "agentgateway-proxy" || parent["namespace"] != "agentgateway-system" {
		t.Fatalf("parentRefs = %v", parentRefs)
	}
	if stored["metadata"].(map[string]any)["labels"].(map[string]any)["a2a-agent-hub/association"] != "gws_1" {
		t.Fatal("router missing association label")
	}
	if _, err := svc.applyResource(ctx, agents.Actor{User: admin, ActorType: "user"},
		"gateway.routers", "agentgateway-system", "demo-route", in); err == nil {
		t.Fatal("update without resourceVersion was accepted")
	}
	in.ResourceVersion = detail.ResourceVersion
	if _, err := svc.applyResource(ctx, agents.Actor{User: admin, ActorType: "user"},
		"gateway.routers", "agentgateway-system", "demo-route", in); err != nil {
		t.Fatalf("update router: %v", err)
	}
	if err := svc.deleteResource(ctx, agents.Actor{User: admin, ActorType: "user"},
		"gateway.routers", "gws_1", "agentgateway-system", "demo-route"); err != nil {
		t.Fatalf("delete router: %v", err)
	}
}
