# Verification log

Date: 2026-12-09 (Asia/Shanghai)
Host: 192.168.188.101, Docker 29.8.0, Go 1.27.1, Node 24.

## Automated gates

| gate | command | result |
|---|---|---|
| Go format | `gofmt -l $(find . -name '*.go' -not -path './.gomodcache/*')` | clean |
| Go vet | `go vet ./...` | clean |
| Go tests | `go test -race ./...` | all packages ok |
| Go build | `go build ./...` / `go build ./cmd/server` | ok |
| Web lint | `pnpm -C web lint` | clean |
| Web typecheck | `pnpm -C web typecheck` | clean (fresh `node_modules/.tmp`) |
| Web tests | `pnpm -C web test` | 6 files / 30 tests passed |
| Web build | `pnpm -C web build` | ok (585 kB main chunk warning only) |
| Playwright E2E | `cd e2e && E2E=1 pnpm test` | 21 passed, 1 skipped |
| Docker image | `docker build -t a2a-agent-hub:local .` | ok |
| Smoke | `scripts/smoke.sh` | SMOKE PASS (reported by T2/QA) |

E2E covers dev login/admin session, adding the A2A fixture by URL and resolving
its card, SSE chat with delta/usage/tool/done, PAT creation, MCP `tools/list` and
`send_message`, audit rows, usage summary, unauthenticated rejection, and the
MCP smoke binary.

## Deployment

- Container `a2a-agent-hub` runs from `a2a-agent-hub:local`, publishes
  `192.168.188.101:8788`, healthcheck healthy, `restart: unless-stopped`.
- DNS `a2a.majorc.eu.org A 192.168.188.11` created via `/data/bin/dns`.
- `.11` Nginx vhost `deploy/nginx/a2a.majorc.eu.org.conf` installed; `nginx -t`
  passed and reloaded; wildcard certificate covers the host.
- Public checks:
  - `GET https://a2a.majorc.eu.org/healthz` → 200
  - `GET https://a2a.majorc.eu.org/` → 200 (React console)
  - `GET https://a2a.majorc.eu.org/assets/...js` → 200
  - `GET https://a2a.majorc.eu.org/api/me` → 401 without a session
  - `GET https://a2a.majorc.eu.org/api/auth/lark/start` → 302 to
    `accounts.feishu.cn` with the correct `client_id` and redirect URI
- Lark app bootstrap: `cli_a9afd4da65395bd7` seeded from the 0600 env; bot
  long-connection status `active`; `POST /api/lark/apps/{id}/test-message`
  returned `om_x100b7ebd66acd4a8c4c809236441959` to the test group.
- OTLP: with `OTEL_EXPORTER_OTLP_ENDPOINT=http://192.168.188.103:4318`, a real
  chat turn produced trace `b3d85013bedffc429e3db7ed11d40e9e`; Tempo returned:
  - `chat.turn`: `user_id`, `agent_id`, `chat.source=web`,
    `gen_ai.usage.input_tokens=128`, `output_tokens=64`, `total_tokens=192`,
    `gen_ai.usage.source=reported`, `tool.names=web_search`,
    `a2a.task_id`, `a2a.context_id`
  - `a2a.send_streaming_message`: `agent.url`, `a2a.transport=JSONRPC`
  - `agent.tool`: `tool.name=web_search`, `tool.source=agent`,
    `tool.status=ok`

## Pending user-side checks

These require the Lark console configuration and a human login/DM:

1. Open `https://a2a.majorc.eu.org`, sign in with Lark; confirm the audit page
   shows `auth.login.success`.
2. Set the bot app's default agent, DM the bot (or @mention it in a test group)
   with `hello`; confirm a CardKit streaming card and the final usage footer.
3. Confirm the first OAuth user has the `admin` role (or set
   `ADMIN_OPEN_IDS` and re-login).

Until step 1, the hub intentionally has no production admin and dev login is
disabled (`AUTH_DEV_LOGIN=0`).

## Security checks

- No plaintext secrets in the repository; local `.deploy/` is git-ignored and
  Docker-ignored. The app secret is encrypted with AES-256-GCM at rest.
- Docker image context excludes `.deploy`, `.env`, caches, and e2e node_modules.
- SSRF guard rejects metadata/link-local addresses; private ranges require
  `A2A_ALLOW_PRIVATE_HOSTS`/`MCP_ALLOW_PRIVATE_HOSTS`.
- CSRF is enforced for browser mutations; the Lark webhook path is exempt.
  Configure `encrypt_key` for signed/encrypted webhook events; with only a
  verification token the webhook is plaintext token-authenticated.

## Independent review (2026-12-09)

Verdict: **conditional pass** against commit `473561f`; no auth bypass, secret
exposure, or XSS/CSRF bypass. Findings fixed before the final commit:

- **High** — Lark group chats rejected the second sender: shared Lark
  conversations are now authorized by `(app, chat)` for `SourceLark`, with a
  two-sender regression test.
- **High** — upstream MCP URLs bypassed SSRF checks: MCP now uses the A2A
  `Guard` (metadata/link-local always blocked, private hosts per
  `MCP_ALLOW_PRIVATE_HOSTS`), disables environment proxies, and pins redirects;
  tests cover metadata and loopback policy.
- **Medium** — upstream MCP auth headers could follow cross-host redirects:
  `CheckRedirect` rejects cross-host and scheme downgrade; A2A redirects are
  pinned the same way and Agent Card interface URLs are validated.
- **Medium** — MCP `get_task`/`cancel_task` ignored task ownership: the task
  bridge checks the `turns` table for `(user_id, agent_id, task_id)`.
- **Medium** — unauthenticated write amplification: auth/MCP paths are
  rate-limited; a maintenance loop prunes expired OAuth states and sessions.
- **Medium** — OTLP docs overstated coverage: docs now match the emitted
  `chat.turn` / `a2a.send_streaming_message` / `agent.tool` / `mcp.tool.call`
  spans; `agent.tool` carries `user_id`/`agent_id`; Lark/auth remain in the
  audit log.
- **Low** — audit CSV formula injection escaped; production dev-login hidden via
  `GET /api/auth/config`; CSP/HSTS added; unknown `/api/*` returns JSON 404;
  `/readyz` returns 503; webhook plaintext mode documented.
- **Pending** — Lark OAuth live login currently returns Lark error `20029`
  (“重定向 URL 有误”): the exact redirect URL is not yet saved in the app
  console. Add `https://a2a.majorc.eu.org/api/auth/lark/callback` and republish;
  the authorize redirect itself is correct.
- **Pending** — inbound bot DM/group message needs a human sender; the bot's
  long connection is `active` and an outbound CardKit test card was delivered
  (`om_x100b7ebd66acd4a8c4c809236441959`).

## Lark card redesign (2026-12-10)

Turn cards now fold agent reasoning, progress notes and tool calls into a
collapsed `思考与工具` panel, and every command reply is an interactive card.

Automated gates rerun on this change:

| gate | command | result |
|---|---|---|
| Go format | `gofmt -l` over the repo | clean |
| Go vet | `go vet ./...` | clean |
| Go race tests | `make test` | all packages ok |
| Web lint/typecheck/tests | `pnpm lint && pnpm typecheck && pnpm test` | clean; 30 tests passed |
| Docker image | `docker build -t a2a-agent-hub:local .` | ok (`9a00ceb`) |

Live CardKit schema probe (no message sent; the card entity expires on its
own): using the deployment app credentials, the production helpers were run
against `open.feishu.cn` (repeated after the review fixes):

- `cardkit.create` with the streaming card JSON (collapsible panel + answer +
  status) → card entity created;
- `cardkit.element.update` (PUT) replacing the `activity` panel with the final
  summary/body → ok;
- `cardkit.content` streaming the answer into the `answer` element → ok;
- `cardkit.settings` closing `streaming_mode` → ok.

Code review (independent subagent on `e7a29ae`): verdict **with fixes**.

- **Critical** — the chat runner decorates every sink with instrumentation and
  task tracking, and both wrappers embedded `turn.Sink`, so the accumulator's
  `ThoughtSink` assertion failed in production. Fixed with
  `turn.SinkUnwrapper`/`turn.ResolveThoughtSink`, `Unwrap` on both wrappers and
  an end-to-end test (`TestChatRunnerDeliversThoughtsToLarkSink`:
  `chat.Service.Run` → A2A caller → Lark sink → fake CardKit).
- **Important** — thought parts are excluded from the visible status detail;
  the activity panel uses per-section budgets so the tool list always renders;
  answer/panel/footer budgets keep the assembled card under the platform's
  30 KB limit; id-only function responses correlate with their call and a late
  call snapshot no longer double counts.
- **Accepted trade-off** — metadata-declared tools and `function_call` data
  parts use different identity schemes, so an agent reporting both can count
  one invocation twice; the tool list is documented as an observation log.

Deployment: container recreated from `a2a-agent-hub:local` with the same
`--env-file .deploy/env`, `--volume /root/github/.a2a-agent-hub-data:/data` and
`192.168.188.101:8788` binding; `/healthz` returns 200, the long connection
logs `lark bot starting` (`cli_a8d2473d27b0d00c`, `mode=ws`) and the container
is healthy (`version 9a00ceb`). Previous image kept as
`a2a-agent-hub:pre-activity-panel` for rollback.

The production composition (`chat.Service.Run` decorate the Lark sink with
instrumentation + task tracking) is covered by
`TestChatRunnerDeliversThoughtsToLarkSink`, which asserts reasoning reaches the
card panel and never the answer element.

Pending human checks (need a Lark sender):

1. DM `/help` → interactive card with rendered bold/inline code, no literal
   `**`; repeat for `/agents`, `/whoami`, `/agent`, `/new`, `/cancel`.
2. Ask a question that invokes tools → card shows a collapsed
   `思考与工具 · 思考 N 字 · 进度 M 条 · 工具 K 次` panel; expanding it shows
   reasoning, progress and tool calls; the answer contains only the final reply.
3. `docker logs a2a-agent-hub` has no `lark card degraded`; the audit log has no
   new `lark.card.error` rows. The admin **发送测试消息** button returns a card.

## OCR gate (2026-12-10)

- `/usr/local/bin/ocr review --from bf570c3 --to HEAD --audience agent` completed
  with exit code 0 under the launcher's 4G cgroup cap (peak 74 MiB, mode=cgroup).
- Confirmed and fixed:
  - **high** — reasoning classification was derived from the current event's
    artifact name only, so chunked reasoning artifacts (name on the first chunk
    only) split across the thought channel and the answer. Classification is now
    persisted per artifact id.
  - **medium** — the per-channel snapshot baseline was wiped when a later
    snapshot omitted one channel, re-emitting content; the old baseline is kept.
  - **medium** — name-only calls and id-only responses never correlated and
    produced a bogus `called` entry. Pending calls are indexed by id and name
    with a single-in-flight fallback.
  - **medium** — `BuildCard`'s single shrink pass could zero the answer and
    still return an oversized document. It now loops with guards and returns an
    error so callers degrade to text.
  - **medium** — a degraded card dropped buffered reasoning. The plain-text
    fallback now appends it.
  - **low** — thought/notes budgets were inconsistent with what the panel
    renders; the buffers and render budgets now agree.
- Accepted with rationale: generic `type` metadata aliases (only matched on data
  parts with exact `function_call`/`function_response` values); repeated
  same-name calls that omit ids collapse into one record; a `SendCard` failure
  can theoretically fall back to text after delivery.

## OCR gate (2026-12-09)

- Full `ocr review --commit 473561f` covered 136 files; 16 sub-reviews timed out
  (LLM 30-minute task budget) and the session writer could not create its state
  directory because `/root/workspace/.ocr-home` is read-only in this sandbox.
  Usable findings were all addressed:
  - `TaskBridge` user scoping, MCP redirect credential forwarding (already fixed
    in the review pass), MCP panel admin-only API, `sender_type=app` filtering,
    Lark group conversations and finished-task persistence.
- Re-run on `a5d642d`: 4 files, 3 findings (2 low maintainability, 1 high
  task-id clearing) — the high one was fixed and covered by
  `TestCompletedTurnClearsConversationTaskID`.
- Final run on `a2532c3` (formatting-only commit): 1 file, **0 findings**.
- The launcher always logs an `OCR` peak/session warning because its HOME is
  read-only; this is environmental and did not affect review results.

## Repository

- Private repo: <https://github.com/mingjiezxc/a2a-agent-hub>
- Branch `main`; CI workflow runs Go race tests, web lint/typecheck/tests/build,
  and a Docker build.

## CI

Run `48195263150` on commit `567e8ee`: **success** — Go (gofmt, vet,
`go test -race`, build), web (install, lint, typecheck, 30 tests, build), and
Docker image build all green.
<https://github.com/mingjiezxc/a2a-agent-hub/actions/runs/48195263150>

## Lark app ACL, multi-agent bindings and console gaps (2026-12-10)

Change set: T1 `5d6a62c`, T2 `fca447e`, T3 `f628285`, T4 `1a5236a`,
T5 `716b9e1`, T6 `30af2a1`, T7 `077d9d7`, T8 `fa5895d`, console gaps `b64dbf4`;
API/E2E regression in `test(e2e): cover lark bindings and agent ACL APIs`.

### Automated gates

Verified on a clean `git archive` of `30af2a1` (all backend tasks through T6
plus the console/docs merges) together with this commit's E2E spec. The web
gates also ran on `bd59145`; `web/` has not changed since.

| gate | command | result |
|---|---|---|
| Go format | `gofmt -l` over tracked `*.go` | clean |
| Go build | `go build ./...` | ok |
| Go vet | `go vet ./...` | ok |
| Go tests | `go test -count=1 ./internal/...` | all packages ok (`internal/lark`, `agents`, `auth`, `chat`, `mcp`, `db` included) |
| Go race tests | `go test -race -count=1 ./internal/lark ./internal/agents ./internal/auth ./internal/chat ./internal/mcp ./internal/db` | all ok (10.1s / 8.1s / 7.0s / 8.1s / 4.7s / 2.9s) |
| Web lint/typecheck/tests | `make web-check` | lint + typecheck clean; 10 files / 52 tests passed (3.4s) |
| Playwright API E2E | `cd e2e && pnpm exec playwright test tests/hub.spec.ts` | **14 passed** (16.0s; also green before T6 merged, 1.3m cold) |

### Package-level evidence

| package | what the tests now assert |
|---|---|
| `internal/lark` | PATCH accepts an unchanged `app_id` with an empty secret (the reported `unknown field "app_id"` regression); changing `app_id` without a new secret is 400, with a secret it persists; multi-agent `agent_ids` are trimmed/de-duplicated/validated; `default_agent_id` must be in the set; enabling or creating with `enabled:true` and no bindings is 400; an unbound app is not started and exposes `status=error` with a binding hint; cleared bindings never inherit the legacy default fallback. T6 adds `resolveAgent` (bound ∩ user ACL, `ErrNoBoundAgent`/`ErrNoAgentAccess`, no global-default fallback), filtered `/agents` and `/agent`, and the deny/allow bypass rules for the bot path |
| `internal/db` | migration `0002` is additive and idempotent; `agents.access_mode` CHECK, `agent_access_entries` PK/FK/index and cascade behavior; ACL replace/list round-trip (transactional, missing agent → `sql.ErrNoRows`, invalid mode/effect/unknown user rejected); `lark_apps.agent_ids_json` default `[]` and round-trip |
| `internal/agents`, `internal/auth` | ACL semantics table (open/restricted, allow/deny, deny wins, admin bypass, disabled/unknown user denied); `SetAccess` validation with the exact overlap message; `GET /api/agents` member filtering + `access_mode`, detail 403 `无权访问该 Agent`; `GET/PUT /api/agents/{id}/access` admin-only; `agent.access.update` audit; `GET /api/users?q=&limit=` (admin, 200/500 bounds) returning `domain.UserBrief` with open_id/role/source/status/timestamps |
| `internal/chat`, `internal/mcp` | ACL denial returns 403 before any conversation/message/turn row is written; whitelisted members and admins pass; `Access == nil` keeps the old behavior; MCP `allowedAgents` is the token allowlist ∩ user ACL, all four core tools share `ensureAgentAccess` (`无权访问该 Agent（用户未被授权）`), upstream tools of denied agents stay hidden, admins bypass |

