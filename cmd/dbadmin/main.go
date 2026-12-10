// Command dbadmin performs small operational tasks against the PostgreSQL
// database used by the hub and the end-to-end suite.
//
// It is intentionally tiny (no migrations, no data copy): the E2E harness uses
// it to reset the test schema before every run, and to fail early when the
// TimescaleDB extension is missing.
//
// Usage:
//
//	dbadmin -dsn "postgres://..." -reset -require-timescaledb
//	DATABASE_URL="postgres://..." dbadmin -reset
package main

import (
	"context"
	"database/sql"
	"flag"
	"fmt"
	"os"
	"regexp"
	"time"

	"github.com/mingjiezxc/a2a-agent-hub/internal/db"
)

// schemaPattern keeps schema names safe to interpolate as identifiers.
var schemaPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func main() {
	dsn := flag.String("dsn", os.Getenv("DATABASE_URL"), "PostgreSQL DSN (defaults to $DATABASE_URL)")
	schema := flag.String("schema", "public", "schema to reset/check")
	reset := flag.Bool("reset", false, "empty the schema so the next hub start migrates from scratch")
	requireTimescale := flag.Bool("require-timescaledb", false, "fail when the timescaledb extension is not installed")
	flag.Parse()

	if err := run(context.Background(), *dsn, *schema, *reset, *requireTimescale); err != nil {
		fmt.Fprintln(os.Stderr, "dbadmin:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, dsn, schema string, reset, requireTimescale bool) error {
	if dsn == "" {
		return fmt.Errorf("no DSN: pass -dsn or set DATABASE_URL")
	}
	if !schemaPattern.MatchString(schema) {
		return fmt.Errorf("invalid schema name %q", schema)
	}
	sqlDB, err := db.Open(dsn)
	if err != nil {
		return err
	}
	defer func() { _ = sqlDB.Close() }()

	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()

	if requireTimescale {
		version, err := timescaleVersion(ctx, sqlDB)
		if err != nil {
			return err
		}
		fmt.Printf("dbadmin: timescaledb %s\n", version)
	}
	if reset {
		if err := resetSchema(ctx, sqlDB, schema); err != nil {
			return err
		}
		fmt.Printf("dbadmin: reset schema %q\n", schema)
	}
	return nil
}

func timescaleVersion(ctx context.Context, sqlDB *sql.DB) (string, error) {
	var version string
	err := sqlDB.QueryRowContext(ctx,
		`SELECT extversion FROM pg_extension WHERE extname = 'timescaledb'`).Scan(&version)
	if err == sql.ErrNoRows {
		return "", fmt.Errorf("timescaledb extension is not installed in this database (CREATE EXTENSION timescaledb requires a superuser)")
	}
	if err != nil {
		return "", fmt.Errorf("read timescaledb extension: %w", err)
	}
	return version, nil
}

// resetSchema empties the target schema. The default public schema keeps the
// timescaledb extension (which lives there) and only drops its tables; a named
// schema is dropped and recreated so its tables, indexes and hypertable chunks
// all disappear.
func resetSchema(ctx context.Context, sqlDB *sql.DB, schema string) error {
	if schema == "public" {
		_, err := sqlDB.ExecContext(ctx, `DO $$
DECLARE r record;
BEGIN
  FOR r IN SELECT tablename FROM pg_tables WHERE schemaname = 'public' LOOP
    EXECUTE format('DROP TABLE IF EXISTS public.%I CASCADE', r.tablename);
  END LOOP;
END $$;`)
		if err != nil {
			return fmt.Errorf("drop public tables: %w", err)
		}
		return nil
	}
	quoted := `"` + schema + `"`
	if _, err := sqlDB.ExecContext(ctx, `DROP SCHEMA IF EXISTS `+quoted+` CASCADE`); err != nil {
		return fmt.Errorf("drop schema %s: %w", schema, err)
	}
	if _, err := sqlDB.ExecContext(ctx, `CREATE SCHEMA `+quoted); err != nil {
		return fmt.Errorf("create schema %s: %w", schema, err)
	}
	return nil
}
