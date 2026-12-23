# A2A Agent Hub

![A2A Agent Hub login](docs/assets/login.png)

Self-hosted control plane for **A2A (Agent2Agent)** agents. A single Go binary
serves a React console, streaming chat, Lark/Feishu bot cards, a personal-token
MCP gateway, and OTLP telemetry keyed by `user_id` / `agent_id` / tool / token
usage.

```
Web console ──┐
Lark bot ─────┼── Go API + SSE + MCP ── A2A agents
MCP clients ──┘        │                  └─ upstream MCP tools
                       ├─ PostgreSQL + TimescaleDB
                       └─ OTLP → Tempo / Grafana
```

## Features

- **Agent directory** — add an A2A agent by URL, resolve its Agent Card (v1.0,
  best-effort v0.3), inspect skills/interfaces, and keep card/status fresh.
  Path-based endpoints (for example kagent `/agents/<ns>/<name>`) are
  auto-completed with `/.well-known/agent-card.json`; supply the agent's Bearer
  key when the gateway requires one.
- **Inbound A2A CLI** — agents expose an A2A v1.0 JSON-RPC endpoint by default
  and admins can turn it off per agent from **Agents → A2A CLI**; use the
  official `a2a` CLI with a personal token or an admin-created virtual token. Sends run through
  the Hub chat pipeline (history, source `a2a`, usage, observability,
  cancellation); tasks are persisted and scoped per caller/agent. See
  [docs/a2a-cli.md](docs/a2a-cli.md).
- **Kube Admin multi-cluster** — manage the built-in in-cluster connection plus
  external clusters added on the `/kube/clusters` page (kubeconfig or API Server
  + Token; credentials encrypted at rest and write-only). Each cluster has its
  own discovery/write namespace allowlists, Kagent/Agentgateway associations,
  ConfigMap/Secret editing and MCP deployments. Workspace APIs are
  cluster-scoped under `/api/kube/clusters/{clusterId}/...`; unscoped
  `/api/kube/*` and `/api/kagent/sources*` remain compatibility aliases bound to
  the built-in cluster.
- **Kagent sources** — add a kagent directory on a Kube Admin cluster connection
  and the hub discovers its Agents through read-only Kubernetes access: new
  Agents are registered automatically, existing rows are adopted, and the
  kagent snapshot (template, model, MCP tools, skills, Ready conditions,
  revisions) is shown on the agent page. Deleting an upstream Agent marks the
  hub row `missing` without deleting its conversations/ACL. Each source has a
  **default access mode** (`restricted` by default, or `open`) applied to newly
  discovered agents only. See [docs/kagent-integration.md](docs/kagent-integration.md).
- **Streaming chat** — web SSE chat with status, deltas, artifacts, tool calls,
  token usage, cancellation, history, and `INPUT_REQUIRED` continuation.
- **Human-in-the-loop confirmations** — when a kagent agent declares the A2A
  HITL extension (`https://kagent.dev/extensions/hitl/v1`), the Hub asks for
  tool approval or answers to `ask_user` questions in the Web console and as
  Lark interactive forms, then resumes the exact paused A2A task.
- **Per-agent access control** — each agent is `open` (everyone, deny list wins)
  or `restricted` (allow list only), configured with **user groups and
  individual users** combined. The same policy gates the web console, Lark bot
  and MCP gateway, and every change is audited.
- **User groups + default groups** — reusable groups with members, referenced
  by agent ACLs. A **default** group is joined automatically by every newly
  created user (Lark OAuth first login, Lark bot first contact, dev login), so
  a fresh user is authorized as soon as they appear.
- **User management** — admins can promote/demote members and enable/disable
  accounts from the console; disabling revokes live sessions immediately, an
  admin cannot lock themselves out, and the last active administrator is
  protected.
- **Lark OAuth** — sign in with a Lark/Feishu app; server-side sessions, CSRF,
  admin/member roles, and an append-only auth/management audit trail.
- **Lark bots** — register an app bot, bind it to one or more agents, receive
  events over long connection (or webhook), and stream the answer into a
  CardKit card with a typewriter effect. Bot users are keyed by the tenant-wide
  `union_id` and agent reasoning/tool calls fold into a collapsed
  **思考与工具** panel so only the final answer is shown.
- **Lark attachments** — images, files, audio, video and rich-text embedded or
  attachment-zone files sent to a bot are downloaded and streamed into an
  S3-compatible object store (RustFS; dedicated bucket and credentials) with a
  metadata row in PostgreSQL. The turn text gets the attachment description
  (name, kind, MIME, size, object key, console link); small files are also
  inlined into the A2A message as raw file parts with `a2a_hub.attachments`
  metadata. The Web console lists attachments on the user message and serves
  them through the owner/admin-only `GET /api/attachments/{id}/content`.
- **Personal tokens + MCP** — users issue scoped PATs and connect any MCP client
  to `/mcp`: core tools (`list_agents`, `get_agent_card`, `send_message`,
  `get_task`, `cancel_task`) plus agent-linked upstream MCP tools.
