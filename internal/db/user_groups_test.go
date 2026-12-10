package db_test

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	"github.com/mingjiezxc/a2a-agent-hub/internal/db"
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
	"github.com/mingjiezxc/a2a-agent-hub/internal/testutil"
)

// TestMigration0004GroupSchema asserts the PostgreSQL shape of the user group
// tables: the production target, migrated together with the rest of the schema.
func TestMigration0004GroupSchema(t *testing.T) {
	sqlDB := testutil.NewDB(t)
	ctx := context.Background()

	t.Run("user_groups columns", func(t *testing.T) {
		cols := pgTableColumns(t, sqlDB, "user_groups")
		for _, name := range []string{
			"id", "name", "description", "is_default", "created_by", "created_at", "updated_at",
		} {
			if _, ok := cols[name]; !ok {
				t.Fatalf("user_groups.%s column missing", name)
			}
		}
		for _, name := range []string{"name", "description", "is_default", "created_at", "updated_at"} {
			if !cols[name].NotNull {
				t.Fatalf("user_groups.%s must be NOT NULL", name)
			}
		}
		if cols["created_by"].NotNull {
			t.Fatal("user_groups.created_by must be nullable")
		}
		if got, want := cols["is_default"].Default.String, "0"; got != want {
			t.Fatalf("user_groups.is_default default = %q, want %q", got, want)
		}
	})

	t.Run("user_groups unique name index", func(t *testing.T) {
		var def string
		if err := sqlDB.QueryRowContext(ctx, `
			SELECT indexdef FROM pg_indexes
			WHERE schemaname = current_schema() AND indexname = 'idx_user_groups_name'`).Scan(&def); err != nil {
			t.Fatalf("read idx_user_groups_name: %v", err)
		}
		if !strings.Contains(strings.ToLower(def), "unique") ||
			!strings.Contains(strings.ToLower(def), "lower(name)") {
			t.Fatalf("idx_user_groups_name = %q, want a unique lower(name) index", def)
		}
	})

	t.Run("user_group_members columns and primary key", func(t *testing.T) {
		cols := pgTableColumns(t, sqlDB, "user_group_members")
		for _, name := range []string{"group_id", "user_id", "created_by", "created_at"} {
			if _, ok := cols[name]; !ok {
				t.Fatalf("user_group_members.%s column missing", name)
			}
		}
		if !cols["group_id"].NotNull || !cols["user_id"].NotNull || !cols["created_at"].NotNull {
			t.Fatal("group_id, user_id and created_at must be NOT NULL")
		}
		if cols["created_by"].NotNull {
			t.Fatal("user_group_members.created_by must be nullable")
		}
		if got := []int{cols["group_id"].PrimaryKey, cols["user_id"].PrimaryKey}; got[0] != 1 || got[1] != 2 {
			t.Fatalf("PK positions = %v, want group_id=1 user_id=2", got)
		}
	})

	t.Run("user_group_members foreign keys and index", func(t *testing.T) {
		want := map[[2]string]string{
			{"group_id", "user_groups"}: "CASCADE",
			{"user_id", "users"}:        "CASCADE",
			{"created_by", "users"}:     "SET NULL",
		}
		got := make(map[[2]string]string)
		for _, fk := range pgForeignKeys(t, sqlDB, "user_group_members") {
			got[[2]string{fk.From, fk.Table}] = fk.OnDelete
		}
		for key, wantAction := range want {
			if got[key] != wantAction {
				t.Fatalf("fk %s -> %s ON DELETE = %q, want %q", key[0], key[1], got[key], wantAction)
			}
		}
		cols := pgIndexColumns(t, sqlDB, "idx_user_group_members_user")
		if len(cols) != 2 || cols[0] != "user_id" || cols[1] != "group_id" {
			t.Fatalf("idx_user_group_members_user columns = %v, want [user_id group_id]", cols)
		}
	})

	t.Run("agent_group_access_entries columns and primary key", func(t *testing.T) {
		cols := pgTableColumns(t, sqlDB, "agent_group_access_entries")
		for _, name := range []string{"agent_id", "group_id", "effect", "created_by", "created_at"} {
			if _, ok := cols[name]; !ok {
				t.Fatalf("agent_group_access_entries.%s column missing", name)
			}
		}
		if !cols["agent_id"].NotNull || !cols["group_id"].NotNull ||
			!cols["effect"].NotNull || !cols["created_at"].NotNull {
			t.Fatal("agent_id, group_id, effect and created_at must be NOT NULL")
		}
		if cols["created_by"].NotNull {
			t.Fatal("agent_group_access_entries.created_by must be nullable")
		}
		got := []int{cols["agent_id"].PrimaryKey, cols["group_id"].PrimaryKey, cols["effect"].PrimaryKey}
		if got[0] != 1 || got[1] != 2 || got[2] != 3 {
			t.Fatalf("PK positions = %v, want agent_id=1 group_id=2 effect=3", got)
		}
	})

	t.Run("agent_group_access_entries foreign keys", func(t *testing.T) {
		want := map[[2]string]string{
			{"agent_id", "agents"}:      "CASCADE",
			{"group_id", "user_groups"}: "CASCADE",
			{"created_by", "users"}:     "SET NULL",
		}
		got := make(map[[2]string]string)
		for _, fk := range pgForeignKeys(t, sqlDB, "agent_group_access_entries") {
			got[[2]string{fk.From, fk.Table}] = fk.OnDelete
		}
		for key, wantAction := range want {
			if got[key] != wantAction {
				t.Fatalf("fk %s -> %s ON DELETE = %q, want %q", key[0], key[1], got[key], wantAction)
			}
		}
		cols := pgIndexColumns(t, sqlDB, "idx_agent_group_access_group")
		if len(cols) != 2 || cols[0] != "group_id" || cols[1] != "agent_id" {
			t.Fatalf("idx_agent_group_access_group columns = %v, want [group_id agent_id]", cols)
		}
	})

	t.Run("check constraints reject unknown values", func(t *testing.T) {
		agent := testutil.SeedAgent(t, sqlDB, "group schema agent")
		user := testutil.SeedUser(t, sqlDB, "member")
		now := domain.MS(domain.Now())
		if _, err := sqlDB.ExecContext(ctx,
			`INSERT INTO user_groups (id, name, created_at, updated_at) VALUES (?,?,?,?)`,
			"grp_schema", "Schema Group", now, now); err != nil {
			t.Fatalf("insert user group: %v", err)
		}
		if _, err := sqlDB.ExecContext(ctx,
			`UPDATE user_groups SET is_default = 2 WHERE id = ?`, "grp_schema"); err == nil {
			t.Fatal("CHECK accepted user_groups.is_default = 2")
		}
		if _, err := sqlDB.ExecContext(ctx,
			`INSERT INTO user_group_members (group_id, user_id, created_at) VALUES (?,?,?)`,
			"grp_schema", user.ID, now); err != nil {
			t.Fatalf("insert group member: %v", err)
		}
		if _, err := sqlDB.ExecContext(ctx,
			`INSERT INTO agent_group_access_entries (agent_id, group_id, effect, created_at) VALUES (?,?,?,?)`,
			agent.ID, "grp_schema", "maybe", now); err == nil {
			t.Fatal("CHECK accepted effect = 'maybe'")
		}
	})
}

