package mcp

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/mingjiezxc/a2a-agent-hub/internal/db"
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
	"github.com/mingjiezxc/a2a-agent-hub/internal/secrets"
	"github.com/mingjiezxc/a2a-agent-hub/internal/testutil"
)

func TestUpstreamServerCRUDRoutes(t *testing.T) {
	sqlDB := testutil.NewDB(t)
	admin := testutil.SeedUser(t, sqlDB, domain.RoleAdmin)
	member := testutil.SeedUser(t, sqlDB, domain.RoleMember)
	agent := testutil.SeedAgent(t, sqlDB, "Research Agent")
	cfg := testutil.NewConfig(t)
	box, err := secrets.New(cfg.EncryptionKey)
	if err != nil {
		t.Fatalf("secrets box: %v", err)
	}
	agents := &fakeAgents{agents: []domain.Agent{agent}}
	svc := NewUpstreamService(UpstreamOptions{
		DB: sqlDB, Box: box, Cfg: cfg, Agents: agents,
		Logger: testutil.NewLogger(), Version: "test",
	})
	mux := http.NewServeMux()
	svc.Register(mux)
	adminH := testutil.WithPrincipal(mux, testutil.Principal(admin))
	memberH := testutil.WithPrincipal(mux, testutil.Principal(member))

	upstream := newFakeUpstream(t)
	defer upstream.Close()

	// Create: headers are encrypted at rest and never echoed.
	rec := testutil.DoJSON(t, adminH, http.MethodPost, "/api/agents/"+agent.ID+"/mcp-servers", map[string]any{
		"name":    "fake",
		"url":     upstream.URL,
		"headers": map[string]string{"Authorization": "Bearer topsecret"},
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("create status = %d body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "topsecret") || strings.Contains(rec.Body.String(), "headers_enc") {
		t.Fatalf("create response leaked headers: %s", rec.Body.String())
	}
	created := testutil.ReadEnvelope(t, rec).Data.(map[string]any)
	id, _ := created["id"].(string)
	if id == "" || created["agent_id"] != agent.ID || created["name"] != "fake" || created["enabled"] != true {
		t.Fatalf("created = %#v", created)
	}

	stored, err := db.GetMCPServer(context.Background(), sqlDB, id)
	if err != nil {
		t.Fatalf("load stored server: %v", err)
	}
	if !strings.HasPrefix(stored.HeadersEnc, "v1:") {
		t.Fatalf("headers not encrypted: %q", stored.HeadersEnc)
	}
	plain, err := box.Decrypt(stored.HeadersEnc)
	if err != nil || !strings.Contains(plain, "topsecret") {
		t.Fatalf("decrypted headers = %q err=%v", plain, err)
	}

	// List.
	rec = testutil.DoJSON(t, adminH, http.MethodGet, "/api/agents/"+agent.ID+"/mcp-servers", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list status = %d", rec.Code)
	}
	items := testutil.ReadEnvelope(t, rec).Data.([]any)
	if len(items) != 1 || items[0].(map[string]any)["id"] != id {
		t.Fatalf("list = %#v", items)
	}

	// Refresh fetches the upstream catalogue.
	rec = testutil.DoJSON(t, adminH, http.MethodPost, "/api/mcp-servers/"+id+"/refresh", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("refresh status = %d body=%s", rec.Code, rec.Body.String())
	}
	refreshed := testutil.ReadEnvelope(t, rec).Data.(map[string]any)
	tools, _ := refreshed["tools"].([]any)
	if len(tools) != 1 || tools[0].(map[string]any)["name"] != "echo" {
		t.Fatalf("refreshed tools = %#v", refreshed["tools"])
	}
	if refreshed["tools_refreshed_at"] == nil {
		t.Fatalf("tools_refreshed_at missing: %#v", refreshed)
	}

	// Patch keeps omitted fields.
	rec = testutil.DoJSON(t, adminH, http.MethodPatch, "/api/mcp-servers/"+id, map[string]any{
		"name": "fake-renamed",
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("patch status = %d body=%s", rec.Code, rec.Body.String())
	}
	patched := testutil.ReadEnvelope(t, rec).Data.(map[string]any)
	if patched["name"] != "fake-renamed" || patched["url"] != upstream.URL {
		t.Fatalf("patched = %#v", patched)
	}

	// Duplicate name conflicts.
	rec = testutil.DoJSON(t, adminH, http.MethodPost, "/api/agents/"+agent.ID+"/mcp-servers", map[string]any{
		"name": "fake-renamed", "url": upstream.URL,
	}, nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("duplicate create status = %d, want 409 (body=%s)", rec.Code, rec.Body.String())
	}

	// Validation and authorization failures.
	rec = testutil.DoJSON(t, adminH, http.MethodPost, "/api/agents/"+agent.ID+"/mcp-servers", map[string]any{
		"name": "bad", "url": "ftp://example.com",
	}, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad url status = %d, want 400", rec.Code)
	}
	rec = testutil.DoJSON(t, adminH, http.MethodPost, "/api/agents/ag_missing/mcp-servers", map[string]any{
		"name": "x", "url": upstream.URL,
	}, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("missing agent status = %d, want 404", rec.Code)
	}
	rec = testutil.DoJSON(t, memberH, http.MethodGet, "/api/agents/"+agent.ID+"/mcp-servers", nil, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("member list status = %d, want 403", rec.Code)
	}

	// Delete.
	rec = testutil.DoJSON(t, adminH, http.MethodDelete, "/api/mcp-servers/"+id, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete status = %d body=%s", rec.Code, rec.Body.String())
	}
	rec = testutil.DoJSON(t, adminH, http.MethodGet, "/api/agents/"+agent.ID+"/mcp-servers", nil, nil)
	if items := testutil.ReadEnvelope(t, rec).Data.([]any); len(items) != 0 {
		t.Fatalf("servers after delete = %#v", items)
	}
}

func TestUpstreamRefreshFailure(t *testing.T) {
	sqlDB := testutil.NewDB(t)
	admin := testutil.SeedUser(t, sqlDB, domain.RoleAdmin)
	agent := testutil.SeedAgent(t, sqlDB, "Agent")
	cfg := testutil.NewConfig(t)
	box, _ := secrets.New(cfg.EncryptionKey)
	svc := NewUpstreamService(UpstreamOptions{
		DB: sqlDB, Box: box, Cfg: cfg, Agents: &fakeAgents{agents: []domain.Agent{agent}},
		Logger: testutil.NewLogger(), Version: "test",
	})
	mux := http.NewServeMux()
	svc.Register(mux)
	h := testutil.WithPrincipal(mux, testutil.Principal(admin))

	// Port 1 is closed; refresh must report an upstream error, not hang.
	rec := testutil.DoJSON(t, h, http.MethodPost, "/api/agents/"+agent.ID+"/mcp-servers", map[string]any{
		"name": "down", "url": "http://127.0.0.1:1/mcp",
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("create status = %d body=%s", rec.Code, rec.Body.String())
	}
	id := testutil.ReadEnvelope(t, rec).Data.(map[string]any)["id"].(string)
	rec = testutil.DoJSON(t, h, http.MethodPost, "/api/mcp-servers/"+id+"/refresh", nil, nil)
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("refresh down status = %d, want 502 (body=%s)", rec.Code, rec.Body.String())
	}
}

func TestToolNameSlugs(t *testing.T) {
	agent := domain.Agent{ID: "ag_1", Name: "Research Agent"}
	srv := domain.MCPServer{Name: "web-search.v2"}
	got := upstreamToolName(agent, srv, "find.thing")
	if got != "mcp__research_agent__web-search.v2__find.thing" {
		t.Fatalf("tool name = %q", got)
	}
	unnamed := domain.Agent{ID: "ag_1"}
	if got := upstreamToolName(unnamed, srv, "x"); !strings.HasPrefix(got, "mcp__ag_1__") {
		t.Fatalf("unnamed agent tool = %q", got)
	}
	long := upstreamToolName(domain.Agent{ID: "a"}, srv, strings.Repeat("t", 200))
	if len(long) > 128 {
		t.Fatalf("long tool name length = %d", len(long))
	}
	if slugify("  ") != "x" {
		t.Fatalf("empty slug = %q", slugify("  "))
	}
}

func TestUpstreamCreateRejectsBlockedURLs(t *testing.T) {
	sqlDB := testutil.NewDB(t)
	agent := testutil.SeedAgent(t, sqlDB, "Research Agent")
	box, _ := secrets.New(testutil.NewConfig(t).EncryptionKey)

	t.Run("cloud metadata is always blocked", func(t *testing.T) {
		cfg := testutil.NewConfig(t)
		cfg.MCPAllowPrivate = true
		svc := NewUpstreamService(UpstreamOptions{DB: sqlDB, Box: box, Cfg: cfg, Logger: testutil.NewLogger()})
		_, err := svc.Create(context.Background(), agent.ID, MCPServerInput{
			Name: "meta", URL: "http://169.254.169.254/mcp",
		})
		if err == nil {
			t.Fatal("metadata URL was accepted")
		}
	})

	t.Run("loopback blocked when private hosts are disabled", func(t *testing.T) {
		cfg := testutil.NewConfig(t)
		cfg.MCPAllowPrivate = false
		svc := NewUpstreamService(UpstreamOptions{DB: sqlDB, Box: box, Cfg: cfg, Logger: testutil.NewLogger()})
		_, err := svc.Create(context.Background(), agent.ID, MCPServerInput{
			Name: "loop", URL: "http://127.0.0.1:9999/mcp",
		})
		if err == nil {
			t.Fatal("loopback URL was accepted")
		}
	})
}
