package kubecluster

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mingjiezxc/a2a-agent-hub/internal/db"
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
	"github.com/mingjiezxc/a2a-agent-hub/internal/kube"
	"github.com/mingjiezxc/a2a-agent-hub/internal/secrets"
	"github.com/mingjiezxc/a2a-agent-hub/internal/testutil"
)

// authKube is a minimal TLS Kubernetes API that authenticates bearer tokens on
// the self-subject access review used by connection tests.
type authKube struct {
	mu        sync.Mutex
	accepted  map[string]bool
	lastAuth  string
	authCalls int
}

func newAuthKube(t *testing.T, tokens ...string) (*authKube, string, string) {
	t.Helper()
	fake := &authKube{accepted: map[string]bool{}}
	for _, token := range tokens {
		fake.accepted[token] = true
	}
	srv := httptest.NewTLSServer(fake)
	t.Cleanup(srv.Close)
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	return fake, srv.URL, string(caPEM)
}

func (f *authKube) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	f.mu.Lock()
	f.lastAuth = token
	f.authCalls++
	accepted := f.accepted[token]
	f.mu.Unlock()
	if !accepted {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"kind":"Status","status":"Failure","reason":"Unauthorized","message":"invalid token"}`)
		return
	}
	if r.Method == http.MethodPost && r.URL.Path == "/apis/authorization.k8s.io/v1/selfsubjectaccessreviews" {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"kind":"SelfSubjectAccessReview","status":{"allowed":false}}`)
		return
	}
	w.WriteHeader(http.StatusNotFound)
}

func (f *authKube) last() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.lastAuth
}

func newTestRegistry(t *testing.T, cfg *configLike) (*Service, *sql.DB) {
	t.Helper()
	if cfg == nil {
		cfg = &configLike{}
	}
	sqlDB := testutil.NewDB(t)
	testCfg := testutil.NewConfig(t)
	testCfg.KubeDiscoveryNamespaces = cfg.discovery
	testCfg.KubeWriteNamespaces = cfg.write
	box, err := secrets.New(testCfg.EncryptionKey)
	if err != nil {
		t.Fatalf("box: %v", err)
	}
	svc := NewService(Deps{DB: sqlDB, Box: box, Config: testCfg, Logger: testutil.NewLogger()})
	if err := svc.EnsureBuiltin(context.Background()); err != nil {
		t.Fatalf("ensure builtin: %v", err)
	}
	return svc, sqlDB
}

type configLike struct {
	discovery, write []string
}