### E2E API regression (`e2e/tests/hub.spec.ts`)

The existing serial workflow (dev-login → add agent → SSE chat → PAT →
`mcp-smoke` → audit → usage → anonymous 401) stayed green and four API cases
were added:

1. **Lark bindings round-trip without starting a bot** — creates a fake app
   with `enabled:false` (mode `ws`); PATCHes the console body (unchanged
   `app_id`, empty secret, `agent_ids`); asserts 200 with `agent_ids`,
   `default_agent_id` and `webhook_url` (`PUBLIC_BASE_URL + /api/lark/events/`);
   PATCHes `agent_ids: []` and asserts 200 with empty bindings and default;
   POSTs a second `enabled:true` app with no bindings and asserts 400
   `启用前请先绑定至少一个 Agent`. No real Lark WS connection is attempted.
2. **Agent access lists** — `PUT .../access` restricted + allow current admin →
   200, `GET` readback matches; the same user in both lists with `mode:"open"`
   → 400 `同一用户不能同时出现在白名单和黑名单中`; restores `open`.
3. **User picker** — `GET /api/users?q=` returns `items` containing the
   dev-login admin with role/status/open_id/timestamps.
4. **ACL audit** — `GET /api/audit?action=agent.access.update` returns rows for
   the agent with `detail.mode` `restricted` and `open`.

### Known gaps / not verified here

1. Real Lark long-connection/bot behavior is out of scope for E2E: the fake app
   stays disabled and the 400 path never connects, so bound-agent switching and
   allow/deny of a real Lark user are covered by `internal/lark` unit tests only
   (T6, `30af2a1`). Human checks remain: DM `/agents`, switch with `/agent`, and
   verify a denied member gets the no-access reply.
2. `e2e/tests/console.spec.ts` (full console page matrix) and `E2E_UI=1`
   browser checks were not run in this step.
3. Full `go test -race ./...`, `make web` and the Docker image build are the
   final T10 gates and were not rerun here.

## T10 final gate, CSP fix and OCR closure (2026-12-10)

This section supersedes the "not run" notes above. Change set: T1 `5d6a62c`,
T2 `fca447e`, T3 `f628285`, T4 `1a5236a`, T5 `716b9e1`, T6 `30af2a1`,
T7 `077d9d7`, T8 `fa5895d`, T9a `b64dbf4`/`100bcd5`/`bd59145`, T9b `ddb2fde`,
docs `6cba87b`/`8d5de8b`/`004dda9`/`f2ee9b3`, plus the final fixes below.

### Fixes found by the final gates

| commit | fix |
|---|---|
| `298cd84` | `fix(web): load theme boot script without inline CSP` — the inline theme bootstrap in `web/index.html` was blocked by `script-src 'self'`, producing a `console.error` on every page (caught by the new route matrix). Moved to same-origin `web/public/theme-boot.js`, kept the pre-paint theme and the strict CSP, rebuilt `internal/webui/dist`. |
| `3ac457e`, `7b36190`, `fb18c6b` | Playwright strict-mode locator fixes (duplicate toast live-region nodes; audit action label also matched a hidden `<option>`). |
| `b070965` | OCR findings: MCP edit no longer pre-fills `headerName=Authorization` (a custom header is preserved unless name **and** value are supplied); `AgentAccessForm` gets `key={agentId}` so switching agents resets stale ACL state. |
| `1451d34` | OCR finding: Lark `availableAgents` now uses one `Agents.List` + one `Access.FilterAllowed` instead of per-bound-agent `Get`/`CanUseAgent` (about 3N → 4 DB round-trips per message; N=50 is 150 → 4). Tests assert one batched call, binding order, and fail-closed on filter errors. |

### Final automated gates

| gate | command | result |
|---|---|---|
| Go format | `gofmt -l` over changed `*.go` | clean |
| Go vet | `go vet ./...` | clean |
| Go race tests | `go test -race -count=1 ./...` | all packages ok (lark 9.8s, agents, auth, chat, mcp, db included) |
| Web lint/typecheck/tests | `make web-check` | lint+typecheck clean; **10 files / 54 tests passed** |
| Web build | `make web` then `make build` | embedded dist rebuilt; `bin/a2a-agent-hub` 44 MB |
| Full Playwright | `cd e2e && E2E_UI=1 pnpm test` | **37 passed (38.6s)**: console 11, hub API 14, dev-agent 5, dev-mcp 5, hub-ui 2 |
| Console route matrix | inside the suite | `/`, `/agents`, `/agents/:id`, `/lark`, `/credentials`, `/audit`, `/observability`, `/settings`, unknown route: no `pageerror`/`console.error` |

The console page matrix and ACL/binding browser assertions are also recorded in
`docs/page-audit.md`.

### OCR review and finding dispositions

Run: `ocr review --from bf570c3 --to HEAD --audience agent` (43 files scanned).
The review produced its findings, then failed only at **session finalization**
because `OCR_HOME=/root/workspace/.ocr-home` is read-only in this sandbox
(`create session writer: open session lock ... read-only file system`). This is
environmental, not a review failure. A rerun with a writable `OCR_HOME` could
not resolve the LLM endpoint because this deployment's provider config
(`custom_providers.llm.api_key_cmd`) is tied to the default OCR home; the
review content below is from the completed scan.

| finding | disposition |
|---|---|
| MCP edit pre-filled `Authorization`, could silently replace a custom header | **fixed** `b070965` + regression test |
| `AgentAccessForm` did not reset when the selected agent changed | **fixed** `b070965` + regression test |
| Lark `availableAgents` N+1 DB lookups per message | **fixed** `1451d34` + batching/fail-closed tests |
| Create with omitted `enabled` + no bindings is stored as an enabled draft | **accepted by design** (approved plan §T5): `enabled` records intent; an unbound app never starts, shows `error`「未绑定 Agent，机器人不会启动」, and the console disables 启用. No routing or security impact. |
| Clearing all bindings while enabled returns 200 plus an `error` status | **accepted by design** (approved plan §T5): clearing bindings is a valid configuration edit; the bot stops (`ErrNoBoundAgent` on restart) and routes nothing. Explicit `enabled:true` and `/enable` still return 400. |

No unresolved OCR Error/Warning remains after the fixes above; the two accepted
items are intentional product semantics and are covered by tests.

### Residual gaps (manual / out of scope)

- Real Lark long-connection behaviour needs a human check before release: DM
  `/agents`, switch with `/agent`, and confirm a denied member receives the
  no-access reply. Logic is covered by `internal/lark` tests.
- Docker image build was not rerun in this session; `make build` produced the
  binary and the embedded web assets.
- **Deploy note:** the existing online Lark app is likely unbound. Bind it
  before rolling out this binary (`PATCH /api/lark/apps/{id}` with
  `{"default_agent_id":"ag_..."}` on the old API, or immediately in the new
  UI), otherwise the bot will not start until rebound.

## User identity and name resolution (2026-12-10)

Change set: T13 `44c0383` (union_id-keyed users, display names, observability
names), T14a `847998b` (union/user ids on inbound events plus the contact
`UserProfile` API), T15 `2689402` (console prefers names and union ids).
T14b (bot profile-name resolution in `internal/lark/handler.go`) was still in
flight when this section was written; add its package tests and the full E2E
gate once it lands.

| gate | command | result |
|---|---|---|
| Go tests (T13) | `go test -count=1 ./internal/db ./internal/auth ./internal/usage ./internal/agents` | all ok (0.15s / 0.37s / 0.05s / 0.38s) |
| Go tests (T14a) | `go test -count=1 ./internal/lark` | ok (0.54s) |
| Go race tests | `go test -race -count=1 ./internal/db ./internal/auth ./internal/usage ./internal/lark` | all ok (3.9s / 7.7s / 1.9s / 10.4s) |
| Web (T15) | `make web-check` | lint + typecheck clean; 12 files / 60 tests passed |
| Final E2E | `make web` + `cd e2e && E2E_UI=1 pnpm test` | **37 passed (35.4s)** — hub API 14 (incl. identity/name assertions), console 11, dev-agent 5, dev-mcp 5, hub-ui 2 |

Behaviour covered by this change set:

- Migration `0003`: adds `users.lark_user_id`; empty union ids become NULL;
  duplicate non-empty union ids keep the earliest row (`MIN(id)`) and detach
  the rest; `CREATE UNIQUE INDEX idx_users_lark_union`. The db test rebuilds a
  pre-0003 database (0001+0002 applied, duplicate/empty union rows) and asserts
  the clean-up, the unique-index behaviour (duplicates rejected, many NULLs
  allowed) and that a second `Migrate` is a no-op.
- Union-first `db.UpsertUser`: a union hit refreshes only the profile (the
  stored open_id is kept because open_id is per-app), an open_id hit completes
  the union/user ids of a legacy row, an empty union id is stored as NULL,
  role/source/status are never overwritten, empty profile values never clear
  stored data, and a unique conflict retries the resolution once.
  `GetUserByUnionID` and `lark_user_id` on every user read complete the layer.
- OAuth stores `user_id` from `authen/v1/user_info`; bot upserts take
  `(openID, unionID, userID, name)`. The display-name fallback is
  `union_id > user_id > open_id` and is tested for a named bot, union-only,
  user-id-only and open-id-only identities. A second OAuth login from another
  app's open_id with the same union id reuses the same `users.id` (one row, the
  stored open_id unchanged).
- `/api/me` exposes `union_id` and `user_id`; `GET /api/users?q=` matches
  union_id/lark_user_id in addition to name/email/open_id; `UserBrief` carries
  `union_id` and `lark_user_id` while `open_id` stays display-only.
- `/api/usage/events` items carry `user_name`/`agent_name` resolved in one
  batch query per dimension; rows whose account/agent no longer exists stay
  empty and are labelled by id in the console.

Update (T17): T14b landed as `0997830` (contact-directory name resolution;
`/whoami` now shows name, Union ID and User ID) after the package gates above
were recorded. The hub E2E (`e2e/tests/hub.spec.ts`, still **14 cases**) now
asserts that `/api/me` exposes `union_id`/`user_id`, that `GET /api/users`
items and the `allow[]` briefs of `GET /api/agents/{id}/access` carry
`union_id`/`lark_user_id`, and that `/api/usage/events` returns a
`usage_event` with `user_name=E2E Admin` and a resolved `agent_name`; the suite
passed 14/14 on the T14b backend.

Known gaps / pending:

- The tenant contact permission can only be verified against a live Lark app:
  DM the bot as a fresh user and confirm `/whoami` shows the resolved name and
  Union ID/User ID.
- The full gates for this change set are recorded below.

Update (T18 final gate, 2026-12-10): T14b `0997830`, T15 `2689402`,
T16 `acede71`, T17 `74d70f4` all landed. Full `go test -race ./...` is green
(all packages, lark 10.8s), `make web-check` is 12 files / **60 tests**, and
`E2E_UI=1 pnpm test` is **37 passed (35.4s)** on the T14b backend with the new
identity assertions (14 hub cases). `make web` rebuilt the embedded bundle and
`make build` produced the final binary. OCR findings for this change set were
triaged separately; any accepted items are documented in the T10 OCR closure
section (the environment's read-only `OCR_HOME` still prevents session
finalization, while the review content is produced normally).


### OCR identity review and fixes

OCR reviewed `44c0383..HEAD` (3 files, ~1.5M tokens) and produced four findings
before its session writer hit the same read-only `OCR_HOME` limitation. All
were triaged; three required code changes and the fourth was resolved by the
filter change:

| finding | disposition |
|---|---|
| The resolved contact name was reset on the next message: `UpsertBotUser` passed the identity fallback as a non-empty name, so the empty-name upsert overwrote `张三` with `un_...` and the once-per-process cache prevented re-resolution. | **fixed** `bf3a624`: `UpsertBotUser` passes the name as given; `db.insertUser` applies the identity fallback only on insert while `refreshUserProfile` keeps the non-empty-only overwrite rule. Tests cover insert fallback, preservation across two empty upserts, and later non-empty updates. |
| `ShouldHandle` accepted `user_id`-only senders, but auth/db provisioning requires open_id or union_id, so those messages got “无法识别你的账号”. | **fixed** `a2ee62b`: filter requires open_id or union_id; `user_id` is still parsed and stored, but is not a processing identity. Test flips user-only to filtered and keeps union-only/open-only accepted. |
| `profileTried` was global per process, so one app missing the contact scope suppressed resolution through every other app; a failed name write also poisoned the identity permanently. | **fixed** `a2ee62b`: key is `appRecordID + "|" + identity`; the marker is deleted when the name write fails so the next message retries, while resolver failures stay cached to avoid API hammering. Tests cover per-app resolution and retry-after-write-failure. |
| `Resolve` never queried `SenderUserID` although the filter accepted it. | **resolved by the filter change**: user_id-only events are no longer processed; the field remains stored for display/diagnostics. |

The full gates were rerun after these fixes: `go test -race ./...` all green,
`make web-check` 12 files / 60 tests, `make web` + `make build` (46 MB), and
`E2E_UI=1 pnpm test` **37 passed (35.4s)**. The real-Lark manual checks remain
as listed above.

## PostgreSQL + TimescaleDB (2026-12-10)

Change set: T20 `0bf466c` (placeholder driver, PG migrations, test harness),
T21 `d60680f` (dialect port, full Go suite on PostgreSQL), T23 (this change):
CI service + E2E on PostgreSQL + deployment docs.

### Local gates on PostgreSQL

DSN injected as `TEST_DATABASE_URL="$(genc dec …)"` (never printed):

| gate | command | result |
|---|---|---|
| Go race tests | `go test -race ./...` | all 16 test packages ok (agents 36.3s, lark 43.6s, auth 33.7s, chat 32.1s, db 19.0s, mcp 17.4s, credentials 10.4s, audit 6.7s, usage 6.7s, wiring 3.4s) |
| PostgreSQL integration | `go test -run 'TestPlaceholder|TestMigrate' ./internal/db` | ok; asserts `schema_migrations`, 16 tables, hypertables `audit_logs`/`usage_events`/`tool_calls`, composite PKs, partial unique index and `?` placeholders against the real server |
| E2E | `cd e2e && E2E_UI=1 E2E_DATABASE_URL="$(genc dec …)" pnpm test` | **37 passed** (45.0s) on the `a2a_hub_e2e` database |
| E2E DB reset helper | `DATABASE_URL="$(genc dec …)" go run ./cmd/dbadmin -reset -require-timescaledb` | `timescaledb 2.11.1`, `reset schema "public"` |

