#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."

source scripts/goenv.sh

if [[ -f .env ]]; then
  set -a
  # shellcheck disable=SC1091
  source .env
  set +a
fi

if [[ -z "${APP_ENCRYPTION_KEY:-}" ]]; then
  APP_ENCRYPTION_KEY="$(openssl rand -base64 32)"
  export APP_ENCRYPTION_KEY
  echo "warning: generated an ephemeral APP_ENCRYPTION_KEY for this dev session" >&2
fi

export AUTH_DEV_LOGIN="${AUTH_DEV_LOGIN:-1}"
export APP_ADDR="${APP_ADDR:-:8788}"

if [[ -z "${DATABASE_URL:-}" ]]; then
  echo "DATABASE_URL is required (PostgreSQL DSN; SQLite support has been removed)" >&2
  exit 2
fi

exec go run ./cmd/server
