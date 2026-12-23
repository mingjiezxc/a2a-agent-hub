package db

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
	"github.com/mingjiezxc/a2a-agent-hub/migrations"
)

// TestA2ACLIDefaultEnabledMigration builds a pre-0018 agents table in a
// private schema, applies only migration 0018, and verifies the new column
// default plus the enabled backfill for existing rows.
func TestA2ACLIDefaultEnabledMigration(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("TEST_DATABASE_URL"))
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set; PostgreSQL migrations are integration-tested only")
	}
	sqlDB, err := Open(dsn)
	if err != nil {
		t.Fatalf("open test postgres: %v", err)
	}
	defer sqlDB.Close()
	sqlDB.SetMaxOpenConns(1)
	sqlDB.SetMaxIdleConns(1)
	ctx := context.Background()

	schema := `"` + strings.ReplaceAll(domain.NewID("mig"), "-", "") + `"`
	if _, err := sqlDB.ExecContext(ctx, `CREATE SCHEMA `+schema); err != nil {
		t.Fatalf("create migration schema: %v", err)
	}
	t.Cleanup(func() {
		_, _ = sqlDB.ExecContext(context.Background(), `DROP SCHEMA IF EXISTS `+schema+` CASCADE`)
	})
	if _, err := sqlDB.ExecContext(ctx, `SET search_path TO `+schema+`, public`); err != nil {
		t.Fatalf("set migration search_path: %v", err)
	}

	legacy := []string{
		`CREATE TABLE agents (id TEXT PRIMARY KEY, a2a_cli_enabled BOOLEAN NOT NULL DEFAULT FALSE)`,
		`INSERT INTO agents (id, a2a_cli_enabled) VALUES ('ag_off', FALSE), ('ag_on', TRUE)`,
	}
	for _, stmt := range legacy {
		if _, err := sqlDB.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("build pre-0018 schema: %v", err)
		}
	}

	body, err := migrations.PostgresFS.ReadFile("postgres/0018_a2a_cli_default_enabled.sql")
	if err != nil {
		t.Fatalf("read migration 0018: %v", err)
	}
	statements, err := splitSQLStatements(string(body))
	if err != nil {
		t.Fatalf("split migration 0018: %v", err)
	}
	tx, err := sqlDB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin migration: %v", err)
	}
	for _, stmt := range statements {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			_ = tx.Rollback()
			t.Fatalf("apply migration 0018: %v", err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit migration: %v", err)
	}

	for _, id := range []string{"ag_off", "ag_on"} {
		var enabled bool
		if err := sqlDB.QueryRowContext(ctx,
			`SELECT a2a_cli_enabled FROM agents WHERE id = ?`, id).Scan(&enabled); err != nil {
			t.Fatalf("read %s: %v", id, err)
		}
		if !enabled {
			t.Fatalf("%s must be enabled after migration 0018", id)
		}
	}

	if _, err := sqlDB.ExecContext(ctx, `INSERT INTO agents (id) VALUES ('ag_new')`); err != nil {
		t.Fatalf("insert default agent: %v", err)
	}
	var enabled bool
	if err := sqlDB.QueryRowContext(ctx,
		`SELECT a2a_cli_enabled FROM agents WHERE id = ?`, "ag_new").Scan(&enabled); err != nil {
		t.Fatalf("read default agent: %v", err)
	}
	if !enabled {
		t.Fatal("new agent must have a2a CLI access enabled by default")
	}
}
