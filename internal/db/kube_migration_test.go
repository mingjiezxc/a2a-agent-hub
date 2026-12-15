package db

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/mingjiezxc/a2a-agent-hub/internal/domain"
	"github.com/mingjiezxc/a2a-agent-hub/migrations"
)

// TestKubeClusterMigrationBackfillsLegacyAssociations builds the pre-0008
// association schema in a private schema, inserts existing rows, applies only
// migration 0008, and verifies the built-in backfill plus per-cluster
// uniqueness. It intentionally avoids testutil.NewDB so the database has not
// already applied 0008.
func TestKubeClusterMigrationBackfillsLegacyAssociations(t *testing.T) {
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
		`CREATE TABLE users (id TEXT PRIMARY KEY)`,
		`CREATE TABLE agent_sources (
			id TEXT PRIMARY KEY, name TEXT NOT NULL, namespace TEXT NOT NULL,
			controller_url TEXT NOT NULL, console_url TEXT NOT NULL DEFAULT '',
			created_at BIGINT NOT NULL, updated_at BIGINT NOT NULL)`,
		`CREATE UNIQUE INDEX idx_agent_sources_name ON agent_sources(name)`,
		`CREATE UNIQUE INDEX idx_agent_sources_target ON agent_sources(namespace, controller_url)`,
		`INSERT INTO agent_sources (id, name, namespace, controller_url, created_at, updated_at)
			VALUES ('src_old', 'old kagent', 'kagent', 'http://kagent-controller:8083', 1, 1)`,
		`CREATE TABLE agentgateway_sources (
			id TEXT PRIMARY KEY, name TEXT NOT NULL, namespace TEXT NOT NULL,
			gateway_name TEXT NOT NULL, gateway_class TEXT NOT NULL DEFAULT '',
			created_at BIGINT NOT NULL, updated_at BIGINT NOT NULL)`,
		`CREATE UNIQUE INDEX idx_agentgateway_sources_name ON agentgateway_sources(name)`,
		`CREATE UNIQUE INDEX idx_agentgateway_sources_target ON agentgateway_sources(namespace, gateway_name)`,
		`INSERT INTO agentgateway_sources (id, name, namespace, gateway_name, created_at, updated_at)
			VALUES ('gws_old', 'old gateway', 'agentgateway-system', 'proxy', 1, 1)`,
	}
	for _, stmt := range legacy {
		if _, err := sqlDB.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("build pre-0008 schema: %v", err)
		}
	}

	body, err := migrations.PostgresFS.ReadFile("postgres/0008_kube_clusters.sql")
	if err != nil {
		t.Fatalf("read migration 0008: %v", err)
	}
	statements, err := splitSQLStatements(string(body))
	if err != nil {
		t.Fatalf("split migration 0008: %v", err)
	}
	tx, err := sqlDB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin migration: %v", err)
	}
	for _, stmt := range statements {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			_ = tx.Rollback()
			t.Fatalf("apply migration 0008: %v", err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit migration: %v", err)
	}

	var clusterID, gatewayCluster string
	if err := sqlDB.QueryRowContext(ctx, `SELECT cluster_id FROM agent_sources WHERE id = 'src_old'`).Scan(&clusterID); err != nil {
		t.Fatalf("read backfilled source cluster: %v", err)
	}
	if err := sqlDB.QueryRowContext(ctx, `SELECT cluster_id FROM agentgateway_sources WHERE id = 'gws_old'`).Scan(&gatewayCluster); err != nil {
		t.Fatalf("read backfilled gateway cluster: %v", err)
	}
	if clusterID != domain.KubeClusterBuiltInID || gatewayCluster != domain.KubeClusterBuiltInID {
		t.Fatalf("backfilled clusters = %q/%q, want %q", clusterID, gatewayCluster, domain.KubeClusterBuiltInID)
	}
	var builtinRows, initialized int
	if err := sqlDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM kube_clusters WHERE id = 'incluster'`).Scan(&builtinRows); err != nil || builtinRows != 1 {
		t.Fatalf("builtin cluster rows = %d err=%v", builtinRows, err)
	}
	if err := sqlDB.QueryRowContext(ctx, `SELECT namespaces_initialized FROM kube_clusters WHERE id = 'incluster'`).Scan(&initialized); err != nil || initialized != 0 {
		t.Fatalf("builtin namespaces_initialized = %d err=%v, want 0 for first-run seeding", initialized, err)
	}

	if _, err := sqlDB.ExecContext(ctx, `INSERT INTO kube_clusters
		(id, name, auth_type, api_server, created_at, updated_at)
		VALUES ('kcl_other', 'other', 'api_token', 'https://other.example', 2, 2)`); err != nil {
		t.Fatalf("insert second cluster: %v", err)
	}
	if _, err := sqlDB.ExecContext(ctx, `INSERT INTO agent_sources
		(id, name, namespace, controller_url, cluster_id, created_at, updated_at)
		VALUES ('src_other', 'old kagent', 'kagent', 'http://kagent-controller:8083', 'kcl_other', 2, 2)`); err != nil {
		t.Fatalf("same association name in another cluster should be allowed: %v", err)
	}
	if _, err := sqlDB.ExecContext(ctx, `INSERT INTO agent_sources
		(id, name, namespace, controller_url, cluster_id, created_at, updated_at)
		VALUES ('src_dup', 'old kagent', 'kagent', 'http://kagent-controller:8083', 'incluster', 3, 3)`); err == nil {
		t.Fatal("duplicate association name within the same cluster was accepted")
	}
}
