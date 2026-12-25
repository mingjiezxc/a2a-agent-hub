# API contract (frozen for parallel implementation)

Base URL in production: `https://hub.example.com`.
All browser endpoints are same-origin. JSON responses use this envelope:

```json
{ "code": 0, "data": {}, "message": "ok", "trace_id": "4bf92f3577b34da6a3ce929d0e0e4736" }
```

- Success: HTTP 2xx, `code` 0.
- Failure: non-2xx, `code` one of:

| code | HTTP | meaning |
|---|---|---|
| 1001 | 400 | invalid_request / validation |
| 1002 | 401 | unauthorized |
| 1003 | 403 | forbidden |
| 1004 | 404 | not_found |
| 1005 | 409 | conflict |
| 1006 | 502 | upstream_error |
| 1007 | 429 | rate_limited |
| 1008 | 500 | internal |

`data` may be `null`. List endpoints return a bare JSON array in `data` (for example `{"code":0,"data":[...]}`) unless their section says otherwise; audit uses `{items,next_cursor}`. `message` is user-facing Chinese where practical.

## Authentication

- **Browser**: `a2a_session` cookie (HttpOnly, SameSite=Lax, Secure on HTTPS).
  Mutating requests must send `X-CSRF-Token`, equal to the `a2a_csrf` cookie.
- **MCP**: `Authorization: Bearer ahub_<prefix>_<secret>` on `/mcp` only.
- **Lark identity**: `union_id` is the tenant-wide identity of a person and is
  what the hub keys accounts by; `open_id` is app-scoped (the same person has a
  different one in every Lark app) and is only a fallback, used to complete
  legacy rows. `user_id` is the tenant-scoped Lark user id when the profile
  returns it. Hub ids remain `u_...` and are stable regardless of which app the
  person logs in through, so web login and bot messages share one `users.id`
  (and therefore one ACL).
- Roles: `admin` (manage agents/apps/tokens/audit, see all usage) and `member`
  (chat, own conversations/tokens, own usage).
- `GET /api/me`:

```json
{
  "user": { "id": "u_...", "open_id": "ou_...", "union_id": "un_...", "user_id": "on_...",
            "name": "张三", "avatar_url": "", "email": "", "role": "admin" },
  "csrf_token": "...",
  "features": { "dev_login": false, "oauth_enabled": true },
  "version": "0.1.0"
}
```

## Health

- `GET /healthz` → `{ "code": 0, "data": { "status": "ok" } }`
- `GET /readyz` → DB ping; 503 when not ready.

## Auth endpoints

| Method | Path | Body / query | Notes |
|---|---|---|---|
| GET | `/api/auth/config` | — | public login config `{dev_login, oauth_enabled, version}` |
| GET | `/api/auth/lark/start` | `?return_to=/agents` | 302 to Lark authorize; sets OAuth state cookie |
| GET | `/api/auth/lark/callback` | `?code=&state=` | 302 to `/`; creates session + audit |
| POST | `/api/auth/dev-login` | optional `{ "name": "dev" }` | only when `AUTH_DEV_LOGIN=1`; creates dev admin |
| POST | `/api/auth/logout` | — | revokes session, audit |
| GET | `/api/me` | — | current principal |

## Agents

Agent object (never includes secrets):

```json
{
  "id": "ag_...",
  "name": "Research Agent",
  "description": "...",
  "url": "https://agent.example.com",
  "card_url": "https://agent.example.com/.well-known/agent-card.json",
  "protocol_version": "1.0",
  "transport": "JSONRPC",
  "status": "online",
  "status_detail": "",
  "access_mode": "open",
  "a2a_cli_enabled": true,
  "auth_type": "none",
  "auth_header_name": "",
  "has_auth": false,
  "skills": [{ "id": "web", "name": "Web search", "description": "", "tags": [] }],
  "capabilities": { "streaming": true, "pushNotifications": false, "extendedAgentCard": false },
  "interfaces": [{ "url": "https://agent.example.com", "transport": "JSONRPC", "protocolVersion": "1.0" }],
  "mcp_server_count": 0,
  "source": null,
  "created_at": "2026-12-09T00:00:00Z",
  "updated_at": "2026-12-09T00:00:00Z",
  "last_checked_at": "2026-12-09T00:00:00Z"
}
```

`source` is non-null only for an agent discovered from an agent source:

```json
{
  "id": "src_...",
  "name": "kagent 集群",
  "kind": "kagent",
  "cluster_id": "incluster",
  "ref": "kagent/kagent/sre-dev-agent",
  "state": "active",
  "ready": true
}
```

`state` is `active` or `missing` (the upstream agent disappeared; the row and its
history are kept). `cluster_id` identifies the Kube Admin cluster that owns the
source; the console uses it to open the association in the right cluster. The
detail endpoint additionally returns `kagent` for
**admins only** — the whitelisted kagent snapshot (template, model, MCP tools,
skills, Ready conditions, revisions, workload image). It never contains system
prompts, environment variables or secret references.

| Method | Path | Body | Notes |
|---|---|---|---|
| GET | `/api/agents` | — | admin sees all; members see only agents their ACL allows |
| POST | `/api/agents` | `{ "name"?, "description"?, "url", "auth": { "type": "none\|bearer\|header", "header_name"?, "token"? } }` | admin; fetches card synchronously (15s), saves even on failure with `status=error` |
| GET | `/api/agents/{id}` | — | includes `card` raw object; a member without access gets 403 `无权访问该 Agent` |
| GET | `/api/agents/{id}/access` | — | admin; returns `{ "mode", "allow": [UserBrief], "deny": [UserBrief], "allow_groups": [GroupBrief], "deny_groups": [GroupBrief] }` |
| PUT | `/api/agents/{id}/access` | `{ "mode": "open\|restricted", "allow_user_ids": [...], "deny_user_ids": [...], "allow_group_ids": [...], "deny_group_ids": [...] }` | admin; replaces the whole policy in one transaction |
| GET | `/api/users?q=&limit=` | — | admin user picker; `q` matches name/email/open_id/union_id/lark_user_id; default 200, max 500; returns `{ "items": [UserBrief] }` |
| PATCH | `/api/users/{id}` | `{ "role"?: "admin\|member", "status"?: "active\|disabled" }` | admin; at least one field; returns `UserBrief` |
| PATCH | `/api/agents/{id}` | same as create, all optional; `auth.token` omitted = keep | admin |
| DELETE | `/api/agents/{id}` | `?cascade=true` | admin; 409 unless `cascade=true` is explicit |
| POST | `/api/agents/{id}/refresh` | — | admin; re-resolve card |
| GET | `/api/agents/{id}/mcp-servers` | — | admin |
| POST | `/api/agents/{id}/mcp-servers` | `{ "name", "url", "headers": { "Authorization": "Bearer ..." } }` | admin |
| PATCH | `/api/mcp-servers/{id}` | same | admin |
| DELETE | `/api/mcp-servers/{id}` | — | admin |
| POST | `/api/mcp-servers/{id}/refresh` | — | admin; refresh tool cache |

