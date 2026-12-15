package db_test

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mingjiezxc/a2a-agent-hub/internal/db"
	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
	"github.com/mingjiezxc/a2a-agent-hub/internal/testutil"
)

func TestMigrateSQLite(t *testing.T) {
	sqlDB, err := db.Open(filepath.Join(t.TempDir(), "migrate.db"))
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	ctx := context.Background()

	if err := db.Migrate(ctx, sqlDB); err != nil {
		t.Fatalf("migrate sqlite: %v", err)
	}
	if got := db.Dialect(sqlDB); got != db.DialectSQLite {
		t.Fatalf("Dialect = %q, want %q", got, db.DialectSQLite)
	}
	var applied int
	if err := sqlDB.QueryRowContext(ctx,
		`SELECT COUNT(1) FROM schema_migrations WHERE version = 3`).Scan(&applied); err != nil {
		t.Fatalf("count sqlite migrations: %v", err)
	}
	if applied != 1 {
		t.Fatalf("sqlite migration 3 recorded %d times, want 1", applied)
	}
	var groupsApplied int
	if err := sqlDB.QueryRowContext(ctx,
		`SELECT COUNT(1) FROM schema_migrations WHERE version = 4`).Scan(&groupsApplied); err != nil {
		t.Fatalf("count sqlite group migration: %v", err)
	}
	if groupsApplied != 1 {
		t.Fatalf("sqlite migration 4 recorded %d times, want 1", groupsApplied)
	}
	var errorColumn int
	if err := sqlDB.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM pragma_table_info('messages') WHERE name = 'error_message'`).
		Scan(&errorColumn); err != nil {
		t.Fatalf("check sqlite messages.error_message: %v", err)
	}
	if errorColumn != 1 {
		t.Fatalf("sqlite messages.error_message columns = %d, want 1", errorColumn)
	}
	// A second run is a no-op.
	if err := db.Migrate(ctx, sqlDB); err != nil {
		t.Fatalf("second sqlite migrate: %v", err)
	}
}

func TestMigratePostgres(t *testing.T) {
	if strings.TrimSpace(os.Getenv("TEST_DATABASE_URL")) == "" {
		t.Skip("TEST_DATABASE_URL not set; PostgreSQL migrations are integration-tested only")
	}
	sqlDB := testutil.NewDB(t)
	ctx := context.Background()

	if got := db.Dialect(sqlDB); got != db.DialectPostgres {
		t.Fatalf("Dialect = %q, want %q", got, db.DialectPostgres)
	}

	var applied int
	if err := sqlDB.QueryRowContext(ctx,
		`SELECT COUNT(1) FROM schema_migrations WHERE version = 1`).Scan(&applied); err != nil {
		t.Fatalf("count pg migrations: %v", err)
	}
	if applied != 1 {
		t.Fatalf("pg migration 1 recorded %d times, want 1", applied)
	}
	var groupsApplied int
	if err := sqlDB.QueryRowContext(ctx,
		`SELECT COUNT(1) FROM schema_migrations WHERE version = 2`).Scan(&groupsApplied); err != nil {
		t.Fatalf("count pg group migration: %v", err)
	}
	if groupsApplied != 1 {
		t.Fatalf("pg migration 2 recorded %d times, want 1", groupsApplied)
	}
	var errorColumn bool
	if err := sqlDB.QueryRowContext(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM information_schema.columns
			WHERE table_schema = current_schema() AND table_name = 'messages'
			  AND column_name = 'error_message'
		)`).Scan(&errorColumn); err != nil {
		t.Fatalf("check pg messages.error_message: %v", err)
	}
	if !errorColumn {
		t.Fatalf("pg messages.error_message column missing")
	}

	// Core tables live in the private search_path schema.
	for _, table := range []string{
		"users", "sessions", "oauth_states", "agents", "lark_apps",
		"conversations", "messages", "turns", "api_tokens",
		"agent_access_entries", "lark_chat_bindings", "lark_events", "mcp_servers",
		"audit_logs", "usage_events", "tool_calls",
		"user_groups", "user_group_members", "agent_group_access_entries",
	} {
		var exists bool
		if err := sqlDB.QueryRowContext(ctx, `
			SELECT EXISTS (
				SELECT 1 FROM information_schema.tables
				WHERE table_schema = current_schema() AND table_name = ?
			)`, table).Scan(&exists); err != nil {
			t.Fatalf("table check %s: %v", table, err)
		}
		if !exists {
			t.Fatalf("table %s missing from schema %s", table, currentSchema(t, sqlDB))
		}
	}

	// Log tables are TimescaleDB hypertables in this schema.
	rows, err := sqlDB.QueryContext(ctx, `
		SELECT hypertable_name
		FROM timescaledb_information.hypertables
		WHERE hypertable_schema = current_schema()
		ORDER BY hypertable_name`)
	if err != nil {
		t.Fatalf("query hypertables (is TimescaleDB enabled?): %v", err)
	}
	defer rows.Close()
	var hypertables []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatalf("scan hypertable: %v", err)
		}
		hypertables = append(hypertables, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate hypertables: %v", err)
	}
	for _, want := range []string{"audit_logs", "tool_calls", "usage_events"} {
		found := false
		for _, name := range hypertables {
			if name == want {
				found = true
			}
		}
		if !found {
			t.Fatalf("hypertable %s missing (have %v)", want, hypertables)
		}
	}

	// Hypertable-compatible composite primary keys.
	for table, want := range map[string][]string{
		"usage_events": {"id", "created_at"},
		"tool_calls":   {"id", "created_at"},
		"audit_logs":   {"id", "created_at"},
	} {
		got := primaryKeyColumns(t, sqlDB, table)
		if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
			t.Fatalf("%s primary key = %v, want %v", table, got, want)
		}
	}

	// The SQLite partial unique index keeps its predicate.
	var indexDef string
	if err := sqlDB.QueryRowContext(ctx, `
		SELECT indexdef FROM pg_indexes
		WHERE schemaname = current_schema() AND indexname = 'idx_lark_apps_single_login'`).Scan(&indexDef); err != nil {
		t.Fatalf("read partial index: %v", err)
	}
	if !strings.Contains(strings.ToUpper(indexDef), "WHERE") {
		t.Fatalf("idx_lark_apps_single_login is not partial: %s", indexDef)
	}

	// The wrapper driver rewrites ? placeholders against the real server.
	now := domain.MS(domain.Now())
	if _, err := sqlDB.ExecContext(ctx, `INSERT INTO users
		(id, lark_open_id, name, role, source, status, created_at)
		VALUES (?,?,?,?,?,?,?)`,
		"u_pg", "ou_pg", "PG User", "member", "dev", "active", now); err != nil {
		t.Fatalf("insert with ? placeholders: %v", err)
	}
	var name string
	if err := sqlDB.QueryRowContext(ctx, `SELECT name FROM users WHERE id = ?`, "u_pg").Scan(&name); err != nil {
		t.Fatalf("select with ? placeholder: %v", err)
	}
	if name != "PG User" {
		t.Fatalf("name = %q", name)
	}

	// A second run must not try to recreate the schema.
	if err := db.Migrate(ctx, sqlDB); err != nil {
		t.Fatalf("second pg migrate: %v", err)
	}
}

