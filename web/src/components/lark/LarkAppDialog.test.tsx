import { describe, expect, it, vi } from 'vitest'
import { fireEvent, screen, waitFor } from '@testing-library/react'
import { LarkAppDialog } from './LarkAppDialog'
import { LarkSetupChecklist } from './LarkSetupChecklist'
import { LarkTestMessageDialog } from './LarkTestMessageDialog'
import LarkAppsPage from '../../pages/LarkAppsPage'
import { agentSchema, larkAppSchema, type Agent, type LarkApp } from '../../lib/schemas'
import { errorResponse, jsonResponse, renderWithProviders, urlOf } from '../../test/harness'

function makeAgent(id: string, name: string): Agent {
  return agentSchema.parse({ id, name })
}

const AGENTS = [
  makeAgent('ag_1', '研究 Agent'),
  makeAgent('ag_2', '客服 Agent'),
  makeAgent('ag_3', '翻译 Agent'),
]

function agentBrief(id: string, name: string) {
  return { id, name, missing: false }
}

function makeApp(overrides: Record<string, unknown> = {}): LarkApp {
  return larkAppSchema.parse({
    id: 'la_1',
    name: 'A2A Bot',
    app_id: 'cli_old',
    mode: 'ws',
    brand: 'feishu',
    use_for_login: false,
    default_agent_id: 'ag_1',
    default_agent_name: '研究 Agent',
    enabled: false,
    status: 'inactive',
    status_detail: '',
    redirect_url: '',
    webhook_url: 'https://hub.example.com/api/lark/events/cli_old',
    agent_ids: ['ag_1'],
    agents: [agentBrief('ag_1', '研究 Agent')],
    ...overrides,
  })
}

function stubFetch(
  handler: (input: RequestInfo | URL, init?: RequestInit) => Promise<Response> | Response,
) {
  const mock = vi.fn(
    async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => handler(input, init),
  )
  vi.stubGlobal('fetch', mock)
  return mock
}

function bodyOf(mock: ReturnType<typeof stubFetch>, method: string): Record<string, unknown> {
  const call = mock.mock.calls.find((entry) => (entry[1]?.method ?? 'GET') === method)
  if (!call) throw new Error(`missing ${method} request`)
  return JSON.parse(String(call[1]?.body)) as Record<string, unknown>
}

