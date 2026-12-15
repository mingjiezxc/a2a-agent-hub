// Package migrate_tool copies the legacy SQLite database into PostgreSQL.
//
// The tool is deliberately explicit: it knows the exact column mapping of every
// table (the SQLite history 0001-0003 and the merged PostgreSQL schema), copies
// parents before children, keeps timestamps/booleans as int64 milliseconds,
// copies encrypted columns byte-for-byte and verifies every row count.
package migrate_tool

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/mingjiezxc/a2a-agent-hub/internal/db"
)

// DefaultBatchSize is how many rows one INSERT carries.
const DefaultBatchSize = 500

// Options tunes one migration run.
type Options struct {
	// Truncate clears the target tables before copying. Without it a non-empty
	// target is refused.
	Truncate bool
	// BatchSize is the number of rows per INSERT (default DefaultBatchSize).
	BatchSize int
	// Logger receives one progress line per table (default slog.Default()).
	Logger *slog.Logger
}

// TableCount is the verified row count of one migrated table.
type TableCount struct {
	Table string
	Rows  int64
}

// tableSpec describes one table copy: the PostgreSQL/SQLite table name and the
// columns in copy order. The identifiers are compile-time constants.
type tableSpec struct {
	name    string
	columns []string
	// optionalColumns may be absent from older snapshots; they are selected
	// as an empty string so the target's full column set still receives rows.
	optionalColumns []string
	// usersDedupe enables the 0003 union_id cleanup while copying users.
	usersDedupe bool
}

// tables is ordered so every referenced parent row exists before its children:
// users → user_groups/members → agents → lark_apps → conversations →
// messages/turns → auth/session tables → ACL/bindings/events/mcp → log tables
// (no foreign keys).
var tables = []tableSpec{
	{
		name: "users",
		columns: []string{
			"id", "lark_open_id", "lark_union_id", "lark_user_id", "name", "avatar_url",
			"email", "tenant_key", "role", "source", "status", "created_at", "last_login_at",
		},
		usersDedupe: true,
	},
	{
		name: "user_groups",
		columns: []string{
			"id", "name", "description", "is_default", "created_by", "created_at", "updated_at",
		},
	},
	{
		name:    "user_group_members",
		columns: []string{"group_id", "user_id", "created_by", "created_at"},
	},
	{
		name: "agents",
		columns: []string{
			"id", "name", "description", "url", "card_url", "card_json", "protocol_version",
			"transport", "status", "status_detail", "access_mode", "auth_type",
			"auth_header_name", "auth_secret_enc", "created_by", "created_at", "updated_at",
			"last_checked_at",
		},
	},
	{
		name: "lark_apps",
		columns: []string{
			"id", "name", "app_id", "app_secret_enc", "verification_token_enc", "encrypt_key_enc",
			"mode", "brand", "use_for_login", "default_agent_id", "agent_ids_json",
			"bot_open_id", "bot_name", "status", "status_detail", "enabled", "created_at",
			"updated_at",
		},
	},
	{
		name: "conversations",
		columns: []string{
			"id", "user_id", "agent_id", "title", "source", "lark_app_id", "lark_chat_id",
			"lark_thread_id", "context_id", "task_id", "state", "created_at", "updated_at",
		},
	},
	{
		name: "messages",
		columns: []string{
			"id", "conversation_id", "role", "content", "parts_json", "a2a_task_id",
			"trace_id", "usage_json", "tools_json", "error_code", "error_message",
			"created_at",
		},
		optionalColumns: []string{"error_message"},
	},
	{
		name: "turns",
		columns: []string{
			"id", "conversation_id", "user_id", "agent_id", "state", "trace_id", "task_id",
			"context_id", "started_at", "ended_at",
		},
	},
	{
		name: "sessions",
		columns: []string{
			"id", "user_id", "token_hash", "csrf_hash", "ip", "user_agent", "created_at",
			"last_seen_at", "expires_at", "revoked_at",
		},
	},
	{
		name:    "oauth_states",
		columns: []string{"id", "state_hash", "return_to", "created_at", "expires_at", "consumed_at"},
	},
	{
		name: "api_tokens",
		columns: []string{
			"id", "user_id", "name", "prefix", "token_hash", "scopes_json", "agent_ids_json",
			"created_at", "expires_at", "last_used_at", "revoked_at",
		},
	},
	{
		name:    "agent_access_entries",
		columns: []string{"agent_id", "user_id", "effect", "created_by", "created_at"},
	},
	{
		name:    "agent_group_access_entries",
		columns: []string{"agent_id", "group_id", "effect", "created_by", "created_at"},
	},
	{
		name: "lark_chat_bindings",
		columns: []string{
			"id", "lark_app_id", "chat_id", "user_id", "agent_id", "updated_at",
		},
	},
	{
		name:    "lark_events",
		columns: []string{"event_id", "app_id", "event_type", "received_at", "expires_at"},
	},
	{
		name: "mcp_servers",
		columns: []string{
			"id", "agent_id", "name", "url", "headers_enc", "enabled", "tools_json",
			"tools_refreshed_at", "created_at", "updated_at",
		},
	},
	{
		name: "tool_calls",
		columns: []string{
			"id", "user_id", "agent_id", "conversation_id", "turn_id", "source", "tool_name",
			"status", "duration_ms", "trace_id", "detail_json", "created_at",
		},
	},
	{
		name: "usage_events",
		columns: []string{
			"id", "user_id", "agent_id", "conversation_id", "turn_id", "source",
			"input_tokens", "output_tokens", "total_tokens", "usage_source", "tools_json",
			"trace_id", "created_at",
		},
	},
	{
		name: "audit_logs",
		columns: []string{
			"id", "actor_user_id", "actor_type", "action", "target_type", "target_id",
			"outcome", "reason", "ip", "user_agent", "detail_json", "trace_id", "created_at",
		},
	},
}