func TestCreateTokenEncryptsRotatesAndNeverExposesSecret(t *testing.T) {
	fake, apiServer, caPEM := newAuthKube(t, "token-one", "token-two", "token-three")
	svc, sqlDB := newTestRegistry(t, nil)
	ctx := context.Background()

	c, err := svc.CreateWithToken(ctx, "", CreateTokenInput{
		Name: "prod", APIServer: apiServer, Token: "token-one", CAPEM: caPEM,
		DiscoveryNamespaces: []string{"zeta", "alpha", "alpha"},
		WriteNamespaces:     []string{"team"},
	})
	if err != nil {
		t.Fatalf("create token cluster: %v", err)
	}
	if c.Name != "prod" || c.AuthType != domain.KubeClusterAuthAPIToken || !c.CredentialConfigured {
		t.Fatalf("created cluster = %+v", c)
	}
	if strings.Join(c.DiscoveryNamespaces, ",") != "alpha,zeta" || strings.Join(c.WriteNamespaces, ",") != "team" {
		t.Fatalf("namespaces discovery=%v write=%v", c.DiscoveryNamespaces, c.WriteNamespaces)
	}
	if fake.last() != "token-one" {
		t.Fatalf("test did not use bearer token, got %q", fake.last())
	}

	var enc string
	if err := sqlDB.QueryRowContext(ctx, `SELECT credential_enc FROM kube_cluster_credentials WHERE cluster_id = ?`, c.ID).Scan(&enc); err != nil {
		t.Fatalf("read encrypted credential: %v", err)
	}
	if enc == "" || strings.Contains(enc, "token-one") || strings.Contains(enc, apiServer) {
		t.Fatalf("credential was not encrypted: %q", enc)
	}
	var exposed int
	if err := sqlDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM kube_clusters WHERE id = ? AND (name ILIKE '%token-one%' OR api_server ILIKE '%token-one%')`, c.ID).Scan(&exposed); err != nil {
		t.Fatalf("check metadata: %v", err)
	}

	client, err := svc.Client(ctx, c.ID)
	if err != nil {
		t.Fatalf("resolve client: %v", err)
	}
	if _, err := client.Allowed(ctx, "get", kube.Namespaces, "", ""); err != nil {
		t.Fatalf("use client: %v", err)
	}
	if fake.last() != "token-one" {
		t.Fatalf("resolved client used token %q", fake.last())
	}

	next := "token-two"
	updated, err := svc.Update(ctx, c.ID, UpdateInput{Token: &next})
	if err != nil {
		t.Fatalf("rotate token: %v", err)
	}
	if updated.LastTestStatus != domain.KubeTestStatusOK {
		t.Fatalf("test status after rotation = %q", updated.LastTestStatus)
	}
	client2, err := svc.Client(ctx, c.ID)
	if err != nil {
		t.Fatalf("resolve rotated client: %v", err)
	}
	if _, err := client2.Allowed(ctx, "get", kube.Namespaces, "", ""); err != nil {
		t.Fatalf("use rotated client: %v", err)
	}
	if fake.last() != "token-two" {
		t.Fatalf("rotated client used token %q", fake.last())
	}

	// A failed rotation must not overwrite the working credential.
	bad := "token-invalid"
	if _, err := svc.Update(ctx, c.ID, UpdateInput{Token: &bad}); err == nil {
		t.Fatal("rotation to an invalid token succeeded")
	}
	client3, err := svc.Client(ctx, c.ID)
	if err != nil {
		t.Fatalf("resolve client after failed rotation: %v", err)
	}
	if _, err := client3.Allowed(ctx, "get", kube.Namespaces, "", ""); err != nil {
		t.Fatalf("use client after failed rotation: %v", err)
	}
	if fake.last() != "token-two" {
		t.Fatalf("failed rotation replaced working token, used %q", fake.last())
	}

	// A token-only rotation candidate can reuse the saved custom CA.
	res, err := svc.TestCandidate(ctx, CandidateInput{
		ClusterID: c.ID, AuthType: domain.KubeClusterAuthAPIToken,
		APIServer: apiServer, Token: "token-three",
	})
	if err != nil {
		t.Fatalf("test token candidate with stored CA: %v", err)
	}
	if res.Status != domain.KubeTestStatusOK {
		t.Fatalf("token candidate with stored CA = %+v", res)
	}

	// Cache invalidation is credential-based, not timestamp-based: rotating the
	// ciphertext directly (same updated_at) must not keep serving the old client.
	enc3, err := svc.encryptCredential(credentialEnvelope{Token: "token-three", CAPEM: []byte(caPEM)})
	if err != nil {
		t.Fatalf("encrypt third credential: %v", err)
	}
	if _, err := sqlDB.ExecContext(ctx, `UPDATE kube_cluster_credentials SET credential_enc = ? WHERE cluster_id = ?`, enc3, c.ID); err != nil {
		t.Fatalf("swap credential ciphertext: %v", err)
	}
	client4, err := svc.Client(ctx, c.ID)
	if err != nil {
		t.Fatalf("resolve client after ciphertext swap: %v", err)
	}
	if _, err := client4.Allowed(ctx, "get", kube.Namespaces, "", ""); err != nil {
		t.Fatalf("use client after ciphertext swap: %v", err)
	}
	if fake.last() != "token-three" {
		t.Fatalf("cache served stale client after ciphertext swap, token %q", fake.last())
	}
}

func TestKubeconfigPreviewAndAtomicImport(t *testing.T) {
	_, serverOne, caOne := newAuthKube(t, "one-token")
	_, serverTwo, caTwo := newAuthKube(t, "two-token")
	svc, sqlDB := newTestRegistry(t, nil)
	ctx := context.Background()

	combined := func(secondToken string) string {
		ca1 := base64.StdEncoding.EncodeToString([]byte(caOne))
		ca2 := base64.StdEncoding.EncodeToString([]byte(caTwo))
		return fmt.Sprintf(`apiVersion: v1
kind: Config
clusters:
- name: c1
  cluster:
    server: %s
    certificate-authority-data: %s
- name: c2
  cluster:
    server: %s
    certificate-authority-data: %s
users:
- name: u1
  user:
    token: one-token
- name: u2
  user:
    token: %s
contexts:
- name: ctx-one
  context:
    cluster: c1
    user: u1
- name: ctx-two
  context:
    cluster: c2
    user: u2
current-context: ctx-one
`, serverOne, ca1, serverTwo, ca2, secondToken)
	}

	raw := combined("wrong-token")
	contexts, err := svc.KubeconfigContexts(raw)
	if err != nil {
		t.Fatalf("inspect kubeconfig: %v", err)
	}
	if len(contexts) != 2 || contexts[0].Name != "ctx-one" || contexts[1].APIServer != serverTwo || contexts[1].AuthKind != "token" {
		t.Fatalf("contexts = %+v", contexts)
	}
	previewJSON, _ := json.Marshal(contexts)
	if strings.Contains(string(previewJSON), "one-token") || strings.Contains(string(previewJSON), "wrong-token") {
		t.Fatal("preview leaked a token")
	}

	_, err = svc.ImportKubeconfig(ctx, "", ImportKubeconfigInput{
		Kubeconfig: raw,
		Contexts:   []KubeconfigImportItem{{Context: "ctx-one", Name: "one"}, {Context: "ctx-two", Name: "two"}},
	})
	if err == nil {
		t.Fatal("import with a bad second context succeeded")
	}
	list, err := svc.List(ctx)
	if err != nil {
		t.Fatalf("list after failed import: %v", err)
	}
	if len(list) != 1 || list[0].ID != domain.KubeClusterBuiltInID {
		t.Fatalf("failed import partially created clusters: %+v", list)
	}

	created, err := svc.ImportKubeconfig(ctx, "", ImportKubeconfigInput{
		Kubeconfig:      combined("two-token"),
		Contexts:        []KubeconfigImportItem{{Context: "ctx-one", Name: "one"}, {Context: "ctx-two", Name: "two"}},
		WriteNamespaces: []string{"apps"},
	})
	if err != nil {
		t.Fatalf("import valid contexts: %v", err)
	}
	if len(created) != 2 || created[0].APIServer != serverOne || created[1].APIServer != serverTwo {
		t.Fatalf("imported = %+v", created)
	}
	for _, c := range created {
		if c.AuthType != domain.KubeClusterAuthKubeconfig || !c.CredentialConfigured {
			t.Fatalf("imported auth = %+v", c)
		}
	}
	var count int
	if err := sqlDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM kube_clusters`).Scan(&count); err != nil || count != 3 {
		t.Fatalf("cluster count = %d err=%v", count, err)
	}

	// Replacing kubeconfig credentials may not silently rebind the connection
	// to a different API server.
	ca2 := base64.StdEncoding.EncodeToString([]byte(caTwo))
	otherServerYAML := fmt.Sprintf(`apiVersion: v1
kind: Config
clusters:
- name: c2
  cluster:
    server: %s
    certificate-authority-data: %s
users:
- name: u2
  user:
    token: two-token
contexts:
- name: ctx-two
  context:
    cluster: c2
    user: u2
current-context: ctx-two
`, serverTwo, ca2)
	ctxName := "ctx-two"
	if _, err := svc.Update(ctx, created[0].ID, UpdateInput{
		Kubeconfig: &otherServerYAML, Context: &ctxName,
	}); err == nil || !strings.Contains(err.Error(), "不同的 API Server") {
		t.Fatalf("rebinding update error = %v", err)
	}

	// Rotating to another context with the same API server succeeds and
	// persists the new context name.
	ca1 := base64.StdEncoding.EncodeToString([]byte(caOne))
	sameServerYAML := fmt.Sprintf(`apiVersion: v1
kind: Config
clusters:
- name: c1
  cluster:
    server: %s
    certificate-authority-data: %s
users:
- name: u1
  user:
    token: one-token
contexts:
- name: ctx-one
  context:
    cluster: c1
    user: u1
- name: ctx-one-b
  context:
    cluster: c1
    user: u1
current-context: ctx-one
`, serverOne, ca1)
	nextContext := "ctx-one-b"
	rotated, err := svc.Update(ctx, created[0].ID, UpdateInput{
		Kubeconfig: &sameServerYAML, Context: &nextContext,
	})
	if err != nil {
		t.Fatalf("rotate kubeconfig context: %v", err)
	}
	if rotated.KubeconfigContext != nextContext {
		t.Fatalf("kubeconfig context = %q, want %q", rotated.KubeconfigContext, nextContext)
	}
}