describe('LarkAppDialog', () => {
  it('sends app_id and multi-agent bindings when saving an edit', async () => {
    const app = makeApp({
      agent_ids: ['ag_1', 'ag_2'],
      agents: [agentBrief('ag_1', '研究 Agent'), agentBrief('ag_2', '客服 Agent')],
      default_agent_id: 'ag_2',
      default_agent_name: '客服 Agent',
    })
    const mock = stubFetch((input, init) => {
      if ((init?.method ?? 'GET') === 'PATCH' && urlOf(input).includes('/api/lark/apps/la_1')) {
        return jsonResponse(app)
      }
      throw new Error(`unhandled ${init?.method ?? 'GET'} ${urlOf(input)}`)
    })
    const onOpenChange = vi.fn()

    renderWithProviders(
      <LarkAppDialog open onOpenChange={onOpenChange} app={app} agents={AGENTS} />,
    )
    fireEvent.click(screen.getByRole('button', { name: '保存修改' }))

    await waitFor(() => expect(onOpenChange).toHaveBeenCalledWith(false))
    const body = bodyOf(mock, 'PATCH')
    expect(body.app_id).toBe('cli_old')
    expect(body.agent_ids).toEqual(['ag_1', 'ag_2'])
    expect(body.default_agent_id).toBe('ag_2')
    expect(body.brand).toBe('feishu')
    expect(body).not.toHaveProperty('app_secret')
  })

  it('rejects an App ID change without a new secret and never calls the API', async () => {
    const mock = stubFetch(() => {
      throw new Error('the save must not be attempted')
    })

    renderWithProviders(
      <LarkAppDialog open onOpenChange={vi.fn()} app={makeApp()} agents={AGENTS} />,
    )
    fireEvent.change(screen.getByLabelText(/App ID/), { target: { value: 'cli_new' } })
    fireEvent.click(screen.getByRole('button', { name: '保存修改' }))

    expect(
      await screen.findByText('修改 App ID 时需同时填写新的 App Secret'),
    ).toBeInTheDocument()
    expect(mock).not.toHaveBeenCalled()
  })

  it('clears bindings by sending an empty agent_ids and omitting default_agent_id', async () => {
    const app = makeApp({
      agent_ids: ['ag_1', 'ag_2'],
      agents: [agentBrief('ag_1', '研究 Agent'), agentBrief('ag_2', '客服 Agent')],
      default_agent_id: 'ag_2',
      default_agent_name: '客服 Agent',
    })
    const mock = stubFetch((input, init) => {
      if ((init?.method ?? 'GET') === 'PATCH' && urlOf(input).includes('/api/lark/apps/la_1')) {
        return jsonResponse(app)
      }
      throw new Error(`unhandled ${init?.method ?? 'GET'} ${urlOf(input)}`)
    })
    const onOpenChange = vi.fn()

    renderWithProviders(
      <LarkAppDialog open onOpenChange={onOpenChange} app={app} agents={AGENTS} />,
    )
    fireEvent.click(screen.getByRole('button', { name: '移除 研究 Agent' }))
    fireEvent.click(screen.getByRole('button', { name: '移除 客服 Agent' }))

    expect(screen.getByText('未绑定 Agent 时机器人不会启动')).toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: '保存修改' }))
    await waitFor(() => expect(onOpenChange).toHaveBeenCalledWith(false))

    const body = bodyOf(mock, 'PATCH')
    expect(body.agent_ids).toEqual([])
    expect(body).not.toHaveProperty('default_agent_id')
    expect(body.app_id).toBe('cli_old')
  })

  it('searches agents and keeps the default limited to the selected set', async () => {
    const app = makeApp({ agent_ids: ['ag_1'], default_agent_id: 'ag_1' })
    const mock = stubFetch((input, init) => {
      if ((init?.method ?? 'GET') === 'PATCH' && urlOf(input).includes('/api/lark/apps/la_1')) {
        return jsonResponse(app)
      }
      throw new Error(`unhandled ${init?.method ?? 'GET'} ${urlOf(input)}`)
    })
    const onOpenChange = vi.fn()

    renderWithProviders(
      <LarkAppDialog open onOpenChange={onOpenChange} app={app} agents={AGENTS} />,
    )

    expect(screen.getAllByRole('checkbox')).toHaveLength(2)
    fireEvent.change(screen.getByLabelText('搜索 Agent'), { target: { value: '客服' } })
    expect(screen.queryByRole('checkbox', { name: '翻译 Agent' })).not.toBeInTheDocument()
    fireEvent.click(screen.getByRole('checkbox', { name: '客服 Agent' }))
    fireEvent.change(screen.getByLabelText('默认 Agent'), { target: { value: 'ag_2' } })

    fireEvent.click(screen.getByRole('button', { name: '保存修改' }))
    await waitFor(() => expect(onOpenChange).toHaveBeenCalledWith(false))

    const body = bodyOf(mock, 'PATCH')
    expect(body.agent_ids).toEqual(['ag_1', 'ag_2'])
    expect(body.default_agent_id).toBe('ag_2')
  })
})

describe('LarkTestMessageDialog', () => {
  it('posts chat_id and reports the message id on success', async () => {
    const mock = stubFetch((input, init) => {
      if (
        init?.method === 'POST' &&
        urlOf(input).includes('/api/lark/apps/la_1/test-message')
      ) {
        return jsonResponse({ ok: true, message_id: 'om_test_1' })
      }
      throw new Error(`unhandled ${init?.method ?? 'GET'} ${urlOf(input)}`)
    })

    renderWithProviders(
      <LarkTestMessageDialog open onOpenChange={vi.fn()} appId="la_1" appName="A2A Bot" />,
    )
    fireEvent.change(screen.getByLabelText(/chat_id/), { target: { value: 'oc_test_chat' } })
    fireEvent.click(screen.getByRole('button', { name: '发送测试消息' }))

    expect(await screen.findByText('om_test_1')).toBeInTheDocument()
    expect(bodyOf(mock, 'POST')).toEqual({ chat_id: 'oc_test_chat' })
  })

  it('shows the backend message when the test message fails', async () => {
    stubFetch((input, init) => {
      if (init?.method === 'POST' && urlOf(input).includes('/api/lark/apps/la_1/test-message')) {
        return errorResponse(
          1006,
          502,
          '发送测试卡片失败，请检查 im:message:send_as_bot 权限与 chat_id',
        )
      }
      throw new Error(`unhandled ${init?.method ?? 'GET'} ${urlOf(input)}`)
    })

    renderWithProviders(
      <LarkTestMessageDialog open onOpenChange={vi.fn()} appId="la_1" appName="A2A Bot" />,
    )
    fireEvent.change(screen.getByLabelText(/chat_id/), { target: { value: 'oc_test_chat' } })
    fireEvent.click(screen.getByRole('button', { name: '发送测试消息' }))

    expect(
      await screen.findByText('发送测试卡片失败，请检查 im:message:send_as_bot 权限与 chat_id'),
    ).toBeInTheDocument()
  })
})