// OpenSource opens the SQLite snapshot read-only. The caller owns the handle.
func OpenSource(path string) (*sql.DB, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil, errors.New("sqlite snapshot path is empty")
	}
	sqlDB, err := sql.Open("sqlite", "file:"+path+"?mode=ro")
	if err != nil {
		return nil, fmt.Errorf("open sqlite snapshot: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := sqlDB.PingContext(ctx); err != nil {
		_ = sqlDB.Close()
		return nil, fmt.Errorf("open sqlite snapshot %q: %w", path, err)
	}
	return sqlDB, nil
}

// Run opens the SQLite snapshot, opens and migrates the PostgreSQL target, then
// copies every table in foreign-key order. The DSN is never logged.
func Run(ctx context.Context, sqlitePath, postgresDSN string, opts Options) ([]TableCount, error) {
	if strings.TrimSpace(postgresDSN) == "" {
		return nil, errors.New("postgres DSN is empty")
	}
	source, err := OpenSource(sqlitePath)
	if err != nil {
		return nil, err
	}
	defer func() { _ = source.Close() }()

	target, err := db.Open(postgresDSN)
	if err != nil {
		return nil, err
	}
	defer func() { _ = target.Close() }()

	if db.Dialect(target) != db.DialectPostgres {
		return nil, errors.New("target is not PostgreSQL; pass a postgres:// DSN")
	}
	if err := db.Migrate(ctx, target); err != nil {
		return nil, fmt.Errorf("migrate postgres schema: %w", err)
	}
	return Copy(ctx, source, target, opts)
}

// Copy copies all tables from an open SQLite source into a PostgreSQL target.
// It refuses a non-empty target unless opts.Truncate is set and verifies every
// table row count before returning.
func Copy(ctx context.Context, source, target *sql.DB, opts Options) ([]TableCount, error) {
	if source == nil || target == nil {
		return nil, errors.New("source and target databases are required")
	}
	if db.Dialect(target) != db.DialectPostgres {
		return nil, errors.New("target is not PostgreSQL")
	}
	opts = normalizeOptions(opts)
	if err := prepareTarget(ctx, target, opts); err != nil {
		return nil, err
	}
	counts := make([]TableCount, 0, len(tables))
	for _, spec := range tables {
		if !sourceHasTable(ctx, source, spec.name) {
			if spec.name == "users" {
				return counts, fmt.Errorf(
					"source snapshot has no users table; refusing to copy an empty or wrong schema")
			}
			opts.Logger.Warn("source table missing; copying 0 rows", "table", spec.name)
			counts = append(counts, TableCount{Table: spec.name, Rows: 0})
			continue
		}
		rows, err := copyTable(ctx, source, target, spec, opts)
		if err != nil {
			return counts, fmt.Errorf("copy %s: %w", spec.name, err)
		}
		counts = append(counts, TableCount{Table: spec.name, Rows: rows})
		opts.Logger.Info("migrated table", "table", spec.name, "rows", rows)
	}
	return counts, nil
}

