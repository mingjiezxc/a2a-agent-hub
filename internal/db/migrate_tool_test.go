package db_test

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mingjiezxc/a2a-agent-hub/internal/db"
	"github.com/mingjiezxc/a2a-agent-hub/internal/db/migrate_tool"
	"github.com/mingjiezxc/a2a-agent-hub/internal/testutil"
)

// migrationTables mirrors the copy order of the migration tool.
var migrationTables = []string{
	"users", "user_groups", "user_group_members", "agents", "lark_apps",
	"conversations", "messages", "turns", "sessions", "oauth_states",
	"api_tokens", "agent_access_entries", "agent_group_access_entries",
	"lark_chat_bindings", "lark_events", "mcp_servers", "tool_calls",
	"usage_events", "audit_logs",
}

func requireTestPostgres(t *testing.T) *sql.DB {
	t.Helper()
	if strings.TrimSpace(os.Getenv("TEST_DATABASE_URL")) == "" {
		t.Skip("TEST_DATABASE_URL not set; decrypt .deploy/pg_test_dsn.genc with genc")
	}
	return testutil.NewDB(t)
}

// legacySnapshot returns the prepared production SQLite copy under .data.
func legacySnapshot(t *testing.T) string {
	t.Helper()
	path := filepath.Join("..", "..", ".data", "legacy", "a2a-latest.db")
	if _, err := os.Stat(path); err != nil {
		t.Skipf("legacy snapshot is not available: %v", err)
	}
	return path
}

func openSnapshot(t *testing.T, path string) *sql.DB {
	t.Helper()
	source, err := migrate_tool.OpenSource(path)
	if err != nil {
		t.Fatalf("OpenSource: %v", err)
	}
	t.Cleanup(func() { _ = source.Close() })
	return source
}

func newSQLiteSource(t *testing.T) *sql.DB {
	t.Helper()
	sqlDB, err := db.Open(":memory:")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if err := db.Migrate(context.Background(), sqlDB); err != nil {
		t.Fatalf("migrate sqlite: %v", err)
	}
	return sqlDB
}

func readCounts(t *testing.T, sqlDB *sql.DB, tables []string) map[string]int64 {
	t.Helper()
	out := make(map[string]int64, len(tables))
	for _, table := range tables {
		var n int64
		if err := sqlDB.QueryRow("SELECT COUNT(*) FROM " + table).Scan(&n); err != nil {
			// A legacy snapshot predates later migrations; the tool copies an
			// absent table as zero rows, so the expectation is zero too.
			if strings.Contains(strings.ToLower(err.Error()), "no such table") {
				out[table] = 0
				continue
			}
			t.Fatalf("count %s: %v", table, err)
		}
		out[table] = n
	}
	return out
}

func copySnapshot(t *testing.T, target *sql.DB, source *sql.DB, opts migrate_tool.Options) []migrate_tool.TableCount {
	t.Helper()
	if opts.Logger == nil {
		opts.Logger = testutil.NewLogger()
	}
	counts, err := migrate_tool.Copy(context.Background(), source, target, opts)
	if err != nil {
		t.Fatalf("Copy: %v", err)
	}
	return counts
}

