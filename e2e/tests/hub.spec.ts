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

function mutateWith(
  api: APIRequestContext,
  csrf: string,
  method: 'PATCH' | 'PUT',
  path: string,
  payload: unknown,
) {
  const options = { data: payload, headers: { 'X-CSRF-Token': csrf } }
  return method === 'PATCH' ? api.patch(path, options) : api.put(path, options)
}

/** Opens an independent admin session for a fresh dev user. */
async function playwrightRequest(playwright: any, user: { name: string }) {
  const context = await playwright.request.newContext({ baseURL: hubURL })
  const login = await context.post('/api/auth/dev-login', { data: user })
  if (login.status() >= 400) {
    const text = await login.text()
    await context.dispose()
    throw new Error(`dev login failed: ${login.status()} ${text}`)
  }
  const me = await data(await context.get('/api/me'))
  return { api: context, userId: me.user.id as string, dispose: async () => { await context.dispose() } }
}

/** Reads the envelope without throwing, for 4xx assertions. */
async function envelope(res: APIResponse) {
  const text = await res.text()
  let body: any = {}
  try {
    body = JSON.parse(text)
  } catch {
    body = {}
  }
  return {
    status: res.status(),
    code: Number(body.code ?? 0),
    message: String(body.message ?? ''),
    data: body.data,
  }
}