describe('LarkSetupChecklist bindings', () => {
  it('uses the server webhook URL and disables enable for an unbound app', () => {
    const app = makeApp({
      mode: 'webhook',
      enabled: false,
      status: 'error',
      status_detail: '未绑定 Agent，机器人不会启动',
      agent_ids: [],
      agents: [],
      default_agent_id: '',
      webhook_url: 'https://hub.example.com/api/lark/events/cli_old',
    })

    renderWithProviders(
      <LarkSetupChecklist app={app} onAction={vi.fn()} pendingAction={null} />,
    )

    expect(
      screen.getByTitle('https://hub.example.com/api/lark/events/cli_old'),
    ).toBeInTheDocument()
    expect(document.body).not.toHaveTextContent(`${window.location.origin}/api/lark/events`)
    expect(screen.getByText('未绑定 Agent 时机器人不会启动')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: '启用' })).toBeDisabled()
    expect(screen.getByRole('button', { name: '发送测试消息' })).toBeInTheDocument()
  })

  it('keeps enable available for a bound app', () => {
    const app = makeApp({ agent_ids: ['ag_1'], agents: [agentBrief('ag_1', '研究 Agent')] })

    renderWithProviders(
      <LarkSetupChecklist app={app} onAction={vi.fn()} pendingAction={null} />,
    )

    expect(screen.getByRole('button', { name: '启用' })).toBeEnabled()
    expect(screen.queryByText('未绑定 Agent 时机器人不会启动')).not.toBeInTheDocument()
  })
})

describe('LarkAppsPage cards', () => {
  it('shows bound agents, the default and the unbound warning', async () => {
    const bound = makeApp({
      id: 'la_bound',
      name: '已绑定 Bot',
      app_id: 'cli_bound',
      status: 'active',
      enabled: true,
      agent_ids: ['ag_1'],
      agents: [agentBrief('ag_1', '研究 Agent')],
      default_agent_id: 'ag_1',
      default_agent_name: '研究 Agent',
    })
    const unbound = makeApp({
      id: 'la_unbound',
      name: '未绑定 Bot',
      app_id: 'cli_unbound',
      enabled: false,
      status: 'error',
      status_detail: '未绑定 Agent，机器人不会启动',
      agent_ids: [],
      agents: [],
      default_agent_id: '',
      default_agent_name: '',
    })

    stubFetch((input) => {
      const url = urlOf(input)
      if (url.includes('/api/me')) {
        return jsonResponse({
          user: {
            id: 'u_admin',
            open_id: 'ou_admin',
            name: '管理员',
            avatar_url: '',
            email: 'admin@example.com',
            role: 'admin',
          },
          csrf_token: 'csrf',
          features: { dev_login: false, oauth_enabled: true },
          version: 'test',
        })
      }
      if (url.includes('/api/lark/apps')) return jsonResponse([bound, unbound])
      if (url.includes('/api/agents')) return jsonResponse([])
      return jsonResponse(null)
    })

    renderWithProviders(<LarkAppsPage />)

    expect(await screen.findByRole('heading', { name: '飞书应用' })).toBeInTheDocument()
    expect(await screen.findByText('已绑定 Bot')).toBeInTheDocument()
    expect(screen.getAllByText('研究 Agent').length).toBeGreaterThan(0)
    expect(screen.getAllByText('未绑定 Agent 时机器人不会启动').length).toBeGreaterThan(0)
    expect(screen.getAllByText('未绑定 Agent，机器人不会启动').length).toBeGreaterThan(0)
  })
})