Server facts: PostgreSQL 14.17, TimescaleDB 2.11.1; schema applied from
`migrations/postgres/0001_init.sql` with BIGINT millisecond timestamps and
one-day hypertable chunks. The E2E harness resets the dedicated
`a2a_hub_e2e` schema through `cmd/dbadmin` before the hub starts
(`E2E_DB_RESET=1`), so every run migrates from scratch; the TimescaleDB
extension is preserved because only tables are dropped.

### CI assumptions (`.github/workflows/ci.yml`)

- The `go` job starts a `timescale/timescaledb:latest-pg14` service container
  (`a2a_hub` / `a2a_hub` / `a2a_hub_test`, port 15432) and exports
  `TEST_DATABASE_URL=postgres://a2a_hub:a2a_hub@localhost:15432/a2a_hub_test?sslmode=disable`
  (disposable test credentials only).
- An `init timescaledb extension` step installs `postgresql-client` when
  `psql` is absent, waits for the service and runs
  `CREATE EXTENSION IF NOT EXISTS timescaledb;` before `go test -race ./...`.
- CI still has no E2E job; the Playwright suite is run locally (or by the
  release gate) against `a2a_hub_e2e`.

### Data migration tool and production cutover (2026-12-10)

T22 `8fed3b4` added `cmd/migrate-sqlite-to-pg`. The staging rehearsal copied
the production snapshot into `a2a_hub_stage` with **93 rows** across 16 tables
(users 1, agents 1, lark_apps 1, conversations 6, messages 18, turns 9,
sessions 2, oauth_states 1, lark_events 14, tool_calls 5, usage_events 9,
audit_logs 26); a second run without `-truncate` was refused and a
`-truncate` rerun matched the counts. The PostgreSQL schema had the three
Timescale hypertables.

Production cutover executed after the interim SQLite deployment:

1. Tagged the running SQLite image `a2a-agent-hub:sqlite-identity` and backed
   up the production SQLite database (`.data/backup-20261210-215347/a2a.db`).
2. Stopped the hub, took a consistent snapshot
   (`.data/legacy/a2a-cutover.db`) and ran
   `cmd/migrate-sqlite-to-pg -sqlite … -postgres "$(genc dec …)"` into the empty
   `a2a_hub` database: **93 rows verified**, all 16 tables.
3. Rendered `.deploy/env` with `DATABASE_URL` (no `DB_PATH`) via
   `scripts/render-env.sh`, tagged the PG image (`pg-candidate`, built from
   `8ffb54c`, server code incl. T20/T21/T23) as `a2a-agent-hub:local`, and
   recreated the container.
4. Verified `/healthz` and `/readyz` 200, the public console root 200, Lark
   long connection `active` (the app was bound to `sre-signoz` during the
   interim release), and PostgreSQL data: users 1, agents 1, lark_apps 1,
   conversations 6, messages 18, turns 9, audit_logs 26, usage_events 9,
   tool_calls 5; hypertables `audit_logs`, `usage_events`, `tool_calls`.
   A fresh `GET /api/auth/lark/start?return_to=/` then wrote a new
   `auth.login.start` audit row and `oauth_states` row, proving runtime writes
   land in PostgreSQL rather than the migrated snapshot.
5. Backups before/after: SQLite snapshot, `.deploy/env.bak-pre-pg`,
   `.deploy/env` (PG), `a2a-agent-hub:sqlite-identity`, and
   `pg_dump` at `.data/pg-backups/a2a_hub-after-cutover.sql`. Rollback:
   stop the container, restore `env.bak-pre-pg`, tag/run
   `sqlite-identity`, restart; writes made after cutover are PG-only and would
   be lost, so restore the SQLite snapshot if that matters.

Known remaining gaps:

- OCR was attempted on the PostgreSQL change set (`--from 00b1518`) but the
  tool stalled on the large diff with `git grep` regex errors and a missing
  file-in-revision error; it was stopped after 12 minutes rather than treated
  as a review result. The PG diff is covered by the full `go test -race ./...`
  suite (16 packages on PostgreSQL), the migration-tool integration tests and
  the PostgreSQL-backed Playwright suite; the previous OCR closures remain in
  this document.
- Real Lark tenant checks (DM `/agents`, `/agent`, denied-member reply and
  first-message name resolution) still need a human; the bot is connected and
  the logic is covered by `internal/lark` tests.
- `E2E_DATABASE_URL` is mandatory for Playwright runs (`E2E=0` disables the
  suite); the local E2E DB was prepared with the TimescaleDB extension.
- CI has the Timescale service and runs Go tests, but still has no E2E job.

## User groups, default groups and user management (2026-12-10)

Feature range `fb5f91a..HEAD` (18 commits). Plan:
`docs/superpowers/plans/2026-12-10-user-groups-and-default-groups.md`; contract:
`docs/api-contract.md` sections *Users (admin)* and *User groups (admin)*.

### Schema

- SQLite `migrations/0004_user_groups.sql` and PostgreSQL
  `migrations/postgres/0002_user_groups.sql`: `user_groups` (with `is_default`),
  `user_group_members`, `agent_group_access_entries`. Applied exactly once on
  both backends (`TestMigration0004GroupSchema` over the PG catalogs,
  `TestMigration0004GroupSchemaSQLite` for version 4 + NOCASE behaviour,
  `TestMigration0003UserIdentity`-style upgrade path untouched).
- `cmd/migrate-sqlite-to-pg` copies the three tables, records 0 rows for the
  legacy snapshot that predates them, and now refuses a source without the
  `users` table (`TestMigrationToolCopiesGroupTables`,
  `TestMigrationToolRejectsSourceWithoutUsers`).

### Automated gates

| gate | command | result |
|---|---|---|
| Go format | `gofmt -l` over tracked `*.go` | clean |
| Go vet | `go vet ./...` | clean |
| Go tests | `TEST_DATABASE_URL="$(genc dec - < .deploy/pg_test_dsn.genc)" go test -race ./...` | every package ok (`internal/agents` 49 s, `internal/db` 53 s, `internal/lark` 56 s, `internal/groups` 12 s) |
| Web lint | `pnpm -C web lint` | clean |
| Web typecheck | `pnpm -C web typecheck` | clean |
| Web tests | `pnpm -C web test` | 15 files / 79 tests pass |
| Web build | `make web` | ok (chunk-size warning only) |
| Playwright | `E2E_DATABASE_URL=… E2E_UI=1 pnpm test` (in `e2e/`) | 40 passed (hub API 16, console UI 12, fixtures 12) |

### Behaviour pinned by tests

- ACL: `TestCanUseAgentWithGroups` (open + deny group, restricted + allow group,
  direct deny beats group allow, group deny beats direct allow, admin in deny
  group, disabled user in allow group, empty allow group), `TestFilterAllowedWithGroups`,
  `TestSetAccessWithGroups` (round-trip, unknown group, same-group conflict,
  >500 groups, audit detail, reset clears), `TestListAgentAccessEffects*`,
  `TestReplaceAgentAccessWithGroups` (single transaction, duplicate collapse,
  invalid/unknown group rollback), `TestGroupListCounts`, e2e
  `user groups drive the agent ACL and receive new users`.
- Default groups: `TestNewUsersJoinDefaultGroups` (OAuth / bot / dev creation,
  removal is final, every default joined), `TestNewUsersJoinNoGroupWithoutDefaults`,
  `TestUpsertUserReportsCreated`, `TestJoinDefaultGroups` (PG) and
  `TestJoinDefaultGroupsSQLite`, `TestUpdateUserGroupPreservesAutomaticMembership`
  (diff rewrite keeps the NULL marker, new rows record the actor).
- User management: `TestUpdateUserRole`, `TestUpdateUserValidation`,
  `TestUpdateUserRejectsSelfDemotionAndDisable`, `TestUpdateUserKeepsLastActiveAdmin`,
  `TestUpdateUserDisableRevokesSessions`, `TestUpdateUserHandler`,
  `TestSetUserRoleStatusOnlyWritesGivenColumns`, plus e2e role/status + audit.
- Group management: `TestCreateGroupValidation`, `TestUpdateGroupReplacesMembersOnlyWhenGiven`,
  `TestGroupNameUniquenessAcrossDialects` (Unicode case variant 409),
  `TestGroupViewAlwaysCarriesMembersArray`, `TestDeleteGroupReturnsAgentsAffectedAndAudits`,
  `TestGroupHandlersAuthz` (401/403/CRUD), `TestGroupListCounts`.
- Cascades: `TestAgentGroupAccessCascades`, `TestDeleteUserGroupCascades`, and the
  extended `TestAgentAccessCascades` user-delete case (memberships removed, group
  entry survives with `created_by` NULL).

### Independent reviews and closures

**OCR** (`/usr/local/bin/ocr review --from fb5f91a`): 6 findings, all closed —
`displayName`/`identityHint` extracted to `web/src/lib/user.ts`; group member and
ACL subject validation now uses `MissingUserIDs`/`MissingGroupIDs`
(id-only, bounded by the request instead of a full directory scan); the users
page got a keyword search plus a truncation notice; the migration tool refuses a
source without `users`; `SetUserRoleStatus` writes only the requested column; the
group picker shows loading / no-match states. The OCR session could not be
persisted (`/root/workspace/.ocr-home` is read-only in this sandbox) — the
findings are quoted from the run output; the launcher's 4 GB cap held and the run
finished in 6 m 27 s.

**Reviewer subagent** (read-only, `fb5f91a..e376b45`): verdict *Ready with
fixes* — 0 Critical, 2 Important, 10 Minor, all addressed:

| id | finding | closure |
|---|---|---|
| I1 | Editing a >500-member group 400s because every save resends `member_ids` | dialog omits `member_ids` unless the set changed (`GroupsPage.test` rename case) |
| I2 | User-delete cascade (memberships) untested | extended `TestAgentAccessCascades` |
| M1 | Auto-membership `created_by` marker lost on rewrite | membership update is a diff (`replaceGroupMembers`) |
| M2 | `group.update` audit wrote `member_ids: null` | audit records the stored member ids |
| M3 | empty `members` omitted instead of `[]` | `members` always an array; test asserts the JSON |
| M4 | NOCASE vs `lower()` uniqueness divergence | Go `strings.EqualFold` pre-check + test |
| M5 | rename-to-duplicate 409 untested | `TestGroupNameUniquenessAcrossDialects` |
| M6 | e2e "promote" was a no-op for dev admins | demote → promote + `user.role.update` audit assertions |
| M7 | last-admin race documented but not in the contract | documented in `## Users (admin)` |
| M8 | page-audit counts stale | panel row 6 → 10 cases |
| M9 | verification log not extended | this section |
| M10 | `make fmt` still walked the e2e module cache | same exclusions as `lint` |

The reviewer also observed a transient uncompilable working tree mid-refactor
(`validateAccessGroups` removed while the call site remained); that was
uncommitted work in progress — the function was reinstated on the targeted
`MissingGroupIDs` lookup (overlap check preserved) and the full suite re-ran
green before these commits.

### Known windows / rollback

- Last-admin protection reads and writes in one transaction; two admins demoting
  each other at the same instant can still both pass (documented in the contract).
- A failed default-group join is logged and never blocks a login.
- Rollback to a pre-feature binary: group deny entries disappear (deny→allow) and
  restricted group allow lists disappear (allow→admins only); set affected agents
  to `open` and clear group entries first. Old binaries also stop auto-joining
  default groups, so new users arrive unauthorized until an admin adds them.
- Real Feishu tenant checks (a fresh OAuth/bot user landing in the default group)
  still need a human; the dev-login e2e and the Go service tests cover the code
  paths.

### Deployment (2026-12-11)

Rolled the feature out to the production hub on `192.168.188.101:8788`
(reverse-proxied by `.11` nginx at `https://a2a.majorc.eu.org`).

| step | evidence |
|---|---|
| Pre-upgrade backup | `pg_dump -U postgres -Fc` of `a2a_hub` → `.data/pg-backups/a2a_hub-pre-groups-20261211-105117.dump` (111 KB, PGDMP, 75 restorable objects; 0600) |
| Rollback image | previous binary tagged `a2a-agent-hub:pre-groups` (`7f54164b5402`) |
| Build + rollout | `VERSION=6de8483 bash deploy/local/run.sh` → image `a2a-agent-hub:local` rebuilt (web bundle + Go binary), container recreated |
| Container | `Up (healthy)`, `192.168.188.101:8788->8788/tcp`, version `6de8483` |
| Health | `/healthz` 200, `/readyz` 200 (direct and through nginx) |
| Migration | `schema_migrations` now `1|0001_init.sql`, `2|0002_user_groups.sql`; `user_groups`, `user_group_members`, `agent_group_access_entries` present; `user_groups` has 0 rows |
| Data intact | `users=1 agents=1 audit=32 conversations=7` — identical to the pre-upgrade snapshot |
| New API | `GET /api/groups` → 401, `PATCH /api/users/{id}` with a valid CSRF double-submit but no session → 401 (routes registered behind `RequireAdmin`) |
| Console | `/groups` and `/users` serve the SPA (200); the deployed chunks contain the new UI (`GroupsPage` → 新用户默认加入, `UsersPage` → 设为管理员/搜索用户, `AgentDetailPage` → 组白名单) |
| Lark bot | `lark_apps.status = active` (WS long connection), `lark bot starting` in the logs, no errors |
| Logs | startup + request logs clean (no panics/errors) |

Authenticated smoke (create the first group, mark it default, assign it to an
agent) needs a browser Lark OAuth login because production runs with
`AUTH_DEV_LOGIN=0`; every server path behind it is covered by the gates above
and the E2E suite.

## Kagent sources + .102 cutover (2026-12-13)

Commit `370b592` adds the Kagent source feature and the `.102` deployment assets.
The `.101` docker console was retired and its `.103` database was migrated into
the new `.102` TimescaleDB.

### Gates

| gate | command | result |
|---|---|---|
| Go tests | `TEST_DATABASE_URL="$(genc dec - < .deploy/pg_test_dsn.genc)" go test -race ./...` | every package ok (`internal/kagent` 12.4s, `internal/agents` 50.2s, `internal/lark` 58.4s) |
| Go lint | `make lint` | pass (gofmt + vet) |
| Web lint/typecheck/tests | `cd web && pnpm lint && pnpm typecheck && pnpm test` | lint 0/0, `tsc -b` clean, **87 passed / 16 files** |
| Web build | `make web` | Vite build ok (KagentPage chunk served) |
| E2E | `cd e2e && E2E_UI=1 E2E_DATABASE_URL="$(genc dec - < .deploy/pg_e2e_dsn.genc)" pnpm test` | **40 passed (54.9s)**, including `/kagent` in the console route matrix; a later rerun flaked once on the chat test, which passed in isolation and on the full rerun (**40 passed, 39.5s**) |

### `.102` kagent prerequisites (environment-only)

- PostgreSQL grant fix (`kagent_readwrite` tables/sequences) → controller
  `Running 1/1` instead of CrashLoopBackOff.
- Substrate authorization bootstrap owner
  (`spiffe://cluster.local/ns/kagent/sa/kagent-controller`) added to the
  `ate-api-server` args → AgentTemplate reconcile succeeds.
- Test `Harness`/`AgentTemplate`/`Agent` (`test-echo`, `test-echo-2`) applied and
  `Ready=True`; the model uses the in-cluster agentgateway `deepseek-flash`
  virtual model.
- Scripts: `deploy/k8s-test/kagent/00-fix-substrate-authz.sh`,
  `01-fix-db-grants.sh`.

### Migration (`.103` → `.102`)

