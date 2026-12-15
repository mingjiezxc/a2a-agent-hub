// Package migrations embeds schema migrations.
package migrations

import "embed"

// PostgresFS holds the PostgreSQL/TimescaleDB migrations applied by db.Migrate.
// 0001 is the baseline schema; every later migration is a separate file whose
// version follows the PostgreSQL sequence, so a database already at 0001
// applies 0002, 0003, ... one at a time.
//
//go:embed postgres/*.sql
var PostgresFS embed.FS
