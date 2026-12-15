#!/usr/bin/env bash
# End-to-end smoke test for a2a-agent-hub.
#
# Builds the real binaries, starts the hub server and the dev A2A agent, then
# drives the documented HTTP API: health, dev login, add agent (card resolve),
# SSE chat, personal access token, and mcp-smoke against /mcp.
#
# Usage:
#   scripts/smoke.sh                 # full run, temp dir cleaned up
#   SMOKE_KEEP=1 scripts/smoke.sh    # keep temp dir with logs/artifacts
#   SMOKE_HUB_PORT=18788 SMOKE_AGENT_PORT=9999 scripts/smoke.sh
#   SMOKE_DATABASE_URL=postgres://... scripts/smoke.sh
#                                      # required: a disposable PostgreSQL DB
#   SMOKE_DB_RESET=1 scripts/smoke.sh  # required: allows dropping the DB schema
#
# Exit codes: 0 pass, 1 failure (or API not implemented yet), 2 bad environment.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
# shellcheck disable=SC1091
source "$ROOT/scripts/goenv.sh"

HUB_PORT="${SMOKE_HUB_PORT:-18788}"
AGENT_PORT="${SMOKE_AGENT_PORT:-9999}"
HUB="http://127.0.0.1:${HUB_PORT}"
AGENT="http://127.0.0.1:${AGENT_PORT}"
KEEP="${SMOKE_KEEP:-0}"
if [[ -n "${SMOKE_WORKDIR:-}" ]]; then
  WORK="$SMOKE_WORKDIR"
  mkdir -p "$WORK"
else
  WORK="$(mktemp -d "${TMPDIR:-/tmp}/a2a-hub-smoke.XXXXXX")"
fi

BIN="$WORK/bin"
LOG="$WORK/log"
JAR="$WORK/cookies.txt"
mkdir -p "$BIN" "$LOG"

HUB_PID=""
AGENT_PID=""
CLEANED=0
CSRF=""
AGENT_ID=""
CONVERSATION_ID=""
TOKEN=""

say() { printf '\n==> %s\n' "$*"; }
ok() { printf '  ok  %s\n' "$*"; }

cleanup() {
  local status=$?
  if [[ "$CLEANED" == "1" ]]; then
    return 0
  fi
  CLEANED=1
  for pid in "${HUB_PID:-}" "${AGENT_PID:-}"; do
    if [[ -n "$pid" ]] && kill -0 "$pid" 2>/dev/null; then
      kill "$pid" 2>/dev/null || true
      for _ in $(seq 1 30); do
        kill -0 "$pid" 2>/dev/null || break
        sleep 0.1
      done
      kill -9 "$pid" 2>/dev/null || true
    fi
  done

  if [[ $status -ne 0 && $status -ne 2 ]]; then
    echo
    ls -l "$LOG" >&2 2>/dev/null || true
    echo "--- hub log (tail) ---" >&2
    tail -n 60 "$LOG/hub.log" >&2 || true
    echo "--- dev-agent log (tail) ---" >&2
    tail -n 30 "$LOG/dev-agent.log" >&2 || true
    echo "--- artifacts ---" >&2
    echo "  $WORK" >&2
  fi

  if [[ "$KEEP" == "1" || ( $status -ne 0 && $status -ne 2 ) ]]; then
    echo "kept artifacts in $WORK" >&2
  else
    rm -rf "$WORK"
  fi
  exit "$status"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

fail() {
  echo "FAIL: $*" >&2
  exit 1
}

gap() {
  echo "FAIL: $*" >&2
  echo "GAP: the hub API this step needs is not available yet." >&2
  echo "     T1-T4 routes are still landing; the fixtures (dev-agent, dev-mcp, mcp-smoke) are healthy." >&2
  exit 1
}

wait_for() {
  local name=$1 url=$2 tries=${3:-150}
  for _ in $(seq 1 "$tries"); do
    if curl -fsS --max-time 1 "$url" >/dev/null 2>&1; then
      return 0
    fi
    sleep 0.2
  done
  fail "timed out waiting for $name at $url"
}

expect_ok_code() {
  local code=$1 path=$2
  case "$code" in
    2*) return 0 ;;
    404) gap "POST/GET $path returned 404" ;;
    401 | 403) fail "$path returned $code (auth/CSRF wiring problem)" ;;
    *) fail "$path returned HTTP $code: $(jq -c '{code,message,trace_id}' "$WORK/resp.json" 2>/dev/null || cat "$WORK/resp.json")" ;;
  esac
}