func currentSchema(t *testing.T, sqlDB *sql.DB) string {
	t.Helper()
	var schema string
	if err := sqlDB.QueryRowContext(context.Background(), `SELECT current_schema()`).Scan(&schema); err != nil {
		t.Fatalf("current_schema: %v", err)
	}
	return schema
}

func primaryKeyColumns(t *testing.T, sqlDB *sql.DB, table string) []string {
	t.Helper()
	rows, err := sqlDB.QueryContext(context.Background(), `
		SELECT kcu.column_name
		FROM information_schema.table_constraints tc
		JOIN information_schema.key_column_usage kcu
		  ON kcu.constraint_name = tc.constraint_name
		 AND kcu.table_schema = tc.table_schema
		 AND kcu.table_name = tc.table_name
		WHERE tc.constraint_type = 'PRIMARY KEY'
		  AND tc.table_schema = current_schema()
		  AND tc.table_name = ?
		ORDER BY kcu.ordinal_position`, table)
	if err != nil {
		t.Fatalf("primary key %s: %v", table, err)
	}
	defer rows.Close()
	var cols []string
	for rows.Next() {
		var col string
		if err := rows.Scan(&col); err != nil {
			t.Fatalf("scan primary key %s: %v", table, err)
		}
		cols = append(cols, col)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate primary key %s: %v", table, err)
	}
	return cols
}