// TestMigration0004GroupSchemaSQLite pins the SQLite dialect: migration 4 is
// recorded once and the NOCASE unique index is enforced by behaviour.
func TestMigration0004GroupSchemaSQLite(t *testing.T) {
	sqlDB, err := db.Open(":memory:")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	ctx := context.Background()
	if err := db.Migrate(ctx, sqlDB); err != nil {
		t.Fatalf("migrate sqlite: %v", err)
	}

	var applied int
	if err := sqlDB.QueryRowContext(ctx,
		`SELECT COUNT(1) FROM schema_migrations WHERE version = 4`).Scan(&applied); err != nil {
		t.Fatalf("count sqlite migration 4: %v", err)
	}
	if applied != 1 {
		t.Fatalf("sqlite migration 4 recorded %d times, want 1", applied)
	}

	now := domain.MS(domain.Now())
	if _, err := sqlDB.ExecContext(ctx,
		`INSERT INTO user_groups (id, name, created_at, updated_at) VALUES (?,?,?,?)`,
		"grp_a", "Team", now, now); err != nil {
		t.Fatalf("insert group: %v", err)
	}
	var isDefault int
	if err := sqlDB.QueryRowContext(ctx,
		`SELECT is_default FROM user_groups WHERE id = ?`, "grp_a").Scan(&isDefault); err != nil {
		t.Fatalf("read is_default: %v", err)
	}
	if isDefault != 0 {
		t.Fatalf("is_default = %d, want 0", isDefault)
	}
	if _, err := sqlDB.ExecContext(ctx,
		`INSERT INTO user_groups (id, name, created_at, updated_at) VALUES (?,?,?,?)`,
		"grp_b", "team", now, now); !db.IsUniqueViolation(err) {
		t.Fatalf("case variant insert error = %v, want a unique violation", err)
	}
	if _, err := sqlDB.ExecContext(ctx,
		`INSERT INTO user_groups (id, name, is_default, created_at, updated_at) VALUES (?,?,?,?,?)`,
		"grp_c", "Other", 2, now, now); err == nil {
		t.Fatal("CHECK accepted is_default = 2 on SQLite")
	}
}

