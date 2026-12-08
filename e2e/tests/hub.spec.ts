import { expect, test, type APIRequestContext, type APIResponse } from '@playwright/test'

import { devAgentURL, e2eDisabled, hubURL, mcpSmokeBin } from '../env'
import { runMCPSmoke } from '../lib/mcp'
import { allStrings, findAll, parseJSONEvents, parseSSE, deltaText } from '../lib/sse'

test.skip(e2eDisabled, 'E2E=0 disables the end-to-end suite')

async function data<T = any>(res: APIResponse): Promise<T> {
  const text = await res.text()
  let body: any
  try {
    body = JSON.parse(text)
  } catch {
    if (text.trimStart().startsWith('<')) {
      throw new Error(
        `hub API route is not implemented yet: the SPA fallback answered HTTP ${res.status()} ` +
          `with HTML. T1-T4 routes must be registered in cmd/server before this suite can pass.`,
      )
    }
    throw new Error(`expected JSON, got HTTP ${res.status()}: ${text.slice(0, 300)}`)
  }
  if (!res.ok() || body.code !== 0) {
    throw new Error(
      `HTTP ${res.status()} code=${body.code} message=${body.message ?? ''} trace=${body.trace_id ?? ''}`,
    )
  }
  return body.data as T
}

function mutate(api: APIRequestContext, csrf: string, path: string, payload: unknown) {
  return api.post(path, { data: payload, headers: { 'X-CSRF-Token': csrf } })
}

