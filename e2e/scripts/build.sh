#!/usr/bin/env bash
# Build the hub binaries used by the Playwright E2E suite into e2e/.tmp/bin.
#
# Usage:
#   e2e/scripts/build.sh                 # build server, dev-agent, dev-mcp, mcp-smoke, dbadmin
#   e2e/scripts/build.sh mcp-smoke       # build one target
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
out="$root/e2e/.tmp/bin"
mkdir -p "$out"

# shellcheck disable=SC1091
source "$root/scripts/goenv.sh"

targets=("$@")
if [[ ${#targets[@]} -eq 0 ]]; then
  targets=(server dev-agent dev-mcp mcp-smoke dbadmin)
fi

for name in "${targets[@]}"; do
  case "$name" in
    server | dev-agent | dev-mcp | mcp-smoke | dbadmin) ;;
    *)
      echo "build.sh: unknown target '$name' (want server|dev-agent|dev-mcp|mcp-smoke|dbadmin)" >&2
      exit 2
      ;;
  esac
  (
    cd "$root"
    go build -trimpath -o "$out/$name" "./cmd/$name"
  )
  echo "built $out/$name"
done