func seedGroup(t *testing.T, sqlDB *sql.DB, id, name string, isDefault bool, members ...string) domain.UserGroup {
	t.Helper()
	now := domain.Now()
	group, err := db.CreateUserGroup(context.Background(), sqlDB, domain.UserGroup{
		ID: id, Name: name, Description: "描述 " + name, IsDefault: isDefault,
		CreatedAt: now, UpdatedAt: now,
	}, members)
	if err != nil {
		t.Fatalf("create group %s: %v", id, err)
	}
	return group
}

func TestUserGroupCRUD(t *testing.T) {
	sqlDB := testutil.NewDB(t)
	ctx := context.Background()

	u1 := testutil.SeedUser(t, sqlDB, domain.RoleMember)
	u2 := testutil.SeedUser(t, sqlDB, domain.RoleMember)

	zeta := seedGroup(t, sqlDB, "grp_zeta", "zeta", false, u1.ID)
	alpha := seedGroup(t, sqlDB, "grp_alpha", "Alpha", true, u1.ID, u2.ID)

	if zeta.MemberCount != 1 || zeta.IsDefault {
		t.Fatalf("zeta = %+v, want 1 member and not default", zeta)
	}
	if alpha.MemberCount != 2 || !alpha.IsDefault || alpha.AgentCount != 0 {
		t.Fatalf("alpha = %+v, want 2 members, default, 0 agents", alpha)
	}

	groups, err := db.ListUserGroups(ctx, sqlDB)
	if err != nil {
		t.Fatalf("list groups: %v", err)
	}
	if len(groups) != 2 {
		t.Fatalf("groups = %d, want 2", len(groups))
	}
	// ORDER BY name: ASCII "Alpha" sorts before lowercase "zeta".
	if groups[0].ID != alpha.ID || groups[1].ID != zeta.ID {
		t.Fatalf("order = [%s %s], want [%s %s]", groups[0].Name, groups[1].Name, alpha.Name, zeta.Name)
	}

	got, err := db.GetUserGroup(ctx, sqlDB, alpha.ID)
	if err != nil {
		t.Fatalf("get group: %v", err)
	}
	if got.Name != "Alpha" || !got.IsDefault || got.MemberCount != 2 {
		t.Fatalf("get group = %+v", got)
	}

	members, err := db.ListUserGroupMembers(ctx, sqlDB, alpha.ID)
	if err != nil {
		t.Fatalf("list members: %v", err)
	}
	if len(members) != 2 {
		t.Fatalf("members = %d, want 2", len(members))
	}
	if members[0].ID == "" || members[0].Status != "active" {
		t.Fatalf("member brief = %+v", members[0])
	}

	if _, err := db.GetUserGroup(ctx, sqlDB, "grp_missing"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("missing group error = %v, want sql.ErrNoRows", err)
	}
}

