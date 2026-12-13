package kagent

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
	"github.com/mingjiezxc/a2a-agent-hub/internal/testutil"
)

func TestHandlersRequireAdmin(t *testing.T) {
	env := newSyncEnv(t)
	mux := http.NewServeMux()
	env.svc.Register(mux)

	rec := testutil.DoJSON(t, mux, http.MethodGet, "/api/kagent/config", nil, nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous status = %d, want 401", rec.Code)
	}

	member := testutil.SeedUser(t, env.db, domain.RoleMember)
	memberHandler := testutil.WithPrincipal(mux, testutil.Principal(member))
	rec = testutil.DoJSON(t, memberHandler, http.MethodGet, "/api/kagent/config", nil, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("member status = %d, want 403", rec.Code)
	}
}

func TestHandlersCreateAndValidate(t *testing.T) {
	env := newSyncEnv(t)
	mux := http.NewServeMux()
	env.svc.Register(mux)
	adminHandler := testutil.WithPrincipal(mux, testutil.Principal(env.actor.User))

	rec := testutil.DoJSON(t, adminHandler, http.MethodGet, "/api/kagent/config", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("config status = %d body=%s", rec.Code, rec.Body.String())
	}
	envelope := testutil.ReadEnvelope(t, rec)
	raw, err := json.Marshal(envelope.Data)
	if err != nil {
		t.Fatal(err)
	}
	var view ConfigView
	if err := json.Unmarshal(raw, &view); err != nil {
		t.Fatal(err)
	}
	if !view.InCluster || view.DefaultNamespace != "kagent" {
		t.Fatalf("config = %+v", view)
	}

	// An invalid controller URL is a 400, not a panic.
	rec = testutil.DoJSON(t, adminHandler, http.MethodPost, "/api/kagent/sources", map[string]any{
		"name": "bad", "namespace": "kagent", "controller_url": "not-a-url",
	}, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid create status = %d body=%s", rec.Code, rec.Body.String())
	}

	// A valid source is created; sync is skipped so the fake controller is not
	// needed for this handler path.
	rec = testutil.DoJSON(t, adminHandler, http.MethodPost, "/api/kagent/sources", map[string]any{
		"name": "kagent test", "namespace": "kagent", "controller_url": env.controller.URL,
		"sync": false,
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create status = %d body=%s", rec.Code, rec.Body.String())
	}
}
