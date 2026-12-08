# Deployment

Target: Docker container on `192.168.188.101:8788`, reverse-proxied by the
`.11` Nginx container at `https://a2a.majorc.eu.org`.

## 1. Build

```bash
make build          # web + Go binary in bin/
docker build -t a2a-agent-hub:local .
```

## 2. Runtime environment

Create a 0600 env file (do not commit it). Required:

```bash
APP_ENV=production
APP_ADDR=:8788
PUBLIC_BASE_URL=https://a2a.majorc.eu.org
DB_PATH=/data/a2a.db
APP_ENCRYPTION_KEY=<32-byte base64>
AUTH_DEV_LOGIN=0
TRUST_PROXY=true
LARK_BRAND=feishu
LARK_OAUTH_SCOPES=contact:user.base:readonly
ADMIN_OPEN_IDS=<ou_...>          # optional; first OAuth login becomes admin otherwise
BOOTSTRAP_LARK_APP_ID=cli_a9afd4da65395bd7
BOOTSTRAP_LARK_APP_SECRET=<secret, from the 0600 host config>
BOOTSTRAP_LARK_APP_NAME=A2A Agent Hub
BOOTSTRAP_LARK_USE_FOR_LOGIN=true
A2A_ALLOW_PRIVATE_HOSTS=true
MCP_ALLOW_PRIVATE_HOSTS=true
OTEL_EXPORTER_OTLP_ENDPOINT=http://192.168.188.103:4318
OTEL_SERVICE_NAME=a2a-agent-hub
OTEL_METRIC_USER_LABELS=true
GRAFANA_BASE_URL=http://192.168.188.103:4316
```

Local convention: keep `secrets.genc` under `/root/.config/a2a-agent-hub/`
and render a plaintext `env` (0600) at deploy time with `genc dec`. Never echo
secret values.

## 3. Run

```bash
install -d -o 10001 -g 10001 /root/.local/share/a2a-agent-hub
docker compose --env-file /root/.config/a2a-agent-hub/env \
  -e ENV_FILE=/root/.config/a2a-agent-hub/env \
  -e BIND_ADDR=192.168.188.101 \
  -e DATA_DIR=/root/.local/share/a2a-agent-hub up -d --build
```

Verify:

```bash
curl -fsS http://192.168.188.101:8788/healthz
docker logs --tail=100 a2a-agent-hub
```

## 4. DNS and Nginx (.11)

```bash
/data/bin/dns add a2a A 192.168.188.11   # check `dns -h` for exact syntax
# backup first
cp /data/nginx/conf.d/a2a.majorc.eu.org.conf{,.bak-$(date +%Y%m%d-%H%M%S)} 2>/dev/null || true
# install deploy/nginx/a2a.majorc.eu.org.conf, then:
nginx -t && nginx -s reload
```

The wildcard certificate `*.majorc.eu.org` already covers the host.

## 5. Live checks

- `https://a2a.majorc.eu.org/healthz`
- Lark OAuth login and audit row
- DM the bot and watch the CardKit stream
- create a personal token and run `go run ./cmd/mcp-smoke -url ... -token ...`
- confirm a trace in Grafana (`.103:4316`) with `user_id` / `agent_id`

## Rollback

Keep the previous image tag. `docker compose down` then run the previous image;
restore the Nginx backup and reload. The SQLite file lives on the host volume.