### Agent access control

`access_mode` is `open` (default) or `restricted`. The same policy is enforced
by the web console, the Lark bot and the MCP gateway.

- A user with `role=admin` **and** `status=active` is always allowed.
- A missing or non-active user is denied.
- `open`: members are allowed unless they have a `deny` entry.
- `restricted`: a member needs an `allow` entry; `deny` always wins over
  `allow` and over the mode.
- `allow_user_ids` and `deny_user_ids` are each capped at 500, trimmed and
  de-duplicated; every id must exist (400 on unknown users). The same user in
  both lists is rejected (400 `同一用户不能同时出现在白名单和黑名单中`).
- Group entries (`allow_group_ids` / `deny_group_ids`, each capped at 500) are
  evaluated by expanding the caller's memberships: a user allowed by **any**
  group entry (or a direct entry) is allowed, and a deny entry on **either** the
  user or a group they belong to rejects. The same group in both lists is
  rejected (400 `同一用户组不能同时出现在白名单和黑名单中`). A user in an allow
  group who is denied directly is simply denied: that is the documented
  precedence, not a configuration error. A user later added to an allow group
  gains access immediately.
- `PUT` replaces the whole policy: omitting a list stores it as empty. Publish the
  console and the server together — an older console would clear the group lists.
- `allow`/`deny` entries are returned as `UserBrief`:

```json
{ "id": "u_...", "open_id": "ou_...", "union_id": "un_...", "lark_user_id": "on_...",
  "name": "张三", "email": "", "avatar_url": "", "role": "member",
  "source": "lark_oauth", "status": "active",
  "created_at": "...", "last_login_at": "..." }
```

`union_id` is the cross-app identity; `lark_user_id` is the tenant Lark user id
when known. `open_id` is retained for display/compatibility but is **not** an
identity. `GET /api/users?q=` matches all three case-insensitively.

`GroupBrief` is the compact group projection used by the ACL lists:

```json
{ "id": "grp_...", "name": "研发组", "member_count": 3 }
```

- Denied web chat: `POST /api/conversations` and
  `POST /api/conversations/{id}/turns` return 403
  `无权使用该 Agent，请联系管理员授权` **before** persisting a conversation,
  message or turn. Existing conversations stay readable, but new turns are
  rejected.
- Denied MCP tools (`get_agent_card`, `send_message`, `get_task`,
  `cancel_task`) return an `IsError` result
  `无权访问该 Agent（用户未被授权）`; `list_agents` and the upstream tool
  catalogue are filtered to the intersection of the token allowlist and the
  user ACL.
- Denied Lark senders get
  `你没有权限使用该飞书应用绑定的 Agent，请联系管理员授权` and no turn starts.
- Every policy change writes an `agent.access.update` audit entry with the
  mode, both counts and the user ids.

MCP server object:

```json
{ "id": "mcps_...", "agent_id": "ag_...", "name": "search", "url": "https://mcp.example.com/mcp",
  "enabled": true, "tools": [{ "name": "search", "description": "" }], "tools_refreshed_at": "..." }
```

## Kagent sources (admin)

A source mirrors a kagent directory into the agent list. Discovery uses the
Kube Admin cluster connection that owns the source: the built-in `incluster`
connection's ServiceAccount, or a page-added external connection's encrypted
kubeconfig / token credentials (read-only `get/list` on `api.kagent.dev`). The
source row stores `cluster_id`, the namespace and the controller URL — no kube
token and no per-agent key. External clusters' kagent associations are created
through the Kube Admin association endpoints below; the legacy `/api/kagent/*`
management endpoints are compatibility aliases bound to the built-in
`incluster` connection.

```json
{
  "id": "src_...",
  "name": "kagent 集群",
  "kind": "kagent",
  "cluster_id": "incluster",
  "namespace": "kagent",
  "controller_url": "http://kagent-controller.kagent.svc.cluster.local:8083",
  "console_url": "",
  "sync_interval": 300,
  "default_access_mode": "restricted",
  "enabled": true,
  "status": "ok",
  "status_detail": "",
  "last_synced_at": "2026-12-13T00:00:00Z",
  "agent_count": 2,
  "missing_count": 0,
  "created_at": "2026-12-13T00:00:00Z",
  "updated_at": "2026-12-13T00:00:00Z"
}
```

| Method | Path | Body / query | Notes |
|---|---|---|---|
| GET | `/api/kagent/config` | — | `{ in_cluster, default_namespace, default_controller_url }`; `in_cluster` only reports whether the hub itself runs in a Kubernetes cluster |
| GET | `/api/kagent/sources` | — | array of built-in (`cluster_id=incluster`) sources with linked/missing counts |
| POST | `/api/kagent/sources` | `{ "name", "namespace"?, "controller_url"?, "console_url"?, "sync_interval"?, "default_access_mode"?, "enabled"?, "sync"? }` | always creates a built-in source (any `cluster_id` in the body is ignored); `sync` defaults true; `default_access_mode` defaults `restricted`; `console_url` is the optional Hub-side Kagent UI link; returns `{ source, sync }`; a failed first sync still creates the source with `status=error` |
| GET | `/api/kagent/sources/{id}` | — | `{ source, items: [{ ref, name, template, model, ready, state, agent_id, agent_name, agent_url, agent_status }] }`; another cluster's source id returns 404 |
| PATCH | `/api/kagent/sources/{id}` | same fields, all optional; `sync` optional | partial update; built-in sources only; returns `{ source, sync }` |
| DELETE | `/api/kagent/sources/{id}` | — | built-in sources only; unlinks every agent (they stay) and deletes the source; returns `{ unlinked }` |
| POST | `/api/kagent/sources/{id}/sync` | — | built-in sources only; 409 while another sync of the same source runs; returns `{ source, sync }`; a kube API failure is 502 and the source row carries `status=error` |

`sync` is:

```json
{
  "scanned": 11, "created": 1, "adopted": 10, "updated": 10, "missing": 0,
  "refreshed": 1, "url_changed": 10, "auth_cleared": 10,
  "warnings": [], "errors": []
}
```

An unreachable/not-ready card is a per-agent `errors` entry, not a source
failure. A hub agent whose upstream disappears is marked `source_state=missing`
and `status=offline`; its conversations and ACL are kept.

`default_access_mode` is `open` or `restricted` (default `restricted`) and is
applied only when the sync **creates** an agent. An existing/adopted agent keeps
its own `access_mode` and ACL entries, so re-syncing or changing the default
never overwrites a manual policy.

For any cluster (including external clusters), sync resolves the owning
cluster's kube client from `cluster_id` and uses the source's `controller_url`
for Agent Card/A2A traffic. For non-built-in clusters the `controller_url` is
required on association create and must be reachable from the Hub; kubeconfig
API access alone does not provide controller connectivity. `KAGENT_*` startup
bootstrap variables still only create a source on the built-in connection.

