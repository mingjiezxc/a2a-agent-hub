#!/usr/bin/env bash
# Build (if needed) and exec a hub binary for the Playwright webServer entries.
#
# Usage: e2e/scripts/run.sh <server|dev-agent|dev-mcp|mcp-smoke> [args...]
set -euo pipefail

name="${1:?usage: run.sh <server|dev-agent|dev-mcp|mcp-smoke> [args...]}"
shift

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
bin="$root/e2e/.tmp/bin/$name"

# Always rebuild: the suite must test the current checkout, not a stale binary
# left in e2e/.tmp/bin by an earlier run. `go build` is a no-op when cached.
"$root/e2e/scripts/build.sh" "$name" >&2

# The E2E hub uses PostgreSQL. Reset the dedicated test schema first so every
# run starts from the migrations (guarded by E2E_DB_RESET=1 to never touch a
# non-E2E database).
if [[ "$name" == "server" && "${E2E_DB_RESET:-}" == "1" ]]; then
  if [[ -z "${DATABASE_URL:-}" ]]; then
    echo "run.sh: E2E_DB_RESET=1 requires DATABASE_URL (PostgreSQL DSN)" >&2
    exit 2
  fi
  "$root/e2e/scripts/build.sh" dbadmin >&2
  "$root/e2e/.tmp/bin/dbadmin" -dsn "$DATABASE_URL" -reset -require-timescaledb >&2
fi

exec "$bin" "$@"