# post PATH JSON [csrf]
post() {
  local path=$1 body=$2 csrf=${3:-}
  local args=(-sS -X POST "$HUB$path" -H 'Content-Type: application/json'
    -b "$JAR" -c "$JAR" -o "$WORK/resp.json" -w '%{http_code}')
  [[ -n "$csrf" ]] && args+=(-H "X-CSRF-Token: $csrf")
  curl "${args[@]}" -d "$body"
}

# get PATH
get() {
  curl -sS "$HUB$1" -b "$JAR" -c "$JAR" -o "$WORK/resp.json" -w '%{http_code}'
}

assert_envelope_ok() {
  jq -e '.code == 0' "$WORK/resp.json" >/dev/null \
    || fail "unexpected envelope: $(jq -c '{code,message,trace_id}' "$WORK/resp.json" 2>/dev/null || head -c 300 "$WORK/resp.json")"
}

# ── environment preflight ────────────────────────────────────────────────────
say "preflight"
command -v curl >/dev/null || fail "curl is required"
command -v jq >/dev/null || fail "jq is required"
command -v openssl >/dev/null || fail "openssl is required"
if [[ -z "${SMOKE_DATABASE_URL:-}" ]]; then
  echo "FAIL: SMOKE_DATABASE_URL is required: use a disposable PostgreSQL/TimescaleDB database (SQLite is removed)" >&2
  exit 2
fi
if [[ "${SMOKE_DB_RESET:-}" != "1" ]]; then
  echo "FAIL: SMOKE_DB_RESET=1 is required: the smoke run drops and recreates the public schema of SMOKE_DATABASE_URL" >&2
  exit 2
fi
if curl -fsS --max-time 1 "$HUB/healthz" >/dev/null 2>&1; then
  fail "$HUB is already in use (set SMOKE_HUB_PORT)"
fi
if curl -fsS --max-time 1 "$AGENT/healthz" >/dev/null 2>&1; then
  fail "$AGENT is already in use (set SMOKE_AGENT_PORT)"
fi
ok "ports free (hub $HUB_PORT, agent $AGENT_PORT)"

# ── build ────────────────────────────────────────────────────────────────────
say "build binaries"
(
  cd "$ROOT"
  go build -trimpath -o "$BIN/server" ./cmd/server
  go build -trimpath -o "$BIN/dev-agent" ./cmd/dev-agent
  go build -trimpath -o "$BIN/dev-mcp" ./cmd/dev-mcp
  go build -trimpath -o "$BIN/mcp-smoke" ./cmd/mcp-smoke
  go build -trimpath -o "$BIN/dbadmin" ./cmd/dbadmin
)
ok "server, dev-agent, dev-mcp, mcp-smoke, dbadmin"

DATABASE_URL="$SMOKE_DATABASE_URL" "$BIN/dbadmin" -reset -require-timescaledb >/dev/null

# ── start fixtures ───────────────────────────────────────────────────────────
say "start dev-agent"
"$BIN/dev-agent" -addr "127.0.0.1:${AGENT_PORT}" -base-url "$AGENT" -log-level warn \
  >"$LOG/dev-agent.log" 2>&1 &
AGENT_PID=$!
wait_for "dev-agent" "$AGENT/healthz"
ok "dev-agent $AGENT"

say "start hub server (disposable PostgreSQL DB, AUTH_DEV_LOGIN=1)"
ENCRYPTION_KEY="$(openssl rand -base64 32)"
env \
  APP_ENV=development \
  APP_ADDR="127.0.0.1:${HUB_PORT}" \
  PUBLIC_BASE_URL="$HUB" \
  DATABASE_URL="$SMOKE_DATABASE_URL" \
  AUTH_DEV_LOGIN=1 \
  APP_ENCRYPTION_KEY="$ENCRYPTION_KEY" \
  A2A_ALLOW_PRIVATE_HOSTS=true \
  MCP_ALLOW_PRIVATE_HOSTS=true \
  MCP_PUBLIC_URL="$HUB/mcp" \
  LOG_LEVEL=info \
  "$BIN/server" >"$LOG/hub.log" 2>&1 &
