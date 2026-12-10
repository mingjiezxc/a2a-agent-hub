// Package migrations embeds schema migrations.
package migrations

import "embed"

// FS holds the SQLite migrations applied by db.Migrate for a SQLite DSN.
//
//go:embed *.sql
var FS embed.FS

// PostgresFS holds the PostgreSQL/TimescaleDB migrations applied by db.Migrate
// for a postgres:// DSN. They keep the same version numbers as the SQLite
// history but are merged files (the SQLite path evolved through ALTERs).
//
//go:embed postgres/*.sql
var PostgresFS embed.FS
