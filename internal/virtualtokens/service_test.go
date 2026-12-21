package virtualtokens

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/mingjiezxc/a2a-agent-hub/internal/apperr"
	"github.com/mingjiezxc/a2a-agent-hub/internal/audit"
	"github.com/mingjiezxc/a2a-agent-hub/internal/auth"
	"github.com/mingjiezxc/a2a-agent-hub/internal/db"
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
	"github.com/mingjiezxc/a2a-agent-hub/internal/secrets"
	"github.com/mingjiezxc/a2a-agent-hub/internal/testutil"
)

type recordingAudit struct {
	events []audit.Event
}

func (r *recordingAudit) Record(_ context.Context, e audit.Event) error {
	r.events = append(r.events, e)
	return nil
}

type stubAgents struct {
	byID map[string]domain.Agent
}

func (s *stubAgents) Get(_ context.Context, id string) (*domain.Agent, error) {
	a, ok := s.byID[id]
	if !ok {
		return nil, apperr.NotFound("Agent 不存在")
	}
	return &a, nil
}

type testEnv struct {
	svc    *Service
	db     *sql.DB
	admin  domain.User
	member domain.User
	agentA domain.Agent
	agentB domain.Agent
	agentC domain.Agent
	agents *stubAgents
	audit  *recordingAudit
	now    time.Time
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	sqlDB := testutil.NewDB(t)
	admin := testutil.SeedUser(t, sqlDB, domain.RoleAdmin)
	member := testutil.SeedUser(t, sqlDB, domain.RoleMember)
	agentA := testutil.SeedAgent(t, sqlDB, "Agent A")
	agentB := testutil.SeedAgent(t, sqlDB, "Agent B")
	agentC := testutil.SeedAgent(t, sqlDB, "Agent C")
	agents := &stubAgents{byID: map[string]domain.Agent{
		agentA.ID: agentA, agentB.ID: agentB, agentC.ID: agentC,
	}}
	rec := &recordingAudit{}
	env := &testEnv{
		svc: New(sqlDB, agents, rec), db: sqlDB, admin: admin, member: member,
		agentA: agentA, agentB: agentB, agentC: agentC, agents: agents,
		audit: rec, now: time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC),
	}
	env.svc.SetClock(func() time.Time { return env.now })
	return env
}

func (e *testEnv) create(t *testing.T, agentIDs ...string) Created {
	t.Helper()
	created, err := e.svc.Create(context.Background(), e.admin, CreateInput{
		Name: "Ops Webhook", AgentIDs: agentIDs,
	})
	if err != nil {
		t.Fatalf("create virtual token: %v", err)
	}
	return created
}

