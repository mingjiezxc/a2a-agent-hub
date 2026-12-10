package db_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/mingjiezxc/a2a-agent-hub/internal/db"
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
	"github.com/mingjiezxc/a2a-agent-hub/internal/testutil"
)

// tableColumn is one row of PRAGMA table_info.
type tableColumn struct {
	Name       string
	Type       string
	NotNull    bool
	Default    sql.NullString
	PrimaryKey int
}

func tableColumns(t *testing.T, sqlDB *sql.DB, table string) map[string]tableColumn {
	t.Helper()
	rows, err := sqlDB.QueryContext(context.Background(), `PRAGMA table_info(`+table+`)`)
	if err != nil {
		t.Fatalf("table_info %s: %v", table, err)
	}
	defer rows.Close()
	out := make(map[string]tableColumn)
	for rows.Next() {
		var (
			cid     int
			col     tableColumn
			notNull int
			pk      int
		)
		if err := rows.Scan(&cid, &col.Name, &col.Type, &notNull, &col.Default, &pk); err != nil {
			t.Fatalf("scan table_info %s: %v", table, err)
		}
		col.NotNull = notNull != 0
		col.PrimaryKey = pk
		out[col.Name] = col
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("table_info %s: %v", table, err)
	}
	return out
}

// foreignKey is one row of PRAGMA foreign_key_list.
type foreignKey struct {
	Table    string
	From     string
	To       string
	OnDelete string
}

func foreignKeys(t *testing.T, sqlDB *sql.DB, table string) []foreignKey {
	t.Helper()
	rows, err := sqlDB.QueryContext(context.Background(), `PRAGMA foreign_key_list(`+table+`)`)
	if err != nil {
		t.Fatalf("foreign_key_list %s: %v", table, err)
	}
	defer rows.Close()
	var out []foreignKey
	for rows.Next() {
		var (
			id, seq                     int
			tableName, from, to         string
			onUpdate, onDelete, matches string
		)
		if err := rows.Scan(&id, &seq, &tableName, &from, &to, &onUpdate, &onDelete, &matches); err != nil {
			t.Fatalf("scan foreign_key_list %s: %v", table, err)
		}
		out = append(out, foreignKey{Table: tableName, From: from, To: to, OnDelete: onDelete})
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("foreign_key_list %s: %v", table, err)
	}
	return out
}

