#!/usr/bin/env bash
# Build and run the hub on this host, exposing 192.168.188.101:8788 for the
# .11 Nginx vhost. Secrets are rendered from .deploy/*.genc by render-env.sh.
set -euo pipefail
cd "$(dirname "$0")/../.."

ENV_FILE="${ENV_FILE:-.deploy/env}"
DATA_DIR="${DATA_DIR:-/root/github/.a2a-agent-hub-data}"
BIND_ADDR="${BIND_ADDR:-192.168.188.101}"
VERSION="${VERSION:-$(git describe --tags --always --dirty 2>/dev/null || echo dev)}"

if [[ ! -f "$ENV_FILE" ]]; then
  echo "missing $ENV_FILE; run scripts/render-env.sh first" >&2
  exit 1
fi

install -d -m 750 "$DATA_DIR"
chown 10001:10001 "$DATA_DIR"

ENV_FILE="$ENV_FILE" DATA_DIR="$DATA_DIR" BIND_ADDR="$BIND_ADDR" VERSION="$VERSION" \
  docker compose --env-file "$ENV_FILE" up -d --build

echo "waiting for health..."
for _ in $(seq 1 30); do
  if curl -fsS "http://${BIND_ADDR}:8788/healthz" >/dev/null 2>&1; then
    echo "healthy: http://${BIND_ADDR}:8788"
    docker compose --env-file "$ENV_FILE" ps
    exit 0
  fi
  sleep 2
done

echo "health check failed; recent logs:" >&2
docker logs --tail=120 a2a-agent-hub >&2 || true
exit 1
