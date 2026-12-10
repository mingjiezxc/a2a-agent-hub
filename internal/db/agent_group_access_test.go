package db_test

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/mingjiezxc/a2a-agent-hub/internal/db"
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
	"github.com/mingjiezxc/a2a-agent-hub/internal/testutil"
)

// effectKey identifies one ACL decision input independently of iteration order.
func effectKey(kind, subject, effect string) string {
	return kind + ":" + subject + ":" + effect
}

func effectSet(t *testing.T, effects []db.AccessEffect) map[string]db.AccessEffect {
	t.Helper()
	out := make(map[string]db.AccessEffect, len(effects))
	for _, e := range effects {
		key := effectKey(e.Kind, e.Subject, e.Effect)
		if _, dupe := out[key]; dupe {
			t.Fatalf("duplicate effect %s in %+v", key, effects)
		}
		out[key] = e
	}
	return out
}

func TestListAgentAccessEffects(t *testing.T) {
	sqlDB := testutil.NewDB(t)
	ctx := context.Background()
	agent := testutil.SeedAgent(t, sqlDB, "effects agent")
	empty := testutil.SeedAgent(t, sqlDB, "effects empty agent")
	alice := testutil.SeedUser(t, sqlDB, domain.RoleMember)
	bob := testutil.SeedUser(t, sqlDB, domain.RoleMember)
	group := seedGroup(t, sqlDB, "grp_effects", "Effects", false, alice.ID, bob.ID)

	if err := db.ReplaceAgentAccess(ctx, sqlDB, agent.ID, domain.AgentAccessRestricted,
		[]domain.AgentAccessEntry{
			{UserID: alice.ID, Effect: domain.AgentAccessAllow},
			{UserID: bob.ID, Effect: domain.AgentAccessDeny},
		},
		[]domain.AgentGroupAccessEntry{{GroupID: group.ID, Effect: domain.AgentAccessAllow}},
	); err != nil {
		t.Fatalf("replace access: %v", err)
	}

	effects, err := db.ListAgentAccessEffects(ctx, sqlDB, agent.ID)
	if err != nil {
		t.Fatalf("list effects: %v", err)
	}
	got := effectSet(t, effects)
	for _, want := range []string{
		effectKey(domain.AccessSubjectUser, alice.ID, domain.AgentAccessAllow),
		effectKey(domain.AccessSubjectUser, bob.ID, domain.AgentAccessDeny),
		effectKey(domain.AccessSubjectGroup, group.ID, domain.AgentAccessAllow),
	} {
		if _, ok := got[want]; !ok {
			t.Fatalf("effects = %v, missing %s", got, want)
		}
	}
	for _, e := range effects {
		if e.AgentID != agent.ID {
			t.Fatalf("effect agent_id = %q, want %q", e.AgentID, agent.ID)
		}
	}

	emptyEffects, err := db.ListAgentAccessEffects(ctx, sqlDB, empty.ID)
	if err != nil {
		t.Fatalf("list empty effects: %v", err)
	}
	if len(emptyEffects) != 0 {
		t.Fatalf("empty agent effects = %+v, want none", emptyEffects)
	}
	if emptyEffects == nil {
		t.Fatal("empty agent effects must be a non-nil slice")
	}
}