func indexColumns(t *testing.T, sqlDB *sql.DB, index string) []string {
	t.Helper()
	rows, err := sqlDB.QueryContext(context.Background(), `PRAGMA index_info(`+index+`)`)
	if err != nil {
		t.Fatalf("index_info %s: %v", index, err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var (
			seqNo, cid int
			name       string
		)
		if err := rows.Scan(&seqNo, &cid, &name); err != nil {
			t.Fatalf("scan index_info %s: %v", index, err)
		}
		out = append(out, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("index_info %s: %v", index, err)
	}
	return out
}

// pgTableColumns mirrors tableColumns using the PostgreSQL catalogs. The
// default value loses PostgreSQL's ::type cast suffix (for example 'open').
func pgTableColumns(t *testing.T, sqlDB *sql.DB, table string) map[string]tableColumn {
	t.Helper()
	rows, err := sqlDB.QueryContext(context.Background(), `
		SELECT c.column_name, c.data_type, c.is_nullable, COALESCE(c.column_default, ''),
		       COALESCE(pk.ord, 0)
		FROM information_schema.columns c
		LEFT JOIN (
			SELECT kcu.column_name, kcu.ordinal_position AS ord
			FROM information_schema.table_constraints tc
			JOIN information_schema.key_column_usage kcu
			  ON kcu.constraint_name = tc.constraint_name
			 AND kcu.constraint_schema = tc.constraint_schema
			 AND kcu.table_name = tc.table_name
			WHERE tc.constraint_type = 'PRIMARY KEY'
			  AND tc.table_schema = current_schema()
			  AND tc.table_name = ?
		) pk ON pk.column_name = c.column_name
		WHERE c.table_schema = current_schema() AND c.table_name = ?`, table, table)
	if err != nil {
		t.Fatalf("pg columns %s: %v", table, err)
	}
	defer rows.Close()
	out := make(map[string]tableColumn)
	for rows.Next() {
		var (
			col     tableColumn
			typ     string
			notNull string
			pk      int
		)
		if err := rows.Scan(&col.Name, &typ, &notNull, &col.Default, &pk); err != nil {
			t.Fatalf("scan pg columns %s: %v", table, err)
		}
		col.NotNull = notNull == "NO"
		col.PrimaryKey = pk
		if raw := col.Default.String; raw != "" {
			if idx := strings.Index(raw, "::"); idx >= 0 {
				col.Default.String = raw[:idx]
			}
		}
		out[col.Name] = col
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate pg columns %s: %v", table, err)
	}
	return out
}

// pgForeignKeys mirrors foreignKeys using the PostgreSQL catalogs.
func pgForeignKeys(t *testing.T, sqlDB *sql.DB, table string) []foreignKey {
	t.Helper()
	rows, err := sqlDB.QueryContext(context.Background(), `
		SELECT kcu.column_name, ccu.table_name, ccu.column_name, rc.delete_rule
		FROM information_schema.referential_constraints rc
		JOIN information_schema.key_column_usage kcu
		  ON kcu.constraint_name = rc.constraint_name
		 AND kcu.constraint_schema = rc.constraint_schema
		JOIN information_schema.constraint_column_usage ccu
		  ON ccu.constraint_name = rc.unique_constraint_name
		 AND ccu.constraint_schema = rc.unique_constraint_schema
		WHERE rc.constraint_schema = current_schema() AND kcu.table_name = ?`, table)
	if err != nil {
		t.Fatalf("pg foreign keys %s: %v", table, err)
	}
	defer rows.Close()
	var out []foreignKey
	for rows.Next() {
		var fk foreignKey
		if err := rows.Scan(&fk.From, &fk.Table, &fk.To, &fk.OnDelete); err != nil {
			t.Fatalf("scan pg foreign keys %s: %v", table, err)
		}
		out = append(out, fk)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate pg foreign keys %s: %v", table, err)
	}
	return out
}

// pgIndexColumns mirrors indexColumns using the PostgreSQL catalogs.
func pgIndexColumns(t *testing.T, sqlDB *sql.DB, index string) []string {
	t.Helper()
	rows, err := sqlDB.QueryContext(context.Background(), `
		SELECT a.attname
		FROM pg_index i
		JOIN pg_class ic ON ic.oid = i.indexrelid
		JOIN pg_class tc ON tc.oid = i.indrelid
		JOIN pg_namespace n ON n.oid = ic.relnamespace
		JOIN LATERAL unnest(string_to_array(i.indkey::text, ' ')::int2[]) WITH ORDINALITY AS k(attnum, ord) ON TRUE
		JOIN pg_attribute a ON a.attrelid = tc.oid AND a.attnum = k.attnum
		WHERE n.nspname = current_schema() AND ic.relname = ?
		ORDER BY k.ord`, index)
	if err != nil {
		t.Fatalf("pg index columns %s: %v", index, err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatalf("scan pg index columns %s: %v", index, err)
		}
		out = append(out, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate pg index columns %s: %v", index, err)
	}
	return out
}

// entryKey identifies one allow/deny rule independently of iteration order.
func entryKey(userID, effect string) string { return userID + "|" + effect }

func entriesByKey(entries []domain.AgentAccessEntry) map[string]domain.AgentAccessEntry {
	out := make(map[string]domain.AgentAccessEntry, len(entries))
	for _, e := range entries {
		out[entryKey(e.UserID, e.Effect)] = e
	}
	return out
}

func TestMigration0002Schema(t *testing.T) {
	// Assert the PostgreSQL schema (the production target); the SQLite PRAGMA
	// helpers below are kept for the pre-0003 upgrade simulation in users_test.go.
	sqlDB := testutil.NewDB(t)
	ctx := context.Background()

	t.Run("agents.access_mode", func(t *testing.T) {
		cols := pgTableColumns(t, sqlDB, "agents")
		col, ok := cols["access_mode"]
		if !ok {
			t.Fatal("agents.access_mode column missing")
		}
		if !col.NotNull {
			t.Fatal("agents.access_mode must be NOT NULL")
		}
		if got, want := col.Default.String, "'open'"; got != want {
			t.Fatalf("agents.access_mode default = %q, want %q", got, want)
		}
	})

	t.Run("lark_apps.agent_ids_json", func(t *testing.T) {
		cols := pgTableColumns(t, sqlDB, "lark_apps")
		col, ok := cols["agent_ids_json"]
		if !ok {
			t.Fatal("lark_apps.agent_ids_json column missing")
		}
		if !col.NotNull {
			t.Fatal("lark_apps.agent_ids_json must be NOT NULL")
		}
		if got, want := col.Default.String, "'[]'"; got != want {
			t.Fatalf("lark_apps.agent_ids_json default = %q, want %q", got, want)
		}
	})

	t.Run("users identity columns and unique index", func(t *testing.T) {
		cols := pgTableColumns(t, sqlDB, "users")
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
		if idx := pgIndexColumns(t, sqlDB, "idx_users_lark_union"); len(idx) != 1 || idx[0] != "lark_union_id" {
			t.Fatalf("idx_users_lark_union columns = %v, want [lark_union_id]", idx)
		}
	})

	t.Run("agent_access_entries columns and primary key", func(t *testing.T) {
		cols := pgTableColumns(t, sqlDB, "agent_access_entries")
		for _, name := range []string{"agent_id", "user_id", "effect", "created_by", "created_at"} {
			if _, ok := cols[name]; !ok {
				t.Fatalf("agent_access_entries.%s column missing", name)
			}
		}
		if !cols["agent_id"].NotNull || !cols["user_id"].NotNull ||
			!cols["effect"].NotNull || !cols["created_at"].NotNull {
			t.Fatal("agent_id, user_id, effect and created_at must be NOT NULL")
		}
		if cols["created_by"].NotNull {
			t.Fatal("created_by must be nullable")
		}
		if got := []int{cols["agent_id"].PrimaryKey, cols["user_id"].PrimaryKey, cols["effect"].PrimaryKey}; got[0] != 1 || got[1] != 2 || got[2] != 3 {
			t.Fatalf("PK positions = %v, want agent_id=1 user_id=2 effect=3", got)
		}
	})

	t.Run("agent_access_entries foreign keys", func(t *testing.T) {
		want := map[[2]string]string{
			{"agent_id", "agents"}:  "CASCADE",
			{"user_id", "users"}:    "CASCADE",
			{"created_by", "users"}: "SET NULL",
		}
		got := make(map[[2]string]string)
		for _, fk := range pgForeignKeys(t, sqlDB, "agent_access_entries") {
			got[[2]string{fk.From, fk.Table}] = fk.OnDelete
			if fk.To != "id" {
				t.Fatalf("fk %s -> %s.%s, want target id", fk.From, fk.Table, fk.To)
			}
		}
		for key, wantAction := range want {
			if got[key] != wantAction {
				t.Fatalf("fk %s -> %s ON DELETE = %q, want %q", key[0], key[1], got[key], wantAction)
			}
		}
	})

	t.Run("agent_access_entries user index", func(t *testing.T) {
		cols := pgIndexColumns(t, sqlDB, "idx_agent_access_user")
		if len(cols) != 2 || cols[0] != "user_id" || cols[1] != "agent_id" {
			t.Fatalf("idx_agent_access_user columns = %v, want [user_id agent_id]", cols)
		}
	})

	t.Run("check constraints reject unknown values", func(t *testing.T) {
		agent := testutil.SeedAgent(t, sqlDB, "schema agent")
		if _, err := sqlDB.ExecContext(ctx,
			`UPDATE agents SET access_mode = 'everyone' WHERE id = ?`, agent.ID); err == nil {
			t.Fatal("CHECK accepted access_mode = 'everyone'")
		}
		user := testutil.SeedUser(t, sqlDB, domain.RoleMember)
		if _, err := sqlDB.ExecContext(ctx,
			`INSERT INTO agent_access_entries (agent_id, user_id, effect, created_at) VALUES (?,?,?,?)`,
			agent.ID, user.ID, "maybe", domain.MS(domain.Now())); err == nil {
			t.Fatal("CHECK accepted effect = 'maybe'")
		}
	})
}

func TestMigrateIsIdempotentForAgentAccess(t *testing.T) {
	sqlDB := testutil.NewDB(t)
	ctx := context.Background()

	// NewDB already migrated once; a repeated startup must be a no-op.
	if err := db.Migrate(ctx, sqlDB); err != nil {
		t.Fatalf("second migrate: %v", err)
	}
	if err := db.Migrate(ctx, sqlDB); err != nil {
		t.Fatalf("third migrate: %v", err)
	}
	// PostgreSQL applies the merged 0001 migration; the SQLite history keeps
	// 0002 as a separate version. (T21 rewrites the rest of this SQLite-shaped
	// schema test for PostgreSQL.)
	wantedVersion := 2
	if db.Dialect(sqlDB) == db.DialectPostgres {
		wantedVersion = 1
	}
	var n int
	if err := sqlDB.QueryRowContext(ctx,
		`SELECT COUNT(1) FROM schema_migrations WHERE version = ?`, wantedVersion).Scan(&n); err != nil {
		t.Fatalf("count migrations: %v", err)
	}
	if n != 1 {
		t.Fatalf("migration %d recorded %d times, want 1", wantedVersion, n)
	}

	// Rows created after re-migration keep the open default.
	agent := testutil.SeedAgent(t, sqlDB, "post-migrate agent")
	mode, entries, err := db.ListAgentAccess(ctx, sqlDB, agent.ID)
	if err != nil {
		t.Fatalf("list agent access: %v", err)
	}
	if mode != domain.AgentAccessOpen || len(entries) != 0 {
		t.Fatalf("mode/entries = %q/%d, want open/0", mode, len(entries))
	}
}

func TestReplaceAndListAgentAccess(t *testing.T) {
	sqlDB := testutil.NewDB(t)
	ctx := context.Background()
	agent := testutil.SeedAgent(t, sqlDB, "ACL agent")
	alice := testutil.SeedUser(t, sqlDB, domain.RoleAdmin)
	bob := testutil.SeedUser(t, sqlDB, domain.RoleMember)

	mode, entries, err := db.ListAgentAccess(ctx, sqlDB, agent.ID)
	if err != nil {
		t.Fatalf("list default access: %v", err)
	}
	if mode != domain.AgentAccessOpen {
		t.Fatalf("default mode = %q, want %q", mode, domain.AgentAccessOpen)
	}
	if len(entries) != 0 {
		t.Fatalf("default entries = %+v, want none", entries)
	}

	created := domain.Now()
	lastLogin := domain.Time(domain.MS(domain.Now()))
	if _, err := sqlDB.ExecContext(ctx,
		`UPDATE users SET last_login_at = ? WHERE id = ?`, domain.MS(lastLogin), alice.ID); err != nil {
		t.Fatalf("set last_login_at: %v", err)
	}
	if err := db.ReplaceAgentAccess(ctx, sqlDB, agent.ID, domain.AgentAccessRestricted, []domain.AgentAccessEntry{
		{UserID: alice.ID, Effect: domain.AgentAccessAllow, CreatedBy: bob.ID, CreatedAt: created},
		{UserID: bob.ID, Effect: domain.AgentAccessDeny},
	}); err != nil {
		t.Fatalf("replace access: %v", err)
	}

	mode, entries, err = db.ListAgentAccess(ctx, sqlDB, agent.ID)
	if err != nil {
		t.Fatalf("list replaced access: %v", err)
	}
	if mode != domain.AgentAccessRestricted {
		t.Fatalf("mode = %q, want %q", mode, domain.AgentAccessRestricted)
	}
	if len(entries) != 2 {
		t.Fatalf("entries = %+v, want 2", entries)
	}
	byKey := entriesByKey(entries)
	allow, ok := byKey[entryKey(alice.ID, domain.AgentAccessAllow)]
	if !ok {
		t.Fatalf("alice allow entry missing: %+v", entries)
	}
	if allow.AgentID != agent.ID {
		t.Fatalf("allow agent_id = %q, want %q", allow.AgentID, agent.ID)
	}
	if allow.CreatedBy != bob.ID {
		t.Fatalf("allow created_by = %q, want %q", allow.CreatedBy, bob.ID)
	}
	if allow.CreatedAt.UnixMilli() != created.UnixMilli() {
		t.Fatalf("allow created_at = %v, want %v", allow.CreatedAt, created)
	}
	if allow.User.ID != alice.ID || allow.User.Name != alice.Name || allow.User.Email != alice.Email ||
		allow.User.AvatarURL != alice.AvatarURL {
		t.Fatalf("allow user brief = %+v, want %+v", allow.User, domain.Brief(alice))
	}
	// The picker labels admins/members and Lark accounts from the brief.
	if allow.User.LarkOpenID != alice.LarkOpenID || allow.User.Role != domain.RoleAdmin ||
		allow.User.Source != alice.Source || allow.User.Status != alice.Status {
		t.Fatalf("allow user labels = %+v, want open_id=%q role=admin source=%q status=%q",
			allow.User, alice.LarkOpenID, alice.Source, alice.Status)
	}
	if allow.User.CreatedAt.UnixMilli() != alice.CreatedAt.UnixMilli() {
		t.Fatalf("allow user created_at = %v, want %v", allow.User.CreatedAt, alice.CreatedAt)
	}
	if allow.User.LastLoginAt == nil || allow.User.LastLoginAt.UnixMilli() != lastLogin.UnixMilli() {
		t.Fatalf("allow user last_login_at = %v, want %v", allow.User.LastLoginAt, lastLogin)
	}
	deny, ok := byKey[entryKey(bob.ID, domain.AgentAccessDeny)]
	if !ok {
		t.Fatalf("bob deny entry missing: %+v", entries)
	}
	if deny.CreatedAt.IsZero() {
		t.Fatal("deny created_at not defaulted")
	}
	if deny.User.ID != bob.ID || deny.User.Name != bob.Name || deny.User.Role != domain.RoleMember {
		t.Fatalf("deny user brief = %+v, want %s/%s/member", deny.User, bob.ID, bob.Name)
	}
	if deny.User.LastLoginAt != nil {
		t.Fatalf("deny user last_login_at = %v, want nil", deny.User.LastLoginAt)
	}

	// The mode is persisted on the agents row, not only returned by the join.
	var storedMode string
	if err := sqlDB.QueryRowContext(ctx,
		`SELECT access_mode FROM agents WHERE id = ?`, agent.ID).Scan(&storedMode); err != nil {
		t.Fatalf("read agents.access_mode: %v", err)
	}
	if storedMode != domain.AgentAccessRestricted {
		t.Fatalf("agents.access_mode = %q, want %q", storedMode, domain.AgentAccessRestricted)
	}

	// Replacing is a full rewrite: the previous deny must disappear.
	if err := db.ReplaceAgentAccess(ctx, sqlDB, agent.ID, domain.AgentAccessRestricted, []domain.AgentAccessEntry{
		{UserID: alice.ID, Effect: domain.AgentAccessAllow, CreatedAt: created},
	}); err != nil {
		t.Fatalf("replace access again: %v", err)
	}
	_, entries, err = db.ListAgentAccess(ctx, sqlDB, agent.ID)
	if err != nil {
		t.Fatalf("list after second replace: %v", err)
	}
	if len(entries) != 1 || entries[0].Effect != domain.AgentAccessAllow || entries[0].UserID != alice.ID {
		t.Fatalf("entries after second replace = %+v, want only alice allow", entries)
	}

	// An open mode may carry no entries at all.
	if err := db.ReplaceAgentAccess(ctx, sqlDB, agent.ID, domain.AgentAccessOpen, nil); err != nil {
		t.Fatalf("replace with open: %v", err)
	}
	mode, entries, err = db.ListAgentAccess(ctx, sqlDB, agent.ID)
	if err != nil {
		t.Fatalf("list after open: %v", err)
	}
	if mode != domain.AgentAccessOpen || len(entries) != 0 {
		t.Fatalf("mode/entries after open = %q/%+v, want open/none", mode, entries)
	}
}

func TestAgentAccessRejectsUnknownAgentAndBadInput(t *testing.T) {
	sqlDB := testutil.NewDB(t)
	ctx := context.Background()

	if _, _, err := db.ListAgentAccess(ctx, sqlDB, "ag_missing"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("ListAgentAccess missing agent error = %v, want sql.ErrNoRows", err)
	}
	if err := db.ReplaceAgentAccess(ctx, sqlDB, "ag_missing", domain.AgentAccessOpen, nil); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("ReplaceAgentAccess missing agent error = %v, want sql.ErrNoRows", err)
	}

	agent := testutil.SeedAgent(t, sqlDB, "validation agent")
	user := testutil.SeedUser(t, sqlDB, domain.RoleMember)

	if err := db.ReplaceAgentAccess(ctx, sqlDB, agent.ID, "everyone", nil); err == nil {
		t.Fatal("ReplaceAgentAccess accepted an invalid mode")
	}
	if err := db.ReplaceAgentAccess(ctx, sqlDB, agent.ID, domain.AgentAccessRestricted, []domain.AgentAccessEntry{
		{UserID: user.ID, Effect: "maybe"},
	}); err == nil {
		t.Fatal("ReplaceAgentAccess accepted an invalid effect")
	}
	if err := db.ReplaceAgentAccess(ctx, sqlDB, agent.ID, domain.AgentAccessRestricted, []domain.AgentAccessEntry{
		{UserID: "u_missing", Effect: domain.AgentAccessAllow},
	}); err == nil {
		t.Fatal("ReplaceAgentAccess accepted an unknown user (FK must fail)")
	}

	// Every failed replace must roll back: no partial mode/entry writes survive.
	mode, entries, err := db.ListAgentAccess(ctx, sqlDB, agent.ID)
	if err != nil {
		t.Fatalf("list after failed replaces: %v", err)
	}
	if mode != domain.AgentAccessOpen || len(entries) != 0 {
		t.Fatalf("state after failed replaces = %q/%+v, want open/none", mode, entries)
	}
}

func TestListAgentAccessForAgents(t *testing.T) {
	sqlDB := testutil.NewDB(t)
	ctx := context.Background()
	first := testutil.SeedAgent(t, sqlDB, "first agent")
	second := testutil.SeedAgent(t, sqlDB, "second agent")
	empty := testutil.SeedAgent(t, sqlDB, "empty agent")
	alice := testutil.SeedUser(t, sqlDB, domain.RoleMember)
	bob := testutil.SeedUser(t, sqlDB, domain.RoleMember)

	if err := db.ReplaceAgentAccess(ctx, sqlDB, first.ID, domain.AgentAccessRestricted, []domain.AgentAccessEntry{
		{UserID: alice.ID, Effect: domain.AgentAccessAllow},
		{UserID: bob.ID, Effect: domain.AgentAccessDeny},
	}); err != nil {
		t.Fatalf("replace first: %v", err)
	}
	if err := db.ReplaceAgentAccess(ctx, sqlDB, second.ID, domain.AgentAccessRestricted, []domain.AgentAccessEntry{
		{UserID: bob.ID, Effect: domain.AgentAccessAllow},
	}); err != nil {
		t.Fatalf("replace second: %v", err)
	}

	grouped, err := db.ListAgentAccessForAgents(ctx, sqlDB, []string{first.ID, second.ID, empty.ID})
	if err != nil {
		t.Fatalf("list for agents: %v", err)
	}
	if got := len(grouped[first.ID]); got != 2 {
		t.Fatalf("first agent entries = %d, want 2", got)
	}
	if got := len(grouped[second.ID]); got != 1 {
		t.Fatalf("second agent entries = %d, want 1", got)
	}
	if _, ok := grouped[empty.ID]; ok {
		t.Fatalf("empty agent must not appear in the map: %+v", grouped)
	}
	secondEntry := entriesByKey(grouped[second.ID])[entryKey(bob.ID, domain.AgentAccessAllow)]
	if secondEntry.User.Name != bob.Name || secondEntry.User.LarkOpenID != bob.LarkOpenID ||
		secondEntry.User.Role != bob.Role || secondEntry.User.Status != bob.Status {
		t.Fatalf("second agent user brief = %+v, want %+v", secondEntry.User, domain.Brief(bob))
	}

	// Duplicate ids must not duplicate rows, an empty selection short-circuits.
	grouped, err = db.ListAgentAccessForAgents(ctx, sqlDB, []string{first.ID, first.ID})
	if err != nil {
		t.Fatalf("list duplicate ids: %v", err)
	}
	if got := len(grouped[first.ID]); got != 2 {
		t.Fatalf("duplicate id entries = %d, want 2", got)
	}
	grouped, err = db.ListAgentAccessForAgents(ctx, sqlDB, nil)
	if err != nil {
		t.Fatalf("list no ids: %v", err)
	}
	if grouped == nil || len(grouped) != 0 {
		t.Fatalf("empty selection = %+v, want empty map", grouped)
	}
}

func TestAgentAccessCascades(t *testing.T) {
	ctx := context.Background()

	t.Run("agent delete removes entries", func(t *testing.T) {
		sqlDB := testutil.NewDB(t)
		agent := testutil.SeedAgent(t, sqlDB, "cascade agent")
		alice := testutil.SeedUser(t, sqlDB, domain.RoleMember)
		bob := testutil.SeedUser(t, sqlDB, domain.RoleMember)
		if err := db.ReplaceAgentAccess(ctx, sqlDB, agent.ID, domain.AgentAccessRestricted, []domain.AgentAccessEntry{
			{UserID: alice.ID, Effect: domain.AgentAccessAllow, CreatedBy: bob.ID},
			{UserID: bob.ID, Effect: domain.AgentAccessDeny},
		}); err != nil {
			t.Fatalf("replace access: %v", err)
		}
		if _, err := sqlDB.ExecContext(ctx, `DELETE FROM agents WHERE id = ?`, agent.ID); err != nil {
			t.Fatalf("delete agent: %v", err)
		}
		var n int
		if err := sqlDB.QueryRowContext(ctx,
			`SELECT COUNT(1) FROM agent_access_entries WHERE agent_id = ?`, agent.ID).Scan(&n); err != nil {
			t.Fatalf("count entries: %v", err)
		}
		if n != 0 {
			t.Fatalf("entries after agent delete = %d, want 0", n)
		}
	})

	t.Run("user delete cascades rows and nulls created_by", func(t *testing.T) {
		sqlDB := testutil.NewDB(t)
		agent := testutil.SeedAgent(t, sqlDB, "cascade agent")
		alice := testutil.SeedUser(t, sqlDB, domain.RoleMember)
		bob := testutil.SeedUser(t, sqlDB, domain.RoleMember)
		if err := db.ReplaceAgentAccess(ctx, sqlDB, agent.ID, domain.AgentAccessRestricted, []domain.AgentAccessEntry{
			{UserID: alice.ID, Effect: domain.AgentAccessAllow, CreatedBy: bob.ID},
			{UserID: bob.ID, Effect: domain.AgentAccessDeny, CreatedBy: alice.ID},
		}); err != nil {
			t.Fatalf("replace access: %v", err)
		}
		if _, err := sqlDB.ExecContext(ctx, `DELETE FROM users WHERE id = ?`, bob.ID); err != nil {
			t.Fatalf("delete user: %v", err)
		}

		rows, err := sqlDB.QueryContext(ctx,
			`SELECT user_id, COALESCE(created_by, '') FROM agent_access_entries WHERE agent_id = ?`, agent.ID)
		if err != nil {
			t.Fatalf("query entries: %v", err)
		}
		defer rows.Close()
		var userIDs, createdBys []string
		for rows.Next() {
			var userID, createdBy string
			if err := rows.Scan(&userID, &createdBy); err != nil {
				t.Fatalf("scan entry: %v", err)
			}
			userIDs = append(userIDs, userID)
			createdBys = append(createdBys, createdBy)
		}
		if err := rows.Err(); err != nil {
			t.Fatalf("iterate entries: %v", err)
		}
		if len(userIDs) != 1 || userIDs[0] != alice.ID {
			t.Fatalf("remaining user ids = %v, want [%s]", userIDs, alice.ID)
		}
		if createdBys[0] != "" {
			t.Fatalf("created_by after user delete = %q, want NULL", createdBys[0])
		}
	})
}

// TestLarkAppAgentIDsJSON covers the raw column added by migration 0002 only;
// the LarkAppRepo column/scan/insert/update wiring belongs to T5
// (internal/db/lark_apps.go) and is intentionally not asserted here.
func TestLarkAppAgentIDsJSON(t *testing.T) {
	sqlDB := testutil.NewDB(t)
	ctx := context.Background()
	now := domain.MS(domain.Now())
	if _, err := sqlDB.ExecContext(ctx, `INSERT INTO lark_apps
		(id, name, app_id, app_secret_enc, created_at, updated_at)
		VALUES (?,?,?,?,?,?)`, "la_test", "Test App", "cli_test", "enc-secret", now, now); err != nil {
		t.Fatalf("insert lark app: %v", err)
	}

	var raw string
	if err := sqlDB.QueryRowContext(ctx,
		`SELECT agent_ids_json FROM lark_apps WHERE id = 'la_test'`).Scan(&raw); err != nil {
		t.Fatalf("read default agent_ids_json: %v", err)
	}
	if raw != "[]" {
		t.Fatalf("default agent_ids_json = %q, want []", raw)
	}

	want := []string{"ag_one", "ag_two"}
	encoded, err := json.Marshal(want)
	if err != nil {
		t.Fatalf("marshal ids: %v", err)
	}
	if _, err := sqlDB.ExecContext(ctx,
		`UPDATE lark_apps SET agent_ids_json = ? WHERE id = 'la_test'`, string(encoded)); err != nil {
		t.Fatalf("update agent_ids_json: %v", err)
	}
	if err := sqlDB.QueryRowContext(ctx,
		`SELECT agent_ids_json FROM lark_apps WHERE id = 'la_test'`).Scan(&raw); err != nil {
		t.Fatalf("read agent_ids_json: %v", err)
	}
	var decoded []string
	if err := json.Unmarshal([]byte(raw), &decoded); err != nil {
		t.Fatalf("decode agent_ids_json %q: %v", raw, err)
	}
	if len(decoded) != len(want) || decoded[0] != want[0] || decoded[1] != want[1] {
		t.Fatalf("agent_ids_json round trip = %v, want %v", decoded, want)
	}

	if _, err := sqlDB.ExecContext(ctx,
		`UPDATE lark_apps SET agent_ids_json = NULL WHERE id = 'la_test'`); err == nil {
		t.Fatal("lark_apps.agent_ids_json accepted NULL")
	}
}

func TestListAgentAccessModes(t *testing.T) {
	sqlDB := testutil.NewDB(t)
	ctx := context.Background()
	openAgent := testutil.SeedAgent(t, sqlDB, "open mode agent")
	restrictedAgent := testutil.SeedAgent(t, sqlDB, "restricted mode agent")
	if err := db.ReplaceAgentAccess(ctx, sqlDB, restrictedAgent.ID, domain.AgentAccessRestricted, nil); err != nil {
		t.Fatalf("restrict agent: %v", err)
	}

	modes, err := db.ListAgentAccessModes(ctx, sqlDB, []string{openAgent.ID, restrictedAgent.ID, openAgent.ID, "ag_missing"})
	if err != nil {
		t.Fatalf("list access modes: %v", err)
	}
	if len(modes) != 2 {
		t.Fatalf("modes = %v, want 2 entries", modes)
	}
	if modes[openAgent.ID] != domain.AgentAccessOpen {
		t.Fatalf("open agent mode = %q", modes[openAgent.ID])
	}
	if modes[restrictedAgent.ID] != domain.AgentAccessRestricted {
		t.Fatalf("restricted agent mode = %q", modes[restrictedAgent.ID])
	}
	if _, ok := modes["ag_missing"]; ok {
		t.Fatalf("missing agent must be absent: %v", modes)
	}

	empty, err := db.ListAgentAccessModes(ctx, sqlDB, nil)
	if err != nil {
		t.Fatalf("list access modes without ids: %v", err)
	}
	if empty == nil || len(empty) != 0 {
		t.Fatalf("empty selection = %v, want empty map", empty)
	}
}
