package kagent

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func newTestClient(t *testing.T, handler http.Handler) (*Client, *httptest.Server) {
	t.Helper()
	srv := httptest.NewTLSServer(handler)
	t.Cleanup(srv.Close)
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	client, err := NewClient(ClientConfig{
		APIServer: srv.URL,
		Namespace: "kagent",
		Token:     func() (string, error) { return "test-token", nil },
		RootCAs:   pool,
		Timeout:   2 * time.Second,
	})
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	return client, srv
}

func TestClientPaginationAndHeaders(t *testing.T) {
	var paths []string
	client, _ := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer test-token" {
			t.Errorf("authorization = %q", got)
		}
		paths = append(paths, r.URL.Path+"?"+r.URL.RawQuery)
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Query().Get("continue") == "" {
			_, _ = w.Write([]byte(`{"metadata":{"continue":"next-page"},"items":[{"metadata":{"name":"a"}}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"metadata":{},"items":[{"metadata":{"name":"b"}}]}`))
	}))

	items, err := client.List(context.Background(), "agents")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("items = %d, want 2", len(items))
	}
	var names []string
	for _, raw := range items {
		var obj struct {
			Metadata struct {
				Name string `json:"name"`
			} `json:"metadata"`
		}
		if err := json.Unmarshal(raw, &obj); err != nil {
			t.Fatal(err)
		}
		names = append(names, obj.Metadata.Name)
	}
	if strings.Join(names, ",") != "a,b" {
		t.Fatalf("names = %v", names)
	}
	if len(paths) != 2 || !strings.Contains(paths[0], "/apis/api.kagent.dev/v1alpha3/namespaces/kagent/agents") {
		t.Fatalf("paths = %v", paths)
	}
	if !strings.Contains(paths[1], "continue=next-page") {
		t.Fatalf("second page = %q", paths[1])
	}
}

func TestClientErrorMapping(t *testing.T) {
	for _, tc := range []struct {
		status int
		want   string
	}{
		{http.StatusUnauthorized, "401"},
		{http.StatusForbidden, "403"},
		{http.StatusNotFound, "404"},
		{http.StatusInternalServerError, "500"},
	} {
		client, _ := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(tc.status)
			_, _ = w.Write([]byte(`{"message":"nope"}`))
		}))
		_, err := client.List(context.Background(), "agents")
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("status %d: err = %v", tc.status, err)
		}
	}
}

func TestNewClientRejectsPlainHTTP(t *testing.T) {
	if _, err := NewClient(ClientConfig{
		APIServer: "http://kubernetes.default.svc",
		Namespace: "kagent",
		Token:     func() (string, error) { return "x", nil },
	}); err == nil {
		t.Fatal("plain http must be rejected")
	}
}