| step | evidence |
|---|---|
| Source | PostgreSQL 14.17, TimescaleDB **2.11.1**, 13 MB; `schema_migrations` 1,2 |
| Dump | `ssh .103 'docker exec dev-pgdb pg_dump -U postgres -d a2a_hub -Fc'` → 146,560-byte dump (no permission errors; the app user cannot read TimescaleDB internal tables) |
| Target | `.102` TimescaleDB on `timescale/timescaledb:latest-pg14` (2.11.1), DB created from `template0`, `CREATE EXTENSION timescaledb VERSION '2.11.1'`, then `timescaledb_pre_restore()` → `pg_restore --no-owner --no-privileges` → `timescaledb_post_restore()` |
| Data | users=1, agents=3, lark_apps=1, conversations=8, messages=22, audit_logs=40, usage_events=11, tool_calls=7 — identical to the source |
| Structure | `timescaledb_information.hypertables` = `audit_logs`, `usage_events`, `tool_calls`; `schema_migrations` 1,2 before the hub start, 1,2,3 after |

### Kagent source on `.102`

| step | evidence |
|---|---|
| Source bootstrap | `KAGENT_SOURCE_*` created `kagent .102` (`status=ok`, `agent_count=2`) |
| First sync | log `kagent source synced … scanned=2 created=2 adopted=0 updated=0 missing=0` |
| Agent rows | `test-echo` / `test-echo-2`: `source_ref=kagent/kagent/...`, `source_state=active`, `auth_type=none`, URL `http://kagent-controller.kagent.svc.cluster.local:8083/agents/kagent/...` |
| Interface pinning | stored `card_json` JSON-RPC URL is the controller URL; the GRPC entry retains the public gateway URL (display only) |
| Periodic sync | `last_synced_at` advanced by the 120s scheduler; no-change runs are silent and idempotent |
| Direct card | hub pod `wget` of the controller card returns 200; agentgateway `Host: a2a.majorc.eu.org` → `/healthz` 200, `/readyz` 200 |

### Cutover

| step | evidence |
|---|---|
| Image | initial cutover `a2a-agent-hub:test-20261213-1425`, review-fixed `test-20261213-1529`, default-access-mode `test-20261213-2212`; `/api/auth/config` reports `test-20261213-2212` |
| Hub | `.102` Deployment 1/1; migrations 1,2,3; `/healthz` + `/readyz` 200 |
| Domain | `.11` vhost upstream changed to `192.168.188.102:32509` (backup `a2a.majorc.eu.org.conf.bak-20261213-065104`, `nginx -t` ok); `https://a2a.majorc.eu.org/healthz` 200; OAuth start 302 to Feishu with the existing app and callback |
| UI | deployed main bundle resolves `KagentPage-DeTbVV4i.js` (200); `/api/kagent/sources` 401 without a session |
| Lark | app binding rewritten to the two test agents (default `test-echo`); `.101` container removed; `.102` bot `lark_apps.status=active`, log `lark bot starting` (WS) |
| Legacy agents | `sre-signoz`/`penpot`/`sre-dev-agent` set to `offline` with a deprecation detail; rows/conversations/audit retained (not deleted) |
| `.101` | container removed; image `a2a-agent-hub:local`, `.data` volume and `.103` source DB retained for rollback |
| `.103` | source DB untouched: users=1, agents=3, conversations=8 |

### Pending human acceptance

The real chat path was exercised end-to-end through the hub's MCP endpoint: a
temporary PAT (inserted, used, then deleted) called `send_message` on
`test-echo`; the reply was
`我是 test-echo，来自 kagent 测试环境的测试 Agent。` with
`state=completed`, a real `task_id`/`context_id`/`conversation_id`, and
`trace_id=49852baa44fb75deb5ca0b8d759e9d37`. This proves the pinned controller
endpoint, the kagent runtime and the in-cluster model path. A temporary PAT
leaves `mcp.authenticate.success` + `mcp.tool.call` audit rows; the token row
was removed.

The browser Lark OAuth login itself still needs the human's Feishu session; the
login start redirect and callback registration were verified, and the existing
user row/session table is in the migrated database.

### OCR review (commit 370b592)

`/usr/local/bin/ocr review --from b6aa48e --to HEAD --audience agent --format json`
completed: **32 findings across 47 files** (7m37s, 17.0M tokens). All were
addressed or closed:

| area | findings | closure |
|---|---|---|
| Agent source badges / detail | duplicate wording, nested ternary, member link to an admin page | shared `agentSourceBadge()` + flat badge; the `/kagent` link renders only for admins |
| Dialog | no client validation, hardcoded controller fallback, success toast on a failed sync | `kagentSourceFormSchema` + field errors; preview derives from `config.default_controller_url`; toast uses `source.status`/`sync.errors`/`sync.warnings` |
| Kagent service | manual sync unbounded and status writes on a cancelled ctx; whole-row status writes revert admin PATCH; namespace edit orphans linked rows; `Get` loads every agent; source-level sync failure hidden from the result; 404 wrapped as 502 | `SyncNow` uses `syncTimeout`; status writes use `UpdateAgentSourceSyncState` on a detached 5s ctx; namespace change is rejected when agents are linked; `ListBySource`; the error is appended to `sync.errors`; app errors pass through |
| Sync correctness | card-error count conflated with DB errors; byte truncation splits runes; URL-suffix adoption can cross clusters or adopt a public ingress | dedicated `cardErrors`; rune-safe truncation; suffix adoption requires the same host or a `.svc` service URL |
| Agents backend | `updateSourceLink` never persisted a filled description (audit churn); case-sensitive `UNIQUE` | description added to the statement; `db.IsUniqueViolation` |
| A2A | v0.3 cards were not pinned | `PinJSONRPCInterfaces` handles the v0.3 `url` + `additionalInterfaces` shape (test added) |
| Lark | `ErrBotDisabled` mapped in a dead branch, so Enable/Restart returned 500 | mapping moved into `controlBot` → 400 |
| Deploy scripts | over-broad grants; secrets script rotates the PG password and does not validate the key; substrate patcher assumed `containers[0]` and one flag form; A2A prefix rewrite double slash; moving PG tag; 30s grace vs 300s turn | DML-only grants + `ON_ERROR_STOP`; secrets reuse existing values and validate a 32-byte key; patcher handles both flag forms and verifies; `/a2a/` match; pinned `2.11.1-pg14`; `terminationGracePeriodSeconds: 330` |

The fixes were re-tested: `go test -race ./...` (all packages ok), `make lint`,
`pnpm lint/typecheck/test` (87 passed) and the 40-case E2E suite. The fixed
image (`test-20261213-1529`) is live on `.102`; the Deployment runs with
`terminationGracePeriodSeconds: 330`, the bot is `active`, and the source
continues to sync the two test Agents.

## Kagent default access mode (2026-12-13)

Commit `0b97919` adds `agent_sources.default_access_mode` (migrations
`postgres/0004` and SQLite `0006`): `restricted` (default) or `open`. It is
applied only when a sync **creates** an agent; adopted/existing agents keep
their manual `access_mode`/ACL, so a re-sync or a default change never overwrites
an admin's policy.

| check | evidence |
|---|---|
| Migrations | `.102` `schema_migrations` = 1,2,3,4 (`0004_agent_source_access_mode.sql`) |
| Source | `agent_sources.default_access_mode = restricted` for `kagent .102` |
| Existing agents | the two test agents created before the setting remain `open`; a new source-created agent gets `restricted` (covered by `TestImportUsesRequestedAccessMode` and the sync test assertion) |
| API/UI | source DTO carries `default_access_mode`; the dialog has “新 Agent 默认权限（受限/开放）” and the page shows “默认受限” |
| Gates | `go test -race ./...` all packages ok; `make lint`; `pnpm lint/typecheck/test` 87 passed; E2E **40 passed (50.5s)** |
| Live image | `a2a-agent-hub:test-20261213-2212`, `/api/auth/config` reports it; bot `active` |

## Kagent 用量上报 (2026-12-13)

`internal/a2a` reads kagent's camelCase token usage: the task-lifetime
`https://kagent.dev/extensions/usage/v1` payload and the per-response
`kagent.dev/a2a/usage` key. Reasoning tokens are folded into `output_tokens`
(kagent defines `outputTokens` as excluding reasoning and `totalTokens` as
including it); the hub still never estimates. The A2A client activates the
extension when the agent card advertises it.

Because the extension is task-lifetime, `chat.persist` subtracts the usage
already recorded for the same agent+task before writing the assistant message,
the live usage frame, `usage_events` and the OTLP attributes. A failed prior
lookup degrades that turn to unknown instead of poisoning the next delta; the
lookup's dependence on `turns` row retention is documented in the code.

| check | evidence |
|---|---|
| Unit/stream tests | `TestExtractUsage` (16 cases incl. kagent formats, precedence and zero/unparseable fallbacks), `TestSendTurnReadsKagentUsageExtension`, `TestSendTurnActivatesKagentUsageExtension`, `TestSendTurnSkipsUnadvertisedUsageExtension`, `TestAccumulatorReadsKagentUsageFromTaskMetadata`, `TestCumulativeUsageSinkSuppressesTaskLifetimeReports`, `TestPersistNormalizesCumulativeTaskUsage`, `TestNormalizeCumulativeUsageDegradesOnLookupError`, `TestSubtractTokens` |
| Schema | `migrations/0007_usage_task_indexes.sql` and `migrations/postgres/0005_usage_task_indexes.sql` add `turns(task_id)` / `usage_events(turn_id)`; the PostgreSQL file sets `lock_timeout`/`statement_timeout` and documents out-of-band `CONCURRENTLY` |
| Go gates | `make lint`; `go test -race -count=1 ./...` all packages ok |
| Frontend gate | `make web-check` — lint/typecheck clean, Vitest 16 files / 87 tests passed (no web change) |
| Independent review | subagent found 1 Important (cumulative double count) and 4 Minor (per-response fallback, cross-carrier precedence, zero payload, test gaps); all closed or documented |
| OCR | full feature `--from 6e06304^ --to HEAD` (session `7ed0dbd3`) 9 files / 4 findings, all closed in `2a8b188`; hardening `--commit 2a8b188` (session `23d7c570`) 5 files / 1 comment, fixed in `8bbcdf8`; both exit 0 |
| Live effect | `.102` deployed as `test-20261213-2348` with a live reported turn; production still pending (existing turns stay `unknown`) |

### .102 部署与真机验证 (2026-12-13)

Image `a2a-agent-hub:test-20261213-2348` was built from the commits above,
imported into `.102` containerd and rolled out (the deployment manifest carries
the same tag). The rollout is `1/1`, `/healthz` and `/readyz` return 200, and
`/api/auth/config` reports the new version. PostgreSQL applied
`0005_usage_task_indexes.sql`: `schema_migrations` is 1–5 and both
`idx_turns_task` / `idx_usage_turn` exist.

A live kagent turn through a temporary PAT (`send_message` to `test-echo`)
proved the real runtime path:

| check | evidence |
|---|---|
| MCP response | `usage: {input_tokens:1633, output_tokens:53, total_tokens:1686, source:"reported"}` |
| usage_events | `reported\|1633\|53\|1686` for the new turn (one reported row; the 13 earlier rows stay `unknown`) |
| message | `messages.usage_json` is the same `reported` payload, so the chat page shows `1686 tokens` |
| cleanup | the temporary PAT row was deleted and its local token file removed |
| rollback | `a2a-agent-hub:test-20261213-2212` remains in containerd; the migration only adds indexes |

### 生产 `.49` 发布 (2026-12-13)

`10.82.64.172:5000/ops/a2a-agent-hub:93f4893` was built from the same tree,
pushed to the registry, and rolled out through
`/root/agent-for-dev/agent-deploy/a2a-agent-hub` (the deployment and seed-job
manifests now carry that tag; `90-verify-a2a-hub.sh` expects it too).

| check | evidence |
|---|---|
| Rollout | `1/1`, 0 restarts; `/api/auth/config` reports `93f4893` |
| Migrations | production PG went from 0001–0002 to 0001–0005; `idx_turns_task` / `idx_usage_turn` exist |
| Verify script | `90-verify-a2a-hub.sh` **PASS=26 FAIL=0** (workloads, HTTP, Timescale, 10 agents, Lark app, netpol, secrets) |
| Agent cards | all 10 production agents advertise `https://kagent.dev/extensions/usage/v1` |
| Live chat | production has 0 users/turns yet; the first Feishu OAuth login creates the admin, then a kagent turn reports usage |
| Backup | `.data/pg-backups/a2a_hub-prod-pre-usage-20261213-235736.dump` |
| Rollback | previous image `b6aa48e` is still in the registry; schema additions are additive (0003–0005 only add tables/columns/indexes) |

### 生产飞书登录 `token_exchange_failed` 修复 (2026-12-14)

`http://10.82.57.49:30094` 的飞书登录报 `token_exchange_failed`。第一次把
`internal/auth` 客户端的 10s 超时提到 30s（`965b145`），但复测仍在 30s
超时。用真实应用凭据探针确认：`accounts.feishu.cn/oauth/v3/token` 对真实
应用连续 >25s 无响应，而同样表单发到
`open.feishu.cn/open-apis/authen/v2/oauth/token` 约 **0.1–0.2s** 就返回
`invalid_grant`。因此把 `LarkTokenURL` 切到 v2 端点（`1cd4f02`），保留原有
表单请求和响应解析。

| check | evidence |
|---|---|
| 发布 | `10.82.64.172:5000/ops/a2a-agent-hub:1cd4f02`；`/api/auth/config` 返回 `1cd4f02` |
| 验收 | `90-verify-a2a-hub.sh` **PASS=26 FAIL=0**；pod ready、0 重启 |
| 端点对比 | v3 `accounts.feishu.cn` >25s 超时；v2 `open.feishu.cn/open-apis/authen/v2/oauth/token` ~0.2s |
| 复测 | 需用新的一次性 code 重新点飞书登录（旧回调的 state/code 已失效） |

## 控制台 Agents 与 Kagent 关联并存 (2026-12-14)

控制台保留完整的 Agents 页面（列表、详情、新增/编辑/删除），同时 `/kagent`
关联提供 kagent 目录入口；两条路径并存。生产 `.49` 的 Agent 目录由 kagent
关联发现，10 个历史 Agent 被接管，新发现的 `sre-dev-agent` 默认 restricted。

| check | evidence |
|---|---|
| UI | `/agents` 列表/详情/增删改已恢复；Vitest **87 passed**，`pnpm lint`/`typecheck` 干净；Playwright **40 passed**（路由矩阵含 `/agents`、`/agents/:id`、`/kagent`） |
| 生产 RBAC | `31-rbac.yaml`（SA/Role/RoleBinding）+ `70-kagent-controller-access.yaml`（additive NetPol 放行 hub → controller 8083） |
| 生产来源 | `KAGENT_SOURCE_*` 启动引导；`agent_sources=1`，首次同步 `scanned=11 created=1 adopted=10` |
| Agent 状态 | 11 个 Agent 全部 `auth_type=none`、URL 指向 `kagent-controller...:8083`、`source_id` 已关联；新 `sre-dev-agent` 默认 `restricted` |
| 飞书 | 11 个 Agent 已绑定（含 `sre-dev-agent`），默认 `sre-investigator`；seed Job 标记为历史引导，不再重跑 |
| 真机对话 | 临时 member+PAT 调 `send_message` → `sre-signoz` 完成，`usage reported 20902/109/21011`；临时用户/令牌/会话/用量已清理 |
| 登录 | v2 token 端点切换后，真实管理员 OAuth 登录成功（`users` 行创建于 06:56 UTC） |
| 验收 | `90-verify-a2a-hub.sh` **PASS=28 FAIL=0**（含 source/直连/绑定/密钥检查） |
| 回滚 | 镜像回 `1cd4f02`；gateway 模式需恢复 agent URL/Bearer 并重跑 seed（当前 seed 已标注不要重跑） |

