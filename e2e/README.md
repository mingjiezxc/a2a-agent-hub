# End-to-end tests

Playwright suite that runs the real hub server (`cmd/server`), the real
fixtures (`cmd/dev-agent`, `cmd/dev-mcp`) and the MCP client CLI
(`cmd/mcp-smoke`) against a throwaway SQLite database.

## What is covered

| Spec | Needs browser | Covers |
|---|---|---|
| `tests/dev-agent.spec.ts` | no | A2A 1.0 card, streaming deltas, fixed usage/tool metadata, `input_required` + resume, `/error`, cancellation |
| `tests/dev-mcp.spec.ts` | no | Streamable HTTP MCP `echo`/`add` via `mcp-smoke` (list, call, error exits) |
| `tests/hub.spec.ts` | no | dev login → add agent (card resolved) → SSE chat (delta/usage/tool/done) → persisted message → create PAT → `mcp-smoke` on `/mcp` (list/card/send_message) → audit rows → usage summary → 401 checks |
| `tests/hub-ui.spec.ts` | yes | SPA shell renders without page errors; authenticated route smoke (`E2E_UI=1`) |

The workflow tests call the documented HTTP API with Playwright's request
context, so they do not depend on the console's DOM. Browser checks skip
automatically when Chromium is absent (the API suite still runs).

## Run

```bash
cd e2e
pnpm install                 # once
pnpm exec playwright install chromium   # only if ~/.cache/ms-playwright has none
pnpm test                    # API + fixture suite
E2E_UI=1 pnpm test           # add authenticated console route checks
```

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

## Current integration gaps

`tests/hub.spec.ts` targets the contract in `docs/api-contract.md`. Until T1–T4
register their routes in `cmd/server/main.go` (auth/dev-login, agents,
conversations/turns SSE, credentials, `/mcp`, audit, usage) the hub tests fail
with a clear HTTP status/message. The fixture suites (`dev-agent`,
`dev-mcp`) run today and are the fastest signal that the A2A/MCP fixtures are
healthy. `scripts/smoke.sh` provides the same checks from a shell.
