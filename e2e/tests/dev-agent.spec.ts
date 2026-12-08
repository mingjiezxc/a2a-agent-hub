import { expect, test, type APIRequestContext } from '@playwright/test'

import { devAgentURL, e2eDisabled } from '../env'
import { findAll, parseJSONEvents, parseSSE, type ParsedJSONEvent } from '../lib/sse'

test.skip(e2eDisabled, 'E2E=0 disables the end-to-end suite')

const A2A_HEADERS = { 'Content-Type': 'application/json', 'A2A-Version': '1.0' }

interface StreamIDs {
  taskId?: string
  contextId?: string
}

function rpc(id: string, method: string, params: unknown): Record<string, unknown> {
  return { jsonrpc: '2.0', id, method, params }
}

async function streamMessage(
  request: APIRequestContext,
  text: string,
  ids: StreamIDs = {},
): Promise<{ body: string; events: ParsedJSONEvent[] }> {
  const message: Record<string, unknown> = {
    messageId: `e2e-${Date.now()}-${Math.random().toString(16).slice(2)}`,
    role: 'ROLE_USER',
    parts: [{ text }],
  }
  if (ids.taskId) message.taskId = ids.taskId
  if (ids.contextId) message.contextId = ids.contextId

  const res = await request.post(`${devAgentURL}/invoke`, {
    headers: A2A_HEADERS,
    data: rpc('e2e-stream', 'SendStreamingMessage', { message }),
    timeout: 30_000,
  })
  expect(res.status()).toBe(200)
  expect(res.headers()['content-type'] ?? '').toContain('text/event-stream')
  const body = await res.text()
  const events = parseJSONEvents(parseSSE(body))
  expect(events.length).toBeGreaterThan(0)
  return { body, events }
}

function results(events: ParsedJSONEvent[]): any[] {
  return events
    .map((ev) => (ev.json as any)?.result)
    .filter((result) => result && typeof result === 'object')
}

function lastTaskState(results_: any[]): string | undefined {
  for (let i = results_.length - 1; i >= 0; i--) {
    const state = results_[i].statusUpdate?.status?.state
    if (state) return state
  }
  return undefined
}

function artifactText(results_: any[]): string {
  return results_
    .filter((r) => r.artifactUpdate?.artifact?.parts)
    .map((r) =>
      (r.artifactUpdate.artifact.parts as Array<{ text?: string }>)
        .map((p) => p.text ?? '')
        .join(''),
    )
    .join('')
}