## Lark `/agents` 按钮卡片 (2026-12-14)

`/agents` 不再只回文本列表，而是渲染一张 Card 2.0 选择卡：每个可用 Agent 一个
`behaviors: [{type: callback}]` 按钮，当前 Agent 高亮（`✓ 名称`，primary）。点击
按钮触发 `card.action.trigger`，manager 交给可选的 `CardActionHandler`：
`HandleCardAction` 校验用户/ACL、写入该聊天的 Agent 绑定、返回 toast 和更新后的
卡片（`card.type=raw`），卡片原地刷新。卡片创建失败仍回退到原文本列表。

| check | evidence |
|---|---|
| 单元 | `TestBuildAgentPicker`、`TestHandleCardActionSwitchesAgent`、`TestHandleCardActionRejectsUnavailableAgent`、`TestHandleCardActionRejectsUnknownAction`、`TestAgentsCommandFallsBackToText`、`TestManagerDispatchesCardAction`、app mismatch 测试 |
| 回归 | 既有 `/agents` 列表/ACL/绑定顺序测试已改为断言按钮；`go test -race ./...` 全包通过，`make lint` 干净 |
| 发布 | 镜像 `b9c7e23`；生产 `/api/auth/config` 返回 `b9c7e23`，`90-verify` **PASS=28 FAIL=0** |
| 前置 | 飞书开发者后台「事件与回调」必须订阅 `card.action.trigger`（卡片回传交互）；否则按钮可点但不回调 |
| 手工验收 | DM 机器人 `/agents` → 点击任一 Agent → toast「已切换到 Agent」，卡片高亮更新；下一条消息走新 Agent |

## Lark `/agents` 卡片布局美化 (2026-12-14)

`/agents` 的每个 Agent 渲染为独立带边框交互卡片（左列名称/描述、右列切换按钮），
当前 Agent 蓝色边框 + `当前` 标签 + primary 按钮；列表与底部提示/刷新按钮行用分割线分隔。
整张卡片可点击；超过 20 个或超过卡片字节上限时按预算截断并提示用 `/agent <名称或ID>` 切换，
始终保留当前 Agent。Agent 名称/描述折叠换行并转义 HTML/Markdown 控制字符；切换先构建新卡片
再写绑定，点击当前 Agent 不写库但刷新卡片。

| check | evidence |
|---|---|
| 单元 | `TestBuildAgentPicker`（容器/分栏/按钮/回调/当前高亮）、`TestBuildAgentPickerCapsLargeAgentSets`、`TestBuildAgentPickerFitsSizeLimitForMaxAgents`（50 个 Agent 不超 28KB/200 元素）、`TestBuildAgentPickerEscapesAgentMarkdown` |
| 动作 | `TestHandleCardActionSwitchesAgent`、`TestHandleCardActionCurrentAgentIsNoop`、`TestHandleCardActionRefreshesAgents`、`TestHandleCardActionRejectsUnavailableAgent`、`TestHandleCardActionRejectsUnknownAction` |
| Go gates | `go test -race -count=1 ./...` 全包通过；`make lint` 干净 |
| OCR | `/usr/local/bin/ocr review` session `db0bf28c-ad11-42bf-b2e9-c24debdf2d4f`：0 findings，exit 0 |
| 发布 | 镜像 `70a67cf`（含 `4efb27d` 卡片回调修复）；生产 `/api/auth/config` 返回 `70a67cf`；`90-verify-a2a-hub.sh` **PASS=28 FAIL=0**；pod `1/1`、0 重启 |
| 回滚 | 镜像回 `4efb27d`（registry 保留） |

## 轮次生命周期、错误详情与测试 Agent 移除 (2026-12-15)

提交 `25d24f0`：Hub 不再设置 `A2A_TURN_TIMEOUT`（A2A 客户端、chat、Lark 的
Hub 侧轮次超时全部删除），轮次跟随上游 A2A Agent 直到完成/失败/取消；新增
`messages.error_message`（SQLite 0008 / PostgreSQL 0006）并把 `error_code` +
可读原因持久化、在会话页展示；本地取消/调用方超时时尽力 `CancelTask`，
Lark 停用/删除才取消该应用在途轮次（连接重启保留在途轮次），进程关闭时
拒绝新轮次并取消在途轮次后 drain。

| check | evidence |
|---|---|
| Go | `go test -race -count=1 ./...` 全包通过（含新增上游延迟完成、错误码/原因落库、SSE 错误原因、外部 deadline / Shutdown CancelTask、Lark 重启保留/停用取消在途轮次、SQLite→PG `error_message` 迁移测试） |
| 前端 | `make web-check`：lint/typecheck 干净；Vitest **17 files / 91 tests passed**（新增 `MessageItem` 失败态与 schema 字段测试） |
| E2E | `cd e2e && E2E_UI=1 pnpm test`：**40 passed**（49.6s） |
| 独立审查 | 子代理审查 + OCR 多轮：migrate_tool 丢列、shutdown/Lark 上下文竞态、错误详情脱敏等 findings 全部修复闭环；最后一轮 OCR 5 条 low/medium 已修复（未再跑全量） |
| 发布 | 镜像 `10.82.64.172/ops/a2a-agent-hub:25d24f0`；`/api/auth/config` 返回 `25d24f0`；PG `schema_migrations` 1–6，`messages.error_message` 列存在；`90-verify-a2a-hub.sh` **PASS=28 FAIL=0** |
| 备份/回滚 | PG 备份 `/root/backup/a2a-hub-prod-pre-turn-fix-20261215-105022.dump`；上一镜像 `70a67cf` 保留；迁移仅加列 |
| Agent 移除 | 备份 `/root/backup/kagent-memory-smoke-20261215-105023/`；删除 `HTTPRoute`/`AgentgatewayPolicy`/A2A key `ConfigMap`/`Agent`/`AgentTemplate`，移除 seed ConfigMap 条目、Hub `agents` 行及飞书绑定中的 ID；剩余 10 个 Agent 全部 online/直连/已绑定 |
| 旧失败记录 | 会话 `cv_01a27744b086791399ef7b1d8bee0df5` 两条旧失败消息回填为 `error_code=1006` + 已知原因（超时 / 上游任务仍在运行拒绝继续） |

## Kube Admin、Secret 管理与 PostgreSQL-only (2026-12-15)

本次把 `/kagent` 关联页替换为 **Kube Admin**（`/kube`，`/kagent` 重定向）：自动发现
kagent/agentgateway 并确认关联；kagent 工作区提供 UI 只读信息、`console_url`、
Models/Tools/EgressPolicy；agentgateway 工作区提供 Models/Routers/Rules/vMCP；新增
ConfigMap 与 key-only Secret 管理、按 allowlist 命名空间部署 MCP Deployment/Service；
同时移除 SQLite（`DB_PATH`、根目录 migrations、`cmd/migrate-sqlite-to-pg`、
`internal/db/migrate_tool`、`modernc.org/sqlite`），数据库只接受 `DATABASE_URL`
的 PostgreSQL DSN。新增迁移 `migrations/postgres/0007_kube_admin.sql`。

| check | evidence |
|---|---|
| Go | `go test -race -count=1 ./...` 全包通过；`go vet ./...` 与 `gofmt` 干净 |
| 前端 | `pnpm typecheck`、`pnpm lint` 干净；Vitest **19 files / 89 tests passed**；`pnpm build` 通过 |
| E2E | `cd e2e && E2E_UI=1 pnpm test`：**40 passed (42.3s)**，含 `/kube`、`/kube/config`、`/kube/mcp` 路由矩阵 |
| Secret 边界 | `TestSecretAPIExposesOnlyKeysAndNeverValues`：列表只取 metadata、keys 端点只返回 key 名、PATCH 响应不含值、未改 key 保持原值；`TestConfigMapCRUDAdoptAndDeleteProtection`；`TestMCPPreviewAndDeployBuildRestrictedWorkload` 覆盖 preview/创建/更新/删除、安全上下文与 no-secret-value |
| Kube API 逻辑 | `TestDiscoveryAndGatewayAssociation`、`TestRouterResourcePinsGatewayAndEnforcesOwnership`，fake Kubernetes API 模拟 discovery/list/apply/merge patch/conflict；`internal/kube` 测试覆盖 Secret key 解析 |
| SQLite 移除 | `config.Load` 缺失或非 PG DSN 失败；`db.Open` 拒绝 SQLite 路径；源码/依赖/运行脚本/当前文档不再引用 SQLite；历史计划和旧验证记录作为历史材料保留 |
| OCR | 多轮 `ocr review`：首轮/第三轮发现的高/中/低风险问题（MCP 更新把 Service manifest 写入 Deployment、Secret 更新后读回失败丢审计、system Secret 可被接管、MCP Service 重复与引用检查、query key 缓存、前端 env 来源状态等）已全部修复并由测试覆盖；最终一轮 21 条 low/medium 也已修复（未再整轮重跑）。工具告警（`code_search` 正则被 git grep 拒绝、一次 context compaction 取消、早期 LLM 超时）为环境/工具层问题，已通过改用显式 OpenAI 协议 gateway 与手工复核闭环 |
| 复测（部署前） | `go test -race -count=1 ./...` 全包通过；`make lint` 干净；`make web-check` 19 files / 89 tests passed；E2E `E2E_UI=1 pnpm test` **40 passed (38.8s)** |
| 部署（.102，2026-12-15） | 前次因 `.102` LXC 停机不可达；本次恢复后完成。镜像 `a2a-agent-hub:test-20261215-0d68365`（代码 `0d68365`）导入 containerd，`kubectl set image` 发布（Deployment 既有的 `Recreate` 单副本策略，避免启动迁移并发），rollout `1/1`、0 重启；PG 备份 `/root/backup/a2a-hub-pre-kube-20261215-140443.dump`；`schema_migrations` 1–5 → 1–7（0006 `messages.error_message`、0007 `agentgateway_sources`/`console_url`）；已 apply 只读 ClusterRole/Binding `a2a-agent-hub-kube-reader`，`KUBE_DISCOVERY_NAMESPACES`/`KUBE_WRITE_NAMESPACES` 为空（默认只读）；`/api/auth/config` 返回 `test-20261215-0d68365`，公网 `/healthz` `/readyz` 200，`/api/kube/overview` 未登录 401；回滚镜像 `test-20261213-2348` 保留 |

## Kube Admin 多集群连接与页面化命名空间 (2026-12-15)

本次把 Kube Admin 改为页面管理的多集群控制台：新增 `/kube/clusters`、`GET/POST /api/kube/clusters` 与 cluster-scoped 工作区接口；管理员可通过 config.yaml（kubeconfig，多 context）或 API Server + Token 接入多个集群；每集群独立配置发现/写入命名空间 allowlist（写入留空即只读）；凭据加密落库、只写不读；内置 `incluster` 继续使用 ServiceAccount；`KUBE_DISCOVERY_NAMESPACES`/`KUBE_WRITE_NAMESPACES` 降级为首次启动一次性种子。新增迁移 `migrations/postgres/0008_kube_clusters.sql`，旧 kagent/agentgateway 关联回填到 `incluster`。kagent 同步改用所属集群的 kube client，外部集群 Controller URL 必须 Hub 可达；同步归属并加并发保护，避免跨集群/跨来源接管 Agent。

| check | evidence |
|---|---|
| Go | `go test ./...` 全包通过；受影响包 `go test -race -count=1 ./internal/kubecluster ./internal/kubeadmin ./internal/kagent ./internal/agents` 通过；`go vet ./...`、`gofmt` 干净；`go build ./cmd/server` 通过 |
| 前端 | `pnpm typecheck`、`pnpm lint` 干净；Vitest **25 files / 112 tests passed**；`pnpm build` 通过 |
| 数据库/迁移 | `internal/db/kube_migration_test.go` 在 pre-0008 schema 上验证旧关联回填、builtin 行与按集群唯一约束；`internal/kubecluster` 验证加密、凭据轮换、原子导入/创建、缓存指纹失效、SSAR 403 与 CA 复用 |
| 隔离与安全 | 多集群 fake API 测试覆盖同名 ConfigMap/关联隔离、页面上加/删写白名单、跨集群关联 404、删除有关联集群 409；kagent 测试覆盖外部集群不改写内置 `.svc` seed、并发归属冲突与所属集群 client；审计/日志/响应无凭据 |
| 评审 | 独立后端/前端只读评审结论均已处理（跨集群 kagent 归属、并发同步保护、SSAR 403、非原子创建、kubeconfig context 持久化、缓存轮换、ConfigMap/MCP null 数组、弹窗关闭丢错、Sidebar 集群选择等）。OCR 审查输出的可见 findings 已修复；OCR 会话落盘受只读 `/root/workspace/.ocr-home` 限制失败（环境/工具层），非代码或测试失败 |
| 部署前备份 | .102：`/root/backup/a2a-hub-pre-multicluster-20261215-153603/`（`pre.dump` 144K，`pg_restore --list` 可读；旧 `deployment.yaml`、`configmap.yaml`） |
| 部署（.102，2026-12-15） | 镜像 `a2a-agent-hub:test-20261215-ff41913`（代码 `ff41913`）经 `.101` 构建，`docker save` → `k3s ctr images import` 导入 .102 containerd；`kubectl set image` 发布，Deployment `Recreate` 单副本；rollout `1/1`、Pod `restarts=0`；`schema_migrations` 1–7 → 1–8，`kube_clusters` 生成 `incluster/当前集群/in_cluster/namespaces_initialized=1`，旧 `agent_sources=1`、`agentgateway_sources=1` 均回填 `incluster`，`agents=2` 保持；`KUBE_*` 为空（内置集群默认只读）；公网 `/api/auth/config` 返回 `test-20261215-ff41913`，`/healthz` `/readyz` 200，`/api/kube/overview` `/api/kube/clusters` 未登录 401，`/kube/clusters` 200；回滚镜像 `a2a-agent-hub:test-20261215-0d68365` 保留（迁移 0008 不回退，回滚前先按备份评估） |
| 未重跑 | 多集群更新后未重跑浏览器 E2E（仅更新 `e2e/tests/console.spec.ts` 路由矩阵）；部署后已做公网版本/健康/鉴权/静态页与数据库实测 |

## 生产 .49 Kube Admin 多集群发布 (2026-12-15)

镜像 `10.82.64.172/ops/a2a-agent-hub:ff41913`（代码 `ff41913`）推送到 ops 镜像仓后，通过
`agent-deploy/a2a-agent-hub/40-workloads.yaml`（引用不带 `:5000`）经 `kubectl diff` 确认仅镜像变化后
用 `kubectl apply` 发布；`50-seed-job.yaml`、`90-verify-a2a-hub.sh` 同步更新镜像 tag（seed Job 为历史引导，未重跑）。