func TestCreateAndVerifyVirtualToken(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()

	created, err := env.svc.Create(ctx, env.admin, CreateInput{
		Name:     "  Ops Webhook  ",
		AgentIDs: []string{env.agentB.ID, env.agentA.ID, env.agentA.ID},
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if !strings.HasPrefix(created.Token, TokenPrefix) {
		t.Fatalf("token prefix = %q", created.Token)
	}
	parts := strings.SplitN(created.Token, "_", 3)
	if len(parts) != 3 || parts[0] != tokenRoot || len(parts[1]) != 8 || len(parts[2]) != 43 {
		t.Fatalf("unexpected token format")
	}
	if created.Prefix != parts[0]+"_"+parts[1] {
		t.Fatalf("prefix = %q, want derived prefix", created.Prefix)
	}
	if created.Name != "Ops Webhook" {
		t.Fatalf("name = %q, want trimmed", created.Name)
	}
	if len(created.AgentIDs) != 2 || created.AgentIDs[0] != env.agentA.ID || created.AgentIDs[1] != env.agentB.ID {
		t.Fatalf("agent grants = %v", created.AgentIDs)
	}
	if created.Token == "" || created.ID == "" {
		t.Fatal("created token or id is empty")
	}

	stored, err := db.GetVirtualTokenByID(ctx, env.db, created.ID)
	if err != nil {
		t.Fatalf("load stored token: %v", err)
	}
	if stored.TokenHash != secrets.HashToken(created.Token) {
		t.Fatal("stored hash does not match the token")
	}
	if strings.Contains(stored.TokenHash, created.Token) || stored.TokenHash == created.Token {
		t.Fatal("plaintext token leaked into storage")
	}
	actor, err := db.GetUserByID(ctx, env.db, stored.ActorUserID)
	if err != nil {
		t.Fatalf("load service actor: %v", err)
	}
	if !actor.IsServiceIdentity() || actor.Role != domain.RoleMember || actor.Status != "active" ||
		actor.Name != "Ops Webhook" {
		t.Fatalf("service actor = %+v", actor)
	}

	events := env.audit.events
	if len(events) != 1 || events[0].Action != audit.ActionVirtualTokenCreate ||
		events[0].Outcome != domain.AuditOutcomeSuccess || events[0].ActorUserID != env.admin.ID {
		t.Fatalf("create audit = %+v", events)
	}
	if strings.Contains(fmt.Sprintf("%+v", events), created.Token) {
		t.Fatal("audit leaked the plaintext token")
	}

	env.now = env.now.Add(2 * time.Minute)
	principal, err := env.svc.Verify(ctx, created.Token)
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if principal.Via != auth.ViaVirtualToken || principal.TokenID != created.ID {
		t.Fatalf("principal = %+v", principal)
	}
	if principal.User.ID != actor.ID || !principal.User.IsServiceIdentity() {
		t.Fatalf("principal user = %+v", principal.User)
	}
	if principal.IsAdmin() {
		t.Fatal("virtual token principal must not be an admin")
	}
	if len(principal.Scopes) != 3 ||
		!principal.HasScope(domain.ScopeAgentsRead) ||
		!principal.HasScope(domain.ScopeChatWrite) ||
		!principal.HasScope(domain.ScopeTasksRead) ||
		principal.HasScope(domain.ScopeMCPTools) {
		t.Fatalf("virtual token scopes = %v", principal.Scopes)
	}
	if !principal.AllowsAgent(env.agentA.ID) || !principal.AllowsAgent(env.agentB.ID) ||
		principal.AllowsAgent(env.agentC.ID) {
		t.Fatalf("principal agent grants = %v", principal.AgentIDs)
	}
	if (auth.Principal{Via: auth.ViaVirtualToken}).AllowsAgent(env.agentA.ID) {
		t.Fatal("an empty virtual-token grant must never mean all agents")
	}
	allowed, err := db.VirtualTokenAllowsAgent(ctx, env.db, actor.ID, env.agentA.ID)
	if err != nil || !allowed {
		t.Fatalf("grant check A = %v, %v", allowed, err)
	}
	allowed, err = db.VirtualTokenAllowsAgent(ctx, env.db, actor.ID, env.agentC.ID)
	if err != nil || allowed {
		t.Fatalf("grant check C = %v, %v", allowed, err)
	}

	reloaded, err := db.GetVirtualTokenByID(ctx, env.db, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.LastUsedAt == nil || !reloaded.LastUsedAt.Equal(env.now) {
		t.Fatalf("last_used_at = %v, want %v", reloaded.LastUsedAt, env.now)
	}

	users, err := db.ListUsers(ctx, env.db)
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range users {
		if u.ID == actor.ID {
			t.Fatal("service actor appeared in the human user list")
		}
	}
	missing, err := db.MissingUserIDs(ctx, env.db, []string{actor.ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(missing) != 1 || missing[0] != actor.ID {
		t.Fatalf("service actor must not be assignable as a user: %v", missing)
	}
}

func TestVerifyRejectsInvalidTokens(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()
	created := env.create(t, env.agentA.ID)

	cases := []string{
		created.Token + "x",
		"not-a-token",
		"ahub_" + strings.Repeat("a", 8) + "_" + strings.Repeat("b", 43),
		TokenPrefix + "deadbeef_" + strings.Repeat("a", 43),
		"ahubvt_short_secret",
	}
	for _, token := range cases {
		if _, err := env.svc.Verify(ctx, token); !errors.Is(err, ErrInvalidToken) {
			t.Fatalf("verify(%q) err = %v, want ErrInvalidToken", token, err)
		}
	}
}

func TestCreateValidation(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()
	tooMany := make([]string, 101)
	for i := range tooMany {
		tooMany[i] = fmt.Sprintf("ag_%03d", i)
	}
	cases := []struct {
		name string
		in   CreateInput
	}{
		{"missing name", CreateInput{AgentIDs: []string{env.agentA.ID}}},
		{"long name", CreateInput{Name: strings.Repeat("名", 101), AgentIDs: []string{env.agentA.ID}}},
		{"missing agents", CreateInput{Name: "x"}},
		{"blank agent ids", CreateInput{Name: "x", AgentIDs: []string{" ", ""}}},
		{"unknown agent", CreateInput{Name: "x", AgentIDs: []string{"ag_missing"}}},
		{"too many agents", CreateInput{Name: "x", AgentIDs: tooMany}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := env.svc.Create(ctx, env.admin, tc.in)
			var ae *apperr.Error
			if !errors.As(err, &ae) || ae.Code != apperr.CodeInvalidRequest {
				t.Fatalf("create err = %v, want invalid request", err)
			}
		})
	}
	var n int
	if err := env.db.QueryRow(`SELECT COUNT(1) FROM virtual_tokens`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("invalid creates stored %d tokens", n)
	}
}

func TestCreateRollsBackActorWhenGrantFails(t *testing.T) {
	env := newTestEnv(t)
	// The stub accepts the agent, but it does not exist in the database, so the
	// grant insert hits the foreign key after the actor and token rows exist.
	env.agents.byID["ag_ghost"] = domain.Agent{ID: "ag_ghost", Name: "Ghost"}
	_, err := env.svc.Create(context.Background(), env.admin, CreateInput{
		Name: "Broken", AgentIDs: []string{"ag_ghost"},
	})
	var ae *apperr.Error
	if !errors.As(err, &ae) || ae.Code != apperr.CodeInvalidRequest {
		t.Fatalf("create err = %v, want invalid request", err)
	}
	var tokens, actors int
	if err := env.db.QueryRow(`SELECT COUNT(1) FROM virtual_tokens`).Scan(&tokens); err != nil {
		t.Fatal(err)
	}
	if err := env.db.QueryRow(`SELECT COUNT(1) FROM users WHERE source = ?`, domain.UserSourceVirtual).Scan(&actors); err != nil {
		t.Fatal(err)
	}
	if tokens != 0 || actors != 0 {
		t.Fatalf("failed create left tokens=%d actors=%d", tokens, actors)
	}
}

func TestUpdateAndRevoke(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()
	created := env.create(t, env.agentA.ID)
	stored, err := db.GetVirtualTokenByID(ctx, env.db, created.ID)
	if err != nil {
		t.Fatal(err)
	}

	env.now = env.now.Add(time.Minute)
	renamed, err := env.svc.Update(ctx, env.admin, created.ID, UpdateInput{Name: stringPtr("Renamed Ops")})
	if err != nil {
		t.Fatalf("rename: %v", err)
	}
	if renamed.Name != "Renamed Ops" || len(renamed.AgentIDs) != 1 || renamed.AgentIDs[0] != env.agentA.ID {
		t.Fatalf("renamed view = %+v", renamed)
	}
	actor, err := db.GetUserByID(ctx, env.db, stored.ActorUserID)
	if err != nil {
		t.Fatal(err)
	}
	if actor.Name != "Renamed Ops" {
		t.Fatalf("actor name = %q, want renamed", actor.Name)
	}

	env.now = env.now.Add(time.Minute)
	regranted, err := env.svc.Update(ctx, env.admin, created.ID, UpdateInput{
		AgentIDs: &[]string{env.agentB.ID, env.agentC.ID},
	})
	if err != nil {
		t.Fatalf("regrant: %v", err)
	}
	if len(regranted.AgentIDs) != 2 || regranted.AgentIDs[0] != env.agentB.ID || regranted.AgentIDs[1] != env.agentC.ID {
		t.Fatalf("regranted agents = %v", regranted.AgentIDs)
	}
	principal, err := env.svc.Verify(ctx, created.Token)
	if err != nil {
		t.Fatalf("verify after regrant: %v", err)
	}
	if principal.AllowsAgent(env.agentA.ID) || !principal.AllowsAgent(env.agentB.ID) ||
		!principal.AllowsAgent(env.agentC.ID) {
		t.Fatalf("principal grants after update = %v", principal.AgentIDs)
	}
	allowed, err := db.VirtualTokenAllowsAgent(ctx, env.db, stored.ActorUserID, env.agentA.ID)
	if err != nil || allowed {
		t.Fatalf("removed grant still allowed: %v, %v", allowed, err)
	}

	if _, err := env.svc.Update(ctx, env.admin, created.ID, UpdateInput{AgentIDs: &[]string{}}); err == nil {
		t.Fatal("clearing all grants must be rejected")
	}
	if _, err := env.svc.Update(ctx, env.admin, created.ID, UpdateInput{}); err == nil {
		t.Fatal("empty update must be rejected")
	}

	env.now = env.now.Add(time.Minute)
	if err := env.svc.Revoke(ctx, env.admin, created.ID); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	if _, err := env.svc.Verify(ctx, created.Token); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("verify revoked err = %v, want ErrInvalidToken", err)
	}
	allowed, err = db.VirtualTokenAllowsAgent(ctx, env.db, stored.ActorUserID, env.agentB.ID)
	if err != nil || allowed {
		t.Fatalf("revoked token still allows agents: %v, %v", allowed, err)
	}
	views, err := env.svc.List(ctx, env.admin)
	if err != nil {
		t.Fatal(err)
	}
	if len(views) != 1 || views[0].RevokedAt == nil {
		t.Fatalf("revoked token missing from list: %+v", views)
	}
	if _, err := db.GetUserByID(ctx, env.db, stored.ActorUserID); err != nil {
		t.Fatalf("revocation must keep the service actor: %v", err)
	}
	if err := env.svc.Revoke(ctx, env.admin, created.ID); err == nil {
		t.Fatal("second revoke must return not found")
	}
	if _, err := env.svc.Update(ctx, env.admin, created.ID, UpdateInput{Name: stringPtr("Nope")}); err == nil {
		t.Fatal("revoked token must not be editable")
	}

	wantActions := []string{
		audit.ActionVirtualTokenCreate,
		audit.ActionVirtualTokenUpdate,
		audit.ActionVirtualTokenUpdate,
		audit.ActionVirtualTokenRevoke,
		audit.ActionVirtualTokenRevoke,
	}
	if len(env.audit.events) != len(wantActions) {
		t.Fatalf("audit events = %d, want %d", len(env.audit.events), len(wantActions))
	}
	for i, want := range wantActions {
		if env.audit.events[i].Action != want {
			t.Fatalf("audit[%d] = %q, want %q", i, env.audit.events[i].Action, want)
		}
	}
	if strings.Contains(fmt.Sprintf("%+v", env.audit.events), created.Token) {
		t.Fatal("audit leaked the plaintext token")
	}
}

func TestManagementRequiresAdmin(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()
	if _, err := env.svc.Create(ctx, env.member, CreateInput{Name: "x", AgentIDs: []string{env.agentA.ID}}); err == nil {
		t.Fatal("member created a virtual token")
	}
	if _, err := env.svc.List(ctx, env.member); err == nil {
		t.Fatal("member listed virtual tokens")
	}
	if _, err := env.svc.Update(ctx, env.member, "vt_x", UpdateInput{Name: stringPtr("x")}); err == nil {
		t.Fatal("member updated a virtual token")
	}
	if err := env.svc.Revoke(ctx, env.member, "vt_x"); err == nil {
		t.Fatal("member revoked a virtual token")
	}
}

func TestDeletedAgentClearsGrantAndDeniesAll(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()
	created := env.create(t, env.agentA.ID)
	stored, err := db.GetVirtualTokenByID(ctx, env.db, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.db.ExecContext(ctx, `DELETE FROM agents WHERE id = ?`, env.agentA.ID); err != nil {
		t.Fatalf("delete agent: %v", err)
	}
	reloaded, err := db.GetVirtualTokenByID(ctx, env.db, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(reloaded.AgentIDs) != 0 {
		t.Fatalf("agent grants after deletion = %v, want empty", reloaded.AgentIDs)
	}
	allowed, err := db.VirtualTokenAllowsAgent(ctx, env.db, stored.ActorUserID, env.agentA.ID)
	if err != nil || allowed {
		t.Fatalf("deleted agent still allowed: %v, %v", allowed, err)
	}
	principal, err := env.svc.Verify(ctx, created.Token)
	if err != nil {
		t.Fatalf("token with no grants should still verify: %v", err)
	}
	if len(principal.AgentIDs) != 0 || principal.AllowsAgent(env.agentA.ID) {
		t.Fatalf("empty grants became a wildcard: %+v", principal.AgentIDs)
	}
}

func TestServiceIdentityIsExcludedFromGroupMembers(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()
	created := env.create(t, env.agentA.ID)
	stored, err := db.GetVirtualTokenByID(ctx, env.db, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	groupID := domain.NewID("ug")
	now := domain.MS(env.now)
	if _, err := env.db.ExecContext(ctx, `INSERT INTO user_groups
		(id, name, description, is_default, created_by, created_at, updated_at)
		VALUES (?,?,?,?,?,?,?)`,
		groupID, "Ops group", "", 0, env.admin.ID, now, now); err != nil {
		t.Fatalf("insert group: %v", err)
	}
	if _, err := env.db.ExecContext(ctx, `INSERT INTO user_group_members
		(group_id, user_id, created_by, created_at) VALUES (?,?,?,?)`,
		groupID, stored.ActorUserID, env.admin.ID, now); err != nil {
		t.Fatalf("insert direct service-identity membership: %v", err)
	}
	members, err := db.ListUserGroupMembers(ctx, env.db, groupID)
	if err != nil {
		t.Fatalf("list group members: %v", err)
	}
	if len(members) != 0 {
		t.Fatalf("group member list exposed a service identity: %+v", members)
	}
}

func stringPtr(s string) *string { return &s }