- **Virtual tokens for Ops / Webhooks** — admins create named, locally
  authenticated bearer tokens with explicit per-agent grants. They are
  independent of the creator's account and human ACLs, work only through the
  A2A inbound endpoint, can be re-authorized or revoked without changing the
  secret, and keep each token's conversations and tasks isolated.
- **OTLP observability** — `chat.turn`, `a2a.send_streaming_message`,
  `agent.tool` and `mcp.tool.call` spans with the required `user_id`, `agent_id`,
  `tool.name` and `gen_ai.usage.*` attributes; metrics for turns, tokens and
  MCP calls. Lark/auth events are audited in PostgreSQL, and the
  `audit_logs` / `usage_events` / `tool_calls` tables are TimescaleDB
  hypertables (one-day chunks) so the observability history scales.

## Prerequisites

- Go 1.27+
- Node 24 and pnpm 9.15.9 (for the console)
- PostgreSQL with TimescaleDB (SQLite is no longer supported)

## Quick start (local)

```bash
cp .env.example .env
# set APP_ENCRYPTION_KEY: openssl rand -base64 32
# set DATABASE_URL to a PostgreSQL/TimescaleDB DSN
# set AUTH_DEV_LOGIN=1 for a local-only dev login

make web       # build the React console into internal/webui/dist
make dev       # Go server on http://127.0.0.1:8788
```

Open the console, use **开发登录（本地）**, add the dev agent fixture, and chat:

```bash
go run ./cmd/dev-agent        # A2A fixture on :9999 (streaming, usage, tools)
go run ./cmd/dev-mcp          # upstream MCP fixture on :9998
```

## Docker

```bash
docker build -t a2a-agent-hub:local .
docker run --rm -p 127.0.0.1:8788:8788 --env-file .env a2a-agent-hub:local
```

The container talks to PostgreSQL/TimescaleDB (`DATABASE_URL` from the env
file). A `compose.yaml` is provided as a starting point.

## Lark setup

Use one custom app for both web login and the bot. You need:

- redirect URL `https://<host>/api/auth/lark/callback`;
- user scope `contact:user.base:readonly` (display-name resolution on a user's
  first bot contact);
- app scopes `im:message`, `im:message:send_as_bot`, `cardkit:card:write`;
- event subscription `im.message.receive_v1` over **long connection**;
- a published app version approved by a tenant admin;
- one or more agents bound to the app in 控制台 → 飞书应用 (an app without
  bindings is saved but never starts).

One app can serve multiple agents: the bot replies with the agents bound to it,
and `/agents` / `/agent` only expose that bound set. The full checklist is in
[docs/lark-setup.md](docs/lark-setup.md). App secrets are encrypted with
AES-256-GCM at rest and never returned by the API.

## MCP client example

Create a personal token in **Credentials**, then:

```json
{
  "mcpServers": {
    "a2a-agent-hub": {
      "type": "http",
      "url": "https://hub.example.com/mcp",
      "headers": { "Authorization": "Bearer ahub_<prefix>_<secret>" }
    }
  }
}
```

A token can be restricted to a subset of agents and scopes. Upstream MCP tools
linked to an agent are exposed as `mcp__<agent>__<server>__<tool>`.

## Observability

Set `OTEL_EXPORTER_OTLP_ENDPOINT` (for example `http://127.0.0.1:4318`). The hub
exports traces and metrics over OTLP/HTTP. Required labels:

| label | meaning |
|---|---|
| `user_id` | hub user id |
| `agent_id` | hub agent id |
| `tool.name` / `tool.source` / `tool.status` | tool attribution |
| `gen_ai.usage.input_tokens/output_tokens/total_tokens` | only when the agent reports them |
| `gen_ai.usage.source` | `reported` or `unknown` |

Token counts are never estimated. Agent-internal tools are visible only when the
agent reports them (metadata convention) or when they are invoked through the
hub's MCP gateway. See [docs/otlp-conventions.md](docs/otlp-conventions.md).

## Configuration