| check | evidence |
|---|---|
| 备份 | `.101:/root/backup/a2a-hub-prod-pre-multicluster-20261215-154711/`：`pre.dump`（116K，`pg_restore --list` 可读）、旧 `deployment.yaml`、旧 `configmap.yaml` |
| 发布前基线 | 镜像 `10.82.64.172/ops/a2a-agent-hub:25d24f0`；`schema_migrations` 1–6；`users=1`、`agents=7`、`agent_sources=1`、`conversations=1`、`messages=4`；无 `agentgateway_sources`/`kube_clusters` 表 |
| 发布 | 新 Pod `a2a-agent-hub-6d94d4ccd4-s5hr9` `1/1 Running`，`restarts=0`；Deployment `Recreate`，rollout 成功；镜像 `10.82.64.172/ops/a2a-agent-hub:ff41913` |
| 迁移 | `schema_migrations` 1–6 → 1–8（`0007_kube_admin.sql`、`0008_kube_clusters.sql`）；`kube_clusters` 生成 `incluster/当前集群/in_cluster/namespaces_initialized=1`；旧 `agent_sources=1` 回填 `incluster`，`agentgateway_sources=0` 行；`users=1`、`agents=7`、`conversations=1`、`messages=4` 保持 |
| 验收脚本 | `90-verify-a2a-hub.sh` **PASS=41 FAIL=0**（工作负载、七 Agent online/直连/来源关联、飞书绑定、长连接、NetworkPolicy/RBAC、Secret、镜像 tag、未登录 API 拒绝、Kube reader ClusterRole 与 ClusterRoleBinding） |
| Kube Admin RBAC 修复 | 发布后页面报 `services is forbidden` 与无法列出 GatewayClass：生产 Hub SA 此前只有 `kagent` 命名空间 Role，没有内置集群发现所需的集群只读权限。新增并 apply `agent-deploy/a2a-agent-hub/32-kube-reader-rbac.yaml`（ClusterRole/ClusterRoleBinding `a2a-agent-hub-kube-reader`：services/deployments/ingress/gateway/kagent/agentgateway CR `get/list`，不含 Secret/Pod），并补入验收脚本；`kubectl auth can-i` 及 `--as=system:serviceaccount:a2a-agent-hub:a2a-agent-hub` 实测 `list services -A`、`gateways`、`gatewayclasses`、`agents.api.kagent.dev -A` 均成功。权限即时生效，无需重启 Hub |
| 公网/内网入口 | `http://10.82.57.49:30094/api/auth/config` → `ff41913`；`/healthz`、`/readyz` 200；`/kube/clusters` 200 且前端含“集群连接/添加集群/API + Token”；`/api/kube/overview`、`/api/kube/clusters` 未登录 401 |
| 页面化命名空间 | 生产 ConfigMap 未设置 `KUBE_*` 变量；内置集群命名空间为空（默认只读），发现/写入范围在 `/kube/clusters` 页面配置后即时生效 |
| 回滚 | 上一镜像 `25d24f0` 仍在 ops registry；迁移 0007/0008 为新增表/列/索引变更，回滚镜像前按备份评估（0008 会改变旧关联唯一索引） |

## Kagent 定时任务只读视图 (2026-12-15)

结论：kagent 1.0 的定时任务（Scheduled runs）保存在 kagent 自身 PostgreSQL 中，只通过
controller gRPC `kagent.api.v1.ScheduledRunService` 暴露，不是 Kubernetes CR；Hub 无法通过
Kube Admin 的 kube API 配置。按要求在 kagent 关联工作区新增「定时任务（只读）」标签页：
新增最小 proto/gRPC 客户端 `internal/kagent/scheduled`（只调用 `ListScheduledRuns`）与
`GET /api/kube/clusters/{clusterId}/associations/{kind}/{id}/scheduled-runs`（仅 kagent，
admin + 集群作用域，`Cache-Control: no-store`，`controller_url` 必须是 http(s) origin，最多
10 页 × 100 条并返回 `truncated`），不创建/修改/暂停/触发/删除，不发送 `X-User-Id`；前端展示
名称/Agent/cron/时区/状态/下次执行/创建者/可展开 Prompt，并含空态、错误态与截断提示。配置仍在
Kagent UI 的 Schedules 页面完成。

| check | evidence |
|---|---|
| 实测协议 | .102 `kagent-controller` 1.0.1（`ghcr.io/kagent-dev/kagent/controller:1.0.1`，端口 8083）经 ssh 本地转发运行新客户端 `List`：`runs=0` 成功；`kagent.scheduled_run` 当前 0 行，未写入数据 |
| Go | `go test -race -count=1 ./...` 全包通过；`go build ./cmd/server` 通过；`make lint`（gofmt + go vet）干净 |
| 前端 | `pnpm lint`、`pnpm typecheck`、`pnpm build` 通过；Vitest **25 files / 115 tests passed**（新增定时任务只读/错误/空态/状态测试） |
| 隔离与安全 | 测试覆盖 admin 鉴权、跨集群 404 且不触达 controller、非 kagent kind/缺失关联 404、无效或缺失 controller_url 400、上游 502 映射且不回显原始错误、no-store、不发送 X-User-Id、分页截断 `truncated`；Prompt 仅管理员可见并用原生 details 展开 |
| 评审 | 独立子代理只读审查无阻塞问题；已处理 findings：响应 no-store、拒绝带路径/查询/片段的 controller_url、分页超限返回 partial+truncated、上游错误清洗截断、Prompt 可展开、补齐测试与文档；每请求短连接为有意选择（避免缓存 controller 目标/集群删除后的连接，已注释） |
| OCR | 最终 `ocr review` session `950d6211-4387-4d06-bdd6-e3045d54cc89`：9 files reviewed，0 comments，exit 0；工具告警 `file_read failed: internal/apperr/error.go` 是 OCR 猜测的路径（实际文件为 `internal/apperr/apperr.go`），非代码 finding。前一轮 session `4de4a5c8-969e-43d9-a30a-f759f8605c44` 的 3 条 low（空 namespace 拼接、execution_timeout 合成默认值、连接复用）已修复或说明；更早的 nested ternary 与 proto 3/4 reserved 也已修复 |
| 未部署 / 未重跑 | 本次未构建或发布镜像，未改 .102/.49 运行实例；浏览器 E2E 未重跑（新增标签页由 Vitest 与 Go 端点测试覆盖） |

## 生产 .49 Kagent 定时任务只读视图发布 (2026-12-15)

镜像 `10.82.64.172/ops/a2a-agent-hub:b2d4539`（代码 `b2d4539`）在 `.101` 构建并推送到 ops 镜像仓（digest `sha256:7af0e9a8f9e942413c4f45b185ef9f80c2e7a6a552bdd6107b5f69cbf3dfa068`）；经
`agent-deploy/a2a-agent-hub/40-workloads.yaml`（引用不带 `:5000`）`kubectl diff` 确认仅镜像 tag 变化后用 `kubectl apply` 发布。`50-seed-job.yaml`、`90-verify-a2a-hub.sh` 同步更新 tag；seed Job 未重跑（历史引导）。

| check | evidence |
|---|---|
| 备份 | `.101:/root/backup/a2a-hub-prod-pre-scheduled-runs-20261215-165755/`：`pre.dump` 128041 bytes、旧 `deployment.yaml`、旧 `configmap.yaml`；备份时 DB `users=1 agents=7 agent_sources=1 schema_migrations=8` |
| 发布前基线 | Deployment 镜像 `10.82.64.172/ops/a2a-agent-hub:ff41913`；Pod `a2a-agent-hub-6d94d4ccd4-s5hr9` `1/1 Running`；`/api/auth/config` 返回 `ff41913` |
| 发布 | `docker build --build-arg VERSION=b2d4539` + `docker push` 成功；`kubectl apply` 后 rollout 成功，Pod `a2a-agent-hub-7b8974bfdf-lxfjj` `1/1 Running`、restarts=0，镜像 `...:b2d4539`；`/api/auth/config` 返回 `version=b2d4539` |
| 功能前提 | `.49` kagent controller 为 `ghcr.io/kagent-dev/kagent/controller:1.0.1`；DB 来源 `src_01a2736a69287e02b42667bb73cdacd7` 的 `controller_url=http://kagent-controller.kagent.svc.cluster.local:8083`（origin 根地址），kagent 关联模式启用；未创建或修改定时任务数据 |
| 验收 | `/healthz`、`/readyz` 200；未登录 `GET /api/kube/clusters/incluster/associations/kagent/<id>/scheduled-runs` 返回 401；生产前端 chunk `KubeAssociationPage-D3M3JPVe.js` 含「定时任务（只读）」与 `scheduled-runs`；DB `users=1 agents=7 agent_sources=1 schema_migrations=8` 保持；`90-verify-a2a-hub.sh` **PASS=40 FAIL=1** |
| 验收失败说明 | 唯一 FAIL 为 Lark 应用绑定 Agent 数期望 7 实际 4；审计日志显示 `lark_app.update` 由用户在 2026-12-15 16:34:08 完成，早于本次 17:10 发布，非本次发布引入；未修改生产绑定数据 |
| 回滚 | 上一镜像 `ff41913` 仍在 ops registry；清单备份 `40-workloads.yaml.bak-20261215-170949`、`50-seed-job.yaml.bak-20261215-170949`、`90-verify-a2a-hub.sh.bak-20261215-170949`；回滚改 tag + `kubectl apply`，无数据库迁移 |
| 未重跑 | 浏览器 E2E 未重跑；生产静态页面与 401 路由已实测 |

## 入站 A2A CLI 接入（2026-12-15）

结论：Hub 新增按 Agent 开关的入站 A2A v1.0 JSON-RPC 入口（`/a2a/agents/{id}/...`），
`a2a` CLI 使用 PAT 可完成 Card、发送/流式/异步、任务查询/取消/订阅与
`INPUT_REQUIRED` 续聊；发送仍走 `chat.Service`，会话来源为 `a2a`，任务持久化在
`a2a_tasks` 并按用户与 Agent 隔离。管理端在 Agent 详情「A2A CLI」标签页配置，
设置页展示统一接入说明。

| check | evidence |
|---|---|
| 数据与迁移 | `0009_a2a_cli.sql` 增加 `agents.a2a_cli_enabled`、`a2a_tasks`（含上游 task/context 列与级联外键），并把会话/用量的 `source` 约束扩展到 `a2a`；`go test ./...` 中 PostgreSQL 迁移与全量业务测试通过 |
| 协议与权限 | `internal/a2ainbound` 覆盖 Card 内容、HTTP 401/403/404 矩阵、scope 校验、令牌 Agent 范围、Agent ACL、任务跨用户/跨 Agent 隔离（含 `GetTask`/`ListTasks`/`SubscribeToTask`）、删除会话级联、分页过滤 |
| 任务生命周期 | 覆盖同步发送、流式、异步返回、取消、`INPUT_REQUIRED` 续聊、上游 task/context 精确恢复、重启后任务查询、重启后陈旧 `WORKING` 续聊明确失败、关闭流程取消并等待异步执行收尾、4 MiB JSON-RPC 请求体上限 |
| 真实链路 | `TestInboundThroughRealChatService` 使用真实 `agents.Service` + `chat.Service` + 上游 A2A fixture：发送/续聊/取消输入等待任务后清除会话绑定并新开任务；`TestOfficialA2ACLI` 用本机 `a2a 0.5.0` 实测 card、send（含默认文本与流式输出）、task list/get 和 `--task-id` 续聊 |
| Go | `go test ./...` 全包通过；`go test -race ./internal/a2ainbound ./internal/chat ./internal/agents` 通过；`go vet ./...` 干净；`go build ./...` 通过 |
| 前端 | `cd web && pnpm test` **26 files / 118 tests passed**；`pnpm typecheck`、`pnpm lint`、`pnpm build` 通过；新增 `A2ACLIPanel.test.tsx` 与设置页说明断言 |
| 独立评审 | 后端+协议子代理只读评审发现 7 项（高：`SubscribeToTask` 跨用户实时订阅泄漏；中：`INPUT_REQUIRED` 取消未清上游/绑定、重启后非 `input_required` 误续、异步任务关闭竞态、RPC 无体积/并发/速率限制；低：scope 失败 HTTP 语义文档不一致、续聊上游 context 未持久化），均已修复并补测试；仅保留发送幂等、单实例内存映射与任务全量历史 payload 等记录在案的非阻塞风险 |
| OCR | 两轮 `/usr/local/bin/ocr review` 均以 `effort=low` 运行：首轮 session `479e56b0-7565-457e-a312-219a2ce94a79` 20 files / 11 findings（`SubscribeToTask` 跨租户、取消绑定竞态、store 更新未按用户/Agent 限定、SQL 分页与迁移锁、登记重复、scope 文档等）；修复后复核 session `50870a69-3c1b-4a23-975c-b3124e15fa20` 21 files / 5 findings（shutdown 与 register 竞态、取消旧任务时绑定已变仍须取消上游、3 项 low UI）。两轮 findings 均已修复；关键路径补了测试（shutdown、binding-moved 取消、跨用户订阅/取消、body 上限、UI 提示等），未再整轮重跑。OCR 的 review 结果完整输出，但 session 落盘因 `/root/workspace/.ocr-home` 只读报 `finalize session: ... read-only file system`（环境/工具层），非代码 finding；同一路径的 `peak.log` 只读告警同样为环境问题 |
| 文档 | `README.md`、`docs/api-contract.md`、`docs/page-audit.md` 与新增 `docs/a2a-cli.md` 已更新 |
| 部署 | 已按用户要求先发布 `.102` 测试、验证后发布 `.49` 生产；证据见下一节。浏览器 E2E 未重跑（新增 UI 由 Vitest、构建与线上静态资源检查覆盖） |

## 入站 A2A CLI 接入发布（.102 测试 / .49 生产，2026-12-15）

镜像 `a2a-agent-hub:test-20261215-ad1ccea`（源码提交 `ad1ccea`）在 `.101` 构建，
同一镜像以 `10.82.64.172/ops/a2a-agent-hub:ad1ccea` 推送到生产镜像仓
（digest `sha256:8cf26aee24f56dd4cf2546a0968ae3ff93281e95ee1155b9e89e474efe3edf86`）。

### .102 测试

| check | evidence |
|---|---|
| 备份 | `/root/backup/a2a-hub-102-pre-a2a-cli-20261215-204618/`：`pre.dump` 152549 bytes、旧 `deployment.yaml`、`configmap.yaml`；发布前 `schema_migrations=8`、`users=1`、`agents=2`、`conversations=0` |
| 发布 | 镜像 `docker save \| ssh .102 k3s ctr images import -` 导入 containerd；`kubectl set image` 更新 Deployment（`Recreate`）；rollout `1/1`，Pod `a2a-agent-hub-5f75c5946-dnz9m` `Running`、`restarts=0`；公网 `/api/auth/config` 返回 `test-20261215-ad1ccea`，`/healthz`、`/readyz` 200 |
| 迁移 | `schema_migrations` 8 → 9，`a2a_tasks` 已建；`agents=2` 保持、`a2a_cli_enabled=0`（默认关闭），旧数据计数保持 |
| A2A CLI 实测 | 临时 PAT（仅测试环境）与临时 fixture Agent 指向 `.101:9999` 的 `cmd/dev-agent`：`a2a card get` 返回 Hub Card（JSONRPC 接口为同源 `/rpc`）；`a2a send` 返回 `TASK_STATE_COMPLETED` 与 artifact；`a2a task list` 可查到任务；发送 `/input_required` 后以 `--task-id` 续聊返回 `TASK_STATE_COMPLETED`；对应会话 `source=a2a`、用量 `source=a2a` 且 `total_tokens=192`（reported） |
| 上游测试环境说明 | 直接用 `.102` kagent 的 `test-echo` / `test-echo-2` 做首轮发送时，上游返回 `input was not accepted; retry after the session becomes available`；`atelet` 日志显示 `Restore` 在 60s 内等待拉取 `ghcr.io/kagent-dev/kagent/golang-adk@sha256:d3b115…` 被 context cancel，属于测试环境 actor 镜像拉取问题，非本次 Hub 代码问题；因此改用可控 fixture 完成 Hub/A2A CLI 成功链路验证 |
| 清理 | 临时 PAT、临时 Agent、测试会话/用量/工具调用已清理，`a2a_cli_enabled` 恢复关闭；复查 `users=1 agents=2 conversations=0 a2a_tasks=0 a2a_enabled=0 usage=15` |