func normalizeOptions(opts Options) Options {
	if opts.BatchSize <= 0 {
		opts.BatchSize = DefaultBatchSize
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	return opts
}

// prepareTarget refuses a non-empty target unless truncation was requested.
func prepareTarget(ctx context.Context, target *sql.DB, opts Options) error {
	nonEmpty, err := nonEmptyTables(ctx, target)
	if err != nil {
		return err
	}
	if len(nonEmpty) == 0 {
		return nil
	}
	if !opts.Truncate {
		return fmt.Errorf(
			"target database is not empty (non-empty tables: %s); pass -truncate to overwrite",
			strings.Join(nonEmpty, ", "))
	}
	opts.Logger.Warn("truncating target tables", "tables", nonEmpty)
	names := make([]string, 0, len(tables))
	for _, spec := range tables {
		names = append(names, spec.name)
	}
	if _, err := target.ExecContext(ctx,
		"TRUNCATE TABLE "+strings.Join(names, ", ")+" RESTART IDENTITY CASCADE"); err != nil {
		return fmt.Errorf("truncate target tables: %w", err)
	}
	return nil
}

// nonEmptyTables lists the copied tables that already hold rows.
func nonEmptyTables(ctx context.Context, target *sql.DB) ([]string, error) {
	var out []string
	for _, spec := range tables {
		var n int64
		if err := target.QueryRowContext(ctx,
			"SELECT COUNT(*) FROM "+spec.name).Scan(&n); err != nil {
			return nil, fmt.Errorf("count target table %s: %w", spec.name, err)
		}
		if n > 0 {
			out = append(out, spec.name)
		}
	}
	return out, nil
}

// sourceHasTable reports whether the SQLite snapshot carries a table. A legacy
// snapshot predates later migrations, so an absent table is copied as zero rows
// instead of failing the whole run; a real read error is left to copyTable so
// it still surfaces with its own context.
func sourceHasTable(ctx context.Context, source *sql.DB, table string) bool {
	var one int
	err := source.QueryRowContext(ctx, "SELECT 1 FROM "+table+" LIMIT 1").Scan(&one)
	if err == nil || errors.Is(err, sql.ErrNoRows) {
		return true
	}
	return !strings.Contains(strings.ToLower(err.Error()), "no such table")
}

// copyTable streams one table in INSERT batches and verifies its row count.
func copyTable(ctx context.Context, source, target *sql.DB, spec tableSpec, opts Options) (int64, error) {
	var expected int64
	if err := source.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM "+spec.name).Scan(&expected); err != nil {
		return 0, fmt.Errorf("count source rows: %w", err)
	}

	if spec.usersDedupe {
		return copyUsers(ctx, source, target, spec, opts, expected)
	}

	selectExprs, err := selectExpressions(ctx, source, spec)
	if err != nil {
		return 0, fmt.Errorf("read source columns: %w", err)
	}
	rows, err := source.QueryContext(ctx,
		"SELECT "+strings.Join(selectExprs, ", ")+" FROM "+spec.name)
	if err != nil {
		return 0, fmt.Errorf("read source rows: %w", err)
	}
	defer func() { _ = rows.Close() }()

	tx, err := target.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("begin target transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	batch := make([][]any, 0, opts.BatchSize)
	var inserted int64
	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		if err := insertBatch(ctx, tx, spec.name, spec.columns, batch); err != nil {
			return err
		}
		inserted += int64(len(batch))
		batch = batch[:0]
		return nil
	}
	for rows.Next() {
		values, err := scanRow(rows, len(spec.columns))
		if err != nil {
			return 0, fmt.Errorf("scan source row: %w", err)
		}
		batch = append(batch, values)
		if len(batch) >= opts.BatchSize {
			if err := flush(); err != nil {
				return 0, err
			}
		}
	}
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("read source rows: %w", err)
	}
	if err := flush(); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit target transaction: %w", err)
	}
	if inserted != expected {
		return 0, fmt.Errorf("inserted %d rows, source has %d", inserted, expected)
	}
	return verifyCount(ctx, target, spec.name, expected)
}

// selectExpressions lists the columns to read from the source table. Optional
// columns missing from an older snapshot are replaced by an empty string so
// the target insert still sees the full schema.
func selectExpressions(ctx context.Context, source *sql.DB, spec tableSpec) ([]string, error) {
	exprs := append([]string(nil), spec.columns...)
	if len(spec.optionalColumns) == 0 {
		return exprs, nil
	}
	rows, err := source.QueryContext(ctx, "SELECT * FROM "+spec.name+" LIMIT 0")
	if err != nil {
		return nil, err
	}
	columns, err := rows.Columns()
	_ = rows.Close()
	if err != nil {
		return nil, err
	}
	present := make(map[string]bool, len(columns))
	for _, column := range columns {
		present[column] = true
	}
	optional := make(map[string]bool, len(spec.optionalColumns))
	for _, column := range spec.optionalColumns {
		optional[column] = true
	}
	for i, column := range spec.columns {
		if optional[column] && !present[column] {
			exprs[i] = "'' AS " + column
		}
	}
	return exprs, nil
}

