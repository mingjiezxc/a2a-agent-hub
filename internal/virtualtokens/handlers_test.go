package virtualtokens

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mingjiezxc/a2a-agent-hub/internal/auth"
	"github.com/mingjiezxc/a2a-agent-hub/internal/testutil"
)

func TestAdminHandlers(t *testing.T) {
	env := newTestEnv(t)
	mux := http.NewServeMux()
	env.svc.Register(mux)
	admin := testutil.WithPrincipal(mux, testutil.Principal(env.admin))

	if rec := testutil.DoJSON(t, mux, http.MethodGet, "/api/virtual-tokens", nil, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous GET status = %d, want 401", rec.Code)
	}
	if rec := testutil.DoJSON(t, admin, http.MethodGet, "/api/virtual-tokens", nil, nil); rec.Code != http.StatusOK {
		t.Fatalf("admin GET status = %d body=%s", rec.Code, rec.Body.String())
	}
	member := testutil.WithPrincipal(mux, testutil.Principal(env.member))
	if rec := testutil.DoJSON(t, member, http.MethodGet, "/api/virtual-tokens", nil, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("member GET status = %d, want 403", rec.Code)
	}
	tokenPrincipal := auth.Principal{User: env.admin, TokenID: "vt_other", Via: auth.ViaVirtualToken}
	withToken := testutil.WithPrincipal(mux, tokenPrincipal)
	if rec := testutil.DoJSON(t, withToken, http.MethodGet, "/api/virtual-tokens", nil, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("token GET status = %d, want 403", rec.Code)
	}

	create := testutil.DoJSON(t, admin, http.MethodPost, "/api/virtual-tokens", map[string]any{
		"name": "Ops Webhook", "agent_ids": []string{env.agentA.ID},
	}, nil)
	if create.Code != http.StatusOK {
		t.Fatalf("create status = %d body=%s", create.Code, create.Body.String())
	}
	if got := create.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("create Cache-Control = %q, want no-store", got)
	}
	var createdEnvelope struct {
		Data Created `json:"data"`
	}
	if err := json.Unmarshal(create.Body.Bytes(), &createdEnvelope); err != nil {
		t.Fatalf("decode create: %v", err)
	}
	created := createdEnvelope.Data
	if !strings.HasPrefix(created.Token, TokenPrefix) || created.ID == "" {
		t.Fatalf("created response = %+v", created)
	}

	list := testutil.DoJSON(t, admin, http.MethodGet, "/api/virtual-tokens", nil, nil)
	if list.Code != http.StatusOK {
		t.Fatalf("list status = %d body=%s", list.Code, list.Body.String())
	}
	if got := list.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("list Cache-Control = %q, want no-store", got)
	}
	if strings.Contains(list.Body.String(), created.Token) || strings.Contains(list.Body.String(), `"token"`) {
		t.Fatal("list response exposed a token")
	}

	patch := testutil.DoJSON(t, admin, http.MethodPatch, "/api/virtual-tokens/"+created.ID, map[string]any{
		"name": "Renamed", "agent_ids": []string{env.agentB.ID},
	}, nil)
	if patch.Code != http.StatusOK {
		t.Fatalf("patch status = %d body=%s", patch.Code, patch.Body.String())
	}
	if !strings.Contains(patch.Body.String(), "Renamed") || !strings.Contains(patch.Body.String(), env.agentB.ID) {
		t.Fatalf("patch response = %s", patch.Body.String())
	}
	if strings.Contains(patch.Body.String(), created.Token) {
		t.Fatal("patch response exposed the secret")
	}

	del := testutil.DoJSON(t, admin, http.MethodDelete, "/api/virtual-tokens/"+created.ID, nil, nil)
	if del.Code != http.StatusOK {
		t.Fatalf("delete status = %d body=%s", del.Code, del.Body.String())
	}
	if !strings.Contains(del.Body.String(), `"revoked":true`) {
		t.Fatalf("delete response = %s", del.Body.String())
	}
	again := testutil.DoJSON(t, admin, http.MethodDelete, "/api/virtual-tokens/"+created.ID, nil, nil)
	if again.Code != http.StatusNotFound {
		t.Fatalf("second delete status = %d, want 404", again.Code)
	}

	bad := testutil.DoJSON(t, admin, http.MethodPost, "/api/virtual-tokens", map[string]any{
		"name": "No agents",
	}, nil)
	if bad.Code != http.StatusBadRequest {
		t.Fatalf("create without agents status = %d, want 400", bad.Code)
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/virtual-tokens", nil)
	env.svc.handleList(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("direct unauthenticated handler status = %d, want 401", rec.Code)
	}
}
