package db

import (
	"context"
	"database/sql"
	"fmt"
	"io/fs"
	"sort"
	"time"

	"github.com/mingjiezxc/a2a-agent-hub/migrations"
)

// pgMigrationsDir is the embedded directory holding the PostgreSQL schema.
const pgMigrationsDir = "postgres"

// migratePostgres applies migrations/postgres/*.sql in lexical order.
//
// schema_migrations is created in the schema that is first on the current
// search_path; the test harness points search_path at a throwaway schema so
// every test gets an isolated schema. Each file runs in one transaction, so a
// failed migration leaves no partial schema behind.
func migratePostgres(ctx context.Context, sqlDB *sql.DB) error {
	if _, err := sqlDB.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		version BIGINT PRIMARY KEY,
		name TEXT NOT NULL,
		applied_at BIGINT NOT NULL
	)`); err != nil {
		return fmt.Errorf("create pg schema_migrations: %w", err)
	}

	entries, err := fs.ReadDir(migrations.PostgresFS, pgMigrationsDir)
	if err != nil {
		return fmt.Errorf("read postgres migrations: %w", err)
	}
	files := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !hasSQLSuffix(entry.Name()) {
			continue
		}
		files = append(files, entry.Name())
	}
	sort.Strings(files)

	for _, name := range files {
		version, err := migrationVersion(name)
		if err != nil {
			return err
		}
		var exists int
		err = sqlDB.QueryRowContext(ctx,
			`SELECT 1 FROM schema_migrations WHERE version = ?`, version).Scan(&exists)
		if err == nil {
			continue
		}
		if err != sql.ErrNoRows {
			return fmt.Errorf("check pg migration %s: %w", name, err)
		}

		body, err := migrations.PostgresFS.ReadFile(pgMigrationsDir + "/" + name)
		if err != nil {
			return fmt.Errorf("read pg migration %s: %w", name, err)
		}
		statements, err := splitSQLStatements(string(body))
		if err != nil {
			return fmt.Errorf("parse pg migration %s: %w", name, err)
		}

		tx, err := sqlDB.BeginTx(ctx, nil)
		if err != nil {
			return fmt.Errorf("begin pg migration %s: %w", name, err)
		}
		for _, stmt := range statements {
			if _, err := tx.ExecContext(ctx, stmt); err != nil {
				_ = tx.Rollback()
				return fmt.Errorf("pg migration %s failed: %w", name, err)
			}
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO schema_migrations(version, name, applied_at) VALUES (?,?,?)`,
			version, name, time.Now().UTC().UnixMilli()); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("record pg migration %s: %w", name, err)
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("commit pg migration %s: %w", name, err)
		}
	}
	return nil
}

// hasSQLSuffix reports whether a migration filename is a SQL file.
func hasSQLSuffix(name string) bool {
	return len(name) > 4 && name[len(name)-4:] == ".sql"
}