// copyUsers loads all users, applies the 0003 union_id rules and inserts them.
func copyUsers(ctx context.Context, source, target *sql.DB, spec tableSpec, opts Options, expected int64) (int64, error) {
	rows, err := source.QueryContext(ctx,
		"SELECT "+strings.Join(spec.columns, ", ")+" FROM users")
	if err != nil {
		return 0, fmt.Errorf("read source users: %w", err)
	}
	var all [][]any
	for rows.Next() {
		values, err := scanRow(rows, len(spec.columns))
		if err != nil {
			_ = rows.Close()
			return 0, fmt.Errorf("scan source user: %w", err)
		}
		all = append(all, values)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return 0, fmt.Errorf("read source users: %w", err)
	}
	_ = rows.Close()

	idColumn := columnIndex(spec.columns, "id")
	unionColumn := columnIndex(spec.columns, "lark_union_id")
	if idColumn < 0 || unionColumn < 0 {
		return 0, errors.New("users column mapping is missing id or lark_union_id")
	}
	// Empty union ids become NULL, mirroring migration 0003.
	for _, values := range all {
		if text, _ := values[unionColumn].(string); strings.TrimSpace(text) == "" {
			values[unionColumn] = nil
		}
	}
	// Duplicate non-empty union ids keep the earliest hub row (MIN(id)); the
	// later rows are detached with a NULL union id so the unique index holds.
	keepers := make(map[string]string, len(all))
	for _, values := range all {
		union, ok := values[unionColumn].(string)
		if !ok {
			continue
		}
		id, _ := values[idColumn].(string)
		if keep, seen := keepers[union]; !seen || id < keep {
			keepers[union] = id
		}
	}
	for _, values := range all {
		union, ok := values[unionColumn].(string)
		if !ok {
			continue
		}
		if id, _ := values[idColumn].(string); keepers[union] != id {
			values[unionColumn] = nil
		}
	}

	tx, err := target.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("begin target transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var inserted int64
	for start := 0; start < len(all); start += opts.BatchSize {
		end := start + opts.BatchSize
		if end > len(all) {
			end = len(all)
		}
		if err := insertBatch(ctx, tx, spec.name, spec.columns, all[start:end]); err != nil {
			return 0, err
		}
		inserted += int64(end - start)
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit target transaction: %w", err)
	}
	if inserted != expected {
		return 0, fmt.Errorf("inserted %d rows, source has %d", inserted, expected)
	}
	return verifyCount(ctx, target, spec.name, expected)
}

// columnIndex finds a column position in a table copy spec.
func columnIndex(columns []string, name string) int {
	for i, column := range columns {
		if column == name {
			return i
		}
	}
	return -1
}

// verifyCount re-reads the target count so a silent partial copy fails loudly.
func verifyCount(ctx context.Context, target *sql.DB, table string, expected int64) (int64, error) {
	var got int64
	if err := target.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+table).Scan(&got); err != nil {
		return 0, fmt.Errorf("verify target count: %w", err)
	}
	if got != expected {
		return 0, fmt.Errorf("target has %d rows, source has %d", got, expected)
	}
	return got, nil
}

// scanRow scans one row into plain driver values, normalizing SQLite TEXT (which
// may arrive as []byte) to string. INTEGERS stay int64 and NULL stays nil.
func scanRow(rows *sql.Rows, columns int) ([]any, error) {
	values := make([]any, columns)
	dest := make([]any, columns)
	for i := range values {
		dest[i] = &values[i]
	}
	if err := rows.Scan(dest...); err != nil {
		return nil, err
	}
	for i, value := range values {
		if raw, ok := value.([]byte); ok {
			values[i] = string(raw)
		}
	}
	return values, nil
}

// insertBatch writes one multi-row INSERT using the ? placeholders rewritten by
// the PostgreSQL driver.
func insertBatch(ctx context.Context, tx *sql.Tx, table string, columns []string, batch [][]any) error {
	if len(batch) == 0 {
		return nil
	}
	var b strings.Builder
	b.WriteString("INSERT INTO ")
	b.WriteString(table)
	b.WriteString(" (")
	b.WriteString(strings.Join(columns, ", "))
	b.WriteString(") VALUES ")
	args := make([]any, 0, len(batch)*len(columns))
	for rowIndex, row := range batch {
		if rowIndex > 0 {
			b.WriteString(", ")
		}
		b.WriteString("(")
		for columnIndex := range columns {
			if columnIndex > 0 {
				b.WriteString(", ")
			}
			b.WriteString("?")
			args = append(args, row[columnIndex])
		}
		b.WriteString(")")
	}
	if _, err := tx.ExecContext(ctx, b.String(), args...); err != nil {
		return fmt.Errorf("insert %s batch: %w", table, err)
	}
	return nil
}
