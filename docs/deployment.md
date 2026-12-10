# Deployment

Target: Docker container on `192.168.188.101:8788`, reverse-proxied by the
`.11` Nginx container at `https://a2a.majorc.eu.org`. Storage is PostgreSQL 14
with TimescaleDB; SQLite remains available as the import source and the rollback
path.

## 1. Build

```bash
make build          # web + Go binary in bin/
docker build -t a2a-agent-hub:local .
```

## 2. Database (PostgreSQL + TimescaleDB)

`pgdb` runs on `192.168.188.103:15432` (PostgreSQL 14.17, TimescaleDB 2.11.1)
with the dedicated role/database pairs:

| database | purpose |
|---|---|
| `a2a_hub` | production |
| `a2a_hub_test` | `go test` (`TEST_DATABASE_URL`) |
| `a2a_hub_e2e` | Playwright E2E (`E2E_DATABASE_URL`) |

The DSNs are genc-encrypted on the host as `.deploy/pg_dsn.genc`,
`.deploy/pg_test_dsn.genc` and `.deploy/pg_e2e_dsn.genc`. Decrypt only into an
environment variable and never echo it:

```bash
DATABASE_URL="$(genc dec < .deploy/pg_dsn.genc)"
```

The TimescaleDB extension must exist in each database (it needs a superuser):

```sql
CREATE EXTENSION IF NOT EXISTS timescaledb;
SELECT extversion FROM pg_extension WHERE extname = 'timescaledb';
```

Schema changes are applied automatically at startup from
`migrations/postgres/*.sql` (the SQLite history in `migrations/*.sql` stays for
the rollback path). Each file runs in one transaction inside the current
`search_path` schema. `audit_logs`, `usage_events` and `tool_calls` are
hypertables with one-day chunks; verify after a fresh start:

```sql
SELECT hypertable_name, num_dimensions, compression_enabled
FROM timescaledb_information.hypertables
ORDER BY 1;
-- audit_logs, tool_calls, usage_events
```

## 3. Runtime environment

Create a 0600 env file (do not commit it). Render it from genc:

```bash
scripts/render-env.sh   # writes .deploy/env with DATABASE_URL and secrets
```

Required values in the rendered file:

```bash
APP_ENV=production
APP_ADDR=:8788
PUBLIC_BASE_URL=https://a2a.majorc.eu.org
DATABASE_URL=postgres://a2a_hub:<secret>@192.168.188.103:15432/a2a_hub?sslmode=disable
# DB_PATH=/data/a2a.db            # only for the SQLite rollback image
APP_ENCRYPTION_KEY=<32-byte base64>
AUTH_DEV_LOGIN=0
TRUST_PROXY=true
LARK_BRAND=feishu
LARK_OAUTH_SCOPES=contact:user.base:readonly
ADMIN_OPEN_IDS=<ou_...>          # optional; first OAuth login becomes admin otherwise
BOOTSTRAP_LARK_APP_ID=cli_a8d2473d27b0d00c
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

`scripts/render-env.sh` accepts the genc path as the fourth argument
(`scripts/render-env.sh <app_key> <lark_secret> <out> <pg_dsn>`). Without a
PostgreSQL DSN it falls back to `DB_PATH=/data/a2a.db`.

Local convention: keep `secrets.genc` under `/root/.config/a2a-agent-hub/`
and render a plaintext `env` (0600) at deploy time with `genc dec`. Never echo
secret values.

## 4. Migrate the existing SQLite data

`cmd/migrate-sqlite-to-pg` copies the production SQLite file into the empty
PostgreSQL schema in foreign-key order, de-duplicates `lark_union_id` with the
0003 rules (earliest hub row wins, the rest become NULL), copies encrypted
secrets byte-for-byte and prints per-table row counts. It refuses to write into
a non-empty target unless `-truncate` is explicit.

```bash
# with the hub stopped and a fresh / empty a2a_hub database
go run ./cmd/migrate-sqlite-to-pg \
  -sqlite /root/github/.a2a-agent-hub-data/a2a.db \
  -postgres "$DATABASE_URL" \
  -batch 500
```

Check the printed counts against `sqlite3 a2a.db 'select count(*) from ...'`
and spot-check a user, a conversation and the latest audit rows in psql before
starting the hub.

## 5. Run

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
curl -fsS http://192.168.188.101:8788/readyz     # 503 until PostgreSQL answers
docker logs --tail=100 a2a-agent-hub
```

The `/data` volume is no longer the primary store; it keeps the SQLite file for
the migration tool and the rollback image.

## 6. DNS and Nginx (.11)

```bash
/data/bin/dns add a2a A 192.168.188.11   # check `dns -h` for exact syntax
# backup first
cp /data/nginx/conf.d/a2a.majorc.eu.org.conf{,.bak-$(date +%Y%m%d-%H%M%S)} 2>/dev/null || true
# install deploy/nginx/a2a.majorc.eu.org.conf, then:
nginx -t && nginx -s reload
```

The wildcard certificate `*.majorc.eu.org` already covers the host.

## 7. Live checks

- `https://a2a.majorc.eu.org/healthz` and `/readyz`
- Lark OAuth login and an `auth.login.success` audit row
- DM the bot and watch the CardKit stream
- create a personal token and run `go run ./cmd/mcp-smoke -url ... -token ...`
- confirm a trace in Grafana (`.103:4316`) with `user_id` / `agent_id`
- confirm new rows land in the hypertables:
  `SELECT count(*) FROM audit_logs WHERE created_at > (extract(epoch from now())*1000)::bigint - 300000;`
  (the same shape for `usage_events` / `tool_calls`)

## 8. Backup and rollback

Back up PostgreSQL before every schema/hub upgrade:

```bash
pg_dump "$(genc dec < .deploy/pg_dsn.genc)" -Fc \
  -f /root/backup/a2a-hub-$(date +%Y%m%d-%H%M%S).dump
```

Restore into an empty database with `pg_restore --clean --if-exists -d "$DSN"
backup.dump`, then start the matching hub image.

Rollback options, in order of preference:

1. **Previous image + same database**: the schema is additive, so an older hub
   binary can run against it (ACL/identity checks of the newer version simply
   stop applying). Keep the previous image tag.
2. **Restore the PostgreSQL dump** if a migration needs undoing.
3. **SQLite image** (`DB_PATH=/data/a2a.db`, no `DATABASE_URL`): only a
   pre-cutover safety net. Writes made after the switch live in PostgreSQL, so
   rolling back to SQLite loses them; prefer fixing forward.

Local E2E runs use the same PostgreSQL shape (the harness resets the
`a2a_hub_e2e` schema before each run):

```bash
cd e2e
E2E_UI=1 E2E_DATABASE_URL="$(genc dec < ../.deploy/pg_e2e_dsn.genc)" pnpm test
```

`cmd/dbadmin` is the small helper behind that reset (`-reset
-require-timescaledb`); it is never used against production.