func TestMigrationToolCopiesLegacySnapshot(t *testing.T) {
	target := requireTestPostgres(t)
	source := openSnapshot(t, legacySnapshot(t))
	ctx := context.Background()

	counts := copySnapshot(t, target, source, migrate_tool.Options{BatchSize: 2})

	got := make(map[string]int64, len(counts))
	for _, count := range counts {
		got[count.Table] = count.Rows
	}
	if len(got) != len(migrationTables) {
		t.Fatalf("migrated tables = %d, want %d", len(got), len(migrationTables))
	}
	want := readCounts(t, source, migrationTables)
	for _, table := range migrationTables {
		if got[table] != want[table] {
			t.Errorf("%s rows = %d, source has %d", table, got[table], want[table])
		}
		var targetRows int64
		if err := target.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+table).Scan(&targetRows); err != nil {
			t.Fatalf("count target %s: %v", table, err)
		}
		if targetRows != want[table] {
			t.Errorf("%s target rows = %d, want %d", table, targetRows, want[table])
		}
	}

	// The staging snapshot is a fixed artifact; pin its shape so a swapped
	// snapshot fails loudly instead of silently weakening the test.
	fixture := map[string]int64{
		"users": 1, "agents": 1, "lark_apps": 1, "conversations": 6,
		"messages": 18, "turns": 9, "sessions": 2, "oauth_states": 1,
		"lark_events": 14, "tool_calls": 5, "usage_events": 9, "audit_logs": 26,
	}
	for table, rows := range fixture {
		if want[table] != rows {
			t.Errorf("snapshot %s rows = %d, want %d", table, want[table], rows)
		}
	}

	// Sampling: users, conversations and audit rows must be readable and keep
	// their identity/name/time values.
	var (
		userID, userName string
		union            sql.NullString
		userLarkID       sql.NullString
	)
	if err := target.QueryRowContext(ctx,
		`SELECT id, name, lark_union_id, lark_user_id FROM users LIMIT 1`).
		Scan(&userID, &userName, &union, &userLarkID); err != nil {
		t.Fatalf("sample user: %v", err)
	}
	if userID == "" || userName != "陈铭杰" {
		t.Errorf("user sample = id %q name %q", userID, userName)
	}
	if !union.Valid || union.String == "" {
		t.Errorf("user union id = %+v, want a non-empty value", union)
	}
	if !userLarkID.Valid || userLarkID.String == "" {
		t.Errorf("user lark user id = %+v, want a non-empty value", userLarkID)
	}

	var convID, convTitle string
	if err := target.QueryRowContext(ctx,
		`SELECT id, title FROM conversations ORDER BY created_at LIMIT 1`).
		Scan(&convID, &convTitle); err != nil {
		t.Fatalf("sample conversation: %v", err)
	}
	if convID == "" || convTitle == "" {
		t.Errorf("conversation sample = id %q title %q", convID, convTitle)
	}

	var (
		auditID, auditAction, auditOutcome string
		auditCreated                       int64
	)
	if err := target.QueryRowContext(ctx,
		`SELECT id, action, outcome, created_at FROM audit_logs ORDER BY created_at LIMIT 1`).
		Scan(&auditID, &auditAction, &auditOutcome, &auditCreated); err != nil {
		t.Fatalf("sample audit: %v", err)
	}
	if auditID == "" || auditAction != "lark_app.create" || auditOutcome != "success" {
		t.Errorf("audit sample = %q %q %q", auditID, auditAction, auditOutcome)
	}
	if auditCreated <= 0 {
		t.Errorf("audit created_at = %d, want milliseconds", auditCreated)
	}

	// Boolean-ish INTEGER columns keep their int64 value.
	var srcLogin, dstLogin, srcEnabled, dstEnabled int64
	if err := source.QueryRowContext(ctx,
		`SELECT use_for_login, enabled FROM lark_apps LIMIT 1`).Scan(&srcLogin, &srcEnabled); err != nil {
		t.Fatalf("read source lark flags: %v", err)
	}
	if err := target.QueryRowContext(ctx,
		`SELECT use_for_login, enabled FROM lark_apps LIMIT 1`).Scan(&dstLogin, &dstEnabled); err != nil {
		t.Fatalf("read target lark flags: %v", err)
	}
	if srcLogin != dstLogin || srcEnabled != dstEnabled {
		t.Errorf("lark flags = %d/%d, want %d/%d", dstLogin, dstEnabled, srcLogin, srcEnabled)
	}

	// Encrypted columns are copied verbatim.
	var sourceSecret, targetSecret string
	if err := source.QueryRowContext(ctx, `SELECT app_secret_enc FROM lark_apps LIMIT 1`).Scan(&sourceSecret); err != nil {
		t.Fatalf("read source secret: %v", err)
	}
	if err := target.QueryRowContext(ctx, `SELECT app_secret_enc FROM lark_apps LIMIT 1`).Scan(&targetSecret); err != nil {
		t.Fatalf("read target secret: %v", err)
	}
	if sourceSecret == "" || targetSecret != sourceSecret {
		t.Errorf("encrypted app secret was not copied verbatim")
	}
}

