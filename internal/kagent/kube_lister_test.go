package kagent

import (
	"context"
	"crypto/x509"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mingjiezxc/a2a-agent-hub/internal/kube"
)

func TestKubeListerUsesClusterClientAndNamespacedKagentPath(t *testing.T) {
	var gotPath, gotAuth string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"kind":"AgentList","items":[{"metadata":{"name":"demo","namespace":"kagent"}}]}`)
	}))
	defer srv.Close()
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	client, err := kube.NewClient(kube.Config{
		APIServer: srv.URL, RootCAs: pool,
		Token: func() (string, error) { return "cluster-token", nil },
	})
	if err != nil {
		t.Fatalf("new kube client: %v", err)
	}
	lister := &kubeLister{client: client, namespace: "kagent"}
	items, err := lister.List(context.Background(), "agents")
	if err != nil {
		t.Fatalf("list agents: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("items = %d, want 1", len(items))
	}
	if gotPath != "/apis/api.kagent.dev/v1alpha3/namespaces/kagent/agents" {
		t.Fatalf("list path = %q", gotPath)
	}
	if gotAuth != "Bearer cluster-token" {
		t.Fatalf("authorization = %q", gotAuth)
	}
	if !strings.Contains(string(items[0]), `"name":"demo"`) {
		t.Fatalf("raw item = %s", items[0])
	}
}