HUB_PID=$!
wait_for "hub" "$HUB/healthz"
ok "hub $HUB"

say "GET /healthz"
code=$(curl -sS -o "$WORK/resp.json" -w '%{http_code}' "$HUB/healthz")
[[ "$code" == "200" ]] || fail "/healthz returned $code"
assert_envelope_ok
ok "$(jq -c .data "$WORK/resp.json")"

# ── dev login ────────────────────────────────────────────────────────────────
say "POST /api/auth/dev-login"
code=$(post "/api/auth/dev-login" '{"name":"smoke"}')
expect_ok_code "$code" "/api/auth/dev-login"
if jq -e '.code == 0' "$WORK/resp.json" >/dev/null 2>&1; then
  ok "dev login envelope ok"
else
  ok "dev login accepted (HTTP $code; body is not the JSON envelope)"
fi

say "GET /api/me"
code=$(get "/api/me")
[[ "$code" == "200" ]] || fail "/api/me returned $code"
if ! jq -e '.code == 0' "$WORK/resp.json" >/dev/null 2>&1; then
  gap "GET /api/me is answered by the SPA fallback, not the API (body: $(head -c 120 "$WORK/resp.json" | tr '\n' ' '))"
fi
assert_envelope_ok
CSRF=$(jq -r '.data.csrf_token // empty' "$WORK/resp.json")
if [[ -z "$CSRF" ]]; then
  CSRF=$(awk '$6 == "a2a_csrf" { print $7 }' "$JAR" | tail -n 1)
fi
[[ -n "$CSRF" ]] || fail "/api/me did not expose csrf_token and no a2a_csrf cookie was set"
ROLE=$(jq -r '.data.user.role' "$WORK/resp.json")
[[ "$ROLE" == "admin" ]] || fail "dev login user role is '$ROLE', want admin"
ok "user=$(jq -r '.data.user.id' "$WORK/resp.json") role=$ROLE csrf=${CSRF:0:8}…"

# ── agent create (card resolve) ──────────────────────────────────────────────
say "POST /api/agents (resolves dev-agent card)"
code=$(post "/api/agents" "$(jq -nc --arg u "$AGENT" \
  '{name:"Smoke Dev Agent", description:"created by scripts/smoke.sh", url:$u, auth:{type:"none"}}')" "$CSRF")
expect_ok_code "$code" "/api/agents"
assert_envelope_ok
AGENT_ID=$(jq -r '.data.id // empty' "$WORK/resp.json")
[[ -n "$AGENT_ID" ]] || fail "agent id missing in response"
STATUS=$(jq -r '.data.status' "$WORK/resp.json")
[[ "$STATUS" == "online" ]] || fail "agent status is '$STATUS', want online (card resolve failed)"
ok "agent=$AGENT_ID status=$STATUS skills=$(jq -r '[.data.skills[].id] | join(",")' "$WORK/resp.json")"

# ── conversation + SSE chat ──────────────────────────────────────────────────
say "POST /api/conversations"
code=$(post "/api/conversations" "$(jq -nc --arg a "$AGENT_ID" '{agent_id:$a,title:"smoke chat"}')" "$CSRF")
expect_ok_code "$code" "/api/conversations"
CONVERSATION_ID=$(jq -r '.data.id // empty' "$WORK/resp.json")
[[ -n "$CONVERSATION_ID" ]] || fail "conversation id missing"
ok "conversation=$CONVERSATION_ID"

say "POST /api/conversations/{id}/turns (SSE)"
code=$(curl -sS -N --max-time 60 -X POST "$HUB/api/conversations/${CONVERSATION_ID}/turns" \
  -H 'Content-Type: application/json' \
  -H "X-CSRF-Token: $CSRF" \
  -b "$JAR" -c "$JAR" \
  -D "$WORK/chat.headers" \
  -d '{"text":"hello smoke"}' \
  -o "$WORK/chat.sse" -w '%{http_code}') || fail "SSE request failed"