// TestMigrationToolCopiesGroupTables seeds the group tables in a fresh SQLite
// schema (the legacy snapshot predates them) and verifies the copy.
func TestMigrationToolCopiesGroupTables(t *testing.T) {
	target := requireTestPostgres(t)
	source := newSQLiteSource(t)
	ctx := context.Background()

	const now = int64(1765238400000)
	seed := func(query string, args ...any) {
		t.Helper()
		if _, err := source.ExecContext(ctx, query, args...); err != nil {
			t.Fatalf("seed source: %v", err)
		}
	}
	seed(`INSERT INTO users (id, lark_open_id, name, created_at) VALUES (?,?,?,?)`,
		"u_grp", "ou_grp", "Group User", now)
	seed(`INSERT INTO agents (id, name, url, created_at, updated_at) VALUES (?,?,?,?,?)`,
		"ag_grp", "Group Agent", "https://group-agent.test", now, now)
	seed(`INSERT INTO user_groups (id, name, is_default, created_at, updated_at) VALUES (?,?,?,?,?)`,
		"grp_1", "Default Group", 1, now, now)
	seed(`INSERT INTO user_group_members (group_id, user_id, created_at) VALUES (?,?,?)`,
		"grp_1", "u_grp", now)
	seed(`INSERT INTO agent_group_access_entries (agent_id, group_id, effect, created_at) VALUES (?,?,?,?)`,
		"ag_grp", "grp_1", "allow", now)

	copySnapshot(t, target, source, migrate_tool.Options{BatchSize: 2})

	for table, want := range map[string]int64{
		"user_groups":                1,
		"user_group_members":         1,
		"agent_group_access_entries": 1,
	} {
		var got int64
		if err := target.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+table).Scan(&got); err != nil {
			t.Fatalf("count target %s: %v", table, err)
		}
		if got != want {
			t.Fatalf("%s rows = %d, want %d", table, got, want)
		}
	}

	var isDefault int
	if err := target.QueryRowContext(ctx,
		`SELECT is_default FROM user_groups WHERE id = ?`, "grp_1").Scan(&isDefault); err != nil {
		t.Fatalf("read copied is_default: %v", err)
	}
	if isDefault != 1 {
		t.Fatalf("copied is_default = %d, want 1", isDefault)
	}
	var effect string
	if err := target.QueryRowContext(ctx,
		`SELECT effect FROM agent_group_access_entries WHERE agent_id = ? AND group_id = ?`,
		"ag_grp", "grp_1").Scan(&effect); err != nil {
		t.Fatalf("read copied effect: %v", err)
	}
	if effect != "allow" {
		t.Fatalf("copied effect = %q, want allow", effect)
	}
}

func TestMigrationToolCopiesMessageErrorMessage(t *testing.T) {
	target := requireTestPostgres(t)
	source := newSQLiteSource(t)
	ctx := context.Background()

	const now = int64(1765238400000)
	seed := func(query string, args ...any) {
		t.Helper()
		if _, err := source.ExecContext(ctx, query, args...); err != nil {
			t.Fatalf("seed source: %v", err)
		}
	}
	seed(`INSERT INTO users (id, lark_open_id, name, created_at) VALUES (?,?,?,?)`,
		"u_err", "ou_err", "Error User", now)
	seed(`INSERT INTO agents (id, name, url, created_at, updated_at) VALUES (?,?,?,?,?)`,
		"ag_err", "Error Agent", "https://error-agent.test", now, now)
	seed(`INSERT INTO conversations (id, user_id, agent_id, title, created_at, updated_at) VALUES (?,?,?,?,?,?)`,
		"cv_err", "u_err", "ag_err", "Error Conversation", now, now)
	seed(`INSERT INTO messages (id, conversation_id, role, content, error_code, error_message, created_at)
		VALUES (?,?,?,?,?,?,?)`,
		"msg_err", "cv_err", "assistant", "", "1006", "上游服务调用失败：Agent 任务执行失败: boom", now)

	copySnapshot(t, target, source, migrate_tool.Options{BatchSize: 1})

	var got string
	if err := target.QueryRowContext(ctx,
		`SELECT error_message FROM messages WHERE id = ?`, "msg_err").Scan(&got); err != nil {
		t.Fatalf("read copied error_message: %v", err)
	}
	if got != "上游服务调用失败：Agent 任务执行失败: boom" {
		t.Fatalf("copied error_message = %q", got)
	}
}