### .49 生产

| check | evidence |
|---|---|
| 备份 | `/root/backup/a2a-hub-prod-pre-a2a-cli-20261215-205411/`：`pre.dump` 128430 bytes、旧 `deployment.yaml`、`configmap.yaml`、`AGENT.md`、旧 `40-workloads.yaml`、旧 `90-verify-a2a-hub.sh`；发布前 `schema_migrations=8`、`users=1`、`agents=7`、`agent_sources=1`、`conversations=1`、`usage_events=2` |
| 发布 | 镜像 `10.82.64.172/ops/a2a-agent-hub:ad1ccea` 推送成功；清单与验收脚本同步更新镜像 tag（备份 `40-workloads.yaml.bak-20261215-205426`、`90-verify-a2a-hub.sh.bak-20261215-205426`）；`kubectl diff` 仅镜像 tag 变化；`kubectl apply` 后 rollout `1/1`，Pod `a2a-agent-hub-5bbdc49c4-t8944` `Running`、`restarts=0`；`/api/auth/config` 返回 `ad1ccea` |
| 迁移与数据 | `schema_migrations` 8 → 9，`a2a_tasks` 已建且行数 0；`users=1`、`agents=7`、`agent_sources=1`、`conversations=1`、`usage_events=2` 保持；全部 Agent `a2a_cli_enabled=0`（默认不开放，无生产 PAT 或临时 Agent 创建） |
| 入口与页面 | `http://10.82.57.49:30094/healthz`、`/readyz` 200；未带令牌请求 Card 返回 401 + `WWW-Authenticate: Bearer`；未登录 `GET /api/agents/{id}/a2a-cli` 返回 401；生产前端 bundle `index-BkOY_PmN.js` 含 `A2A CLI` |
| 验收脚本 | `bash agent-deploy/a2a-agent-hub/90-verify-a2a-hub.sh`（`EXPECTED_IMAGE_TAG=ad1ccea`）**PASS=42 FAIL=1**；唯一 FAIL 为既有 Lark 应用绑定 Agent 数 4≠7（17:35 已记录的漂移，非本次发布引入）；7 个 active Agent 均 online/controller 直连 |
| 回滚 | 上一镜像 `10.82.64.172/ops/a2a-agent-hub:b2d4539` 仍在生产镜像仓；回滚把 `40-workloads.yaml` tag 改回并 `kubectl apply`（并保留备份），迁移 0009 为新增列/表，回滚前按备份评估 |

## MCP ConfigMap/Secret 引用与 DNS 子域支持发布（.102 验证 / .49 生产，2026-12-16）

源码提交 `ab2cc4f`。MCP 部署表单的 ConfigMap/Secret 引用（env、文件挂载、imagePullSecrets）支持当前命名空间名称/key 候选并允许手输；ConfigMap/Secret 引用支持 Kubernetes DNS subdomain（含点号，如 `kube-root-ca.crt`），MCP 服务名仍为 63 字符 DNS label。附带修复模态框内组合框的可见性、Escape、预览反馈、IME/hover 与校验问题。无数据库迁移。

| check | evidence |
|---|---|
| .102 验证 | 镜像 `a2a-agent-hub:test-20261216-a88a2a4-subdomain2`（与 `ab2cc4f` 同一源码）部署 `.102`；Chrome 实测 ConfigMap/Secret 候选、点号 ConfigMap key、预览、部署列表/编辑/删除与 Escape/下拉布局；`deploy/k8s-test/31-kube-admin-write-roles.yaml` 已在 `agentgateway-system`、`default` 生效（ClusterRole + 两个 RoleBinding），配置页与 MCP 表单不再 403；测试资源、临时会话已清理 |
| .49 备份 | `/root/backup/a2a-hub-prod-pre-mcp-refs-20261216-091255/`：`pre.dump` 131644 bytes、旧 `deployment.yaml`、`configmap.yaml`、旧 `40-workloads.yaml`、旧 `90-verify-a2a-hub.sh`、旧 `AGENT.md`；发布前镜像 `ad1ccea`、Pod `a2a-agent-hub-5bbdc49c4-t8944` `1/1 Running`、`restarts=0` |
| .49 发布 | `10.82.64.172/ops/a2a-agent-hub:ab2cc4f` 推送（digest `sha256:596ed317dd5970e41b54be1a8e71bbcd0668031a6750da210d87a0c39b3efcaa`）；清单与验收脚本更新 tag；`kubectl diff` 仅镜像 tag（及 generation/last-applied 元数据）变化；`kubectl apply` 后 rollout `1/1`，Pod `a2a-agent-hub-58d7dfc4bf-84x47` `Running`、`restarts=0`；`/api/auth/config` 返回 `ab2cc4f` |
| 数据与入口 | `schema_migrations=9`、`users=1`、`agents=7`、`agent_sources=1`、`conversations=1` 保持；`/healthz`、`/readyz` 200；未登录 `/api/kube/...` 与新 ConfigMap keys 接口返回 401；生产 bundle `index-Cbefdp-K.js` 加载 `KubeMcpPage-vB70_kJU.js`，含“ConfigMap 名称/Secret 名称/imagePullSecrets/预览通过” |
| 验收脚本 | `EXPECTED_IMAGE_TAG=ab2cc4f bash agent-deploy/a2a-agent-hub/90-verify-a2a-hub.sh` **PASS=42 FAIL=1**；唯一 FAIL 仍为既有 Lark 绑定 4≠7（非本次引入） |
| 回滚 | 上一镜像 `10.82.64.172/ops/a2a-agent-hub:ad1ccea` 仍在镜像仓；清单备份在 `/root/backup/a2a-hub-prod-pre-mcp-refs-20261216-091255/40-workloads.yaml`；回滚把 tag 改回并按清单 apply，无迁移 |

## A2A 人工确认（HITL）与交互卡片（.102 验证 / .49 生产，2026-12-17）

Hub 新增 kagent HITL v1 客户端支持：只在 Agent Card 声明
`https://kagent.dev/extensions/hitl/v1` 且回合来自 Web/Lark 时激活扩展；
解析 `tool_approval_request` / `ask_user_request`，持久化待处理请求
（`turn_input_requests`），在 Web 渲染表单、在 Lark 发送 Card 2.0 表单卡片；
用户决定作为同一 A2A task/context 的结构化响应返回。入站 A2A CLI、MCP 回合
不请求该扩展，继续保持纯文本 `input_required` 续聊。

| check | evidence |
|---|---|
| 数据与迁移 | 新增 `migrations/postgres/0010_input_requests.sql`：`turn_input_requests` 表、每会话仅一条 open 的部分唯一索引、Lark 卡片消息关联列；迁移与全量 PostgreSQL 测试通过 |
| 协议 | `internal/a2a/hitl_test.go` 覆盖 extension 激活条件（仅声明 + 主动请求）、tool/ask_user/nested/malformed/unknown 解析、响应消息的 task/context/extensions/metadata/text、同一任务准确续跑；`cmd/dev-agent` 新增 `/hitl` fixture 与 a2aclient 续跑测试 |
| 服务与 API | `internal/chat/hitl_test.go`、`sse_test.go` 覆盖请求持久化、会话 `pending_input`/`waiting_for_input`、普通文本拦截、越权/过期/重复 Claim、取消与上游任务清理、SSE answer 通道、A2A 来源不激活 HITL、旧式 input_required 续聊保持 |
| Web | `InputRequestCard.test.tsx` 覆盖工具批准/拒绝原因、ask_user 单选/多选/自由填写、unknown 仅取消；`ChatPage.hitl.test.tsx` 覆盖刷新后表单、输入框禁用与 answer 请求体；`cd web && pnpm test` **29 files / 141 tests passed**，`pnpm lint`、`pnpm typecheck`、`pnpm build` 通过 |
| Lark | `internal/lark/hitl_test.go` 覆盖 Card 2.0 form 结构、Card 表单解析、发起人校验、过期/重复处理、取消、暂停后发送交互卡与 AttachMessageID、超大内容无盲批按钮降级；`manager_card_action_test.go` 覆盖 `form_value`/`open_message_id` 回调字段 |
| Go | `go test ./...` 全包通过（测试库 `TEST_DATABASE_URL`）；`go test -race ./internal/a2a ./internal/chat ./internal/lark ./cmd/dev-agent` 通过；`go vet ./...` 干净；`gofmt -l` 无输出 |
| 文档 | `README.md`、`docs/api-contract.md`、`docs/kagent-integration.md`、`docs/lark-setup.md`、`docs/a2a-cli.md` 已更新；仓库新增 `AGENTS.md`，记录开发完成后默认自动部署 `.102` 的约定 |
| 镜像 | 源码 `8ac0b78`；`10.82.64.172:5000/ops/a2a-agent-hub:8ac0b78` 推送成功，manifest digest `sha256:fba3d951f31673ddbeb9e3de916ae6b34e433f33c1babf4c4f16548430b94aae`；同一构建的 `.102` 本地镜像 `a2a-agent-hub:test-20261217-8ac0b78` 导入 `.102` containerd |
| .102 备份 | `/root/backup/a2a-hub-102-pre-hitl-20261217-151454/`：`pre.dump` 169K、`deployment.yaml`、`configmap.yaml`、`schema_migrations.txt`、`counts.txt`；发布前镜像 `a2a-agent-hub:test-20261216-a88a2a4-subdomain2`、`schema_migrations=9`、`users=1 agents=2 conversations=0 messages=0` |
| .102 发布 | `kubectl diff` 仅镜像 tag（及 generation/last-applied）变化；`kubectl apply -f deploy/k8s-test/40-deployment.yaml` 后 rollout `1/1`，Pod `a2a-agent-hub-66857cfd5-tz2f2` `Running`、`restarts=0`；`https://a2a.majorc.eu.org/api/auth/config` 返回 `version=8ac0b78`，`/healthz`、`/readyz` 200；DB `schema_migrations` 9→10、`turn_input_requests` 已建、计数 `1|2|0|0` 保持 |
| .49 备份 | `/root/backup/a2a-hub-prod-pre-hitl-20261217-151454/`：`pre.dump` 192K、`deployment.yaml`、`configmap.yaml`、`40-workloads.yaml`、`90-verify-a2a-hub.sh`、`agenttemplate-sre-dev-agent.yaml`、`sre-dev-agent-prompt.txt`；发布前镜像 `...:ab2cc4f`、`schema_migrations=9`、`users=2 agents=9 agent_sources=1 conversations=5 messages=26 usage_events=13` |
| .49 发布 | `kubectl diff -f agent-deploy/a2a-agent-hub/40-workloads.yaml` 仅镜像 tag（及 generation/last-applied）变化；apply 后 rollout `1/1`，Pod `a2a-agent-hub-5ffd7f87-s4mfw` `Running`、`restarts=0`；`http://10.82.57.49:30094/api/auth/config` 返回 `version=8ac0b78`，`/healthz`、`/readyz` 200；DB `schema_migrations` 9→10、`turn_input_requests` 已建、计数 `2|9|1|5|26|13` 保持；未登录新路由返回 403 CSRF（路由存在） |
| .49 验收 | 更新 `90-verify-a2a-hub.sh` 的 active Agent 期望为当前 9 个（含 `n8n-dev`/`n8n-ops`）后，`EXPECTED_IMAGE_TAG=8ac0b78` 运行结果 **PASS=42 FAIL=1**；唯一 FAIL 为既有 Lark 绑定 4≠7（非本次引入；README 已记录） |
| sre-dev-agent | 卡片原本已声明 HITL 扩展；AgentTemplate `sre-dev-agent` 的 systemPrompt 追加“写操作/关键变更确认时调用内置 `ask_user` 发起结构化选项”的约束（备份见上，模板 generation 17），Agent 条件 `Ready=True`；该 Agent 的 kubectl 写入走内建技能而非 MCP 审批面，故未加 `requireApproval`（仅 lark 上传工具已有审批） |
| 待人工验证 | 未用真实 sre-dev-agent 发起一次新的镜像升级来实点卡片；旧 `input-required` 任务没有 HITL payload 无法补答，需重新发起任务后验证；浏览器 E2E 未重跑 |
| 回滚 | `.102` 用 `kubectl set image deploy/a2a-agent-hub hub=a2a-agent-hub:test-20261216-a88a2a4-subdomain2` 并等待 rollout；`.49` 将 `40-workloads.yaml` tag 改为 `ab2cc4f` 后 apply；`0010_input_requests.sql` 为纯新增表/索引，旧版本可忽略；DB 可回滚备份 dump；sre-dev-agent 提示词用备份文件 `sre-dev-agent-prompt.txt` 还原 |

## Lark 卡片内嵌确认表单与精简页脚（.102，2026-12-17）

代码 `9f14d1d`：HITL 表单不再另发第二张卡，改为通过 CardKit `batch_update`/`add_elements` 插入原流式卡片
（在 `status` footer 前，`hitl_form` 元素）；提交/取消通过 `update_element` 原地替换表单并移除控件。
卡片顶部新增 `停止`（`cancel_turn`，等价 `/cancel`，含取消等待中的 HITL）与 `在网页中查看`
（`open_url`）按钮；footer 只保留状态/耗时、Tokens、Trace，不再重复工具次数、`input_required` 长 detail
和网页链接。旧独立卡与内嵌失败降级路径保留兼容。

