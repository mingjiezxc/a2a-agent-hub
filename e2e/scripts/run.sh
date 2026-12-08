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

exec "$bin" "$@"