func TestMigrationToolRefusesNonEmptyTargetAndTruncates(t *testing.T) {
	target := requireTestPostgres(t)
	source := openSnapshot(t, legacySnapshot(t))
	ctx := context.Background()

	counts := copySnapshot(t, target, source, migrate_tool.Options{})
	var firstTotal int64
	for _, count := range counts {
		firstTotal += count.Rows
	}

	// A second run without -truncate must be refused.
	if _, err := migrate_tool.Copy(ctx, source, target,
		migrate_tool.Options{Logger: testutil.NewLogger()}); err == nil {
		t.Fatal("a non-empty target must be refused without -truncate")
	} else if !strings.Contains(err.Error(), "not empty") {
		t.Fatalf("refusal error = %v", err)
	}

	// With -truncate the same copy runs again and keeps the same counts.
	again := copySnapshot(t, target, source, migrate_tool.Options{Truncate: true})
	var total int64
	for _, count := range again {
		total += count.Rows
	}
	if total != firstTotal {
		t.Errorf("total rows after truncate = %d, want %d", total, firstTotal)
	}
}

func TestMigrationToolDedupesUnionIDs(t *testing.T) {
	target := requireTestPostgres(t)
	source := newSQLiteSource(t)
	ctx := context.Background()

	// Simulate a pre-0003 source that can still hold duplicate unions: the
	// tool (not the source schema) is responsible for the cleanup.
	if _, err := source.ExecContext(ctx, `DROP INDEX idx_users_lark_union`); err != nil {
		t.Fatalf("drop union index: %v", err)
	}

	const now = int64(1765238400000)
	for _, row := range []struct {
		id, openID, unionID, name string
	}{
		{"u_b", "ou_b", "on_dup", "B"},
		{"u_a", "ou_a", "on_dup", "A"},
		{"u_c", "ou_c", "", "C"},
	} {
		if _, err := source.ExecContext(ctx,
			`INSERT INTO users (id, lark_open_id, lark_union_id, name, created_at) VALUES (?,?,?,?,?)`,
			row.id, row.openID, row.unionID, row.name, now); err != nil {
			t.Fatalf("seed user %s: %v", row.id, err)
		}
	}

	counts := copySnapshot(t, target, source, migrate_tool.Options{BatchSize: 1})
	if len(counts) != len(migrationTables) {
		t.Fatalf("counts = %+v", counts)
	}

	rows, err := target.QueryContext(ctx,
		`SELECT id, COALESCE(lark_union_id, '') FROM users ORDER BY id`)
	if err != nil {
		t.Fatalf("read users: %v", err)
	}
	defer func() { _ = rows.Close() }()
	got := map[string]string{}
	for rows.Next() {
		var id, union string
		if err := rows.Scan(&id, &union); err != nil {
			t.Fatal(err)
		}
		got[id] = union
	}
	if len(got) != 3 {
		t.Fatalf("users = %v", got)
	}
	if got["u_a"] != "on_dup" {
		t.Errorf("keeper union = %q, want on_dup for the earliest id", got["u_a"])
	}
	if got["u_b"] != "" {
		t.Errorf("duplicate union = %q, want NULL", got["u_b"])
	}
	if got["u_c"] != "" {
		t.Errorf("empty union = %q, want NULL", got["u_c"])
	}
}

func TestMigrationToolRejectsNonPostgresTarget(t *testing.T) {
	source := newSQLiteSource(t)
	if _, err := migrate_tool.Copy(context.Background(), source, source,
		migrate_tool.Options{Logger: testutil.NewLogger()}); err == nil {
		t.Fatal("a SQLite target must be rejected")
	} else if !strings.Contains(err.Error(), "PostgreSQL") {
		t.Fatalf("error = %v", err)
	}
}

func TestMigrationToolRejectsSourceWithoutUsers(t *testing.T) {
	target := requireTestPostgres(t)
	// A brand-new SQLite file has no schema: silently copying zero rows would
	// look like a successful migration.
	source, err := db.Open(filepath.Join(t.TempDir(), "empty.db"))
	if err != nil {
		t.Fatalf("open empty sqlite: %v", err)
	}
	t.Cleanup(func() { _ = source.Close() })

	_, err = migrate_tool.Copy(context.Background(), source, target, migrate_tool.Options{
		Logger: testutil.NewLogger(),
	})
	if err == nil {
		t.Fatal("Copy accepted a source without a users table")
	}
	if !strings.Contains(err.Error(), "users table") {
		t.Fatalf("error = %v, want a users-table refusal", err)
	}
}