| check | evidence |
|---|---|
| 测试 | `go test ./...` 通过；`pnpm lint`、`pnpm typecheck`、`pnpm test`（29 files / 141 tests）通过；新增 `ShowInputForm`、`cancel_turn`、embed 提交/取消原地更新、换行保留等单测 |
| 迁移 | `0011_input_request_lark_card.sql` 增加 `turn_input_requests.lark_card_id` / `lark_card_seq`；`.102` `schema_migrations=11`、两列存在 |
| .102 备份 | `/root/backup/a2a-hub-102-pre-lark-card-20261217-155428/`：`pre.dump` 175K、旧 `deployment.yaml`、`schema.txt=10` |
| .102 发布 | 镜像 `a2a-agent-hub:test-20261217-9f14d1d`（commit `9f14d1d`）导入并 apply；`kubectl diff` 仅镜像 tag/generation；rollout `1/1`，Pod `a2a-agent-hub-f4f969d75-7mfbf` `Running`、`restarts=0`；`https://a2a.majorc.eu.org/api/auth/config` 返回 `version=9f14d1d`，`/healthz`、`/readyz` 200 |
| .49 备份 | `/root/backup/a2a-hub-prod-pre-lark-card-20261217-155952/`：`pre.dump` 203K、旧 `deployment.yaml`、旧 `40-workloads.yaml`、旧 `90-verify-a2a-hub.sh`；发布前 `schema_migrations=10`、`users=2 agents=9 conversations=6 messages=32` |
| .49 发布 | 用户确认“发布 .49”后，将 `40-workloads.yaml` 镜像改为 `10.82.64.172/ops/a2a-agent-hub:9f14d1d`（已推送 digest `sha256:64e046ff…`）；`kubectl diff` 仅镜像 tag/generation；apply 后 rollout `1/1`，Pod `a2a-agent-hub-d5bd74bf7-hwsd4` `Running`、`restarts=0`；`http://10.82.57.49:30094/api/auth/config` 返回 `version=9f14d1d`，`/healthz`、`/readyz` 200；DB `schema_migrations=11`、`lark_card_id`/`lark_card_seq` 两列存在、计数 `2|9|6|32` 保持；`90-verify-a2a-hub.sh`（`EXPECTED_IMAGE_TAG=9f14d1d`）**PASS=42 FAIL=1**，唯一 FAIL 仍为既有 Lark 绑定 4≠7 |
| 回滚 | `.102` 回退镜像 `a2a-agent-hub:test-20261217-8ac0b78`；`.49` 回退镜像 `10.82.64.172/ops/a2a-agent-hub:8ac0b78` 并按清单 apply；`0011` 为纯新增列，旧版本可忽略；DB 备份见上 |
| 待验收 | 尚未在真实 Lark 会话中实点内嵌卡片；`.49` 发布后需在真实 sre-dev-agent 会话确认 CardKit `add_elements`/`update_element` 实际渲染、顶部停止/网页按钮与按钮回调 |

## sre-dev-agent 全 namespace StatefulSet 重启权限（.49，2026-12-17）

按用户追加要求“所有名称空间的 重启 权限”，在 `agent-deploy/kagent/95-sre-dev-agent.yaml` 的
ClusterRole `sre-dev-agent-kubectl` 增加规则：
`apiGroups: ["apps"] / resources: ["statefulsets"] / verbs: ["get","list","watch","patch"]`。
只改映射清单与 `.49` ClusterRole；不授予 delete/update、delete pods、pods/exec、pods/eviction、scale
或其他资源权限。

| check | evidence |
|---|---|
| 备份 | `/root/backup/a2a-hub-prod-rbac-20261217-154219/`：旧 `95-sre-dev-agent.yaml`、旧 `clusterrole-sre-dev-agent-kubectl.yaml` |
| 变更 | `kubectl diff` 仅新增 `apps/statefulsets` 规则；`kubectl apply` 成功（`clusterrole.rbac.authorization.k8s.io/sre-dev-agent-kubectl configured`） |
| 授权验证 | SA `system:serviceaccount:kagent:sre-dev-agent-kubectl`：`get/list/patch statefulsets` 在 `uat-middleware`、`prd-middleware`、`default` 均为 yes；`delete statefulsets`、`update statefulsets`、`delete pods`、`create pods/exec`、`create pods/eviction` 均为 no |
| 精确对象验证 | 以该 SA 对 `uat-middleware/statefulset redis` 做 server dry-run merge patch（`kubectl.kubernetes.io/restartedAt` 注解）成功返回 `statefulset.apps/redis`（未产生真实变更） |
| 后续 | sre-dev-agent 可重试 `kubectl -n uat-middleware rollout restart statefulset/redis`，随后只读验收 Pod/AOF/PING；实际重启未由本次代执行 |
| 回滚 | 将 `95-sre-dev-agent.yaml` 恢复旧备份后 apply，或对 ClusterRole 删除该规则；不影响其他既有权限 |

## Lark 卡片运行态动画与网页链接对话 ID（.102，2026-12-17）

代码 `3c3214e`：回合运行时折叠面板标题以 `进行中.` → `进行中..` → `进行中...` 循环，
通过 CardKit `partial_update_element` 只更新 `activity` 的 `header`（不提交 `expanded`/`elements`/`border`），
回合结束/失败/取消前先停止动画再写最终统计；动画失败只记录告警、不降级卡片。
「在网页中查看」与 HITL 网页链接统一改为 `/?c=<conversation id>`，不再使用 `?conversation=`。

| check | evidence |
|---|---|
| 测试 | `TEST_DATABASE_URL=... go test -race ./...` 全包通过；`make lint` 无输出；`make web-check` 通过（29 files / 141 tests）；新增 `activity_animation_test.go`、`conversation_link_test.go` |
| CardKit 探针 | lark-cli bot 应用创建未发送的 Card 2.0 实体 `7720188108091984860`，对 `activity` 执行仅含完整 `header` 的 `partial_update_element` 两次均成功（返回无错误），验证 payload 结构被平台接受 |
| .102 备份 | `/root/backup/a2a-hub-102-pre-anim-20261217-163535/deployment.yaml`（旧部署清单，回滚镜像 `a2a-agent-hub:test-20261217-9f14d1d`） |
| .102 发布 | 镜像 `a2a-agent-hub:test-20261217-3c3214e`（commit `3c3214e`）导入并 apply；`kubectl diff` 仅镜像 tag/generation；rollout `1/1`，Pod `a2a-agent-hub-69d867648f-7p57x` Running、restarts=0；`/api/auth/config` version `3c3214e`、`/healthz`、`/readyz` 200；Lark bot `cli_a8d2473d27b0d00c` 启动；无数据库迁移 |
| .49 备份 | `/root/backup/a2a-hub-prod-pre-anim-20261217-164629/`：`pre.dump`（212365 bytes，PGDMP）、旧 `deployment.yaml`、旧 `configmap.yaml`、旧 `40-workloads.yaml`、旧 `90-verify-a2a-hub.sh`、`schema.txt=11`、`counts.txt=2|9|1|7|36|18`；发布前镜像 `...:9f14d1d` |
| .49 发布 | 用户明确要求“发布 .49”后，镜像 `10.82.64.172:5000/ops/a2a-agent-hub:3c3214e` 推送成功（digest `sha256:6c6808e2…`）；`kubectl diff` 仅镜像 tag/generation；apply 后 rollout `1/1`，Pod `a2a-agent-hub-58bd47fd79-5kgvh` Running、restarts=0；`http://10.82.57.49:30094/api/auth/config` 返回 `version=3c3214e`，`/healthz`、`/readyz` 200；Lark bot `cli_aa2d23cf78f81bc6` 启动；`schema_migrations=11`、计数 `2|9|1|7|36|18` 保持；`90-verify-a2a-hub.sh`（`EXPECTED_IMAGE_TAG=3c3214e`）**PASS=42 FAIL=1**，唯一 FAIL 仍为既有 Lark 绑定 4≠7 |
| 链接修复 | `TestConversationWebLinkUsesConversationIDParam` 断言卡片 `open_url` 为 `https://hub.example.com/?c=cv_01a28306766d7e59a4eb4a22baa4264c` 且不含 `?conversation=`；HITL 续跑与卡片回调路径统一走 `cardConversationURL` |
| 待验收 | 尚未在真实飞书会话中目视确认运行态圆点动画、展开面板不被重置及点击「在网页中查看」进入对应会话（`.102` 与 `.49` 均已发布） |
| 回滚 | `.102` 回退 `a2a-agent-hub:test-20261217-9f14d1d` 并等待 rollout；`.49` 将 `40-workloads.yaml` 镜像改回 `10.82.64.172/ops/a2a-agent-hub:9f14d1d` 后 apply；无数据库迁移需回滚 |

## 飞书 Session 列表/切换与 /new 全量清空（.102，2026-12-20）

代码 `9ed0a08`：`/new` 改为归档该 chat 全部 agent 的 active 会话；新增 `/sessions`（当前 agent 最近 10 条会话卡片，含切换按钮）与 `/session <ID或标题>`；切换会话用单事务原子完成「归档同 agent 兄弟会话 + 激活目标」，避免竞态；`/agent` 切换语义不变（不归档、同 agent 复用原会话）。新增 `internal/db/lark_chat_bindings_test.go` 集成测试覆盖新 SQL。

| check | evidence |
|---|---|
| Go 测试 | `TEST_DATABASE_URL=... go test -race ./...` 全包通过（含新增 `internal/lark` session 用例与 `internal/db` 集成测试）；`go vet ./...` 干净；`gofmt -l internal/lark internal/db` 无输出；`go build ./cmd/server` 通过 |
| Web 测试 | `pnpm lint` + `pnpm typecheck` + `pnpm test` 通过（29 files / 141 tests；首次 `App.test.tsx` 一条用例偶发超时，重跑单测与全量均通过，未改动 web 代码） |
| 镜像 | `a2a-agent-hub:test-20261220-9ed0a08`（manifest `sha256:6350b7f…`），`docker save \| ssh root@192.168.188.102 'k3s ctr images import -'` 成功 |
| .102 备份 | `/root/backup/a2a-hub-102-pre-session-20261220-114300/deployment.yaml`（回滚镜像 `a2a-agent-hub:test-20261217-3c3214e`） |
| .102 发布 | `kubectl diff -f deploy/k8s-test/40-deployment.yaml` 仅镜像 tag/generation；`kubectl apply` 成功；rollout `1/1`，Pod `a2a-agent-hub-65df49bd8c-vmp2j` Running、restarts=0 |
| 入口与数据 | `https://a2a.majorc.eu.org/api/auth/config` 返回 `version=test-20261220-9ed0a08`；`/healthz`、`/readyz`、首页均 200；DB `schema_migrations=11`（无新迁移）、`users=1 agents=2 conversations=0 lark_chat_bindings=1`；Lark bot `cli_a8d2473d27b0d00c`（ws 模式）启动 |
| .49 | 未发布（按约定仅用户明确要求时发布生产） |
| 待验收 | 真实飞书会话中目视确认 `/sessions` 卡片、按钮切换、`/session`、`/new` 全量清空行为 |
| 回滚 | `.102` 将 `deploy/k8s-test/40-deployment.yaml` 镜像改回 `a2a-agent-hub:test-20261217-3c3214e` 并 apply；无数据库迁移需回滚 |

## OCR 审查修复后重新发布（.102，2026-12-20）

对功能提交 `9ed0a08` 运行 `ocr review --commit 9ed0a08 --background ...`，发现 7 项问题（1 high / 4 medium / 2 low），已在 `f044aef` 全部修复并重新发布。

| ocr 发现 | 修复 |
|---|---|
| high：仅锁目标行，`READ COMMITTED` 下并发切换可留下两个 active | 事务内先按 `ORDER BY id FOR UPDATE` 锁定该 chat/agent 整条车道，再校验/归档/激活 |
| low：目标与兄弟会话同一毫秒，列表排序把 archived 排在 current 之上 | 目标 `updated_at = now+1`，严格晚于兄弟；fake 同步 +1ms |
| medium：替换卡片用切换前快照，目标同时显示「当前」和「已归档」 | 构建卡片前按切换后状态修正快照（仅实际切换时） |
| medium：`/session` 只查最近 10 条，旧 ID 不可达、总数不准 | `/session`、`/sessions`、卡片回调改为不限量拉取（limit<=0），由 picker 负责展示裁剪 |
| security medium：`arg` 与 `target.Title` 原样进卡片 markdown | 回复前统一 `escapeCardMarkdown` |
| security medium：文本降级回显标题，可触发 @all / 钓鱼链接 | `<`/`>`、`http(s)://` 做了中和 |
| low：标题前缀歧义被误报为「未找到」 | `findSession` 返回 ambiguous，提示用完整 ID 或更长标题 |

| check | evidence |
|---|---|
| 测试 | `TEST_DATABASE_URL=... go test -race ./...` 全包通过（新增 5 条回归用例 + DB 集成断言）；`go vet ./...` 干净；`gofmt -l` 无输出 |
| 镜像 | `a2a-agent-hub:test-20261220-f044aef`（manifest `sha256:9222790…`），导入 .102 containerd 成功 |
| .102 备份 | `/root/backup/a2a-hub-102-pre-ocr-fix-20261220-115840/deployment.yaml`（回滚镜像 `a2a-agent-hub:test-20261220-9ed0a08`） |
| .102 发布 | `kubectl diff` 仅镜像 tag；apply 后 rollout `1/1`，Pod `a2a-agent-hub-dff69c5cb-5rgx4` Running、restarts=0 |
| 入口与数据 | `/api/auth/config` 返回 `version=test-20261220-f044aef`；`/healthz`、`/readyz`、首页 200；`schema_migrations=11`（无新迁移），`users=1 agents=2 conversations=0`；Lark bot `cli_a8d2473d27b0d00c` 启动 |
| .49 | 未发布（仅用户明确要求时发布生产） |
| 待验收 | 真实飞书会话中目视确认 session 卡片/切换/`/new` 行为 |
| 回滚 | `.102` 镜像改回 `a2a-agent-hub:test-20261220-9ed0a08` 并 apply；无数据库迁移需回滚 |

## 飞书 Session 管理发布生产 .49（2026-12-20）

用户明确要求「.49 发布」。代码 `f044aef`（含 ocr 审查修复），生产镜像 `10.82.64.172:5000/ops/a2a-agent-hub:f044aef`（push digest `sha256:8b1907be…`），清单引用不带端口 `10.82.64.172/ops/a2a-agent-hub:f044aef`。

| check | evidence |
|---|---|
| 部署前备份 | `/root/backup/a2a-hub-prod-pre-session-20261220-120120/`：`pre.dump`（218163 bytes，PGDMP，`pg_restore --list` 可读，384 TOC）、`deployment.yaml`、`configmap.yaml`、`40-workloads.yaml`、`90-verify-a2a-hub.sh`、`counts.txt=11\|2\|9\|1\|9\|44\|22` |
| 备份时状态 | 旧镜像 `...:3c3214e`，Pod `a2a-agent-hub-58bd47fd79-5kgvh` 1/1 Running、restarts=0；`schema_migrations=11` |
| 清单变更 | `40-workloads.yaml` 镜像 tag `3c3214e`→`f044aef`；`90-verify-a2a-hub.sh` 默认 `EXPECTED_IMAGE_TAG`→`f044aef`；两份旧文件已备份 |
| kubectl diff | 仅镜像 tag（及 generation 22→23），无其他资源变更 |
| 发布 | `kubectl apply -f 40-workloads.yaml` 成功；rollout `1/1`，Pod `a2a-agent-hub-67b58db96-zrbp8` Running、restarts=0；`Recreate` 单副本 |
| 验收脚本 | `90-verify-a2a-hub.sh` **PASS=42 FAIL=1**，唯一 FAIL 仍为既有 Lark 绑定 4≠7 漂移（9 个 active Agent、绑定 4 个），与本次变更无关 |
| 入口与数据 | `http://10.82.57.49:30094/api/auth/config` 返回 `version=f044aef`；`/healthz`、`/readyz`、首页 200；DB `schema_migrations=11` 不变、`users=2 agents=9 agent_sources=1 conversations=9 messages=44 usage_events=22` 与备份前一致；Lark bot `cli_aa2d23cf78f81bc6`（ws）启动 |
| 迁移 | 无新迁移（本次为纯代码/清单变更） |
| .102 | 已发布 `test-20261220-f044aef`（见上条记录），与 .49 同为 `f044aef` 代码 |
| 待验收 | 真实飞书会话中目视确认 `/sessions` 卡片、按钮切换、`/session`、`/new` 全量清空行为 |
| 回滚 | 将 `40-workloads.yaml` 镜像 tag 改回 `3c3214e` 并 apply（旧镜像仍在 registry）；必要时用备份 `pre.dump` 恢复 DB；无迁移需回滚 |
