package seed

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/mingjiezxc/a2a-agent-hub/internal/a2a"
	"github.com/mingjiezxc/a2a-agent-hub/internal/agents"
	"github.com/mingjiezxc/a2a-agent-hub/internal/audit"
	"github.com/mingjiezxc/a2a-agent-hub/internal/db"
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
	"github.com/mingjiezxc/a2a-agent-hub/internal/secrets"
	"github.com/mingjiezxc/a2a-agent-hub/internal/testutil"
)

// TestRunAgainstPostgres drives the real agents.Service and LarkAppRepo on a
// throwaway schema: the fake store proves the decision logic, this proves the
// SQL path (insert, auth encryption, app binding) the Kubernetes job uses.
// TEST_DATABASE_URL is required; the test skips on a machine without it.
func TestRunAgainstPostgres(t *testing.T) {
	if os.Getenv("TEST_DATABASE_URL") == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	sqlDB := testutil.NewDB(t)

	cfg := testutil.NewConfig(t)
	cfg.A2ACardTimeout = 300 * time.Millisecond
	box, err := secrets.New(cfg.EncryptionKey)
	if err != nil {
		t.Fatalf("box: %v", err)
	}
	factory := a2a.NewFactory(a2a.Config{
		AllowPrivate: true,
		CardTimeout:  cfg.A2ACardTimeout,
		TurnTimeout:  cfg.A2ATurnTimeout,
	})
	svc := agents.NewService(agents.Deps{
		DB: sqlDB, Box: box, A2A: factory, Audit: audit.Noop{}, Config: cfg,
	})
	larkRepo := db.NewLarkAppRepo(sqlDB)

	secretEnc, err := box.Encrypt("app-secret")
	if err != nil {
		t.Fatalf("encrypt app secret: %v", err)
	}
	if _, err := larkRepo.Create(context.Background(), domain.LarkApp{
		ID: domain.NewID("la"), Name: "A2A Agent Hub", AppID: "cli_pg_test",
		AppSecretEnc: secretEnc, Mode: "ws", Brand: "feishu",
		UseForLogin: true, Enabled: true, Status: domain.LarkAppStatusInactive,
	}); err != nil {
		t.Fatalf("create app: %v", err)
	}

	// Unreachable endpoints keep the card resolution fast; the rows are still
	// registered (status=error) which is what the seed guarantees.
	manifest := Manifest{
		BaseURL:      "http://127.0.0.1:1",
		DefaultAgent: "second",
		Agents:       []AgentSpec{{Name: "first"}, {Name: "second"}},
	}
	deps := Deps{
		Agents: svc, Lark: larkRepo,
		Actor: agents.Actor{ActorType: "system", UserAgent: "seed-agents-test"},
	}
	opts := Options{
		Manifest: manifest,
		Keys:     map[string]string{"first": "token-first", "second": "token-second"},
		AppID:    "cli_pg_test",
	}

	res, err := Run(context.Background(), deps, opts)
	if err != nil {
		t.Fatalf("first run: %v", err)
	}
	if res.Created != 2 || len(res.Bound) != 2 || !res.BindingChanged {
		t.Fatalf("first run = %+v", res)
	}

	// Rows land with the encrypted bearer and an online/error status.
	rows, err := svc.List(context.Background())
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("agents = %d, want 2", len(rows))
	}
	for _, a := range rows {
		if a.AuthType != a2a.AuthBearer {
			t.Fatalf("agent %s auth = %q", a.Name, a.AuthType)
		}
		plain, err := svc.Auth(context.Background(), &a)
		if err != nil {
			t.Fatalf("auth %s: %v", a.Name, err)
		}
		if plain.Token == "" {
			t.Fatalf("agent %s lost its token", a.Name)
		}
	}

	// The second run converges and reports nothing to do.
	res, err = Run(context.Background(), deps, opts)
	if err != nil {
		t.Fatalf("second run: %v", err)
	}
	if res.Created != 0 || res.Updated != 0 || res.Unchanged != 2 || res.BindingChanged {
		t.Fatalf("second run = %+v", res)
	}
	rows, err = svc.List(context.Background())
	if err != nil {
		t.Fatalf("list after rerun: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("agents after rerun = %d, want 2", len(rows))
	}

	app, err := larkRepo.GetByAppID(context.Background(), "cli_pg_test")
	if err != nil {
		t.Fatalf("load app: %v", err)
	}
	bound := parseAgentIDs(app.AgentIDsJSON)
	if len(bound) != 2 {
		t.Fatalf("app bindings = %v", bound)
	}
	if app.DefaultAgentID == "" || app.DefaultAgentID != res.DefaultAgentID {
		t.Fatalf("app default = %q, result default = %q", app.DefaultAgentID, res.DefaultAgentID)
	}
}