## Kube Admin (admin)

Kube Admin supports the built-in in-cluster connection plus external clusters
managed on the `/kube/clusters` page. All APIs require an `admin` session and
are cluster-scoped: the **canonical** prefix is
`/api/kube/clusters/{clusterId}` for workspace operations, and cluster
connection CRUD lives under `/api/kube/clusters`. The unscoped `/api/kube/*`
routes remain as compatibility aliases bound to the built-in `incluster`
connection; cluster connection CRUD has no unscoped alias. Discovery and
workspace actions use the selected cluster's client (built-in ServiceAccount or
encrypted external credentials); writes are further restricted to that
cluster's `write_namespaces` allowlist and Kubernetes RBAC. Credentials are
encrypted at rest with `APP_ENCRYPTION_KEY`, write-only, and never returned in
responses, logs or audit records. See [kube-admin.md](kube-admin.md) for setup,
namespace allowlist semantics and security boundaries.

Per-cluster `discovery_namespaces` / `write_namespaces` are page-managed;
`KUBE_DISCOVERY_NAMESPACES` and `KUBE_WRITE_NAMESPACES` are deprecated and
only seed the built-in `incluster` connection once on first startup.

### Cluster connections

`ClusterDTO`:

```json
{
  "id": "kcl_...",
  "name": "生产集群",
  "auth_type": "api_token",
  "api_server": "https://10.0.0.1:6443",
  "built_in": false,
  "discovery_namespaces": ["kagent"],
  "write_namespaces": ["team-a"],
  "credential_configured": true,
  "last_test_status": "ok",
  "last_test_detail": "连接成功：API Server 可达，凭据有效",
  "last_tested_at": "2026-12-15T00:00:00Z",
  "association_count": 1,
  "created_at": "2026-12-15T00:00:00Z",
  "updated_at": "2026-12-15T00:00:00Z"
}
```

`auth_type` is `in_cluster` | `kubeconfig` | `api_token`; `built_in` is true only
for the fixed `incluster` connection; `credential_configured` is true for the
built-in connection and for external connections with stored credentials;
`last_test_status` is `unknown` | `ok` | `error`; `last_tested_at` is null when
never tested. `association_count` counts Kagent + Agentgateway associations in
that cluster.

| Method | Path | Body / query | Notes |
|---|---|---|---|
| GET | `/api/kube/clusters` | — | array of `ClusterDTO`; never includes credentials |
| POST | `/api/kube/clusters` | `{ name, auth_type?, api_server, token, ca_pem?, discovery_namespaces?, write_namespaces? }` | creates an `api_token` connection; only `api_token` (or omitted `auth_type`) is accepted; the server tests the connection before saving; 201 `ClusterDTO` |
| POST | `/api/kube/clusters/test` | `{ auth_type: "api_token" \| "kubeconfig", api_server?, token?, ca_pem?, kubeconfig?, context?, cluster_id? }` | tests unsaved candidate credentials without persisting or auditing; for an existing `api_token` connection, optional `cluster_id` reuses its saved CA when `ca_pem` is omitted; returns `{ status, detail, tested_at }` |
| POST | `/api/kube/kubeconfig/preview` | `{ kubeconfig }` | parses kubeconfig and returns `{ contexts: [{ name, cluster, user, api_server, auth_kind, has_ca, is_current }] }`; `auth_kind` is `token` \| `client_certificate` \| `token+client_certificate`; never returns secrets |
| POST | `/api/kube/clusters/import-kubeconfig` | `{ kubeconfig, contexts: [{ context, name? }], discovery_namespaces?, write_namespaces? }` | tests every selected context and atomically creates one `kubeconfig` cluster per context (name defaults to the context name); any failure creates none; 201 `ClusterDTO[]`; unknown fields rejected |
| GET | `/api/kube/clusters/{clusterId}` | — | one `ClusterDTO` |
| PATCH | `/api/kube/clusters/{clusterId}` | `{ name?, discovery_namespaces?, write_namespaces?, token?, ca_pem?, kubeconfig?, context? }` | metadata/namespace edits and optional credential rotation; `auth_type` and `api_server` are immutable (unknown fields are rejected); rotation is tested before saving; returns `ClusterDTO` |
| DELETE | `/api/kube/clusters/{clusterId}` | — | 409 for the built-in connection or while associations exist; removes only the Hub connection and its encrypted credential, never cluster objects; 200 with `data: null` |
| POST | `/api/kube/clusters/{clusterId}/test` | — | tests saved credentials, records `last_test_status/detail/tested_at`, returns `{ status, detail, tested_at }` |

Credential rules: `api_server` must be an `https://` root URL (no userinfo,
path, query or fragment). Kubeconfig auth supports static bearer tokens and/or
client certificate + key (PEM data), optional CA, `tls-server-name` and context
selection; every context in a file is validated and `exec`, `auth-provider`,
`username`/`password`, `insecure-skip-tls-verify: true`, file-based CA/cert/key/
token references, `proxy-url` and impersonation are rejected. Create/import/
rotation require a successful connection test; a failed rotation keeps the old
credential. The connection test verifies API reachability/credentials via
SelfSubjectAccessReview and does not verify installed CRDs or per-namespace RBAC.

### Cluster-scoped workspace routes

Every workspace route in the table below is canonical under
`/api/kube/clusters/{clusterId}` + suffix. The same route table is also mounted
unscoped under `/api/kube` + suffix as a compatibility alias bound to the
built-in `incluster` connection. `GET .../overview` returns
`{ cluster_id, cluster_name, auth_type, built_in, available, availability_error, can_write, write_namespaces, discovery_namespaces }`
(`availability_error` is omitted when the client is available; `can_write` is
true only when the client is available and `write_namespaces` is non-empty).
The pre-multi-cluster `in_cluster` field is retained for legacy clients and
currently mirrors `available`.
Association DTO fields are `id, kind, name, cluster_id, cluster_name, namespace,
status, status_detail, enabled, controller_url, console_url, gateway_name,
gateway_class, sync_interval, default_access_mode, agent_count, missing_count,
last_synced_at, created_at, updated_at` (type-specific fields are omitted when
not applicable). Lists are scoped to the requested cluster and an association
id from another cluster returns 404.