func TestNamespacesAreSeededOnceAndPerCluster(t *testing.T) {
	svc, _ := newTestRegistry(t, &configLike{discovery: []string{"kagent"}, write: []string{"team"}})
	ctx := context.Background()
	builtin, err := svc.Get(ctx, domain.KubeClusterBuiltInID)
	if err != nil {
		t.Fatalf("get builtin: %v", err)
	}
	if strings.Join(builtin.WriteNamespaces, ",") != "team" || strings.Join(builtin.DiscoveryNamespaces, ",") != "kagent" {
		t.Fatalf("builtin namespaces = %+v", builtin)
	}
	// Changing the environment later must not override the page-managed value.
	if svc.cfg != nil {
		svc.cfg.KubeWriteNamespaces = []string{"other"}
	}
	if err := svc.EnsureBuiltin(ctx); err != nil {
		t.Fatalf("ensure builtin again: %v", err)
	}
	builtin, _ = svc.Get(ctx, domain.KubeClusterBuiltInID)
	if strings.Join(builtin.WriteNamespaces, ",") != "team" {
		t.Fatalf("env overwrote builtin write namespaces: %v", builtin.WriteNamespaces)
	}
	empty := []string{}
	updated, err := svc.Update(ctx, domain.KubeClusterBuiltInID, UpdateInput{WriteNamespaces: &empty})
	if err != nil {
		t.Fatalf("clear builtin write namespaces: %v", err)
	}
	if len(updated.WriteNamespaces) != 0 {
		t.Fatalf("write namespaces = %v", updated.WriteNamespaces)
	}
	if err := svc.EnsureBuiltin(ctx); err != nil {
		t.Fatalf("ensure builtin third time: %v", err)
	}
	builtin, _ = svc.Get(ctx, domain.KubeClusterBuiltInID)
	if len(builtin.WriteNamespaces) != 0 {
		t.Fatalf("env re-seeded cleared namespaces: %v", builtin.WriteNamespaces)
	}
	if err := svc.Delete(ctx, domain.KubeClusterBuiltInID); err == nil {
		t.Fatal("builtin cluster was deletable")
	}
}

