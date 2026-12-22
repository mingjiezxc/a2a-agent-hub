import { pendingInputSchema, type Artifact, type PendingInput, type ToolCall, type Usage } from './schemas'

/**
 * Incremental server-sent events parser (WHATWG event stream subset):
 * handles split chunks, CRLF/CR/LF line endings, comments/heartbeats,
 * multi-line `data:` fields and the `event:` field.
 */
export interface SseFrame {
  event: string
  data: string
  id: string
}

export interface SseParserOptions {
  onEvent: (frame: SseFrame) => void
  onComment?: (comment: string) => void
}

export interface SseParser {
  feed: (chunk: string) => void
  end: () => void
  reset: () => void
}

export function createSseParser(options: SseParserOptions): SseParser {
  let buffer = ''
  let eventName = ''
  let dataLines: string[] = []
  let lastId = ''

  function nextLine(): string | null {
    if (!buffer) return null
    const index = buffer.search(/[\r\n]/)
    if (index === -1) return null
    const char = buffer[index]
    // A trailing CR may be the first half of CRLF; wait for the next chunk.
    if (char === '\r' && index === buffer.length - 1) return null
    const consume = char === '\r' && buffer[index + 1] === '\n' ? 2 : 1
    const line = buffer.slice(0, index)
    buffer = buffer.slice(index + consume)
    return line
  }

  function dispatch(): void {
    if (!dataLines.length) {
      eventName = ''
      lastId = ''
      return
    }
    const data = dataLines.join('\n')
    const frame: SseFrame = {
      event: eventName || 'message',
      data,
      id: lastId,
    }
    eventName = ''
    dataLines = []
    lastId = ''
    options.onEvent(frame)
  }

  function handleLine(line: string): void {
    if (line === '') {
      dispatch()
      return
    }
    if (line.startsWith(':')) {
      options.onComment?.(line.slice(1).trimStart())
      return
    }
    const colon = line.indexOf(':')
    const field = colon === -1 ? line : line.slice(0, colon)
    let value = colon === -1 ? '' : line.slice(colon + 1)
    if (value.startsWith(' ')) value = value.slice(1)
    switch (field) {
      case 'event':
        eventName = value
        break
      case 'data':
        dataLines.push(value)
        break
      case 'id':
        if (!value.includes('\0')) lastId = value
        break
      case 'retry':
        break
      default:
        break
    }
  }

  return {
    feed(chunk: string) {
      buffer += chunk
      let line = nextLine()
      while (line !== null) {
        handleLine(line)
        line = nextLine()
      }
    },
    end() {
      if (buffer) {
        const remaining = buffer
        buffer = ''
        handleLine(remaining)
      }
      dispatch()
    },
    reset() {
      buffer = ''
      eventName = ''
      dataLines = []
      lastId = ''
    },
  }
}

/* ── turn events ────────────────────────────────────────────────────────── */

export interface TurnStartEvent {
  type: 'turn.start'
  turnId: string
  messageId: string
  conversationId: string
  traceId: string
  taskId: string
  contextId: string
  state: string
}

export interface TurnStatusEvent {
  type: 'status'
  state: string
  detail: string
}

export interface TurnDeltaEvent {
  type: 'delta'
  text: string
}

export interface TurnThoughtEvent {
  type: 'thought'
  text: string
}

export interface TurnArtifactEvent extends Artifact {
  type: 'artifact'
}

export interface TurnToolEvent extends ToolCall {
  type: 'tool'
}

export interface TurnUsageEvent extends Usage {
  type: 'usage'
}

export interface TurnDoneEvent {
  type: 'done'
  turnId: string
  messageId: string
  traceId: string
  taskId: string
  contextId: string
  state: string
  text: string
  thoughts: string
  usage: Usage | null
  tools: ToolCall[]
  pendingInput: PendingInput | null
}

export interface TurnErrorEvent {
  type: 'error'
  code: number
  message: string
  traceId: string
}

export type TurnEvent =
  | TurnStartEvent
  | TurnStatusEvent
  | TurnDeltaEvent
  | TurnThoughtEvent
  | TurnArtifactEvent
  | TurnToolEvent
  | TurnUsageEvent
  | TurnDoneEvent
  | TurnErrorEvent

function asRecord(value: unknown): Record<string, unknown> | null {
  if (typeof value !== 'object' || value === null || Array.isArray(value)) return null
  return value as Record<string, unknown>
}

function readString(record: Record<string, unknown>, ...keys: string[]): string {
  for (const key of keys) {
    const value = record[key]
    if (typeof value === 'string') return value
  }
  return ''
}

function readNumber(record: Record<string, unknown>, ...keys: string[]): number | undefined {
  for (const key of keys) {
    const value = record[key]
    if (typeof value === 'number' && Number.isFinite(value)) return value
    if (typeof value === 'string' && value.trim() && Number.isFinite(Number(value))) {
      return Number(value)
    }
  }
  return undefined
}

function parseJSONData(data: string): unknown {
  const trimmed = data.trim()
  if (!trimmed) return null
  try {
    return JSON.parse(trimmed) as unknown
  } catch {
    return data
  }
}

function readUsage(value: unknown): Usage | null {
  const record = asRecord(value)
  if (!record) return null
  return {
    input_tokens: readNumber(record, 'input_tokens', 'inputTokens') ?? 0,
    output_tokens: readNumber(record, 'output_tokens', 'outputTokens') ?? 0,
    total_tokens:
      readNumber(record, 'total_tokens', 'totalTokens') ??
      (readNumber(record, 'input_tokens', 'inputTokens') ?? 0) +
        (readNumber(record, 'output_tokens', 'outputTokens') ?? 0),
    source: readString(record, 'source', 'usage_source') || 'unknown',
  }
}