| Method | Path (prefixed by `/api/kube/clusters/{clusterId}`) | Body / query | Notes |
|---|---|---|---|
| GET | `/overview` | — | cluster availability, write capability and allowlists |
| GET | `/discovery` | — | `{ kagent: Candidate[], agentgateway: Candidate[], warnings }`; scoped by `discovery_namespaces`; never writes |
| GET | `/associations` | — | unified kagent + agentgateway association list in this cluster |
| POST | `/associations` | `{ kind, name, namespace, controller_url?, gateway_name?, sync?, ... }` | `controller_url` is required for kagent on non-built-in clusters and must be a Hub-reachable http(s) URL (connectivity is not probed at create); agentgateway revalidates the live Gateway/GatewayClass; 201 |
| GET/PATCH/DELETE | `/associations/{kind}/{id}` | PATCH: partial association fields | detail includes kagent items and `kagent_ui`; DELETE never deletes cluster resources |
| POST | `/associations/{kind}/{id}/sync` | — | refreshes kagent agents (using this cluster's kube client) or Gateway health |
| GET | `/associations/{kind}/{id}/scheduled-runs` | — | kagent only; read-only schedule list from the controller's gRPC `ScheduledRunService/ListScheduledRuns`; returns `{ runs: [{ id, name, creator, agent_namespace, agent_name, schedule, time_zone, prompt, paused, execution_timeout_seconds, next_execution_time, created_at, updated_at, deleted_at }], read_only: true, note, truncated }`; `truncated=true` after the 10-page read cap; `execution_timeout_seconds` is 0 when kagent omits it (controller default); `Cache-Control: no-store`; never creates/updates/triggers/deletes; `controller_url` must be an http(s) origin (path/query/fragment rejected 400); upstream unavailable/unsupported/auth errors are 502, other kinds 404 |
| GET | `/catalog/{type}` | — | concrete kind, API version, allowed/required spec keys |
| GET | `/resources/{type}?association=` | — | list in the association namespace; external resources included read-only |
| GET | `/resources/{type}/{namespace}/{name}?association=` | — | filtered spec + resourceVersion + ownership |
| POST | `/resources/{type}/preview?namespace=&name=` | `{ association, spec, resource_version?, adopt? }` | server-side dry-run; returns `valid`, `error`, action and spec; namespace must be in `write_namespaces` |
| PUT/DELETE | `/resources/{type}/{namespace}/{name}` | PUT: `{ association, spec, resource_version?, adopt? }`; DELETE query `association=` | only Hub-created resources are deletable; external resources require explicit adopt; namespace must be in `write_namespaces` |
| GET | `/configmaps?namespace=` | — | metadata-only ConfigMap list in a writable namespace |
| GET | `/configmaps/{namespace}/{name}` | — | data + binaryData key names + resourceVersion |
| GET | `/configmaps/{namespace}/{name}/keys` | — | `data` key names only (never values or `binaryData`); used for MCP reference suggestions |
| POST | `/configmaps` | `{ namespace, name, data }` | create Hub-owned ConfigMap |
| PUT/DELETE | `/configmaps/{namespace}/{name}` | PUT: `{ data, resource_version, adopt? }` | merge-patches only changed/removed keys |
| POST | `/configmaps/preview` | `{ namespace, name, data }` | dry-run validation |
| GET | `/secrets?namespace=` | — | metadata-only Secret list; no data |
| GET | `/secrets/{namespace}/{name}/keys` | — | type, key names, resourceVersion; **never values** |
| POST | `/secrets` | `{ namespace, name, type, data: { key: value } }` | values are write-only; response has metadata + key names only |
| PATCH/DELETE | `/secrets/{namespace}/{name}` | PATCH: `{ set, remove, resource_version, adopt? }` | merge-patches only named keys; never reads data for the update; no-store |
| GET | `/mcp-templates` | — | server-owned MCP templates |
| GET | `/mcp-services` | — | Hub-managed MCP Deployment summaries in writable namespaces |
| POST | `/mcp-services/preview` | MCP deploy input | dry-run Service + Deployment, returns manifests |
| POST | `/mcp-services` | `{ namespace, name, template, image, protocol?, port?, path?, replicas?, env?, file_mounts?, image_pull_secrets?, cpu_request?, cpu_limit?, memory_request?, memory_limit? }` | creates Deployment + Service; 201 |
| GET/PUT/DELETE | `/mcp-services/{namespace}/{name}` | PUT: same input + `resource_version` | only Hub-created bundles |

Resource list/get routes follow the association's namespace; resource preview,
apply and delete additionally require that namespace in the cluster's
`write_namespaces`. ConfigMap/Secret routes require the target namespace in
`write_namespaces`, and MCP deployments can only target or list writable
namespaces, while discovery, association create/update/sync/delete and
read-only resource views remain available when the write allowlist is empty.

Supported resource types are `kagent.models`, `kagent.tools`,
`kagent.egress`, `gateway.models`, `gateway.routers`, `gateway.rules`, and
`gateway.vmcps`. `gateway.models` resolves to `AgentgatewayModel` when served,
otherwise an LLM `AgentgatewayBackend`; `gateway.routers` pins `parentRefs` to
the associated Gateway. Request bodies reject unknown fields. Secret values
never appear in responses, dry-run output, audit records or logs.

## Users (admin)

`PATCH /api/users/{id}` changes a user's role and/or status and returns the
updated `UserBrief`. Rules:

- at least one field is required (400 `没有需要更新的字段`);
- `role` must be `admin` or `member` (400 `角色必须为 admin 或 member`), `status`
  must be `active` or `disabled` (400 `状态必须为 active 或 disabled`);
- an admin cannot demote or disable themselves (400
  `不能取消自己的管理员权限或禁用自己`);
- the last active administrator cannot be demoted or disabled (400
  `至少保留一名启用状态的管理员`). The check and the write share one transaction;
  two admins demoting each other at the same instant can still both pass (a
  benign race accepted for the single-administrator console);
- disabling a user revokes their live sessions immediately; their next request
  with an old cookie is `401`;
- a request that changes nothing returns the current user and writes no audit row;
- every changed field writes `user.role.update` / `user.status.update` with
  `{ "from", "to" }`.

## User groups (admin)

Groups are reusable sets of users referenced by agent ACLs. A group flagged
`is_default` receives every **newly created** hub user (Lark OAuth first login,
Lark bot first contact, dev login) — this is how a fresh Feishu user is
authorized without a manual step. Existing users are never backfilled, and a
user removed from a default group is not re-added by a later login.

| Method | Path | Body | Notes |
|---|---|---|---|
| GET | `/api/groups` | — | admin; `{ "items": [GroupView] }`, ordered by name, no `members` |
| POST | `/api/groups` | `{ "name", "description"?, "is_default"?, "member_ids"? }` | admin; 201 `GroupView` with `members` |
| GET | `/api/groups/{id}` | — | admin; `GroupView` with `members` |
| PATCH | `/api/groups/{id}` | `{ "name"?, "description"?, "is_default"?, "member_ids"? }` | admin; `member_ids` replaces the whole set when present |
| DELETE | `/api/groups/{id}` | — | admin; `{ "deleted": true, "agents_affected": N }` |

```json
{ "id": "grp_...", "name": "研发组", "description": "平台研发", "is_default": true,
  "member_count": 2, "agent_count": 1, "members": [UserBrief],
  "created_at": "...", "updated_at": "..." }
```

- `name` is required, at most 64 characters; names are unique case-insensitively
  (409 `已存在同名用户组`). The comparison runs in Go (`strings.EqualFold`) on top
  of the PostgreSQL index (`lower()`), so both paths reject the same names.
  `description` is at most 200 characters.
- `members` is always present in a `GroupView` — an empty array, never omitted —
  and lists only the ids/names of the group (never tenant keys or open ids).
- `member_ids` is capped at 500, trimmed and de-duplicated; every id must exist
  (400 `所选用户不存在或已被删除: ...`).
- Deleting a group cascades: its entries disappear from every agent ACL and its
  memberships are removed. `agents_affected` reports how many ACL entries went
  with it, so the console can warn before the click.
- Automatic memberships (default groups) carry no `created_by`; that is the
  marker distinguishing them from admin-added members. Editing the member set
  keeps the marker on rows that stay (the update is a diff, not a rewrite) and
  records the acting admin only on newly added rows. Automatic joins are not
  audited separately — the user's `auth.login.success` row is the trail.
- Every management call writes `group.create` / `group.update` / `group.delete`
  with `{ "name", "is_default", "member_count", "member_ids" }` (delete adds
  `agent_count`).

## Conversations and chat

Conversation:

```json
{ "id": "cv_...", "agent_id": "ag_...", "agent_name": "Research Agent", "title": "新对话",
  "source": "web", "context_id": null, "task_id": null, "last_message": "…",
  "active_turn": null,
  "queued_turns": [],
  "pending_input": null, "waiting_for_input": false,
  "created_at": "...", "updated_at": "..." }
```

`active_turn` is the conversation's running turn (or omitted/null) and
`queued_turns` lists still-waiting turns in execution order, each with
`{ "turn_id", "state": "queued", "text", "queue_position", "created_at" }`.
A conversation has at most one running turn; new messages enqueue behind it.
Decisions answering an open HITL request use priority 0 and run as soon as the
running turn finishes, even while the conversation is paused for input. While
a structured request is open, ordinary messages wait; after a note on an
all-approved tool decision, an automatic priority-1 follow-up turn carries the
remark (see HITL). `POST /api/turns/{id}/cancel` cancels either a running or a
still-queued turn. A Web/Lark disconnect stops streaming only; the accepted
turn keeps running and is persisted.

`pending_input` is the conversation's open structured HITL request (see
[Human-in-the-loop](#human-in-the-loop-hitl)); it is omitted when there is
none. `waiting_for_input` is true for any paused last turn, including a legacy
`input_required` pause without a structured payload.

Message:

```json
{ "id": "msg_...", "conversation_id": "cv_...", "role": "user|assistant",
  "content": "markdown", "parts": [], "usage": { "input_tokens": 0, "output_tokens": 0, "total_tokens": 0, "source": "unknown" },
  "tools": [{ "id": "call-1", "name": "web_search", "status": "ok", "source": "agent", "duration_ms": 120,
              "args": { "q": "..." }, "result": { "hits": 3 } }],
  "thoughts": "内部推理：…",
  "trace_id": "...", "error_code": "1006", "error_message": "上游服务调用失败：...",
  "created_at": "..." }
```

Assistant messages may carry `thoughts`: the reasoning stream captured when the
agent marks text parts as reasoning. It is rendered in a separate collapsed
process panel and is never mixed into `content`. `tools[].id` is the stable
call id shared by the live `running` event and its completion. Older rows omit
`thoughts` (empty) and tool ids.

Each `tools[]` entry may also carry `args` (the tool's input), `result` (its
output) and `error` (a failure reason) when the upstream agent exposes them.
They are optional raw JSON/text and are shown in full in the web console's
process panel. Only one tool's own `args`/`result` is bounded at capture time
(64 KB per field, with a `truncated` marker); there is **no cap on the length of
`thoughts` or on the number of tool rows** in the web console. The Feishu card
keeps its own independent 30 KB budget, so the two renderers differ by design.
Older rows omit these fields and render exactly as before.

`error_code` and `error_message` are present on assistant messages for a failed
turn. `error_code` follows the error-code table above; `error_message` is the
human-readable reason (bounded and persisted for reloads). Both are omitted for
successful messages.

User messages that carried inbound Lark attachments include one `parts` entry
per attachment (other messages keep `"parts": []`):

```json
[{ "type": "attachment", "id": "att_...", "name": "report.pdf", "kind": "file",
   "mime": "application/pdf", "size_bytes": 1536, "sha256": "...",
   "url": "/api/attachments/att_.../content" }]
```

`kind` is `image`, `file`, `audio`, `video` or `video_cover`.

A user message created by a structured HITL decision additionally carries a
persistent `hitl` part so the Web transcript can keep showing the question and
selected result after submission:

```json
[{ "type": "hitl", "status": "answered",
   "request": {"id": "ir_...", "kind": "tool_approval", "hint": "…",
               "tools": [{"id": "tool-1", "name": "kubectl_apply", "args": {}}]},
   "decision": {"kind": "tool_approval",
                "approvals": [{"id": "tool-1", "approved": true}], "note": "…"},
   "answered_at": "…" }]
```

Decisions submitted from either Web or Lark persist the same part; the `request`
uses the `pending_input` shape above.

| Method | Path | Body | Notes |
|---|---|---|---|
| GET | `/api/conversations?agent_id=` | — | own conversations, newest first |
| POST | `/api/conversations` | `{ "agent_id", "title"? }` | own |
| GET | `/api/conversations/{id}` | — | own; returns `{ "conversation": {...}, "messages": [...] }` |
| PATCH | `/api/conversations/{id}` | `{ "title" }` | own |
| DELETE | `/api/conversations/{id}` | — | own |
| POST | `/api/conversations/{id}/turns` | `{ "text", "context_id"?, "task_id"? }` | SSE response, `Content-Type: text/event-stream`; accepted and queued durably |
| GET | `/api/turns/{id}/stream` | — | SSE response; follows an existing queued/running turn of the caller (or of their conversation), replaying buffered events from the start then streaming live; 404 when the turn is unknown, invisible, or its live buffer has expired |
| POST | `/api/turns/{id}/cancel` | — | own running or queued turn |
| POST | `/api/input-requests/{id}/answer` | `{ "kind", "approvals"?, "answers"?, "note"? }` | own paused request; claims the request, then queues and streams the resumed turn over SSE |
| POST | `/api/input-requests/{id}/cancel` | — | own open request; closes it and best-effort cancels the upstream task |
| GET | `/api/attachments/{id}/content` | — | owner or admin; streams the stored bytes with `Content-Type`, `Content-Disposition` and `Cache-Control: private, no-store`; 401 unauthenticated, 404 for another user's or unknown attachment |

SSE events use `event:` names and one JSON object per `data:`. The stream
starts with `turn.start` (carrying `state: "queued"` plus `turn_id`,
`conversation_id`, `message_id`, `trace_id`) and always ends with `done` or
`error`; heartbeat comments `: ping` every 15s. Events are:

- `status` — `{ "state", "detail" }`: `queued` (with detail while waiting), then
  `submitted`/`working`/`completed`/`failed`/`canceled`/`input_required`.
- `delta` — `{ "text" }` for answer text.
- `thought` — `{ "text" }` for reasoning, delivered separately from answer
  deltas; the final text is also returned as `thoughts` on `done`.
- `tool` — a `ToolCall` object `{ "id", "name", "status", "source",
  "duration_ms", "args"?, "result"?, "error"? }`. `status: "running"`
  arrives when the call starts; `called` or `ok`/`error` follows with the same
  `id`. The completion carries `result`/`error`; `args` is present on the
  running event and merged into the final row by the client.
- `artifact`, `usage` — as before.
- `error` — `{ "code", "message", "trace_id" }`, where `code` is an API error
  code and `message` is the readable failure reason.
- `done` — `{ "turn_id", "conversation_id", "message_id", "task_id",
  "context_id", "state", "usage", "tools", "text", "thoughts", "trace_id",
  "pending_input" }`. `pending_input` is the same DTO as the conversation
  field, or `null`: when the resumed agent pauses again, the next form is
  available immediately without a second request.

A disconnect stops only the subscription; a queued/running interactive turn
continues in the background and can be cancelled via `POST /api/turns/{id}/cancel`.
Switching conversations in the Web console likewise only drops that page's
subscription (an accepted message or HITL decision is still persisted); returning
to the conversation reattaches to its running turn via `GET /api/turns/{id}/stream`.
`GET /api/turns/{id}/stream` uses the same SSE event contract and lets the Web
console follow a turn started from Lark, MCP or another browser tab; it replays
the turn's in-memory event buffer (for a running or recently finished turn,
retained 30 seconds after completion) before switching to live delivery.
Turns accepted in one conversation run strictly FIFO, at most one at a time;
different conversations run in parallel. After a restart, `running` turns are
marked failed with an interruption message and `queued` turns resume in order.
A turn for an agent the caller may not use is rejected with 403 and persists
nothing (see [Agent access control](#agent-access-control)).

### Human-in-the-loop (HITL)

The Hub is an A2A client for the kagent HITL message extension
(`https://kagent.dev/extensions/hitl/v1`). Only Web and Lark turns request the
extension; inbound A2A CLI and MCP turns keep their plain-text continuation.
The extension is requested only when the Agent Card advertises it.

`pending_input` shape:

```json
{ "id": "ir_...", "turn_id": "tr_...", "conversation_id": "cv_...",
  "kind": "tool_approval|ask_user|unknown", "hint": "…", "text": "…",
  "asked_by": "", "created_at": "…",
  "tools": [{ "id": "tool-1", "call_id": "call-1", "name": "kubectl_apply", "args": { } }],
  "questions": [{ "question": "…", "choices": ["…"], "multiple": false }] }
```

Answer bodies:

```json
{ "kind": "tool_approval",
  "approvals": [{ "id": "tool-1", "approved": false, "rejection_reason": "…" }],
  "note": "可选备注（最多 2000 字，可多行）" }
{ "kind": "ask_user", "answers": [["us-east-1"], ["follow-up text"]], "note": "…" }
```

`note` is optional and accepted for both kinds (API and Web allow up to 2000
characters; the Lark card input field is capped at 1000 by CardKit). The canonical stored user
message and `DecisionSummary` append `备注：<note>` (newlines preserved). On the
wire, kagent HITL v1 has no note field, so the Hub delivers it compatibly: a
note with a rejected tool is appended to that rejected call's
`rejection_reason` (after any existing reason); a note with `ask_user` is
appended to the first answer; a note on an all-approved tool decision is sent
as an automatic priority-1 follow-up user turn (`确认备注：<note>`) after the
decision turn completes. That follow-up waits if the resumed turn pauses again
and is discarded if the decision turn fails or is canceled.

Every tool id must be decided exactly once; ask_user answers are positional and
must cover every question, with single-choice questions limited to one value.
The server fills the correlation id from the stored request. Submission is
atomic: the first answer wins, and a duplicate, stale, or non-owner request
returns 409/404 (SSE error for the answer endpoint). A plain-text turn from
Web/Lark while a structured request is open is rejected without changing the
request; A2A CLI/MCP text turns supersede it. Only tool approvals and
`ask_user` are supported; an unknown type is shown as unsupported and can only
be canceled (the 1.1 URL-elicitation / `AUTH_REQUIRED` flow is not enabled).

## Lark apps (admin)

App object (`agents` resolves each binding; a deleted agent stays listed with
`missing: true`):

```json
{
  "id": "la_...", "name": "A2A Bot", "app_id": "cli_...", "mode": "ws",
  "brand": "feishu", "use_for_login": true,
  "agent_ids": ["ag_...", "ag_..."],
  "agents": [
    { "id": "ag_...", "name": "Research Agent", "missing": false }
  ],
  "default_agent_id": "ag_...", "default_agent_name": "Research Agent",
  "bot_name": "A2A", "bot_open_id": "ou_...", "enabled": true,
  "status": "active", "status_detail": "",
  "redirect_url": "https://hub.example.com/api/auth/lark/callback",
  "webhook_url": "https://hub.example.com/api/lark/events/cli_<app-id>",
  "required_scopes": ["contact:user.base:readonly", "im:message", "im:message:send_as_bot", "cardkit:card:write"],
  "event_keys": ["im.message.receive_v1"],
  "has_app_secret": true, "has_verification_token": false, "has_encrypt_key": false,
  "created_at": "...", "updated_at": "..."
}
```

`agent_ids` is the bound agent set (at most 50, trimmed and de-duplicated);
`agents` is the same set resolved against the agent table. `default_agent_id`
is omitted when nothing is bound. `webhook_url` is derived from
`PUBLIC_BASE_URL` and `app_id`. Secret columns never appear in responses; the
`has_*` booleans report whether a value is stored.

| Method | Path | Body | Notes |
|---|---|---|---|
| GET | `/api/lark/apps` | — | admin; returns `{ "items": [...], "total": n }`, secrets masked |
| POST | `/api/lark/apps` | `{ "name", "app_id", "app_secret", "mode": "ws\|webhook", "brand"?: "feishu\|lark", "agent_ids"?: [...], "verification_token"?, "encrypt_key"?, "use_for_login", "default_agent_id"?, "enabled"? }` | admin; encrypted at rest; `agent_ids` omitted binds `default_agent_id` (legacy clients) |
| PATCH | `/api/lark/apps/{id}` | same fields, all optional; omitted secret fields keep their value | admin; `app_id` is accepted — a changed value requires a non-empty `app_secret` in the same request (400 `修改 App ID 时需同时填写新的 App Secret`), an unchanged value is ignored; conflicting values return 409 `该 App ID 已存在` |
| DELETE | `/api/lark/apps/{id}` | — | admin |
| POST | `/api/lark/apps/{id}/test` | — | fetch tenant token + bot info |
| POST | `/api/lark/apps/{id}/enable` | — | admin; 400 `启用前请先绑定至少一个 Agent` when the app has no bound agent |
| POST | `/api/lark/apps/{id}/disable` / `restart` | — | manage WS client |
| POST | `/api/lark/events/{appID}` | Lark webhook envelope | optional webhook mode; challenge/verify/decrypt |
| POST | `/api/lark/apps/{id}/test-message` | `{ "chat_id" }` | admin; sends a CardKit test card to verify scopes |

### Agent bindings

- `agent_ids` is trimmed and de-duplicated. Every id must exist
  (400 `agent_ids 包含不存在的 Agent`) and the list is capped at 50
  (400 `agent_ids 最多绑定 50 个 Agent`).
- A non-empty `default_agent_id` must be part of `agent_ids`
  (400 `default_agent_id 必须包含在 agent_ids 中`). When a non-empty set is
  saved without one, the current default is kept if it is still bound;
  otherwise the first bound agent becomes the default. An empty set clears the
  default, so `agent_ids: []` clears the binding and the default in the same
  write.
- An explicit `enabled: true` (on create or update) requires at least one
  bound agent (400 `启用前请先绑定至少一个 Agent`); the same check guards
  `/api/lark/apps/{id}/enable`. An app may be stored without bindings, but it
  never starts.
- Legacy rows written before multi-agent bindings store an empty
  `agent_ids` array and fall back to their single `default_agent_id`. New
  records always persist the full set, so an explicitly cleared binding stays
  empty.
- Status reflects binding health: an app with no binding reports `error` with
  `未绑定 Agent，机器人不会启动`; when every bound agent has been deleted it
  reports `error` with `绑定的 Agent 已不存在，请重新绑定 Agent` (individual
  entries are flagged with `agents[].missing`). Unbound apps never open a
  connection, even when `enabled` is true.

## Credentials (personal access tokens)

Credential object (never includes secret):

```json
{ "id": "pat_...", "name": "Claude MCP", "prefix": "ahub_<prefix>",
  "scopes": ["agents:read", "chat:write", "tasks:read", "mcp:tools"],
  "agent_ids": [], "created_at": "...", "expires_at": null, "last_used_at": null, "revoked_at": null }
```

`agent_ids: []` means all agents. Create response additionally contains
`"token": "ahub_<prefix>_<secret>"` exactly once.

| Method | Path | Body |
|---|---|---|
| GET | `/api/credentials` | — |
| POST | `/api/credentials` | `{ "name", "scopes", "agent_ids"?, "expires_in_days"? }` |
| DELETE | `/api/credentials/{id}` | — (revoke) |

Scopes: `agents:read`, `chat:write`, `tasks:read`, `mcp:tools`.
`mcp:tools` is required for upstream MCP proxy tools.

## Virtual tokens (Ops / Webhooks)

Virtual tokens are admin-managed, locally verified bearer credentials for
machine integrations. They are not owned by a human user, do not inherit the
creator's permissions, and are accepted only by the inbound A2A endpoints.
They cannot call `/mcp` or browser/admin APIs.

Each token has a name and an explicit set of agent grants. Grants are
authoritative for that token: the agent's human `open`/`restricted` mode,
direct user ACLs and user groups are not consulted. The per-agent A2A CLI
switch is still a separate gate. A token's conversations and A2A tasks belong
to its hidden service identity, so two tokens cannot read or cancel each
other's tasks even when both are authorized for the same agent.

Create, update and revoke accept only an admin browser session and return
`Cache-Control: no-store`. The view shape is:

```json
{ "id": "vt_...", "name": "Ops Webhook", "prefix": "ahubvt_1234abcd",
  "agent_ids": ["ag_..."], "created_at": "...", "updated_at": "...",
  "last_used_at": null, "revoked_at": null }
```

| Method | Path | Body |
|---|---|---|
| GET | `/api/virtual-tokens` | — (all records, including revoked) |
| POST | `/api/virtual-tokens` | `{ "name", "agent_ids" }` (`agent_ids` non-empty) |
| PATCH | `/api/virtual-tokens/{id}` | `{ "name"?, "agent_ids"? }`; `agent_ids` replaces the full grant set, at least one field, revoked tokens cannot be edited |
| DELETE | `/api/virtual-tokens/{id}` | — (revoke; existing records and service identity are retained) |

Create returns the view plus `"token": "ahubvt_<prefix>_<secret>"` exactly once.
Only the prefix and SHA-256 digest are stored. Names are trimmed, at most 100
characters, and not required to be unique. Agent lists are deduplicated, sorted
and capped at 100; every listed agent must exist. A deleted agent removes its
grant; a token with no remaining grants denies all agent access (an empty
virtual-token grant never means all agents). There is no expiry or secret
rotation endpoint: revoke and create a replacement. Revocation blocks new
requests immediately; already-running turns finish and history remains.

## Audit

`GET /api/audit?action=&outcome=&actor=&from=&to=&limit=&cursor=` (admin)
returns `{ "items": [...], "next_cursor": "" }`. Audit item:

```json
{ "id": "au_...", "created_at": "...", "actor_user_id": "u_...", "actor_name": "张三",
  "actor_type": "user|token|system|anonymous", "action": "auth.login.success",
  "target_type": "session", "target_id": "s_...", "outcome": "success",
  "reason": "", "ip": "1.2.3.4", "user_agent": "...", "trace_id": "...", "detail": {} }
```

Actions include `auth.login.start`, `auth.login.success`, `auth.login.failure`,
`auth.logout`, `auth.admin.bootstrap`, `credential.create`, `credential.revoke`,
`virtual_token.create`, `virtual_token.update`, `virtual_token.revoke`,
`agent.create/update/delete/refresh`, `lark_app.create/update/delete/enable/disable/test`,
`mcp.authenticate.success`, `mcp.authenticate.failure`, `mcp.tool.call`,
`lark.bot.message`, `lark.card.error`, `lark.attachment.save`（detail: `lark_message_id`、`kind`、`resource_type`，成功时另有 `attachment_id`、`name`、`mime`、`size_bytes`、`bucket`、`object_key`；从不记录字节或 file key）。

`GET /api/audit/export.csv` returns `text/csv` with the same filters.

## Usage / observability

`GET /api/usage/summary?from=&to=&agent_id=&user_id=`:

```json
{
  "turns": 10, "input_tokens": 1200, "output_tokens": 800, "total_tokens": 2000,
  "tool_calls": 14, "reported_turns": 8,
  "by_agent": [{ "agent_id": "ag_...", "agent_name": "...", "turns": 10, "total_tokens": 2000, "tool_calls": 14 }],
  "by_tool": [{ "tool": "web_search", "calls": 5 }],
  "by_user": [{ "user_id": "u_...", "user_name": "...", "turns": 10, "total_tokens": 2000 }]
}
```

`GET /api/usage/events?limit=&cursor=&user_id=&agent_id=` returns recent
`usage_events` + `tool_calls` rows (member limited to self). Each item carries
its ids plus `user_name` / `agent_name` resolved from the directory, so the
observability table labels rows by name and falls back to the id when the
account or agent no longer exists (the fields are omitted when unknown).

## MCP endpoint

`POST /mcp` — Streamable HTTP, JSON-RPC. `Authorization: Bearer ahub_...`.

Core tools:

| Tool | Input schema |
|---|---|
| `list_agents` | `{ "type": "object", "properties": {} }` |
| `get_agent_card` | `{ "type":"object", "properties": { "agent": { "type":"string" } }, "required": ["agent"] }` |
| `send_message` | `{ "type":"object", "properties": { "agent": {"type":"string"}, "message": {"type":"string"}, "conversation_id": {"type":"string"}, "context_id": {"type":"string"}, "task_id": {"type":"string"} }, "required": ["agent","message"] }` |
| `get_task` | `{ "agent", "task_id" }` |
| `cancel_task` | `{ "agent", "task_id" }` |

`agent` accepts id or unique name. Upstream tools are exposed as
`mcp__<agentSlug>__<serverSlug>__<toolSlug>` with the upstream JSON Schema
passed through unchanged.

Errors use MCP `isError: true` plus text; auth failures return HTTP 401/403
with no JSON-RPC result.

## Inbound A2A CLI endpoint

Each opted-in agent exposes:

- `GET /a2a/agents/{id}/.well-known/agent-card.json` — authenticated Agent Card
  (A2A v1.0, JSON-RPC interface only, `streaming=true`, no push notifications
  or extended card).
- `POST /a2a/agents/{id}/rpc` — A2A JSON-RPC methods `SendMessage`,
  `SendStreamingMessage`, `GetTask`, `ListTasks`, `CancelTask`,
  `SubscribeToTask`. Push-config and extended-card methods are unsupported.

Both endpoints require `Authorization: Bearer <PAT or virtual token>` (browser
cookies are not accepted). For a personal token, the token's agent range, the
user's Agent ACL and the per-agent switch must all pass. A virtual token uses
its explicit agent grant and the per-agent switch instead; human ACLs and
groups do not apply. Virtual tokens get fixed `agents:read`, `chat:write` and
`tasks:read` scopes and never have `mcp:tools`. Scope mapping: card →
`agents:read`; send/stream/cancel → `chat:write`; get/list/subscribe →
`tasks:read`. Missing/invalid/revoked tokens return 401; token-range/grant/ACL
failures 403; a missing or disabled agent 404. A card request missing
`agents:read` returns HTTP 403. JSON-RPC methods missing a required scope
return a JSON-RPC `UNAUTHORIZED` error (HTTP 200) whose message names the
missing scope.

Admin endpoints:

| Method | Path | Body / response |
|---|---|---|
| GET | `/api/agents/{id}/a2a-cli` | `{ "enabled", "card_url", "rpc_url", "required_scopes" }` |
| PUT | `/api/agents/{id}/a2a-cli` | `{ "enabled": true\|false }`; same response; writes `agent.a2a_cli.update` audit |

Switching an agent on/off is admin-only and independent of Agent PATCH (it does
not re-resolve the card). Default is on for new and existing agents. Protocol calls create normal Hub
conversations with `source=a2a`, and A2A tasks are stored in `a2a_tasks` scoped
to the calling user (or the virtual token's hidden service identity) and agent.
A2A `contextId` is the Hub conversation id.
The upstream A2A task id and context id are kept in task metadata under
`a2a_agent_hub` and associated DB columns so `INPUT_REQUIRED` continuation
resumes the exact upstream task and context. Only `INPUT_REQUIRED` tasks with a
saved upstream task id are resumable; other non-terminal tasks fail explicitly
after a restart. Canceling an `INPUT_REQUIRED` task also cancels the upstream
task and clears the conversation's resume binding. Task reads, lists, cancels
and subscriptions are ownership-checked. Inbound parts must be text; file/data
parts return invalid-params.
See [docs/a2a-cli.md](a2a-cli.md) for the CLI workflow and limitations.

## A2A metadata convention (outbound)

```json
{
  "a2a_hub": {
    "user_id": "u_...",
    "agent_id": "ag_...",
    "trace_id": "4bf92f...",
    "traceparent": "00-4bf92f...-00f067aa0ba902b7-01",
    "attachments": [
      { "id": "att_...", "name": "report.pdf", "kind": "file", "mime": "application/pdf",
        "size_bytes": 1536, "sha256": "...", "bucket": "a2a-hub-attachments",
        "key": "lark/cli_.../2026/12/att_.../report.pdf",
        "url": "https://hub.example.com/api/attachments/att_.../content" }
    ]
  }
}
```

HTTP headers also carry `traceparent`, `x-a2a-hub-user-id`,
`x-a2a-hub-agent-id`, `x-a2a-hub-turn-id`.

`attachments` is omitted when the turn had none. For attachment turns the
outbound A2A message also carries the human-readable attachment description in
its text part and, for files within the inline budget (default 2 MiB each /
6 MiB per message), one raw file part per inlined file (filename, media type
and `a2a_hub/attachment_id` / `a2a_hub/attachment_kind` part metadata). Larger
files are delivered as metadata only. Attachment bytes themselves are never
returned by the JSON API or logged; the `url` requires the owner's or an
admin's login session.

Agents may report usage/tools back on any Task/Status/Artifact event metadata:

```json
{
  "a2a_hub": {
    "usage": { "input_tokens": 128, "output_tokens": 64, "total_tokens": 192 },
    "tools": [{ "name": "web_search", "status": "ok", "duration_ms": 120 }]
  }
}
```

Top-level `usage` / `token_usage` / `prompt_tokens` / `completion_tokens` /
`total_tokens` are also accepted.

kagent runtimes report usage in their own camelCase format, which the hub reads
as well: the task-lifetime extension under
`https://kagent.dev/extensions/usage/v1` (`inputTokens`, `outputTokens`,
`reasoningTokens`, `totalTokens`) or the per-response `kagent.dev/a2a/usage`
(`promptTokenCount`, `candidatesTokenCount`, `thoughtsTokenCount`,
`totalTokenCount`). The hub activates the extension on the A2A request when the
agent card advertises it. Reasoning tokens are folded into `output_tokens`
because the hub's usage model has no separate bucket. Unknown usage is recorded
as `unknown`, never estimated. Because the extension covers the lifetime of the
task, a task resumed after `input-required` reports a cumulative total; the hub
subtracts the usage already recorded for the earlier turns before writing the
message, publishing the live usage frame and writing the usage row, so
per-turn usage and summaries are not double counted.

### Agent process metadata (consumed)

The hub understands the kagent/ADK process markers:

- `kagent.dev/a2a/thought: true` on a text part (legacy `adk_thought`) marks
  model reasoning. The Lark card renders it inside the collapsed
  `思考与工具` panel instead of the answer; sinks without that capability
  (the web SSE stream) keep it in the answer for compatibility.
- `kagent.dev/a2a/part-type` (aliases `kagent_type`, `adk_type`, `type`) on a
  data part with value `function_call` / `function_response` is recorded as a
  tool call. A call without a matching response ends the turn as `called`.
