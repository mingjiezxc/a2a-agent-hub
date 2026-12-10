package db_test

import (
	"context"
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