func TestListAgentAccessEffectsForAgents(t *testing.T) {
	sqlDB := testutil.NewDB(t)
	ctx := context.Background()
	first := testutil.SeedAgent(t, sqlDB, "batch effects first")
	second := testutil.SeedAgent(t, sqlDB, "batch effects second")
	empty := testutil.SeedAgent(t, sqlDB, "batch effects empty")
	alice := testutil.SeedUser(t, sqlDB, domain.RoleMember)
	group := seedGroup(t, sqlDB, "grp_batch", "Batch", false, alice.ID)

	if err := db.ReplaceAgentAccess(ctx, sqlDB, first.ID, domain.AgentAccessRestricted,
		[]domain.AgentAccessEntry{{UserID: alice.ID, Effect: domain.AgentAccessAllow}},
		[]domain.AgentGroupAccessEntry{{GroupID: group.ID, Effect: domain.AgentAccessAllow}},
	); err != nil {
		t.Fatalf("replace first: %v", err)
	}
	if err := db.ReplaceAgentAccess(ctx, sqlDB, second.ID, domain.AgentAccessRestricted,
		[]domain.AgentAccessEntry{{UserID: alice.ID, Effect: domain.AgentAccessDeny}},
		nil,
	); err != nil {
		t.Fatalf("replace second: %v", err)
	}

	grouped, err := db.ListAgentAccessEffectsForAgents(ctx, sqlDB,
		[]string{first.ID, second.ID, empty.ID, first.ID})
	if err != nil {
		t.Fatalf("list effects for agents: %v", err)
	}
	if got := len(grouped[first.ID]); got != 2 {
		t.Fatalf("first agent effects = %d, want 2", got)
	}
	if got := len(grouped[second.ID]); got != 1 {
		t.Fatalf("second agent effects = %d, want 1", got)
	}
	if _, ok := grouped[empty.ID]; ok {
		t.Fatalf("empty agent must not appear in the map: %+v", grouped)
	}

	none, err := db.ListAgentAccessEffectsForAgents(ctx, sqlDB, nil)
	if err != nil {
		t.Fatalf("list effects without ids: %v", err)
	}
	if none == nil || len(none) != 0 {
		t.Fatalf("empty selection = %+v, want an empty non-nil map", none)
	}
}