[[ "$code" == "200" ]] || gap "SSE turn returned HTTP $code"
grep -qi '^content-type: text/event-stream' "$WORK/chat.headers" || fail "turn response is not text/event-stream"
grep -q 'dev-agent' "$WORK/chat.sse" || fail "SSE stream did not contain dev-agent output: $(head -c 500 "$WORK/chat.sse")"
grep -Eq '"total_tokens"[: ]+192' "$WORK/chat.sse" || fail "SSE stream did not report total_tokens=192"
grep -Eq '"input_tokens"[: ]+128' "$WORK/chat.sse" || fail "SSE stream did not report input_tokens=128"
grep -Eq '"output_tokens"[: ]+64' "$WORK/chat.sse" || fail "SSE stream did not report output_tokens=64"
grep -Eq 'event:[[:space:]]*done' "$WORK/chat.sse" || fail "SSE stream did not end with a done event"
ok "streamed text + usage 128/64/192 + done"

# ── token + MCP smoke ────────────────────────────────────────────────────────
say "POST /api/credentials"
code=$(post "/api/credentials" '{"name":"smoke mcp","scopes":["agents:read","chat:write","tasks:read","mcp:tools"],"agent_ids":[]}' "$CSRF")
expect_ok_code "$code" "/api/credentials"
assert_envelope_ok
TOKEN=$(jq -r '.data.token // empty' "$WORK/resp.json")
[[ "$TOKEN" == ahub_* ]] || fail "credential response did not include an ahub_ token"
ok "token prefix=$(jq -r '.data.prefix' "$WORK/resp.json")"

say "mcp-smoke tools/list ($HUB/mcp)"
"$BIN/mcp-smoke" -url "$HUB/mcp" -token "$TOKEN" -timeout 60s >"$WORK/mcp-list.json" \
  || gap "mcp-smoke could not list tools on /mcp"
jq -e '.tools | map(.name) | index("list_agents") != null' "$WORK/mcp-list.json" >/dev/null \
  || gap "/mcp does not expose the core list_agents tool"
jq -e '.tools | map(.name) | index("send_message") != null' "$WORK/mcp-list.json" >/dev/null \
  || gap "/mcp does not expose the core send_message tool"
ok "tools=$(jq -r '[.tools[].name] | join(",")' "$WORK/mcp-list.json")"

say "mcp-smoke tools/call send_message"
ARGS=$(jq -nc --arg a "$AGENT_ID" '{agent:$a,message:"hello over mcp"}')
"$BIN/mcp-smoke" -url "$HUB/mcp" -token "$TOKEN" -tool send_message -args "$ARGS" -timeout 90s >"$WORK/mcp-call.json" \
  || gap "mcp-smoke send_message failed"
jq -e '.call.is_error == false' "$WORK/mcp-call.json" >/dev/null \
  || fail "send_message returned isError: $(jq -c '.call' "$WORK/mcp-call.json")"
MCP_TEXT="$(jq -r '(.call.text // "") + " " + ([.call.result | .. | strings] | join(" "))' "$WORK/mcp-call.json")"
case "$MCP_TEXT" in
  *dev-agent*) ;;
  *) fail "send_message result did not contain dev-agent output: ${MCP_TEXT:0:300}" ;;
esac
ok "MCP send_message returned dev-agent output"

# ── audit + usage ────────────────────────────────────────────────────────────
say "GET /api/audit"
code=$(get "/api/audit?limit=100")
[[ "$code" == "200" ]] || gap "/api/audit returned HTTP $code"
assert_envelope_ok
ACTIONS=$(jq -r '[.data.items[].action] | unique | join(",")' "$WORK/resp.json")
for want in auth.login.success agent.create credential.create mcp.tool.call; do
  case ",$ACTIONS," in
    *",$want,"*) ;;
    *) fail "audit is missing action '$want' (got: $ACTIONS)" ;;
  esac
done
ok "audit actions include login/agent/credential/mcp.tool.call"

say "GET /api/usage/summary"
code=$(get "/api/usage/summary")
[[ "$code" == "200" ]] || gap "/api/usage/summary returned HTTP $code"
assert_envelope_ok
TURNS=$(jq -r '.data.turns' "$WORK/resp.json")
TOKENS=$(jq -r '.data.total_tokens' "$WORK/resp.json")
[[ "$TURNS" -ge 1 ]] || fail "usage summary turns=$TURNS"
[[ "$TOKENS" -ge 192 ]] || fail "usage summary total_tokens=$TOKENS, want >=192"
ok "usage turns=$TURNS total_tokens=$TOKENS"

printf '\nSMOKE PASS\n'