func TestDeleteClusterRequiresAssociationsRemovedAndEncryptedCredentialFailsClosed(t *testing.T) {
	_, apiServer, caPEM := newAuthKube(t, "token-one")
	svc, sqlDB := newTestRegistry(t, nil)
	ctx := context.Background()
	c, err := svc.CreateWithToken(ctx, "", CreateTokenInput{
		Name: "staging", APIServer: apiServer, Token: "token-one", CAPEM: caPEM,
	})
	if err != nil {
		t.Fatalf("create cluster: %v", err)
	}
	now := time.Now().UTC()
	if err := db.CreateAgentSource(ctx, sqlDB, domain.AgentSource{
		ID: "src_test", Name: "test", Kind: domain.AgentSourceKindKagent, ClusterID: c.ID,
		Namespace: "kagent", ControllerURL: "http://localhost:8083", Enabled: true,
		DefaultAccessMode: domain.AgentAccessRestricted,
		Status:            domain.AgentSourceStatusUnknown, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("create source: %v", err)
	}
	if err := svc.Delete(ctx, c.ID); err == nil {
		t.Fatal("cluster with association was deleted")
	}
	if err := db.DeleteAgentSource(ctx, sqlDB, "src_test"); err != nil {
		t.Fatalf("delete source: %v", err)
	}

	if _, err := sqlDB.ExecContext(ctx, `UPDATE kube_cluster_credentials SET credential_enc = 'v1:not-a-valid-ciphertext' WHERE cluster_id = ?`, c.ID); err != nil {
		t.Fatalf("corrupt credential: %v", err)
	}
	svc.invalidate(c.ID)
	if _, err := svc.Client(ctx, c.ID); err == nil || !strings.Contains(err.Error(), "无法解密") {
		t.Fatalf("corrupt credential error = %v", err)
	}
	// Re-entering both the token and CA recovers the connection without
	// needing to decrypt the previous envelope.
	token := "token-one"
	ca := caPEM
	if _, err := svc.Update(ctx, c.ID, UpdateInput{Token: &token, CAPEM: &ca}); err != nil {
		t.Fatalf("recover corrupt credential: %v", err)
	}
	if _, err := svc.Client(ctx, c.ID); err != nil {
		t.Fatalf("client after credential recovery: %v", err)
	}

	if err := svc.Delete(ctx, c.ID); err != nil {
		t.Fatalf("delete empty cluster: %v", err)
	}
	var credCount int
	if err := sqlDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM kube_cluster_credentials WHERE cluster_id = ?`, c.ID).Scan(&credCount); err != nil || credCount != 0 {
		t.Fatalf("credential rows after delete = %d err=%v", credCount, err)
	}
}

func TestCandidateTestReportsErrorWithoutPersisting(t *testing.T) {
	_, apiServer, caPEM := newAuthKube(t, "good-token")
	svc, sqlDB := newTestRegistry(t, nil)
	ctx := context.Background()
	res, err := svc.TestCandidate(ctx, CandidateInput{
		AuthType: domain.KubeClusterAuthAPIToken, APIServer: apiServer, Token: "bad-token", CAPEM: caPEM,
	})
	if err != nil {
		t.Fatalf("test candidate: %v", err)
	}
	if res.Status != domain.KubeTestStatusError || !strings.Contains(res.Detail, "401") {
		t.Fatalf("candidate result = %+v", res)
	}
	var count int
	if err := sqlDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM kube_clusters WHERE id <> 'incluster'`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("candidate test persisted clusters: %d err=%v", count, err)
	}
}