function readToolPayload(value: unknown): ToolCall['args'] {
  if (value === null || value === undefined) return undefined
  if (typeof value === 'string') return value
  if (typeof value === 'object') return value as Record<string, unknown>
  return JSON.stringify(value)
}

function readTool(value: unknown): ToolCall | null {
  const record = asRecord(value)
  if (!record) return null
  const name = readString(record, 'name', 'tool', 'tool_name')
  if (!name) return null
  return {
    id: readString(record, 'id'),
    name,
    status: readString(record, 'status') || 'running',
    source: readString(record, 'source'),
    duration_ms: readNumber(record, 'duration_ms', 'durationMs') ?? null,
    args: readToolPayload(record.args ?? record.arguments ?? record.params),
    result: readToolPayload(record.result ?? record.response ?? record.output),
    error: readString(record, 'error', 'error_message') || undefined,
  }
}

function readArtifact(value: unknown): Artifact | null {
  const record = asRecord(value)
  if (!record) return null
  const artifact: Artifact = {
    name: readString(record, 'name'),
    mime: readString(record, 'mime', 'mime_type'),
    text: readString(record, 'text'),
    url: readString(record, 'url'),
  }
  if (!artifact.name && !artifact.text && !artifact.url) return null
  return artifact
}

const START_TYPES = new Set(['turn.start', 'turn_start', 'turn.start'])
const STATUS_TYPES = new Set(['status', 'turn.status', 'turn_status'])

/**
 * Maps one SSE frame to a typed turn event. Unknown event names return null so
 * forward-compatible additions never break the stream. Payloads are normalized
 * defensively because the event DTOs are not frozen in docs/api-contract.md.
 */
export function parseTurnEvent(frame: SseFrame): TurnEvent | null {
  const payload = parseJSONData(frame.data)
  const record = asRecord(payload)
  const explicitType = record ? readString(record, 'type') : ''

  let name = frame.event || 'message'
  if (name === 'message' && explicitType) name = explicitType
  if (START_TYPES.has(name)) {
    const data = record ?? {}
    return {
      type: 'turn.start',
      turnId: readString(data, 'turn_id', 'turnId', 'id'),
      messageId: readString(data, 'message_id', 'messageId'),
      conversationId: readString(data, 'conversation_id', 'conversationId'),
      traceId: readString(data, 'trace_id', 'traceId'),
      taskId: readString(data, 'task_id', 'taskId'),
      contextId: readString(data, 'context_id', 'contextId'),
      state: readString(data, 'state', 'status'),
    }
  }
  if (STATUS_TYPES.has(name)) {
    const data = record ?? {}
    return {
      type: 'status',
      state: readString(data, 'state', 'status'),
      detail: readString(data, 'detail', 'message'),
    }
  }
  if (name === 'delta' || name === 'turn.delta' || name === 'turn_delta') {
    if (typeof payload === 'string') return { type: 'delta', text: payload }
    const data = record ?? {}
    return {
      type: 'delta',
      text: readString(data, 'text', 'delta', 'content'),
    }
  }
  if (name === 'thought' || name === 'turn.thought') {
    if (typeof payload === 'string') return { type: 'thought', text: payload }
    const data = record ?? {}
    return {
      type: 'thought',
      text: readString(data, 'text', 'thought', 'content'),
    }
  }
  if (name === 'artifact' || name === 'turn.artifact') {
    const data = record ?? {}
    const artifact = readArtifact(data.artifact ?? data)
    return artifact ? { type: 'artifact', ...artifact } : null
  }
  if (name === 'tool' || name === 'turn.tool') {
    const data = record ?? {}
    const tool = readTool(data.tool ?? data)
    return tool ? { type: 'tool', ...tool } : null
  }
  if (name === 'usage' || name === 'turn.usage') {
    const data = record ?? {}
    const usage = readUsage(data.usage ?? data)
    return usage ? { type: 'usage', ...usage } : null
  }
  if (name === 'done' || name === 'turn.done' || name === 'turn_done') {
    const data = record ?? {}
    const message = asRecord(data.message)
    const usage = readUsage(data.usage ?? message?.usage)
    const rawTools = data.tools ?? message?.tools
    const tools = Array.isArray(rawTools)
      ? rawTools.map(readTool).filter((tool): tool is ToolCall => tool !== null)
      : []
    return {
      type: 'done',
      turnId: readString(data, 'turn_id', 'turnId'),
      messageId: readString(data, 'message_id', 'messageId'),
      traceId: readString(data, 'trace_id', 'traceId'),
      taskId: readString(data, 'task_id', 'taskId'),
      contextId: readString(data, 'context_id', 'contextId'),
      state: readString(data, 'state', 'status'),
      text: readString(data, 'text', 'content') || (message ? readString(message, 'content') : ''),
      thoughts:
        readString(data, 'thoughts') || (message ? readString(message, 'thoughts') : ''),
      usage,
      tools,
      pendingInput: parsePendingInput(data.pending_input),
    }
  }
  if (name === 'error' || name === 'turn.error') {
    const data = record ?? {}
    return {
      type: 'error',
      code: readNumber(data, 'code') ?? 1008,
      message:
        readString(data, 'message', 'detail') ||
        (typeof payload === 'string' ? payload : '') ||
        '对话执行失败',
      traceId: readString(data, 'trace_id', 'traceId'),
    }
  }
  return null
}

function parsePendingInput(value: unknown): PendingInput | null {
  if (value === null || value === undefined) return null
  const parsed = pendingInputSchema.safeParse(value)
  return parsed.success ? parsed.data : null
}