func TestUpdateUserGroupMembers(t *testing.T) {
	sqlDB := testutil.NewDB(t)
	ctx := context.Background()

	u1 := testutil.SeedUser(t, sqlDB, domain.RoleMember)
	u2 := testutil.SeedUser(t, sqlDB, domain.RoleMember)
	group := seedGroup(t, sqlDB, "grp_update", "Update", false, u1.ID)

	// nil keeps the stored members, while name/description/is_default change.
	kept, err := db.UpdateUserGroup(ctx, sqlDB, group.ID, "Update Renamed", "新描述", true, nil, "")
	if err != nil {
		t.Fatalf("update without members: %v", err)
	}
	if kept.Name != "Update Renamed" || kept.Description != "新描述" || !kept.IsDefault {
		t.Fatalf("updated group = %+v", kept)
	}
	if kept.MemberCount != 1 {
		t.Fatalf("member count = %d, want 1 (nil keeps members)", kept.MemberCount)
	}

	// An explicit empty slice clears the members.
	cleared, err := db.UpdateUserGroup(ctx, sqlDB, group.ID, "Update Renamed", "新描述", true, []string{}, "")
	if err != nil {
		t.Fatalf("clear members: %v", err)
	}
	if cleared.MemberCount != 0 {
		t.Fatalf("member count = %d, want 0 after clear", cleared.MemberCount)
	}

	// A new set replaces the old one atomically.
	replaced, err := db.UpdateUserGroup(ctx, sqlDB, group.ID, "Update Renamed", "新描述", true, []string{u2.ID}, u1.ID)
	if err != nil {
		t.Fatalf("replace members: %v", err)
	}
	if replaced.MemberCount != 1 {
		t.Fatalf("member count = %d, want 1 after replace", replaced.MemberCount)
	}
	members, err := db.ListUserGroupMembers(ctx, sqlDB, group.ID)
	if err != nil {
		t.Fatalf("list members: %v", err)
	}
	if len(members) != 1 || members[0].ID != u2.ID {
		t.Fatalf("members = %+v, want only %s", members, u2.ID)
	}

	if _, err := db.UpdateUserGroup(ctx, sqlDB, "grp_missing", "X", "", false, nil, ""); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("missing group update error = %v, want sql.ErrNoRows", err)
	}
}

func TestUserGroupNameUnique(t *testing.T) {
	sqlDB := testutil.NewDB(t)
	ctx := context.Background()
	now := domain.Now()

	if _, err := db.CreateUserGroup(ctx, sqlDB, domain.UserGroup{
		ID: "grp_team", Name: "Team", CreatedAt: now, UpdatedAt: now,
	}, nil); err != nil {
		t.Fatalf("create first group: %v", err)
	}
	_, err := db.CreateUserGroup(ctx, sqlDB, domain.UserGroup{
		ID: "grp_team_2", Name: "team", CreatedAt: now, UpdatedAt: now,
	}, nil)
	if !db.IsUniqueViolation(err) {
		t.Fatalf("case-variant create error = %v, want a unique violation", err)
	}
}

func TestDeleteUserGroupCascades(t *testing.T) {
	sqlDB := testutil.NewDB(t)
	ctx := context.Background()

	user := testutil.SeedUser(t, sqlDB, domain.RoleMember)
	agent := testutil.SeedAgent(t, sqlDB, "group delete agent")
	group := seedGroup(t, sqlDB, "grp_delete", "Delete Me", false, user.ID)
	if _, err := sqlDB.ExecContext(ctx,
		`INSERT INTO agent_group_access_entries (agent_id, group_id, effect, created_at) VALUES (?,?,?,?)`,
		agent.ID, group.ID, domain.AgentAccessAllow, domain.MS(domain.Now())); err != nil {
		t.Fatalf("store group entry: %v", err)
	}

	affected, err := db.DeleteUserGroup(ctx, sqlDB, group.ID)
	if err != nil {
		t.Fatalf("delete group: %v", err)
	}
	if affected != 1 {
		t.Fatalf("agents affected = %d, want 1", affected)
	}

	if _, err := db.GetUserGroup(ctx, sqlDB, group.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("deleted group error = %v, want sql.ErrNoRows", err)
	}
	var members int
	if err := sqlDB.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM user_group_members WHERE group_id = ?`, group.ID).Scan(&members); err != nil {
		t.Fatalf("count members: %v", err)
	}
	if members != 0 {
		t.Fatalf("members = %d, want 0 after cascade", members)
	}
	var entries int
	if err := sqlDB.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM agent_group_access_entries WHERE group_id = ?`, group.ID).Scan(&entries); err != nil {
		t.Fatalf("count ACL entries: %v", err)
	}
	if entries != 0 {
		t.Fatalf("ACL entries = %d, want 0 after cascade", entries)
	}
	if _, err := db.DeleteUserGroup(ctx, sqlDB, group.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("second delete error = %v, want sql.ErrNoRows", err)
	}
}