func TestListAgentGroupAccess(t *testing.T) {
	sqlDB := testutil.NewDB(t)
	ctx := context.Background()
	agent := testutil.SeedAgent(t, sqlDB, "group access agent")
	user := testutil.SeedUser(t, sqlDB, domain.RoleAdmin)
	group := seedGroup(t, sqlDB, "grp_acl", "ACL 组", false, user.ID)
	created := domain.Now()

	if err := db.ReplaceAgentAccess(ctx, sqlDB, agent.ID, domain.AgentAccessRestricted, nil,
		[]domain.AgentGroupAccessEntry{
			{GroupID: group.ID, Effect: domain.AgentAccessDeny, CreatedBy: user.ID, CreatedAt: created},
		},
	); err != nil {
		t.Fatalf("replace access: %v", err)
	}

	entries, err := db.ListAgentGroupAccess(ctx, sqlDB, agent.ID)
	if err != nil {
		t.Fatalf("list group access: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("entries = %+v, want 1", entries)
	}
	entry := entries[0]
	if entry.AgentID != agent.ID || entry.GroupID != group.ID || entry.Effect != domain.AgentAccessDeny {
		t.Fatalf("entry = %+v", entry)
	}
	if entry.CreatedBy != user.ID {
		t.Fatalf("created_by = %q, want %q", entry.CreatedBy, user.ID)
	}
	if entry.CreatedAt.UnixMilli() != created.UnixMilli() {
		t.Fatalf("created_at = %v, want %v", entry.CreatedAt, created)
	}
	if entry.Group.ID != group.ID || entry.Group.Name != "ACL 组" || entry.Group.MemberCount != 1 {
		t.Fatalf("group brief = %+v", entry.Group)
	}

	missing, err := db.ListAgentGroupAccess(ctx, sqlDB, "ag_missing")
	if err != nil {
		t.Fatalf("list missing agent: %v", err)
	}
	if len(missing) != 0 {
		t.Fatalf("missing agent entries = %+v, want none", missing)
	}
}

func TestReplaceAgentAccessWithGroups(t *testing.T) {
	sqlDB := testutil.NewDB(t)
	ctx := context.Background()
	agent := testutil.SeedAgent(t, sqlDB, "group replace agent")
	alice := testutil.SeedUser(t, sqlDB, domain.RoleMember)
	allowGroup := seedGroup(t, sqlDB, "grp_replace_allow", "允许组", false, alice.ID)
	denyGroup := seedGroup(t, sqlDB, "grp_replace_deny", "拒绝组", false)

	if err := db.ReplaceAgentAccess(ctx, sqlDB, agent.ID, domain.AgentAccessRestricted,
		[]domain.AgentAccessEntry{{UserID: alice.ID, Effect: domain.AgentAccessAllow}},
		[]domain.AgentGroupAccessEntry{
			{GroupID: allowGroup.ID, Effect: domain.AgentAccessAllow},
			{GroupID: allowGroup.ID, Effect: domain.AgentAccessAllow}, // duplicate collapses
			{GroupID: denyGroup.ID, Effect: domain.AgentAccessDeny},
		},
	); err != nil {
		t.Fatalf("replace access: %v", err)
	}

	mode, users, err := db.ListAgentAccess(ctx, sqlDB, agent.ID)
	if err != nil {
		t.Fatalf("list user access: %v", err)
	}
	if mode != domain.AgentAccessRestricted || len(users) != 1 {
		t.Fatalf("mode/users = %q/%+v", mode, users)
	}
	groupEntries, err := db.ListAgentGroupAccess(ctx, sqlDB, agent.ID)
	if err != nil {
		t.Fatalf("list group access: %v", err)
	}
	if len(groupEntries) != 2 {
		t.Fatalf("group entries = %d, want 2 after collapsing the duplicate", len(groupEntries))
	}

	// A second replace rewrites both tables: nothing of the previous policy
	// survives, including the user entries.
	if err := db.ReplaceAgentAccess(ctx, sqlDB, agent.ID, domain.AgentAccessOpen, nil,
		[]domain.AgentGroupAccessEntry{{GroupID: denyGroup.ID, Effect: domain.AgentAccessAllow}},
	); err != nil {
		t.Fatalf("second replace: %v", err)
	}
	mode, users, err = db.ListAgentAccess(ctx, sqlDB, agent.ID)
	if err != nil {
		t.Fatalf("list after second replace: %v", err)
	}
	if mode != domain.AgentAccessOpen || len(users) != 0 {
		t.Fatalf("mode/users after second replace = %q/%+v, want open/none", mode, users)
	}
	groupEntries, err = db.ListAgentGroupAccess(ctx, sqlDB, agent.ID)
	if err != nil {
		t.Fatalf("list group access after second replace: %v", err)
	}
	if len(groupEntries) != 1 || groupEntries[0].GroupID != denyGroup.ID ||
		groupEntries[0].Effect != domain.AgentAccessAllow {
		t.Fatalf("group entries after second replace = %+v", groupEntries)
	}

	// Invalid group input rolls the whole transaction back.
	if err := db.ReplaceAgentAccess(ctx, sqlDB, agent.ID, domain.AgentAccessRestricted, nil,
		[]domain.AgentGroupAccessEntry{{GroupID: allowGroup.ID, Effect: "maybe"}},
	); err == nil {
		t.Fatal("ReplaceAgentAccess accepted an invalid group effect")
	}
	if err := db.ReplaceAgentAccess(ctx, sqlDB, agent.ID, domain.AgentAccessRestricted, nil,
		[]domain.AgentGroupAccessEntry{{GroupID: "grp_missing", Effect: domain.AgentAccessAllow}},
	); err == nil {
		t.Fatal("ReplaceAgentAccess accepted an unknown group (FK must fail)")
	}
	mode, _, err = db.ListAgentAccess(ctx, sqlDB, agent.ID)
	if err != nil {
		t.Fatalf("list after failed replaces: %v", err)
	}
	if mode != domain.AgentAccessOpen {
		t.Fatalf("mode after failed replaces = %q, want open (rolled back)", mode)
	}

	if err := db.ReplaceAgentAccess(ctx, sqlDB, "ag_missing", domain.AgentAccessOpen, nil, nil); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("missing agent error = %v, want sql.ErrNoRows", err)
	}
}

func TestAgentGroupAccessCascades(t *testing.T) {
	sqlDB := testutil.NewDB(t)
	ctx := context.Background()
	agent := testutil.SeedAgent(t, sqlDB, "group cascade agent")
	user := testutil.SeedUser(t, sqlDB, domain.RoleMember)
	group := seedGroup(t, sqlDB, "grp_cascade", "级联组", false, user.ID)

	if err := db.ReplaceAgentAccess(ctx, sqlDB, agent.ID, domain.AgentAccessRestricted, nil,
		[]domain.AgentGroupAccessEntry{{GroupID: group.ID, Effect: domain.AgentAccessAllow}},
	); err != nil {
		t.Fatalf("replace access: %v", err)
	}
	if _, err := sqlDB.ExecContext(ctx, `DELETE FROM agents WHERE id = ?`, agent.ID); err != nil {
		t.Fatalf("delete agent: %v", err)
	}
	var entries int
	if err := sqlDB.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM agent_group_access_entries WHERE agent_id = ?`, agent.ID).Scan(&entries); err != nil {
		t.Fatalf("count entries: %v", err)
	}
	if entries != 0 {
		t.Fatalf("entries = %d, want 0 after agent delete", entries)
	}
}
