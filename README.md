# A2A Agent Hub

Self-hosted control plane for **A2A (Agent2Agent)** agents: a Go server + React
console that adds Lark OAuth login and audit, streaming web chat, Lark bot
streaming cards, personal API tokens and an MCP gateway, with OTLP telemetry
keyed by `user_id` / `agent_id` / tool / token usage.

> Status: under active construction. See `docs/api-contract.md` and
> `docs/otlp-conventions.md` for the frozen interfaces.

## Features

- **A2A agents** — add an agent by URL, resolve its Agent Card, inspect skills
  and interfaces, and chat over streaming A2A (v1.0, best-effort v0.3).
- **Lark OAuth** — sign in with a Lark/Feishu app; sessions, CSRF, roles and a
  full auth audit trail.
- **Lark bots** — register app credentials, bind an app bot to an agent, receive
  messages over long connection (or webhook), and stream replies into a CardKit
  card with a typewriter effect.
- **Personal tokens + MCP** — users create scoped personal access tokens and
  connect any MCP client to `/mcp` to talk to agents and call upstream MCP tools
  linked to an agent.
- **OTLP** — traces and metrics for chat turns, A2A calls, card updates, MCP
  tool calls and logins, with `user_id`, `agent_id`, `tool.name` and
  `gen_ai.usage.*` attributes.

## Quick start (development)

```bash
cp .env.example .env
# fill APP_ENCRYPTION_KEY: openssl rand -base64 32
make web          # build the React console
make dev          # run Go server with the built UI on :8788
```

`AUTH_DEV_LOGIN=1` exposes a local-only dev login button so the console can be
used without a Lark app. Never enable it in production.

## Documentation

- [API contract](docs/api-contract.md)
- [OTLP conventions](docs/otlp-conventions.md)
- [Lark setup](docs/lark-setup.md)
- [Deployment](docs/deployment.md)
- [Verification](docs/verification.md)

## Repository layout

```
cmd/server          Go HTTP server (API + SSE + MCP + embedded web)
internal/           auth, a2a, chat, lark, mcp, telemetry, db, ...
web/                React 19 + Vite console
migrations/         SQLite schema
deploy/             Docker, compose, nginx
docs/               contracts and runbooks
```

## License

Apache-2.0.