func TestListUserGroupIDs(t *testing.T) {
	sqlDB := testutil.NewDB(t)
	ctx := context.Background()

	user := testutil.SeedUser(t, sqlDB, domain.RoleMember)
	other := testutil.SeedUser(t, sqlDB, domain.RoleMember)
	g1 := seedGroup(t, sqlDB, "grp_ids_1", "ids one", false, user.ID)
	g2 := seedGroup(t, sqlDB, "grp_ids_2", "ids two", false, user.ID)
	seedGroup(t, sqlDB, "grp_ids_3", "ids three", false, other.ID)

	ids, err := db.ListUserGroupIDs(ctx, sqlDB, user.ID)
	if err != nil {
		t.Fatalf("list group ids: %v", err)
	}
	if len(ids) != 2 {
		t.Fatalf("group ids = %v, want 2", ids)
	}
	for _, want := range []string{g1.ID, g2.ID} {
		if _, ok := ids[want]; !ok {
			t.Fatalf("group ids = %v, missing %s", ids, want)
		}
	}

	empty, err := db.ListUserGroupIDs(ctx, sqlDB, "u_nobody")
	if err != nil {
		t.Fatalf("list ids for unknown user: %v", err)
	}
	if len(empty) != 0 || empty == nil {
		t.Fatalf("unknown user group ids = %v, want an empty non-nil map", empty)
	}
}

func TestJoinDefaultGroups(t *testing.T) {
	sqlDB := testutil.NewDB(t)
	ctx := context.Background()

	user := testutil.SeedUser(t, sqlDB, domain.RoleMember)
	seedGroup(t, sqlDB, "grp_default_1", "默认一", true)
	seedGroup(t, sqlDB, "grp_default_2", "默认二", true)
	seedGroup(t, sqlDB, "grp_plain", "普通组", false)

	inserted, err := db.JoinDefaultGroups(ctx, sqlDB, user.ID, domain.Now())
	if err != nil {
		t.Fatalf("join default groups: %v", err)
	}
	if inserted != 2 {
		t.Fatalf("inserted = %d, want 2", inserted)
	}
	ids, err := db.ListUserGroupIDs(ctx, sqlDB, user.ID)
	if err != nil {
		t.Fatalf("list group ids: %v", err)
	}
	if len(ids) != 2 {
		t.Fatalf("groups = %v, want the two default groups", ids)
	}
	if _, ok := ids["grp_plain"]; ok {
		t.Fatal("a non-default group must not be joined")
	}
	var createdBy sql.NullString
	if err := sqlDB.QueryRowContext(ctx,
		`SELECT created_by FROM user_group_members WHERE user_id = ? LIMIT 1`, user.ID).Scan(&createdBy); err != nil {
		t.Fatalf("read created_by: %v", err)
	}
	if createdBy.Valid {
		t.Fatalf("auto join created_by = %q, want NULL", createdBy.String)
	}

	again, err := db.JoinDefaultGroups(ctx, sqlDB, user.ID, domain.Now())
	if err != nil {
		t.Fatalf("second join: %v", err)
	}
	if again != 0 {
		t.Fatalf("second join inserted = %d, want 0 (idempotent)", again)
	}
}