test.describe.serial('hub end-to-end workflow', () => {
  let api: APIRequestContext
  let csrf = ''
  let agentId = ''
  let conversationId = ''
  let token = ''
  let myUserId = ''
  let larkAppId = ''
  let managed: { api: APIRequestContext; userId: string; dispose: () => Promise<void> } | null = null

  test.beforeAll(async ({ playwright }) => {
    api = await playwright.request.newContext({ baseURL: hubURL })
  })

  test.afterAll(async () => {
    await managed?.dispose()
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
    // T13 identity: union_id is the cross-app identity, user_id the tenant
    // Lark user id. Dev users have empty values but the fields must be there.
    expect(typeof meData.user?.union_id).toBe('string')
    expect(typeof meData.user?.user_id).toBe('string')
    myUserId = meData.user.id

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

    // Event rows carry resolved names, not only ids.
    const events = await data(await api.get('/api/usage/events', { params: { limit: 50 } }))
    const usageRows: any[] = (events.items ?? []).filter((item: any) => item.kind === 'usage_event')
    expect(usageRows.length).toBeGreaterThan(0)
    const named = usageRows.find(
      (item: any) => item.user_name === 'E2E Admin' && (item.agent_name ?? '') !== '',
    )
    expect(named, 'usage_event must expose user_name and agent_name').toBeTruthy()
    expect(named.agent_name).toContain('E2E')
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

  test('lark app bindings round-trip without starting a bot', async () => {
    // A disabled fake app never opens a Lark WS connection.
    const created = await mutate(api, csrf, '/api/lark/apps', {
      name: 'E2E Fake Lark',
      app_id: 'cli_e2e_fake',
      app_secret: 'e2e-fake-secret',
      mode: 'ws',
      enabled: false,
    })
    expect(created.status(), await created.text()).toBe(201)
    const app = await data(created)
    larkAppId = app.id
    expect(larkAppId).toMatch(/^la_/)
    expect(app.enabled).toBe(false)
    expect(app.agent_ids).toEqual([])
    expect(app.webhook_url).toBe(`${hubURL}/api/lark/events/cli_e2e_fake`)

    // The console PATCH body: unchanged app_id, empty secret, bindings included.
    const patched = await mutateWith(api, csrf, 'PATCH', `/api/lark/apps/${larkAppId}`, {
      name: 'E2E Fake Lark',
      app_id: 'cli_e2e_fake',
      mode: 'ws',
      brand: 'feishu',
      use_for_login: false,
      agent_ids: [agentId],
    })
    expect(patched.status(), await patched.text()).toBe(200)
    const bound = await data(patched)
    expect(bound.agent_ids).toEqual([agentId])
    expect(bound.default_agent_id).toBe(agentId)
    expect(bound.webhook_url.startsWith(hubURL)).toBe(true)
    expect(bound.webhook_url).toContain('/api/lark/events/')
    expect(bound.enabled).toBe(false)

    // Clearing the bindings clears the default too and keeps the app stopped.
    const cleared = await mutateWith(api, csrf, 'PATCH', `/api/lark/apps/${larkAppId}`, {
      agent_ids: [],
    })
    expect(cleared.status(), await cleared.text()).toBe(200)
    const unbound = await data(cleared)
    expect(unbound.agent_ids).toEqual([])
    expect(unbound.default_agent_id ?? '').toBe('')
    expect(unbound.enabled).toBe(false)

    // Enabling an unbound app is rejected before anything is persisted or started.
    const rejected = await mutate(api, csrf, '/api/lark/apps', {
      name: 'E2E Unbound Lark',
      app_id: 'cli_e2e_unbound',
      app_secret: 'e2e-fake-secret',
      mode: 'ws',
      enabled: true,
      agent_ids: [],
    })
    const rejection = await envelope(rejected)
    expect(rejection.status).toBe(400)
    expect(rejection.code).toBe(1001)
    expect(rejection.message).toContain('绑定至少一个 Agent')
  })

  test('agent access lists round-trip and reject conflicting entries', async () => {
    const restricted = await mutateWith(api, csrf, 'PUT', `/api/agents/${agentId}/access`, {
      mode: 'restricted',
      allow_user_ids: [myUserId],
      deny_user_ids: [],
    })
    expect(restricted.status(), await restricted.text()).toBe(200)
    const view = await data(restricted)
    expect(view.mode).toBe('restricted')
    expect(view.allow.map((u: any) => u.id)).toContain(myUserId)
    expect(view.deny).toEqual([])
    expect(typeof view.allow[0].union_id).toBe('string')
    expect(typeof view.allow[0].lark_user_id).toBe('string')

    const readback = await data(await api.get(`/api/agents/${agentId}/access`))
    expect(readback.mode).toBe('restricted')
    expect(readback.allow.map((u: any) => u.id)).toEqual([myUserId])
    expect(typeof readback.allow[0].union_id).toBe('string')
    expect(typeof readback.allow[0].lark_user_id).toBe('string')

    // The same user in both lists is rejected with the documented message.
    const conflict = await mutateWith(api, csrf, 'PUT', `/api/agents/${agentId}/access`, {
      mode: 'open',
      allow_user_ids: [myUserId],
      deny_user_ids: [myUserId],
    })
    const body = await envelope(conflict)
    expect(body.status).toBe(400)
    expect(body.message).toBe('同一用户不能同时出现在白名单和黑名单中')

    // Restore the default open policy for the remaining checks.
    const restored = await mutateWith(api, csrf, 'PUT', `/api/agents/${agentId}/access`, {
      mode: 'open',
      allow_user_ids: [],
      deny_user_ids: [],
    })
    expect(restored.status(), await restored.text()).toBe(200)
    expect((await data(restored)).mode).toBe('open')
  })

  test('user picker lists the current admin', async () => {
    const filtered = await data(await api.get('/api/users', { params: { q: 'E2E Admin', limit: 20 } }))
    expect(Array.isArray(filtered.items)).toBe(true)
    const self = filtered.items.find((u: any) => u.id === myUserId)
    expect(self).toBeTruthy()
    expect(self.role).toBe('admin')
    expect(self.status).toBe('active')
    expect(self.open_id).toBeTruthy()
    expect(self.created_at).toBeTruthy()
    // T13/T15: UserBrief carries the cross-app identity fields.
    expect(typeof self.union_id).toBe('string')
    expect(typeof self.lark_user_id).toBe('string')
    expect(typeof filtered.items[0].union_id).toBe('string')
    expect(typeof filtered.items[0].lark_user_id).toBe('string')

    const all = await data(await api.get('/api/users'))
    expect(all.items.some((u: any) => u.id === myUserId)).toBe(true)
  })

  test('user groups drive the agent ACL and receive new users', async ({ playwright }) => {
    // A group the current admin belongs to, marked default: every newly created
    // user joins it, which is how a fresh Feishu user is authorized.
    const created = await api.post('/api/groups', {
      data: {
        name: `E2E Access Group ${Date.now()}`,
        description: 'created by e2e',
        is_default: true,
        member_ids: [myUserId],
      },
      headers: { 'X-CSRF-Token': csrf },
    })
    expect(created.status(), await created.text()).toBe(201)
    const group = await data(created)
    expect(group.is_default).toBe(true)
    expect(group.member_count).toBe(1)
    expect(group.members.map((member: any) => member.id)).toContain(myUserId)

    // Group entries round-trip through the agent ACL.
    const restricted = await mutateWith(api, csrf, 'PUT', `/api/agents/${agentId}/access`, {
      mode: 'restricted',
      allow_user_ids: [],
      deny_user_ids: [],
      allow_group_ids: [group.id],
      deny_group_ids: [],
    })
    expect(restricted.status(), await restricted.text()).toBe(200)
    const view = await data(restricted)
    expect(view.allow).toEqual([])
    expect(view.allow_groups.map((item: any) => item.id)).toEqual([group.id])
    expect(view.allow_groups[0].name).toBe(group.name)
    expect(view.allow_groups[0].member_count).toBe(1)
    expect(view.deny_groups).toEqual([])

    const readback = await data(await api.get(`/api/agents/${agentId}/access`))
    expect(readback.allow_groups.map((item: any) => item.id)).toEqual([group.id])

    // The same group in both lists is rejected with the documented message.
    const conflict = await mutateWith(api, csrf, 'PUT', `/api/agents/${agentId}/access`, {
      mode: 'restricted',
      allow_user_ids: [],
      deny_user_ids: [],
      allow_group_ids: [group.id],
      deny_group_ids: [group.id],
    })
    const conflictBody = await envelope(conflict)
    expect(conflictBody.status).toBe(400)
    expect(conflictBody.message).toBe('同一用户组不能同时出现在白名单和黑名单中')

    // A brand-new user joins the default group on creation. One extra dev login
    // is shared with the user-management case below (the login endpoint is
    // rate limited).
    if (!managed) managed = await playwrightRequest(playwright, { name: 'E2E Managed User' })
    const detail = await data(await api.get(`/api/groups/${group.id}`))
    expect(detail.members.map((member: any) => member.id)).toContain(managed.userId)

    // Restore the fixture: open policy, then delete the group.
    const restored = await mutateWith(api, csrf, 'PUT', `/api/agents/${agentId}/access`, {
      mode: 'open',
      allow_user_ids: [],
      deny_user_ids: [],
      allow_group_ids: [],
      deny_group_ids: [],
    })
    expect(restored.status(), await restored.text()).toBe(200)
    const deleted = await api.delete(`/api/groups/${group.id}`, {
      headers: { 'X-CSRF-Token': csrf },
    })
    expect(deleted.status(), await deleted.text()).toBe(200)
    expect((await data(deleted)).deleted).toBe(true)
    expect((await api.get(`/api/groups/${group.id}`)).status()).toBe(404)
  })

  test('user management changes role and status', async () => {
    expect(managed, 'the group case creates the managed user').toBeTruthy()
    const outsider = managed!
    {
      // Demote first (dev-login accounts start as admin), then promote back; both
      // are real changes and must be audited.
      const demote = await api.patch(`/api/users/${outsider.userId}`, {
        data: { role: 'member' },
        headers: { 'X-CSRF-Token': csrf },
      })
      expect(demote.status(), await demote.text()).toBe(200)
      expect((await data(demote)).role).toBe('member')
      const promote = await api.patch(`/api/users/${outsider.userId}`, {
        data: { role: 'admin' },
        headers: { 'X-CSRF-Token': csrf },
      })
      expect(promote.status(), await promote.text()).toBe(200)
      expect((await data(promote)).role).toBe('admin')

      const roleAudit = await data(
        await api.get('/api/audit', { params: { action: 'user.role.update', limit: 50 } }),
      )
      const roleRows = (roleAudit.items ?? []).filter(
        (row: any) => row.target_id === outsider.userId,
      )
      expect(roleRows.length).toBeGreaterThanOrEqual(2)
      expect(roleRows.some((row: any) => row.detail?.to === 'member')).toBe(true)
      expect(roleRows.some((row: any) => row.detail?.to === 'admin')).toBe(true)

      // Disabling revokes the target's live session immediately.
      const disable = await api.patch(`/api/users/${outsider.userId}`, {
        data: { status: 'disabled' },
        headers: { 'X-CSRF-Token': csrf },
      })
      expect(disable.status(), await disable.text()).toBe(200)
      expect((await data(disable)).status).toBe('disabled')
      expect((await outsider.api.get('/api/me')).status()).toBe(401)

      const enable = await api.patch(`/api/users/${outsider.userId}`, {
        data: { status: 'active' },
        headers: { 'X-CSRF-Token': csrf },
      })
      expect(enable.status(), await enable.text()).toBe(200)
      expect((await data(enable)).status).toBe('active')

      // Admins cannot remove their own access.
      const selfDemote = await api.patch(`/api/users/${myUserId}`, {
        data: { role: 'member' },
        headers: { 'X-CSRF-Token': csrf },
      })
      const selfBody = await envelope(selfDemote)
      expect(selfBody.status).toBe(400)
      expect(selfBody.message).toBe('不能取消自己的管理员权限或禁用自己')

      // Invalid input and unknown users.
      const badRole = await api.patch(`/api/users/${outsider.userId}`, {
        data: { role: 'owner' },
        headers: { 'X-CSRF-Token': csrf },
      })
      expect(badRole.status()).toBe(400)
      expect((await api.patch('/api/users/u_missing', {
        data: { role: 'member' },
        headers: { 'X-CSRF-Token': csrf },
      })).status()).toBe(404)
    }
  })

  test('audit records the agent access update', async () => {
    const audit = await data(
      await api.get('/api/audit', { params: { action: 'agent.access.update', limit: 50 } }),
    )
    const items: any[] = audit.items ?? []
    expect(items.length).toBeGreaterThan(0)
    expect(items.every((item) => item.action === 'agent.access.update')).toBe(true)
    const forAgent = items.filter((item) => item.target_id === agentId)
    expect(forAgent.length).toBeGreaterThan(0)
    expect(forAgent[0].target_type).toBe('agent')
    expect(forAgent.some((item) => item.detail?.mode === 'restricted')).toBe(true)
    expect(forAgent.some((item) => item.detail?.mode === 'open')).toBe(true)
  })
})