| variable | default | notes |
|---|---|---|
| `APP_ENV` | `development` | `production` disables dev login |
| `APP_ADDR` | `:8788` | listen address |
| `PUBLIC_BASE_URL` | `http://127.0.0.1:8788` | OAuth redirect + cookie security |
| `DATABASE_URL` | required | PostgreSQL/TimescaleDB DSN |
| `APP_ENCRYPTION_KEY` | required | 32-byte base64; encrypts app secrets, headers and Kube Admin cluster credentials |
| `AUTH_DEV_LOGIN` | `false` | local-only dev admin login |
| `ADMIN_OPEN_IDS` / `ADMIN_EMAILS` | empty | admin allowlist; first OAuth login bootstraps admin if none |
| `LARK_BRAND` | `feishu` | `feishu` or `lark` |
| `LARK_OAUTH_SCOPES` | `contact:user.base:readonly` | space/comma separated |
| `BOOTSTRAP_LARK_APP_ID/SECRET` | empty | optional first-run app seeding |
| `LARK_BOT_ENABLED` | `true` | `false` keeps OAuth login but opens no bot long connection |
| `ATTACHMENTS_S3_ENDPOINT` | empty | empty disables Lark attachment storage; set to an http(s) S3 endpoint (e.g. RustFS) to enable |
| `ATTACHMENTS_S3_BUCKET` | `a2a-hub-attachments` | dedicated bucket for hub attachments |
| `ATTACHMENTS_S3_REGION` | `us-east-1` | SigV4 region |
| `ATTACHMENTS_S3_PREFIX` | `lark` | object key prefix |
| `ATTACHMENTS_S3_ACCESS_KEY` / `ATTACHMENTS_S3_SECRET_KEY` | empty | required when the endpoint is set; scope to the bucket only |
| `ATTACHMENTS_MAX_BYTES` | `52428800` | per-file cap (max 100 MB, the platform download limit); supports `K/M/G` suffixes |
| `ATTACHMENTS_INLINE_MAX_BYTES` / `ATTACHMENTS_INLINE_TOTAL_BYTES` | `2097152` / `6291456` | per-file / per-message inline budget for A2A raw file parts |
| `A2A_ALLOW_PRIVATE_HOSTS` | `true` | allow LAN A2A URLs |
| `A2A_CARD_TIMEOUT` | `15s` | Agent Card resolution timeout; chat turns have no hub-side timeout |
| `MCP_ALLOW_PRIVATE_HOSTS` | `true` | allow LAN upstream MCP URLs |
| `MCP_TOOL_TIMEOUT` | `60s` | upstream MCP tool timeout |
| `KAGENT_SYNC_ENABLED` | `true` | background discovery loop; manual sync still works when off |
| `KAGENT_SOURCE_NAME` | empty | when set in-cluster, create this built-in-cluster source on startup |
| `KAGENT_SOURCE_NAMESPACE` | `kagent` | namespace the built-in bootstrap source discovers |
| `KAGENT_SOURCE_CONTROLLER_URL` | `http://kagent-controller.kagent.svc.cluster.local:8083` | A2A endpoint prefix for the built-in source |
| `KAGENT_SOURCE_SYNC_INTERVAL` | `5m` | minimum 60s |
| `KUBE_DISCOVERY_NAMESPACES` | empty | **deprecated**; seeds the built-in cluster's discovery allowlist once on first startup |
| `KUBE_WRITE_NAMESPACES` | empty | **deprecated**; seeds the built-in cluster's write allowlist once on first startup |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | empty | empty disables export |
| `OTEL_METRIC_USER_LABELS` | `true` | disable for high-cardinality metrics |
| `TRUST_PROXY` | `false` | trust `X-Forwarded-For` from a reverse proxy |

## Documentation

- [API contract](docs/api-contract.md)
- [A2A CLI](docs/a2a-cli.md)
- [Kagent integration](docs/kagent-integration.md)
- [Kube Admin](docs/kube-admin.md)
- [Lark setup](docs/lark-setup.md)
- [OTLP conventions](docs/otlp-conventions.md)
- [Security policy](SECURITY.md)

## Development

```bash
make test              # Go tests (DB-backed tests need TEST_DATABASE_URL)
make lint              # gofmt + go vet
make web-check         # web lint / typecheck / test
```

Database-backed tests require `TEST_DATABASE_URL` pointing at a disposable
PostgreSQL/TimescaleDB instance. The CI workflow (`.github/workflows/ci.yml`)
runs the full Go, web and Docker matrix on every push and pull request.

## Repository layout

```
cmd/server              API + SSE + MCP + embedded console
cmd/dev-agent           deterministic A2A fixture
cmd/dev-mcp             upstream MCP fixture
cmd/mcp-smoke           MCP client smoke test
internal/a2a            card resolution, SSRF guard, streaming client
internal/agents         agent CRUD/card refresh
internal/chat           turn orchestration, SSE, conversations
internal/lark           app CRUD, WS/webhook, CardKit streaming
internal/credentials    personal access tokens
internal/mcp            MCP gateway + upstream proxy
internal/telemetry      OTLP setup, attributes, metrics
internal/auth           Lark OAuth, sessions, CSRF, users
internal/audit          audit recorder + API
internal/kube           Kube Admin multi-cluster connections
web                     React 19 + Vite + Tailwind console
e2e                     Playwright end-to-end suite
deploy                  example Kube Admin RBAC
migrations              PostgreSQL/TimescaleDB schema
```

## Limitations

- Card buttons/callbacks are not implemented; use `/cancel` in chat.
- Token usage and agent-internal tools require the agent to report them.
- A2A v0.3 is best-effort via the SDK compatibility layer.
- Webhook mode is optional; long connection is the primary path.

## License

Apache-2.0. See [LICENSE](LICENSE).
