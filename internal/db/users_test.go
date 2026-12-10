package db_test

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mingjiezxc/a2a-agent-hub/internal/db"
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
	"github.com/mingjiezxc/a2a-agent-hub/internal/testutil"
	"github.com/mingjiezxc/a2a-agent-hub/migrations"
)

// openRawDB opens an empty database without applying migrations.
func openRawDB(t *testing.T) *sql.DB {
	t.Helper()
	sqlDB, err := db.Open(filepath.Join(t.TempDir(), "raw.db"))
	if err != nil {
		t.Fatalf("open raw db: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	return sqlDB
}

// applyMigrationFile executes one embedded migration file statement by
// statement (the same end-of-line semicolon rule db.Migrate uses).
func applyMigrationFile(t *testing.T, sqlDB *sql.DB, name string) {
	t.Helper()
	body, err := migrations.FS.ReadFile(name)
	if err != nil {
		t.Fatalf("read migration %s: %v", name, err)
	}
	var b strings.Builder
	flush := func() {
		stmt := strings.TrimSpace(b.String())
		b.Reset()
		if stmt == "" {
			return
		}
		if _, err := sqlDB.Exec(stmt); err != nil {
			t.Fatalf("apply %s statement %q: %v", name, stmt, err)
		}
	}
	for _, line := range strings.Split(string(body), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "--") {
			continue
		}
		b.WriteString(line)
		b.WriteByte('\n')
		if strings.HasSuffix(trimmed, ";") {
			flush()
		}
	}
	flush()
}

// TestMigration0003UserIdentity simulates the SQLite pre-0003 upgrade (empty and
// duplicate union ids). PostgreSQL has no such intermediate state: the merged
// migrations/postgres/0001_init.sql is asserted by TestMigratePostgres and
// TestMigration0002Schema (lark_user_id column, unique union index), so the
// pre-0003 path is kept here as SQLite rollback coverage only.
func TestMigration0003UserIdentity(t *testing.T) {
	sqlDB := openRawDB(t)
	ctx := context.Background()

	// Rebuild a pre-0003 database: 0001 + 0002 applied, versions recorded,
	// then duplicate/empty union ids that the migration must clean up.
	if _, err := sqlDB.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		version INTEGER PRIMARY KEY,
		name TEXT NOT NULL,
		applied_at INTEGER NOT NULL
	)`); err != nil {
		t.Fatalf("create schema_migrations: %v", err)
	}
	applyMigrationFile(t, sqlDB, "0001_init.sql")
	applyMigrationFile(t, sqlDB, "0002_agent_access_and_lark_bindings.sql")
	if _, err := sqlDB.ExecContext(ctx, `INSERT INTO schema_migrations (version, name, applied_at) VALUES (1, '0001_init.sql', 0), (2, '0002_agent_access_and_lark_bindings.sql', 0)`); err != nil {
		t.Fatalf("record applied migrations: %v", err)
	}
	now := domain.MS(domain.Now())
	seed := `INSERT INTO users (id, lark_open_id, lark_union_id, name, role, source, status, created_at) VALUES (?,?,?,?,?,?,?,?)`
	for _, row := range []struct {
		id, openID string
		unionID    any
	}{
		{"u_a", "ou_a", "un_dup"},
		{"u_b", "ou_b", "un_dup"},
		{"u_empty", "ou_empty", ""},
		{"u_null", "ou_null", nil},
	} {
		if _, err := sqlDB.ExecContext(ctx, seed, row.id, row.openID, row.unionID, row.id, "member", "lark_bot", "active", now); err != nil {
			t.Fatalf("seed %s: %v", row.id, err)
		}
	}

	if err := db.Migrate(ctx, sqlDB); err != nil {
		t.Fatalf("apply migration 0003: %v", err)
	}

	cols := tableColumns(t, sqlDB, "users")
	col, ok := cols["lark_user_id"]
	if !ok {
		t.Fatal("users.lark_user_id column missing")
	}
	if !col.NotNull {
		t.Fatal("users.lark_user_id must be NOT NULL")
	}
	if got, want := col.Default.String, "''"; got != want {
		t.Fatalf("users.lark_user_id default = %q, want %q", got, want)
	}

	if idx := indexColumns(t, sqlDB, "idx_users_lark_union"); len(idx) != 1 || idx[0] != "lark_union_id" {
		t.Fatalf("idx_users_lark_union columns = %v, want [lark_union_id]", idx)
	}

	unionOf := func(id string) sql.NullString {
		t.Helper()
		var union sql.NullString
		if err := sqlDB.QueryRowContext(ctx, `SELECT lark_union_id FROM users WHERE id = ?`, id).Scan(&union); err != nil {
			t.Fatalf("read union of %s: %v", id, err)
		}
		return union
	}
	// The earliest row (MIN(id)) keeps the identity; later duplicates detach.
	if got := unionOf("u_a"); !got.Valid || got.String != "un_dup" {
		t.Fatalf("u_a union = %+v, want un_dup (MIN(id) row keeps it)", got)
	}
	if got := unionOf("u_b"); got.Valid {
		t.Fatalf("duplicate union was not cleared: %+v", got)
	}
	if got := unionOf("u_empty"); got.Valid {
		t.Fatalf("empty union was not converted to NULL: %+v", got)
	}
	if got := unionOf("u_null"); got.Valid {
		t.Fatalf("NULL union should stay NULL: %+v", got)
	}

	// A second startup must be a no-op, not a failed ALTER TABLE.
	if err := db.Migrate(ctx, sqlDB); err != nil {
		t.Fatalf("second migrate: %v", err)
	}
	var applied int
	if err := sqlDB.QueryRowContext(ctx, `SELECT COUNT(1) FROM schema_migrations WHERE version = 3`).Scan(&applied); err != nil {
		t.Fatalf("count migration 3: %v", err)
	}
	if applied != 1 {
		t.Fatalf("migration 3 recorded %d times, want 1", applied)
	}

	// The unique index rejects new duplicate union ids but allows many NULLs.
	insertUser := func(id, openID, unionID any) error {
		_, err := sqlDB.ExecContext(ctx, seed, id, openID, unionID, id, "member", "lark_bot", "active", now)
		return err
	}
	if err := insertUser("u_dup", "ou_dup", "un_dup"); err == nil {
		t.Fatal("duplicate lark_union_id was accepted after migration")
	}
	if err := insertUser("u_n1", "ou_n1", nil); err != nil {
		t.Fatalf("first NULL union insert: %v", err)
	}
	if err := insertUser("u_n2", "ou_n2", nil); err != nil {
		t.Fatalf("second NULL union insert: %v", err)
	}
}

func TestUpsertUserKeysByUnionID(t *testing.T) {
	sqlDB := testutil.NewDB(t)
	ctx := context.Background()

	first, _, err := db.UpsertUser(ctx, sqlDB, domain.User{
		LarkOpenID:  "ou_alice_app1",
		LarkUnionID: "un_alice",
		Name:        "Alice",
		Email:       "alice@example.com",
		Role:        domain.RoleMember,
		Source:      "lark_oauth",
		Status:      "active",
	})
	if err != nil {
		t.Fatalf("upsert first: %v", err)
	}
	if first.ID == "" || first.LarkUnionID != "un_alice" || first.LarkUserID != "" {
		t.Fatalf("first user = %+v", first)
	}

	// Same union, different per-app open_id and a richer profile: same row,
	// profile updated, open_id and role/source/status preserved.
	second, _, err := db.UpsertUser(ctx, sqlDB, domain.User{
		LarkOpenID:  "ou_alice_app2",
		LarkUnionID: "un_alice",
		LarkUserID:  "on_alice",
		Name:        "Alice Zhang",
		Email:       "az@example.com",
		TenantKey:   "tk_2",
		AvatarURL:   "https://example.com/az.png",
		Role:        domain.RoleAdmin,
		Source:      "lark_bot",
		Status:      "disabled",
	})
	if err != nil {
		t.Fatalf("upsert second: %v", err)
	}
	if second.ID != first.ID {
		t.Fatalf("union hit created a new row: %q != %q", second.ID, first.ID)
	}
	if second.LarkOpenID != "ou_alice_app1" {
		t.Fatalf("open_id = %q, want the original ou_alice_app1", second.LarkOpenID)
	}
	if second.LarkUnionID != "un_alice" || second.LarkUserID != "on_alice" {
		t.Fatalf("union/user id = %q/%q", second.LarkUnionID, second.LarkUserID)
	}
	if second.Name != "Alice Zhang" || second.Email != "az@example.com" ||
		second.TenantKey != "tk_2" || second.AvatarURL != "https://example.com/az.png" {
		t.Fatalf("profile not refreshed: %+v", second)
	}
	if second.Role != domain.RoleMember || second.Source != "lark_oauth" || second.Status != "active" {
		t.Fatalf("role/source/status changed: %q/%q/%q", second.Role, second.Source, second.Status)
	}

	// An empty profile refresh must not clear stored values.
	third, _, err := db.UpsertUser(ctx, sqlDB, domain.User{
		LarkUnionID: "un_alice",
		Name:        "",
		Email:       "",
		AvatarURL:   "",
	})
	if err != nil {
		t.Fatalf("upsert third: %v", err)
	}
	if third.Name != "Alice Zhang" || third.Email != "az@example.com" || third.AvatarURL == "" {
		t.Fatalf("empty refresh cleared profile: %+v", third)
	}
}

func TestUpsertUserCompletesUnionOnOpenIDMatch(t *testing.T) {
	sqlDB := testutil.NewDB(t)
	ctx := context.Background()

	legacy, _, err := db.UpsertUser(ctx, sqlDB, domain.User{
		LarkOpenID: "ou_legacy",
		Name:       "Legacy",
		Role:       domain.RoleMember,
		Source:     "lark_bot",
	})
	if err != nil {
		t.Fatalf("seed legacy user: %v", err)
	}
	if legacy.LarkUnionID != "" || legacy.LarkUserID != "" {
		t.Fatalf("legacy identity = %+v, want empty union/user", legacy)
	}

	completed, _, err := db.UpsertUser(ctx, sqlDB, domain.User{
		LarkOpenID:  "ou_legacy",
		LarkUnionID: "un_legacy",
		LarkUserID:  "on_legacy",
		Name:        "Legacy New",
	})
	if err != nil {
		t.Fatalf("complete union: %v", err)
	}
	if completed.ID != legacy.ID {
		t.Fatalf("open_id match created a new row: %q != %q", completed.ID, legacy.ID)
	}
	if completed.LarkUnionID != "un_legacy" || completed.LarkUserID != "on_legacy" {
		t.Fatalf("identity not completed: %+v", completed)
	}
	if completed.Name != "Legacy New" {
		t.Fatalf("name = %q, want Legacy New", completed.Name)
	}
	if completed.Source != "lark_bot" {
		t.Fatalf("source = %q, want preserved lark_bot", completed.Source)
	}

	byUnion, err := db.GetUserByUnionID(ctx, sqlDB, "un_legacy")
	if err != nil {
		t.Fatalf("get by union: %v", err)
	}
	if byUnion.ID != legacy.ID {
		t.Fatalf("get by union id = %q, want %q", byUnion.ID, legacy.ID)
	}
}

func TestUpsertUserStoresEmptyUnionAsNull(t *testing.T) {
	sqlDB := testutil.NewDB(t)
	ctx := context.Background()

	first, _, err := db.UpsertUser(ctx, sqlDB, domain.User{LarkOpenID: "ou_unionless_1", Name: "One"})
	if err != nil {
		t.Fatalf("upsert without union: %v", err)
	}
	if _, _, err := db.UpsertUser(ctx, sqlDB, domain.User{LarkOpenID: "ou_unionless_2", Name: "Two"}); err != nil {
		t.Fatalf("second unionless upsert must not hit the unique index: %v", err)
	}

	var union sql.NullString
	if err := sqlDB.QueryRowContext(ctx, `SELECT lark_union_id FROM users WHERE id = ?`, first.ID).Scan(&union); err != nil {
		t.Fatalf("read union: %v", err)
	}
	if union.Valid {
		t.Fatalf("lark_union_id = %+v, want SQL NULL", union)
	}

	if _, err := db.GetUserByUnionID(ctx, sqlDB, ""); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("GetUserByUnionID(empty) error = %v, want sql.ErrNoRows", err)
	}
	if _, _, err := db.UpsertUser(ctx, sqlDB, domain.User{Name: "No identity"}); err == nil {
		t.Fatal("upsert without open_id or union_id must fail")
	}
}

func TestUpsertUserInsertNameFallback(t *testing.T) {
	sqlDB := testutil.NewDB(t)
	ctx := context.Background()

	cases := []struct {
		name     string
		openID   string
		unionID  string
		userID   string
		wantName string
	}{
		{name: "union id first", openID: "ou_ins_union", unionID: "un_ins_union", userID: "on_ins_union", wantName: "un_ins_union"},
		{name: "lark user id second", openID: "ou_ins_user", userID: "on_ins_user", wantName: "on_ins_user"},
		{name: "open id last", openID: "ou_ins_open", wantName: "ou_ins_open"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			user, _, err := db.UpsertUser(ctx, sqlDB, domain.User{
				LarkOpenID:  tc.openID,
				LarkUnionID: tc.unionID,
				LarkUserID:  tc.userID,
			})
			if err != nil {
				t.Fatalf("insert without a name: %v", err)
			}
			if user.Name != tc.wantName {
				t.Fatalf("inserted name = %q, want identity fallback %q", user.Name, tc.wantName)
			}
		})
	}
}

func TestUpsertUserPreservesResolvedName(t *testing.T) {
	sqlDB := testutil.NewDB(t)
	ctx := context.Background()

	created, _, err := db.UpsertUser(ctx, sqlDB, domain.User{
		LarkOpenID: "ou_zhang", LarkUnionID: "un_zhang", LarkUserID: "on_zhang", Name: "张三",
	})
	if err != nil {
		t.Fatalf("insert resolved name: %v", err)
	}
	if created.Name != "张三" {
		t.Fatalf("created name = %q, want 张三", created.Name)
	}

	// Every following bot message upserts with an empty name; the resolved one
	// must survive instead of being reset to the identity fallback.
	for i := 0; i < 2; i++ {
		refreshed, _, err := db.UpsertUser(ctx, sqlDB, domain.User{
			LarkOpenID: "ou_zhang", LarkUnionID: "un_zhang", LarkUserID: "on_zhang", Name: "",
		})
		if err != nil {
			t.Fatalf("empty-name refresh %d: %v", i, err)
		}
		if refreshed.Name != "张三" {
			t.Fatalf("refresh %d name = %q, want the resolved 张三", i, refreshed.Name)
		}
	}

	// A newly resolved name still overwrites the stored one.
	renamed, _, err := db.UpsertUser(ctx, sqlDB, domain.User{
		LarkOpenID: "ou_zhang", LarkUnionID: "un_zhang", LarkUserID: "on_zhang", Name: "张三丰",
	})
	if err != nil {
		t.Fatalf("rename: %v", err)
	}
	if renamed.Name != "张三丰" {
		t.Fatalf("renamed name = %q, want 张三丰", renamed.Name)
	}
	stored, err := db.GetUserByUnionID(ctx, sqlDB, "un_zhang")
	if err != nil {
		t.Fatalf("get stored user: %v", err)
	}
	if stored.Name != "张三丰" {
		t.Fatalf("stored name = %q, want 张三丰", stored.Name)
	}
}

func TestUpsertUserReportsCreated(t *testing.T) {
	sqlDB := testutil.NewDB(t)
	ctx := context.Background()

	first, created, err := db.UpsertUser(ctx, sqlDB, domain.User{LarkOpenID: "ou_created", Name: "Created"})
	if err != nil {
		t.Fatalf("insert user: %v", err)
	}
	if !created {
		t.Fatal("first upsert must report created=true")
	}
	second, created, err := db.UpsertUser(ctx, sqlDB, domain.User{LarkOpenID: "ou_created", Name: "Created Again"})
	if err != nil {
		t.Fatalf("refresh user: %v", err)
	}
	if created {
		t.Fatal("profile refresh must report created=false")
	}
	if second.ID != first.ID || second.Name != "Created Again" {
		t.Fatalf("refreshed user = %+v", second)
	}

	// A union_id hit also refreshes instead of inserting.
	unionUser, created, err := db.UpsertUser(ctx, sqlDB, domain.User{
		LarkOpenID: "ou_union_first", LarkUnionID: "on_reported_created", Name: "Union",
	})
	if err != nil || !created {
		t.Fatalf("union insert = created %v err %v", created, err)
	}
	byUnion, created, err := db.UpsertUser(ctx, sqlDB, domain.User{
		LarkOpenID: "ou_union_second", LarkUnionID: "on_reported_created", Name: "Union Renamed",
	})
	if err != nil {
		t.Fatalf("union refresh: %v", err)
	}
	if created {
		t.Fatal("union identity hit must report created=false")
	}
	if byUnion.ID != unionUser.ID {
		t.Fatalf("union refresh id = %s, want %s", byUnion.ID, unionUser.ID)
	}
}

func TestMissingUserIDs(t *testing.T) {
	sqlDB := testutil.NewDB(t)
	ctx := context.Background()
	first := testutil.SeedUser(t, sqlDB, domain.RoleMember)
	second := testutil.SeedUser(t, sqlDB, domain.RoleAdmin)

	missing, err := db.MissingUserIDs(ctx, sqlDB,
		[]string{first.ID, "u_missing", second.ID, " ", first.ID, "u_absent"})
	if err != nil {
		t.Fatalf("missing user ids: %v", err)
	}
	if len(missing) != 2 || missing[0] != "u_missing" || missing[1] != "u_absent" {
		t.Fatalf("missing = %v, want [u_missing u_absent] in input order", missing)
	}

	none, err := db.MissingUserIDs(ctx, sqlDB, []string{first.ID, second.ID})
	if err != nil {
		t.Fatalf("known ids: %v", err)
	}
	if none == nil || len(none) != 0 {
		t.Fatalf("known ids = %v, want an empty non-nil slice", none)
	}

	empty, err := db.MissingUserIDs(ctx, sqlDB, nil)
	if err != nil {
		t.Fatalf("empty input: %v", err)
	}
	if empty == nil || len(empty) != 0 {
		t.Fatalf("empty input = %v, want an empty non-nil slice", empty)
	}
}

func TestSetUserRoleStatusOnlyWritesGivenColumns(t *testing.T) {
	sqlDB := testutil.NewDB(t)
	ctx := context.Background()
	user := testutil.SeedUser(t, sqlDB, domain.RoleMember)

	// A concurrent change the caller never saw: a role-only update must keep it.
	if _, err := sqlDB.ExecContext(ctx,
		`UPDATE users SET status = 'disabled' WHERE id = ?`, user.ID); err != nil {
		t.Fatalf("disable user: %v", err)
	}
	role := domain.RoleAdmin
	if err := db.SetUserRoleStatus(ctx, sqlDB, user.ID, &role, nil); err != nil {
		t.Fatalf("role-only update: %v", err)
	}
	stored, err := db.GetUserByID(ctx, sqlDB, user.ID)
	if err != nil {
		t.Fatalf("read user: %v", err)
	}
	if stored.Role != domain.RoleAdmin {
		t.Fatalf("role = %q, want admin", stored.Role)
	}
	if stored.Status != "disabled" {
		t.Fatalf("status = %q, want the concurrent disabled value preserved", stored.Status)
	}

	// A status-only update keeps the role that was just written.
	status := "active"
	if err := db.SetUserRoleStatus(ctx, sqlDB, user.ID, nil, &status); err != nil {
		t.Fatalf("status-only update: %v", err)
	}
	stored, err = db.GetUserByID(ctx, sqlDB, user.ID)
	if err != nil {
		t.Fatalf("read user: %v", err)
	}
	if stored.Role != domain.RoleAdmin || stored.Status != "active" {
		t.Fatalf("user = %+v, want admin/active", stored)
	}

	if err := db.SetUserRoleStatus(ctx, sqlDB, user.ID, nil, nil); err == nil {
		t.Fatal("an update without columns must fail")
	}
}