test.describe('dev-agent A2A fixture', () => {
  test('serves a JSONRPC A2A 1.0 agent card', async ({ request }) => {
    const res = await request.get(`${devAgentURL}/.well-known/agent-card.json`)
    expect(res.status()).toBe(200)
    const card = await res.json()
    expect(card.name).toBe('Dev Echo Agent')
    expect(card.capabilities.streaming).toBe(true)
    expect(card.protocolVersion ?? '1.0').toBeTruthy()
    expect(Array.isArray(card.supportedInterfaces)).toBe(true)
    const iface = card.supportedInterfaces[0]
    expect(iface.protocolBinding).toBe('JSONRPC')
    expect(iface.protocolVersion).toBe('1.0')
    expect(iface.url).toBe(`${devAgentURL}/invoke`)
    expect(card.skills.map((s: { id: string }) => s.id)).toEqual(
      expect.arrayContaining(['echo', 'input_required', 'slow']),
    )
  })

  test('streams text chunks and reports fixture usage/tools', async ({ request }) => {
    const { events } = await streamMessage(request, 'ping')
    const rs = results(events)

    expect(rs.some((r) => r.task?.status?.state === 'TASK_STATE_SUBMITTED')).toBe(true)
    const states = rs.map((r) => r.statusUpdate?.status?.state).filter(Boolean)
    expect(states).toEqual(
      expect.arrayContaining(['TASK_STATE_WORKING', 'TASK_STATE_COMPLETED']),
    )
    expect(lastTaskState(rs)).toBe('TASK_STATE_COMPLETED')
    expect(artifactText(rs)).toBe('dev-agent echo: ping')

    const chunks = rs.filter((r) => r.artifactUpdate)
    expect(chunks.length).toBeGreaterThan(1) // real deltas, not one blob
    expect(chunks[chunks.length - 1].artifactUpdate.lastChunk).toBe(true)

    const completed = rs.find(
      (r) => r.statusUpdate?.status?.state === 'TASK_STATE_COMPLETED',
    )
    for (const node of [chunks[chunks.length - 1].artifactUpdate, completed.statusUpdate]) {
      expect(findAll(node, 'input_tokens')).toContain(128)
      expect(findAll(node, 'output_tokens')).toContain(64)
      expect(findAll(node, 'total_tokens')).toContain(192)
      const tools = findAll(node, 'tools').flatMap((v) => (Array.isArray(v) ? v : [v]))
      expect(tools.map((t: any) => t?.name)).toContain('web_search')
      expect(tools.map((t: any) => t?.status)).toContain('ok')
    }
  })

  test('pauses in input-required state and resumes with the task id', async ({
    request,
  }) => {
    const first = await streamMessage(request, 'please ask me /input_required')
    const firstResults = results(first.events)
    expect(lastTaskState(firstResults)).toBe('TASK_STATE_INPUT_REQUIRED')
    expect(
      firstResults.some(
        (r) => r.statusUpdate?.status?.message?.parts?.[0]?.text?.includes('favourite colour'),
      ),
    ).toBe(true)

    const taskId = findAll(firstResults, 'taskId')[0] as string
    const contextId = findAll(firstResults, 'contextId')[0] as string
    expect(taskId).toBeTruthy()
    expect(contextId).toBeTruthy()

    const second = await streamMessage(request, 'blue', { taskId, contextId })
    const secondResults = results(second.events)
    expect(lastTaskState(secondResults)).toBe('TASK_STATE_COMPLETED')
    expect(artifactText(secondResults)).toBe('dev-agent received your input: blue')
    // A resumed task must not be re-created.
    expect(secondResults.some((r) => r.task)).toBe(false)
  })

  test('fails the task on the /error trigger', async ({ request }) => {
    const { events } = await streamMessage(request, 'boom /error')
    expect(lastTaskState(results(events))).toBe('TASK_STATE_FAILED')
  })

  test('cancels an in-flight /slow stream', async ({ request }) => {
    const abort = new AbortController()
    const response = await fetch(`${devAgentURL}/invoke`, {
      method: 'POST',
      headers: A2A_HEADERS,
      body: JSON.stringify(
        rpc('e2e-cancel', 'SendStreamingMessage', {
          message: {
            messageId: `e2e-cancel-${Date.now()}`,
            role: 'ROLE_USER',
            parts: [{ text: 'work slowly /slow' }],
          },
        }),
      ),
      signal: abort.signal,
    })
    expect(response.status).toBe(200)

    const reader = response.body!.getReader()
    const decoder = new TextDecoder()
    let buffer = ''
    let taskId = ''
    let cancelSent = false
    let canceled = false
    const states: string[] = []
    const deadline = Date.now() + 20_000

    try {
      while (Date.now() < deadline && !canceled) {
        const { value, done } = await reader.read()
        if (done) break
        buffer += decoder.decode(value, { stream: true })
        const blocks = buffer.split('\n\n')
        buffer = blocks.pop() ?? ''
        for (const block of blocks) {
          for (const ev of parseJSONEvents(parseSSE(`${block}\n\n`))) {
            const result = (ev.json as any)?.result
            if (!result) continue
            const state = result.statusUpdate?.status?.state
            if (state) states.push(state)
            taskId ||=
              result.task?.id ??
              result.statusUpdate?.taskId ??
              result.artifactUpdate?.taskId ??
              ''

            if (taskId && !cancelSent) {
              cancelSent = true
              const cancel = await request.post(`${devAgentURL}/invoke`, {
                headers: A2A_HEADERS,
                data: rpc('e2e-cancel-request', 'CancelTask', { id: taskId }),
              })
              expect(cancel.status()).toBe(200)
            }
            if (state === 'TASK_STATE_CANCELED') canceled = true
          }
        }
      }
    } finally {
      abort.abort()
      await reader.cancel().catch(() => {})
    }

    expect(taskId).not.toBe('')
    expect(states).toContain('TASK_STATE_CANCELED')
    expect(canceled).toBe(true)
  })
})
