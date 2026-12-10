// Package migrations embeds schema migrations.
package migrations

import "embed"

// FS holds the SQLite migrations applied by db.Migrate for a SQLite DSN.
//
//go:embed *.sql
var FS embed.FS

// PostgresFS holds the PostgreSQL/TimescaleDB migrations applied by db.Migrate
// for a postgres:// DSN. 0001 is the merged schema for the SQLite history
// 0001-0003 (the SQLite path evolved through ALTERs); every later migration is
// a separate file whose version follows the PostgreSQL sequence, so a database
// already at 0001 applies 0002, 0003, ... one at a time.
//
//go:embed postgres/*.sql
var PostgresFS embed.FS