test.describe.serial('hub end-to-end workflow', () => {
  let api: APIRequestContext
  let csrf = ''
  let agentId = ''
  let conversationId = ''
  let token = ''

  test.beforeAll(async ({ playwright }) => {
    api = await playwright.request.newContext({ baseURL: hubURL })
  })

  test.afterAll(async () => {
    await api?.dispose()
  })

  test('dev login creates an admin session (AUTH_DEV_LOGIN=1)', async () => {
    const login = await api.post('/api/auth/dev-login', {
      data: { name: 'E2E Admin' },
    })
    expect(login.status(), await login.text()).toBeLessThan(400)

    const me = await api.get('/api/me')
    expect(me.status()).toBe(200)
    const meData = await data(me)
    expect(meData.user?.id).toBeTruthy()
    expect(meData.user?.role).toBe('admin')
    expect(meData.features?.dev_login).toBe(true)

    csrf = meData.csrf_token ?? ''
    if (!csrf) {
      const state = await api.storageState()
      csrf = state.cookies.find((c) => c.name === 'a2a_csrf')?.value ?? ''
    }
    expect(csrf, 'GET /api/me must expose a CSRF token for mutating calls').not.toBe('')
  })

  test('adds the dev-agent by URL and resolves its card', async () => {
    const res = await mutate(api, csrf, '/api/agents', {
      name: 'E2E Dev Agent',
      description: 'created by e2e',
      url: devAgentURL,
      auth: { type: 'none' },
    })
    expect(res.status(), await res.text()).toBeLessThan(400)
    const agent = await data(res)

    expect(agent.id).toMatch(/^ag_/)
    expect(agent.url).toBe(devAgentURL)
    expect(agent.status).toBe('online')
    expect(agent.card_url).toBe(`${devAgentURL}/.well-known/agent-card.json`)
    expect(agent.protocol_version).toBe('1.0')
    expect(agent.transport).toBe('JSONRPC')
    expect(agent.has_auth).toBe(false)
    expect(agent.skills.map((s: { id: string }) => s.id)).toEqual(
      expect.arrayContaining(['echo', 'input_required', 'slow']),
    )
    expect(Array.isArray(agent.interfaces)).toBe(true)
    expect(agent.interfaces[0]?.transport).toBe('JSONRPC')
    agentId = agent.id
  })

  test('streams a chat turn (delta + usage + tool + done)', async () => {
    const created = await mutate(api, csrf, '/api/conversations', {
      agent_id: agentId,
      title: 'E2E chat',
    })
    expect(created.status(), await created.text()).toBeLessThan(400)
    const conversation = await data(created)
    expect(conversation.id).toMatch(/^cv_/)
    conversationId = conversation.id

    const res = await api.post(`/api/conversations/${conversationId}/turns`, {
      data: { text: 'hello from e2e' },
      headers: { 'X-CSRF-Token': csrf, Accept: 'text/event-stream' },
      timeout: 60_000,
    })
    expect(res.status(), await res.text()).toBe(200)
    expect(res.headers()['content-type'] ?? '').toContain('text/event-stream')

    const body = await res.text()
    const events = parseJSONEvents(parseSSE(body))
    expect(events.length).toBeGreaterThan(0)

    const names = parseSSE(body).map((e) => e.event)
    expect(names).toEqual(expect.arrayContaining(['turn.start', 'delta', 'usage', 'done']))
    expect(names[names.length - 1]).toBe('done')
    expect(names).not.toContain('error')

    // Delta events carry only the streamed chunks; `done` repeats the final
    // text, so filter before concatenating to assert the stream itself.
    const text = events
      .filter((e) => e.event === 'delta')
      .map((e) => deltaText(e.json))
      .join('')
    expect(text).toBe('dev-agent echo: hello from e2e')

    const totalTokens = events.flatMap((e) => findAll(e.json, 'total_tokens'))
    expect(totalTokens.map(Number)).toContain(192)
    expect(events.flatMap((e) => findAll(e.json, 'input_tokens')).map(Number)).toContain(128)
    expect(events.flatMap((e) => findAll(e.json, 'output_tokens')).map(Number)).toContain(64)

    const toolNames = events
      .flatMap((e) => findAll(e.json, 'tools'))
      .flatMap((v) => (Array.isArray(v) ? v : [v]))
      .map((t: any) => t?.name)
    expect(toolNames).toContain('web_search')

    // The assistant message is persisted with the same text/usage/tool data.
    const stored = await data(await api.get(`/api/conversations/${conversationId}`))
    const messages: any[] = stored.messages ?? []
    const assistant = messages.find((m) => m.role === 'assistant')
    expect(assistant, 'assistant message must be persisted').toBeTruthy()
    expect(assistant.content).toContain('dev-agent echo: hello from e2e')
    const assistantJSON = JSON.stringify(assistant)
    expect(assistantJSON).toContain('192')
    expect(assistantJSON).toContain('web_search')
  })

  test('creates a personal access token with MCP scopes', async () => {
    const res = await mutate(api, csrf, '/api/credentials', {
      name: 'E2E MCP',
      scopes: ['agents:read', 'chat:write', 'tasks:read', 'mcp:tools'],
      agent_ids: [],
    })
    expect(res.status(), await res.text()).toBeLessThan(400)
    const credential = await data(res)
    token = credential.token ?? ''
    expect(token).toMatch(/^ahub_[a-z0-9]+_/i)
    expect(credential.prefix).toBeTruthy()
    expect(token.startsWith(credential.prefix)).toBe(true)
    expect(credential.scopes).toEqual(
      expect.arrayContaining(['agents:read', 'chat:write', 'tasks:read', 'mcp:tools']),
    )
  })

  test('mcp-smoke lists core tools on the hub /mcp endpoint', () => {
    const run = runMCPSmoke(['-url', `${hubURL}/mcp`, '-token', token])
    expect(run.status, run.stderr).toBe(0)
    const out = run.json as any
    const names = out.tools.map((t: { name: string }) => t.name)
    expect(names).toEqual(
      expect.arrayContaining([
        'list_agents',
        'get_agent_card',
        'send_message',
        'get_task',
        'cancel_task',
      ]),
    )
  })

  test('mcp-smoke gets the agent card and sends a message', () => {
    const card = runMCPSmoke([
      '-url',
      `${hubURL}/mcp`,
      '-token',
      token,
      '-tool',
      'get_agent_card',
      '-args',
      JSON.stringify({ agent: agentId }),
    ])
    expect(card.status, card.stderr).toBe(0)
    const cardOut = card.json as any
    expect(cardOut.call?.is_error).toBe(false)
    expect(allStrings(cardOut.call?.result).join(' ')).toContain('Dev Echo Agent')

    const sent = runMCPSmoke([
      '-url',
      `${hubURL}/mcp`,
      '-token',
      token,
      '-tool',
      'send_message',
      '-args',
      JSON.stringify({ agent: agentId, message: 'hello over mcp' }),
      '-timeout',
      '90s',
    ])
    expect(sent.status, sent.stderr).toBe(0)
    const sentOut = sent.json as any
    expect(sentOut.call?.is_error).toBe(false)
    const sentText = `${sentOut.call?.text ?? ''} ${allStrings(sentOut.call?.result).join(' ')}`
    expect(sentText).toContain('dev-agent')

    // send_message returns a JSON document as text content; usage lives there.
    let sentPayload: any
    try {
      sentPayload = JSON.parse(sentOut.call?.text ?? '')
    } catch {
      sentPayload = undefined
    }
    const sentUsageSource = sentPayload ?? sentOut.call?.result
    expect(findAll(sentUsageSource, 'total_tokens').map(Number)).toContain(192)
  })

  test('audit shows login, agent, credential and MCP tool rows', async () => {
    const audit = await data(await api.get('/api/audit', { params: { limit: 200 } }))
    const items: any[] = audit.items ?? []
    expect(items.length).toBeGreaterThan(0)
    const actions = items.map((item) => item.action)
    expect(actions).toEqual(
      expect.arrayContaining([
        'auth.login.success',
        'agent.create',
        'credential.create',
        'mcp.tool.call',
      ]),
    )
    const mcpRows = items.filter((item) => item.action === 'mcp.tool.call')
    expect(mcpRows.every((row) => row.outcome === 'success')).toBe(true)
  })

  test('usage summary aggregates the turn fixture', async () => {
    const summary = await data(await api.get('/api/usage/summary'))
    expect(summary.turns).toBeGreaterThanOrEqual(1)
    expect(summary.total_tokens).toBeGreaterThanOrEqual(192)
    expect(summary.by_tool?.map((row: { tool: string }) => row.tool)).toContain('web_search')
    const byAgent: any[] = summary.by_agent ?? []
    expect(byAgent.some((row) => row.agent_id === agentId)).toBe(true)
  })

  test('hub rejects unauthenticated API and MCP calls', async ({ playwright }) => {
    const anonymous = await playwright.request.newContext({ baseURL: hubURL })
    try {
      const agents = await anonymous.get('/api/agents')
      expect(agents.status()).toBe(401)
      const envelope = await agents.json()
      expect(envelope.code).toBe(1002)

      const mcp = await anonymous.post('/mcp', {
        data: {
          jsonrpc: '2.0',
          id: 1,
          method: 'initialize',
          params: {
            protocolVersion: '2026-07-28',
            capabilities: {},
            clientInfo: { name: 'e2e', version: '0' },
          },
        },
      })
      expect([401, 403]).toContain(mcp.status())
    } finally {
      await anonymous.dispose()
    }
  })

  test('mcp-smoke binary is executable at the expected path', () => {
    expect(
      runMCPSmoke(['-url', `${hubURL}/mcp`, '-token', 'invalid']).status,
      mcpSmokeBin,
    ).not.toBe(0)
  })
})
