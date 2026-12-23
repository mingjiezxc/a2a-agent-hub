package agents

import (
	"net/http"
	"strings"
	"testing"

	"github.com/mingjiezxc/a2a-agent-hub/internal/audit"
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
)

func TestA2ACLIAdminEndpoints(t *testing.T) {
	env := newTestEnv(t)
	const agentID = "ag_a2a_cli"
	seedAgentWithStatus(t, env.db, agentID, "A2A CLI Agent", domain.AgentStatusOnline)
	path := "/api/agents/" + agentID + "/a2a-cli"

	t.Run("members cannot read or change the switch", func(t *testing.T) {
		for _, method := range []string{http.MethodGet, http.MethodPut} {
			var body any
			if method == http.MethodPut {
				body = map[string]any{"enabled": true}
			}
			rec := doJSON(t, env.mux, env.member, method, path, body)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("%s status = %d, want 403", method, rec.Code)
			}
		}
	})

	rec := doJSON(t, env.mux, env.admin, http.MethodGet, path, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET status = %d body=%s", rec.Code, rec.Body.String())
	}
	var cfg A2ACLIConfig
	decodeEnvelopeData(t, rec, &cfg)
	if !cfg.Enabled {
		t.Fatal("new agent must be enabled by default")
	}
	if cfg.CardURL != "http://127.0.0.1:8788/a2a/agents/"+agentID+"/.well-known/agent-card.json" {
		t.Fatalf("card url = %q", cfg.CardURL)
	}
	if cfg.RPCURL != "http://127.0.0.1:8788/a2a/agents/"+agentID+"/rpc" {
		t.Fatalf("rpc url = %q", cfg.RPCURL)
	}
	joined := strings.Join(cfg.RequiredScopes, ",")
	if joined != "agents:read,chat:write,tasks:read" {
		t.Fatalf("required scopes = %q", joined)
	}

	rec = doJSON(t, env.mux, env.admin, http.MethodPut, path, map[string]any{"enabled": false})
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT status = %d body=%s", rec.Code, rec.Body.String())
	}
	decodeEnvelopeData(t, rec, &cfg)
	if cfg.Enabled {
		t.Fatal("PUT did not disable the endpoint")
	}
	var enabled bool
	if err := env.db.QueryRow(`SELECT a2a_cli_enabled FROM agents WHERE id = ?`, agentID).Scan(&enabled); err != nil {
		t.Fatal(err)
	}
	if enabled {
		t.Fatal("database flag was not updated to false")
	}
	found := false
	for _, event := range env.recorder.events {
		if event.Action == audit.ActionAgentA2ACLIUpdate && event.TargetID == agentID {
			found = true
		}
	}
	if !found {
		t.Fatal("missing A2A CLI audit event")
	}

	rec = doJSON(t, env.mux, env.admin, http.MethodPut, path, map[string]any{"enabled": true})
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT status = %d body=%s", rec.Code, rec.Body.String())
	}
	decodeEnvelopeData(t, rec, &cfg)
	if !cfg.Enabled {
		t.Fatal("PUT did not enable the endpoint")
	}
	if err := env.db.QueryRow(`SELECT a2a_cli_enabled FROM agents WHERE id = ?`, agentID).Scan(&enabled); err != nil {
		t.Fatal(err)
	}
	if !enabled {
		t.Fatal("database flag was not updated to true")
	}

	if rec := doJSON(t, env.mux, env.admin, http.MethodPut, path, map[string]any{}); rec.Code != http.StatusBadRequest {
		t.Fatalf("empty PUT status = %d, want 400", rec.Code)
	}
	if rec := doJSON(t, env.mux, env.admin, http.MethodGet, "/api/agents/ag_missing/a2a-cli", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("missing agent status = %d, want 404", rec.Code)
	}
}
