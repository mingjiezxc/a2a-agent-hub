/** Minimal Server-Sent Events parser (text/event-stream). */

export interface SSEEvent {
  event: string
  data: string
  id?: string
  /** Raw block including field lines, for debugging. */
  raw: string
}

/**
 * Parses a complete SSE body. Incomplete trailing blocks are ignored, which is
 * what callers want for buffered responses. Streaming callers pass complete
 * blocks only.
 */
export function parseSSE(body: string): SSEEvent[] {
  const normalized = body.replace(/\r\n/g, '\n')
  const events: SSEEvent[] = []
  for (const block of normalized.split('\n\n')) {
    if (!block.trim()) continue
    let event = 'message'
    let id: string | undefined
    const data: string[] = []
    for (const line of block.split('\n')) {
      if (line.startsWith(':')) continue // comment / heartbeat
      const sep = line.indexOf(':')
      const field = sep === -1 ? line : line.slice(0, sep)
      let value = sep === -1 ? '' : line.slice(sep + 1)
      if (value.startsWith(' ')) value = value.slice(1)
      switch (field) {
        case 'event':
          event = value
          break
        case 'data':
          data.push(value)
          break
        case 'id':
          id = value
          break
      }
    }
    if (data.length === 0) continue
    events.push({ event, data: data.join('\n'), id, raw: block })
  }
  return events
}

export interface ParsedJSONEvent {
  event: string
  json: unknown
  rawData: string
}

/** Parses every SSE event whose data is JSON; non-JSON frames are skipped. */
export function parseJSONEvents(events: SSEEvent[]): ParsedJSONEvent[] {
  const out: ParsedJSONEvent[] = []
  for (const ev of events) {
    try {
      out.push({ event: ev.event, json: JSON.parse(ev.data), rawData: ev.data })
    } catch {
      // Not JSON (e.g. plain-text error frames); keep it out of the typed list.
    }
  }
  return out
}

/** Recursively collects every value for `key` anywhere in a JSON value. */
export function findAll(node: unknown, key: string, acc: unknown[] = []): unknown[] {
  if (node === null || typeof node !== 'object') return acc
  if (Array.isArray(node)) {
    for (const item of node) findAll(item, key, acc)
    return acc
  }
  for (const [k, v] of Object.entries(node as Record<string, unknown>)) {
    if (k === key) acc.push(v)
    findAll(v, key, acc)
  }
  return acc
}

/** Collects all strings anywhere in a JSON value (for loose text assertions). */
export function allStrings(node: unknown, acc: string[] = []): string[] {
  if (typeof node === 'string') {
    acc.push(node)
    return acc
  }
  if (node === null || typeof node !== 'object') return acc
  if (Array.isArray(node)) {
    for (const item of node) allStrings(item, acc)
    return acc
  }
  for (const v of Object.values(node as Record<string, unknown>)) allStrings(v, acc)
  return acc
}

/** Concatenates text-ish fields from stream delta payloads. */
export function deltaText(json: unknown): string {
  if (typeof json === 'string') return json
  if (json && typeof json === 'object') {
    const obj = json as Record<string, unknown>
    for (const key of ['text', 'delta', 'content', 'message']) {
      const v = obj[key]
      if (typeof v === 'string') return v
    }
    // Common nesting: { data: { text } } or { delta: { text } }
    for (const key of ['data', 'delta', 'payload']) {
      const nested = obj[key]
      if (nested && typeof nested === 'object') {
        const text = deltaText(nested)
        if (text) return text
      }
    }
  }
  return ''
}
