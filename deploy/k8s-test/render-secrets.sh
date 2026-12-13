#!/usr/bin/env bash
# Create the two .102 hub Secrets without printing any value.
#
#   APP_ENCRYPTION_KEY  MUST be the .101 key: the migrated database contains the
#                       Lark app secret and the legacy agent credentials encrypted
#                       with it. A fresh key makes them undecryptable.
#   POSTGRES_PASSWORD   new random password for the .102 TimescaleDB.
#
# The namespace must exist first (00-namespace.yaml).
set -euo pipefail
cd "$(dirname "$0")/../.."

NS="${NAMESPACE:-a2a-agent-hub}"
KEY_FILE="${KEY_FILE:-.deploy/app_encryption_key.genc}"

if ! command -v genc >/dev/null 2>&1; then
  echo "genc is required to decrypt $KEY_FILE" >&2
  exit 1
fi
if [[ ! -f "$KEY_FILE" ]]; then
  echo "missing $KEY_FILE; render it from the .101 deployment first" >&2
  exit 1
fi

umask 077
tmp="$(mktemp -d)"
cleanup() {
  rm -rf "$tmp"
}
trap cleanup EXIT

genc dec - < "$KEY_FILE" > "$tmp/APP_ENCRYPTION_KEY"
# Hex keeps the password URL-safe: it is embedded in the DATABASE_URL without
# escaping, so '+', '/' or '@' would break the DSN parser.
openssl rand -hex 24 | tr -d '\n' > "$tmp/POSTGRES_PASSWORD"

kubectl -n "$NS" create secret generic a2a-hub-app \
  --from-file=APP_ENCRYPTION_KEY="$tmp/APP_ENCRYPTION_KEY" \
  --dry-run=client -o yaml | kubectl apply -f - >/dev/null

kubectl -n "$NS" create secret generic a2a-hub-pg \
  --from-file=POSTGRES_PASSWORD="$tmp/POSTGRES_PASSWORD" \
  --dry-run=client -o yaml | kubectl apply -f - >/dev/null

echo "secrets applied to namespace $NS (values not printed)"