func TestConnectionTestTreatsForbiddenAccessReviewAsReachable(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer valid-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		// A valid identity may be forbidden from creating SSARs on hardened clusters.
		http.Error(w, `{"kind":"Status","status":"Failure","reason":"Forbidden","message":"forbidden"}`, http.StatusForbidden)
	}))
	defer srv.Close()
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	svc, _ := newTestRegistry(t, nil)
	res, err := svc.TestCandidate(context.Background(), CandidateInput{
		AuthType: domain.KubeClusterAuthAPIToken, APIServer: srv.URL, Token: "valid-token", CAPEM: string(caPEM),
	})
	if err != nil {
		t.Fatalf("test candidate: %v", err)
	}
	if res.Status != domain.KubeTestStatusOK {
		t.Fatalf("forbidden access-review result = %+v, want reachable", res)
	}
	// An actually invalid token still fails with 401.
	res, err = svc.TestCandidate(context.Background(), CandidateInput{
		AuthType: domain.KubeClusterAuthAPIToken, APIServer: srv.URL, Token: "invalid-token", CAPEM: string(caPEM),
	})
	if err != nil {
		t.Fatalf("test invalid candidate: %v", err)
	}
	if res.Status != domain.KubeTestStatusError {
		t.Fatalf("invalid token result = %+v, want error", res)
	}
}

func TestNormalizeAPIServerRejectsMalformedHosts(t *testing.T) {
	invalid := []string{
		"https://:443",
		"https://host:",
		"https://host:0",
		"https://host:65536",
		"https://host:abc",
		"https://host:443/path",
		"http://host:443",
		"https://user@host:443",
		"https://host:443?x=1",
	}
	for _, raw := range invalid {
		if got, err := normalizeAPIServer(raw); err == nil {
			t.Errorf("normalizeAPIServer(%q) = %q, want error", raw, got)
		}
	}
	valid := map[string]string{
		"https://host:6443":   "https://host:6443",
		"https://host/":       "https://host",
		"https://[::1]:6443":  "https://[::1]:6443",
		"https://api.example": "https://api.example",
	}
	for raw, want := range valid {
		got, err := normalizeAPIServer(raw)
		if err != nil || got != want {
			t.Errorf("normalizeAPIServer(%q) = %q, %v; want %q", raw, got, err, want)
		}
	}
}

func TestCreateWithTokenIsAtomicWhenCredentialInsertFails(t *testing.T) {
	_, apiServer, caPEM := newAuthKube(t, "token-one")
	svc, sqlDB := newTestRegistry(t, nil)
	ctx := context.Background()
	if _, err := sqlDB.ExecContext(ctx, `CREATE FUNCTION fail_kube_credential_insert() RETURNS trigger
		LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'injected credential failure'; END $$`); err != nil {
		t.Fatalf("create failure function: %v", err)
	}
	if _, err := sqlDB.ExecContext(ctx, `CREATE TRIGGER fail_kube_credential_insert
		BEFORE INSERT ON kube_cluster_credentials FOR EACH ROW
		EXECUTE FUNCTION fail_kube_credential_insert()`); err != nil {
		t.Fatalf("create failure trigger: %v", err)
	}
	_, err := svc.CreateWithToken(ctx, "", CreateTokenInput{
		Name: "atomic", APIServer: apiServer, Token: "token-one", CAPEM: caPEM,
	})
	if err == nil {
		t.Fatal("create succeeded despite credential insert failure")
	}
	var count int
	if err := sqlDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM kube_clusters WHERE name = 'atomic'`).Scan(&count); err != nil {
		t.Fatalf("count clusters: %v", err)
	}
	if count != 0 {
		t.Fatalf("failed create left %d orphan cluster rows", count)
	}
}
