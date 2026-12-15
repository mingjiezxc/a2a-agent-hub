# OTLP conventions

The hub exports **traces and metrics** over OTLP/HTTP. Set
`OTEL_EXPORTER_OTLP_ENDPOINT` (for example `http://192.168.188.103:4318`).
An empty endpoint disables export; export failures never block a request.

## Resource

| attribute | value |
|---|---|
| `service.name` | `OTEL_SERVICE_NAME` (default `a2a-agent-hub`) |
| `service.version` | build version |
| `deployment.environment` | `APP_ENV` |

## Required attributes

These exact keys are required by the product spec and must be present on every
chat/tool span (empty string when unknown):

| attribute | example | notes |
|---|---|---|
| `user_id` | `u_01J...` | hub user id (not Lark open_id) |
| `agent_id` | `ag_01J...` | hub agent id |
| `tool.name` | `web_search` | MCP or agent-reported tool span |
| `tool.source` | `mcp` / `agent` / `lark` | where the call was observed |
| `tool.names` | `web_search,http` | aggregate list on `chat.turn` (non-enumerable labels) |
| `tool.status` | `ok` / `error` | |
| `gen_ai.usage.input_tokens` | `128` | only when reported |
| `gen_ai.usage.output_tokens` | `64` | only when reported |
| `gen_ai.usage.total_tokens` | `192` | only when reported |
| `gen_ai.usage.source` | `reported` / `unknown` | never estimate |

Additional context: `lark.open_id`, `lark.app_id`, `lark.chat_id`,
`a2a.task_id`, `a2a.context_id`, `a2a.transport`, `agent.url`, `chat.source`,
`mcp.server`, `lark.message_id`.

## Span names

| span | when |
|---|---|
| `chat.turn` | one user/agent turn (root for web/Lark/MCP chat) |
| `a2a.resolve_card` | card fetch/refresh |
| `a2a.send_streaming_message` | outbound A2A streaming call |
| `mcp.authenticate` | PAT verification on `/mcp` |
| `mcp.tool.call` | core or upstream MCP tool invocation |
| `agent.tool` | a tool reported by the agent for one turn (carries user_id/agent_id/tool.*) |

Lark bot handling and OAuth are audited in PostgreSQL (`audit_logs`); dedicated
Lark/auth spans are not emitted in v0.1. Lark card updates are logged, not
exported as a metric.

## Propagation

- Outbound A2A HTTP requests carry W3C `traceparent`/`tracestate`, plus
  `x-a2a-hub-user-id`, `x-a2a-hub-agent-id`, `x-a2a-hub-turn-id`.
- Message metadata carries the same identifiers under `a2a_hub` (see
  `docs/api-contract.md`), so an instrumented agent can attach its own spans to
  the same trace.
- Upstream MCP calls get `traceparent` when the server accepts headers.

## Metrics

| metric | type | attributes |
|---|---|---|
| `chat_turns_total` | counter | `agent_id`, `source`, `status`, `user_id` (optional) |
| `chat_turn_duration_seconds` | histogram | `agent_id`, `source` |
| `gen_ai_tokens_total` | counter | `agent_id`, `type=input\|output\|total`, `user_id` (optional) |
| `mcp_tool_calls_total` | counter | `agent_id`, `tool`, `status`, `user_id` (optional) |

`user_id` on metrics is controlled by `OTEL_METRIC_USER_LABELS` (default `true`).
Disable it if the user count is large and cardinality matters; traces still keep
`user_id`.

## Usage parsing

The hub looks for usage on A2A `Task`, `TaskStatusUpdateEvent`,
`TaskArtifactUpdateEvent` and `Message` metadata:

1. `metadata.a2a_hub.usage.{input_tokens,output_tokens,total_tokens}`
2. kagent: `metadata["https://kagent.dev/extensions/usage/v1"]`
   (`inputTokens`, `outputTokens`, `reasoningTokens`, `totalTokens`) or
   `metadata["kagent.dev/a2a/usage"]` (`promptTokenCount`,
   `candidatesTokenCount`, `thoughtsTokenCount`, `totalTokenCount`)
3. `metadata.usage` / `metadata.token_usage` / `metadata.tokens`
4. flat `prompt_tokens` / `completion_tokens` / `total_tokens`
5. `gen_ai.usage.input_tokens` / `gen_ai.usage.output_tokens`

The kagent extension carries task-lifetime totals and wins over its
per-response key when both are present. Reasoning tokens are added to
`output_tokens` because the hub's usage model has no separate field. Before a
cumulative report reaches the stored message, `usage_events` or the OTLP
export, the hub subtracts the usage already recorded for the earlier turns of
the same task, so live frames, the chat page, summaries and counters all stay
per-turn. The per-response key is a single-model-response fallback; without the
extension a turn with several model calls can be under-reported. If the prior
lookup fails, that turn is recorded as unknown rather than risking a double
count on the next resume; deleting the conversation also clears the turns rows
the lookup joins on, so a task resumed after that delete is treated as new.

Tools are read from `metadata.a2a_hub.tools`, `metadata.tools`, or
`metadata.tool_calls` (`[{name,status,duration_ms}]`), and from data parts
marked `kagent.dev/a2a/part-type: function_call|function_response` (a response
records `ok` with a duration; a call without one records `called`).

Anything absent is recorded as unknown with zero tokens; the hub does not
estimate.
