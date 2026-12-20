# End-to-end tests

Playwright suite that runs the real hub server (`cmd/server`), the real
fixtures (`cmd/dev-agent`, `cmd/dev-mcp`) and the MCP client CLI
(`cmd/mcp-smoke`) against a throwaway PostgreSQL database (`a2a_hub_e2e`, TimescaleDB-enabled).

## What is covered

| Spec | Needs browser | Covers |
|---|---|---|
| `tests/dev-agent.spec.ts` | no | A2A 1.0 card, streaming deltas, fixed usage/tool metadata, `input_required` + resume, `/error`, cancellation |
| `tests/dev-mcp.spec.ts` | no | Streamable HTTP MCP `echo`/`add` via `mcp-smoke` (list, call, error exits) |
| `tests/hub.spec.ts` | no | **16 API cases**: dev login → add agent (card resolved) → SSE chat (delta/usage/tool/done) → persisted message → create PAT → `mcp-smoke` on `/mcp` (list/card/send_message) → audit rows → usage summary → unauthenticated 401 → MCP smoke binary; plus the ACL/bindings regressions: **lark bindings round-trip** (create `enabled:false`, console PATCH body with `app_id`/`agent_ids`/`brand`, clear bindings, enable-without-bindings 400, no real WS), **agent access lists round-trip** (restricted + allow admin, GET readback, overlap 400), **user picker** (`GET /api/users` items contain the admin), **user groups drive the agent ACL** (create default group with a member, group entries round-trip, same-group-in-both-lists 400, a fresh dev user joins the default group on creation, delete cascades), **user management** (role promote/demote, disable revokes the target session, self-demotion 400, invalid role 400, unknown user 404), **audit `agent.access.update`** |
| `tests/console.spec.ts` | yes, `E2E_UI=1` | Full console page audit: every route (`/`, `/agents`, `/agents/:id`, `/kagent`, `/lark`, `/credentials`, `/groups`, `/users`, `/audit`, `/observability`, `/settings`, unknown → 404 page) renders with no `pageerror`/`console.error`; anonymous routes redirect to `/login`; agents create/edit/delete; chat send/rename/delete; fake Lark app edit-save through PATCH with multi-agent bindings and test-message error surfacing; access panel save (`PUT .../access`, including `allow_group_ids`) plus the `受限` badge on `/agents`; **user group lifecycle** (create with the default flag and a member, assign the group to an agent allow list, delete it with the cascade warning); credentials create/reveal/revoke; audit filter + CSV export sync; observability preset windows; settings theme + health |
| `tests/hub-ui.spec.ts` | yes | SPA shell serves and renders the app root without page errors; authenticated route smoke for `/agents`, `/kagent`, `/credentials`, `/audit` (`E2E_UI=1`) |

The API workflow tests call the documented HTTP API with Playwright's request
context, so they do not depend on the console's DOM. `console.spec.ts` and the
authenticated `hub-ui` case auto-skip unless `E2E_UI=1`, and every browser spec
skips when Chromium is absent, so `pnpm test` stays green on machines without a
browser (the API suites still run).

## Access-control coverage boundary

Group membership is the authorization unit for default groups: a fresh dev
login is created once per run (the dev-login endpoint is rate limited) and the
suite asserts it joined the default group; member-level gating of an agent stays
with the Go/Vitest suites below.


Browser E2E runs as a dev-login **admin**, and admins bypass the per-agent ACL.
Member gating (403 responses, hidden navigation, revoked-agent composer state)
is therefore covered by the web Vitest suite (`AgentAccessPanel.test.tsx` and
related component tests) plus the Go handler/service tests
(`internal/agents`, `internal/chat`, `internal/mcp`), not by a browser fixture.

The real Feishu side is likewise out of reach for Playwright: `/agents`,
`/agent` and the "no access" reply to a denied member are bot event handlers,
covered by `internal/lark` handler tests. Verify them manually in a Feishu
tenant (DM the bot, switch agents, and deny a member) before a release.

## Run

```bash
cd e2e
pnpm install                            # once
# PG-backed run (required): E2E_DATABASE_URL points at a disposable PG database
E2E_DATABASE_URL="postgres://a2a_hub:a2a_hub@127.0.0.1:15432/a2a_hub_test?sslmode=disable" pnpm test
pnpm exec playwright install chromium   # only if ~/.cache/ms-playwright has none
pnpm test                               # API + fixture suite (no browser needed)
E2E_UI=1 pnpm test                      # add the console page audit + authenticated UI smoke
E2E_UI=1 pnpm exec playwright test tests/console.spec.ts
```

Before the browser cases (`E2E_UI=1`), rebuild the console bundle the hub
embeds:

```bash
make web    # runs `pnpm -C web build` into internal/webui/dist
```

`internal/webui/dist` is generated and git-ignored; a stale bundle makes the
page-audit assertions fail even when the backend is correct.

Playwright starts the servers itself (see `playwright.config.ts`):

* hub: `127.0.0.1:18789`, temp DB in `$TMPDIR/a2a-hub-e2e-*`, `AUTH_DEV_LOGIN=1`,
  fresh `APP_ENCRYPTION_KEY`, private agent/MCP hosts allowed;
* `dev-agent`: `127.0.0.1:9999`, advertised a2a URL
  `http://127.0.0.1:9999` (card interface at `/invoke`);
* `dev-mcp`: `127.0.0.1:9998/mcp`.

Binaries are built into `e2e/.tmp/bin` by `e2e/scripts/build.sh`. Override ports
with `E2E_HUB_PORT`, `E2E_DEV_AGENT_PORT`, `E2E_DEV_MCP_PORT` (and matching
`E2E_*_URL`), pin the DB with `E2E_DATA_DIR`, or disable everything with
`E2E=0`.

Suggested root Makefile target (root owns the Makefile):

```make
e2e:
	cd e2e && pnpm install && pnpm test
```

## Known gaps

* Real Lark long-connection behaviour (streaming cards, `/agents`, `/agent`,
  denied-member replies) needs a live Feishu tenant; Playwright only exercises
  the console and HTTP API against fake, disabled apps.
* `E2E_UI=1` requires both Chromium and a freshly built `internal/webui/dist`
  (`make web`); the API suites do not.
* The hub E2E database is disposable, so assertions only cover rows created by
  the workflow itself (for example the `agent.access.update` audit rows).
