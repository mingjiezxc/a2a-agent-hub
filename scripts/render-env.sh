#!/usr/bin/env bash
# Render the local deployment env file from genc-encrypted secrets.
# Never prints secret values. Output: .deploy/env (0600).
#
# Usage: render-env.sh [app_key.genc] [lark_secret.genc] [out] [pg_dsn.genc]
# When the PostgreSQL DSN file exists, DATABASE_URL is written (the default
# store); otherwise DB_PATH is kept for the SQLite rollback path.
set -euo pipefail
cd "$(dirname "$0")/.."

key_file="${1:-.deploy/app_encryption_key.genc}"
secret_file="${2:-.deploy/lark_app_secret.genc}"
out="${3:-.deploy/env}"
pg_dsn_file="${4:-.deploy/pg_dsn.genc}"

db_env="DB_PATH=/data/a2a.db"
if [[ -f "$pg_dsn_file" ]]; then
  pg_dsn="$(genc dec < "$pg_dsn_file")"
  if [[ -z "$pg_dsn" ]]; then
    echo "failed to decrypt $pg_dsn_file" >&2
    exit 1
  fi
  db_env="DATABASE_URL=${pg_dsn}"
fi

app_key="$(genc dec < "$key_file")"
lark_secret="$(genc dec < "$secret_file")"
if [[ ${#app_key} -eq 0 || ${#lark_secret} -eq 0 ]]; then
  echo "failed to decrypt deployment secrets" >&2
  exit 1
fi

umask 077
cat > "$out" <<ENV
APP_ENV=production
APP_ADDR=:8788
PUBLIC_BASE_URL=https://a2a.majorc.eu.org
${db_env}
LOG_LEVEL=info
TRUST_PROXY=true
AUTH_DEV_LOGIN=0
APP_ENCRYPTION_KEY=${app_key}
ADMIN_OPEN_IDS=
ADMIN_EMAILS=
LARK_BRAND=feishu
LARK_OAUTH_SCOPES=contact:user.base:readonly
BOOTSTRAP_LARK_APP_ID=cli_a8d2473d27b0d00c
BOOTSTRAP_LARK_APP_SECRET=${lark_secret}
BOOTSTRAP_LARK_APP_NAME="A2A Agent Hub"
BOOTSTRAP_LARK_USE_FOR_LOGIN=true
A2A_ALLOW_PRIVATE_HOSTS=true
A2A_CARD_TIMEOUT=15s
A2A_TURN_TIMEOUT=180s
MCP_ALLOW_PRIVATE_HOSTS=true
MCP_TOOL_TIMEOUT=60s
MCP_PUBLIC_URL=https://a2a.majorc.eu.org/mcp
OTEL_EXPORTER_OTLP_ENDPOINT=http://192.168.188.103:4318
OTEL_SERVICE_NAME=a2a-agent-hub
OTEL_METRIC_USER_LABELS=true
GRAFANA_BASE_URL=http://192.168.188.103:4316
ENV
chmod 600 "$out"
echo "rendered $out"
