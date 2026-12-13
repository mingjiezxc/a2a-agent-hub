#!/usr/bin/env bash
# Create/refresh the two .102 hub Secrets without printing any value.
#
#   APP_ENCRYPTION_KEY  MUST match the .101 key: the migrated database contains
#                       the Lark app secret and legacy agent credentials
#                       encrypted with it.
#   POSTGRES_PASSWORD   the password baked into the PVC at initdb time; it must
#                       never rotate under a running cluster.
#
# The script is idempotent: an existing Secret wins, so re-running it to repair
# one value never rotates the other.
set -euo pipefail
cd "$(dirname "$0")/../.."

NS="${NAMESPACE:-a2a-agent-hub}"
KEY_FILE="${KEY_FILE:-.deploy/app_encryption_key.genc}"

if ! command -v kubectl >/dev/null 2>&1; then
  echo "kubectl is required" >&2
  exit 1
fi

umask 077
tmp="$(mktemp -d)"
cleanup() {
  rm -rf "$tmp"
}
trap cleanup EXIT

existing_key="$(kubectl -n "$NS" get secret a2a-hub-app -o jsonpath='{.data.APP_ENCRYPTION_KEY}' 2>/dev/null | base64 -d 2>/dev/null || true)"
if [[ -n "$existing_key" ]]; then
  printf '%s' "$existing_key" > "$tmp/APP_ENCRYPTION_KEY"
  echo "reusing the existing APP_ENCRYPTION_KEY"
else
  if ! command -v genc >/dev/null 2>&1; then
    echo "genc is required to decrypt $KEY_FILE" >&2
    exit 1
  fi
  if [[ ! -f "$KEY_FILE" ]]; then
    echo "missing $KEY_FILE; render it from the .101 deployment first" >&2
    exit 1
  fi
  genc dec - < "$KEY_FILE" > "$tmp/APP_ENCRYPTION_KEY"
fi

key_value="$(cat "$tmp/APP_ENCRYPTION_KEY")"
if [[ -z "$key_value" ]]; then
  echo "APP_ENCRYPTION_KEY is empty" >&2
  exit 1
fi
if ! printf '%s' "$key_value" | base64 -d >/dev/null 2>&1; then
  echo "APP_ENCRYPTION_KEY is not valid base64" >&2
  exit 1
fi
key_bytes="$(printf '%s' "$key_value" | base64 -d | wc -c | tr -d ' ')"
if [[ "$key_bytes" != "32" ]]; then
  echo "APP_ENCRYPTION_KEY must decode to 32 bytes, got $key_bytes" >&2
  exit 1
fi

existing_pw="$(kubectl -n "$NS" get secret a2a-hub-pg -o jsonpath='{.data.POSTGRES_PASSWORD}' 2>/dev/null | base64 -d 2>/dev/null || true)"
if [[ -n "$existing_pw" ]]; then
  printf '%s' "$existing_pw" > "$tmp/POSTGRES_PASSWORD"
  echo "reusing the existing POSTGRES_PASSWORD"
else
  # Hex keeps the password URL-safe: it is embedded in DATABASE_URL without
  # escaping, so '+', '/' or '@' would break the DSN parser.
  openssl rand -hex 24 | tr -d '\n' > "$tmp/POSTGRES_PASSWORD"
fi

kubectl -n "$NS" create secret generic a2a-hub-app \
  --from-file=APP_ENCRYPTION_KEY="$tmp/APP_ENCRYPTION_KEY" \
  --dry-run=client -o yaml | kubectl apply -f - >/dev/null

kubectl -n "$NS" create secret generic a2a-hub-pg \
  --from-file=POSTGRES_PASSWORD="$tmp/POSTGRES_PASSWORD" \
  --dry-run=client -o yaml | kubectl apply -f - >/dev/null

echo "secrets applied to namespace $NS (values not printed)"