func TestJoinDefaultGroupsSQLite(t *testing.T) {
	sqlDB, err := db.Open(":memory:")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	ctx := context.Background()
	if err := db.Migrate(ctx, sqlDB); err != nil {
		t.Fatalf("migrate sqlite: %v", err)
	}

	now := domain.MS(domain.Now())
	if _, err := sqlDB.ExecContext(ctx,
		`INSERT INTO users (id, lark_open_id, name, created_at) VALUES (?,?,?,?)`,
		"u_sqlite", "ou_sqlite", "SQLite User", now); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	for _, row := range []struct {
		id        string
		name      string
		isDefault int
	}{{"grp_sql_1", "默认", 1}, {"grp_sql_2", "普通", 0}} {
		if _, err := sqlDB.ExecContext(ctx,
			`INSERT INTO user_groups (id, name, is_default, created_at, updated_at) VALUES (?,?,?,?,?)`,
			row.id, row.name, row.isDefault, now, now); err != nil {
			t.Fatalf("seed group %s: %v", row.id, err)
		}
	}

	inserted, err := db.JoinDefaultGroups(ctx, sqlDB, "u_sqlite", domain.Now())
	if err != nil {
		t.Fatalf("join default groups on sqlite: %v", err)
	}
	if inserted != 1 {
		t.Fatalf("sqlite inserted = %d, want 1", inserted)
	}
	ids, err := db.ListUserGroupIDs(ctx, sqlDB, "u_sqlite")
	if err != nil {
		t.Fatalf("list group ids: %v", err)
	}
	if len(ids) != 1 {
		t.Fatalf("sqlite groups = %v, want only the default group", ids)
	}
}

func TestMissingGroupIDs(t *testing.T) {
	sqlDB := testutil.NewDB(t)
	ctx := context.Background()
	first := seedGroup(t, sqlDB, "grp_present_1", "存在一", false)
	second := seedGroup(t, sqlDB, "grp_present_2", "存在二", false)

	missing, err := db.MissingGroupIDs(ctx, sqlDB,
		[]string{first.ID, "grp_missing", second.ID, "", "grp_absent"})
	if err != nil {
		t.Fatalf("missing group ids: %v", err)
	}
	if len(missing) != 2 || missing[0] != "grp_missing" || missing[1] != "grp_absent" {
		t.Fatalf("missing = %v, want [grp_missing grp_absent] in input order", missing)
	}

	none, err := db.MissingGroupIDs(ctx, sqlDB, []string{first.ID, second.ID})
	if err != nil {
		t.Fatalf("known ids: %v", err)
	}
	if none == nil || len(none) != 0 {
		t.Fatalf("known ids = %v, want an empty non-nil slice", none)
	}
}

func TestUpdateUserGroupPreservesAutomaticMembership(t *testing.T) {
	sqlDB := testutil.NewDB(t)
	ctx := context.Background()
	user := testutil.SeedUser(t, sqlDB, domain.RoleMember)
	admin := testutil.SeedUser(t, sqlDB, domain.RoleAdmin)
	group := seedGroup(t, sqlDB, "grp_auto_marker", "默认组", true)

	if _, err := db.JoinDefaultGroups(ctx, sqlDB, user.ID, domain.Now()); err != nil {
		t.Fatalf("join default groups: %v", err)
	}
	// Rewriting the same member set keeps the automatic (NULL) marker.
	if _, err := db.UpdateUserGroup(ctx, sqlDB, group.ID, group.Name, "", true,
		[]string{user.ID}, admin.ID); err != nil {
		t.Fatalf("rewrite members: %v", err)
	}
	createdBy := membershipCreatedBy(t, sqlDB, group.ID, user.ID)
	if createdBy.Valid {
		t.Fatalf("automatic membership created_by = %q after rewrite, want NULL", createdBy.String)
	}

	// A newly added member records the acting admin.
	if _, err := db.UpdateUserGroup(ctx, sqlDB, group.ID, group.Name, "", true,
		[]string{user.ID, admin.ID}, admin.ID); err != nil {
		t.Fatalf("add member: %v", err)
	}
	if got := membershipCreatedBy(t, sqlDB, group.ID, user.ID); got.Valid {
		t.Fatalf("automatic membership created_by = %q, want NULL", got.String)
	}
	if got := membershipCreatedBy(t, sqlDB, group.ID, admin.ID); !got.Valid || got.String != admin.ID {
		t.Fatalf("added membership created_by = %+v, want %q", got, admin.ID)
	}
}

func membershipCreatedBy(t *testing.T, sqlDB *sql.DB, groupID, userID string) sql.NullString {
	t.Helper()
	var createdBy sql.NullString
	if err := sqlDB.QueryRowContext(context.Background(),
		`SELECT created_by FROM user_group_members WHERE group_id = ? AND user_id = ?`,
		groupID, userID).Scan(&createdBy); err != nil {
		t.Fatalf("read created_by: %v", err)
	}
	return createdBy
}
