package kubeadmin

import (
	"context"
	"database/sql"
	"testing"

	"github.com/mingjiezxc/a2a-agent-hub/internal/audit"
	"github.com/mingjiezxc/a2a-agent-hub/internal/kubecluster"
	"github.com/mingjiezxc/a2a-agent-hub/internal/secrets"
	"github.com/mingjiezxc/a2a-agent-hub/internal/testutil"
)

// kubeTestEnv wires a real cluster registry and encrypted credential against a
// fake Kubernetes API server. Tests then have a genuine cluster id to scope
// requests with.
type kubeTestEnv struct {
	svc       *Service
	db        *sql.DB
	clusters  *kubecluster.Service
	clusterID string
	base      string
}

func newKubeTestEnv(t *testing.T, apiServer, caPEM string, discovery, write []string) *kubeTestEnv {
	t.Helper()
	sqlDB := testutil.NewDB(t)
	cfg := testutil.NewConfig(t)
	box, err := secrets.New(cfg.EncryptionKey)
	if err != nil {
		t.Fatalf("secrets box: %v", err)
	}
	clusters := kubecluster.NewService(kubecluster.Deps{
		DB: sqlDB, Box: box, Config: cfg, Logger: testutil.NewLogger(),
	})
	if err := clusters.EnsureBuiltin(context.Background()); err != nil {
		t.Fatalf("ensure builtin cluster: %v", err)
	}
	c, err := clusters.CreateWithToken(context.Background(), "", kubecluster.CreateTokenInput{
		Name: "primary", APIServer: apiServer, Token: "test-token", CAPEM: caPEM,
		DiscoveryNamespaces: discovery, WriteNamespaces: write,
	})
	if err != nil {
		t.Fatalf("create test cluster: %v", err)
	}
	svc := NewService(Deps{
		DB: sqlDB, Clusters: clusters, Audit: audit.Noop{}, Config: cfg, Logger: testutil.NewLogger(),
	})
	return &kubeTestEnv{
		svc: svc, db: sqlDB, clusters: clusters, clusterID: c.ID,
		base: "/api/kube/clusters/" + c.ID,
	}
}

func (e *kubeTestEnv) scoped(t *testing.T) *Service {
	t.Helper()
	scoped, err := e.svc.forCluster(context.Background(), e.clusterID)
	if err != nil {
		t.Fatalf("scope service: %v", err)
	}
	return scoped
}

func (e *kubeTestEnv) addCluster(t *testing.T, name, apiServer, caPEM string, discovery, write []string) string {
	t.Helper()
	c, err := e.clusters.CreateWithToken(context.Background(), "", kubecluster.CreateTokenInput{
		Name: name, APIServer: apiServer, Token: "test-token", CAPEM: caPEM,
		DiscoveryNamespaces: discovery, WriteNamespaces: write,
	})
	if err != nil {
		t.Fatalf("add test cluster: %v", err)
	}
	return c.ID
}
