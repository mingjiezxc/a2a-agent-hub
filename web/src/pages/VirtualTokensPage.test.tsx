import { describe, expect, it, vi } from 'vitest'
import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import VirtualTokensPage from './VirtualTokensPage'
import { jsonResponse, renderWithProviders, urlOf } from '../test/harness'

const ME_ADMIN = {
  user: {
    id: 'u_admin',
    open_id: 'ou_admin',
    union_id: '',
    user_id: '',
    name: '管理员',
    avatar_url: '',
    email: '',
    role: 'admin',
  },
  csrf_token: 'csrf',
  features: { dev_login: true, oauth_enabled: false },
  version: 'test',
}

const ME_MEMBER = {
  ...ME_ADMIN,
  user: { ...ME_ADMIN.user, id: 'u_member', name: '成员', role: 'member' },
}

const AGENTS = [
  {
    id: 'ag_ops',
    name: 'Ops Agent',
    url: 'https://ops.example.com',
    a2a_cli_enabled: true,
  },
  {
    id: 'ag_pending',
    name: 'Pending Agent',
    url: 'https://pending.example.com',
    a2a_cli_enabled: false,
  },
]

const OPS_TOKEN = {
  id: 'vt_ops',
  name: 'Ops Webhook',
  prefix: 'ahubvt_1234abcd',
  agent_ids: ['ag_ops'],
  created_at: '2026-12-20T10:00:00Z',
  updated_at: '2026-12-20T10:00:00Z',
  last_used_at: '2026-12-20T10:05:00Z',
  revoked_at: null,
}

const REVOKED_TOKEN = {
  ...OPS_TOKEN,
  id: 'vt_old',
  name: 'Old Webhook',
  prefix: 'ahubvt_old00001',
  agent_ids: ['ag_pending'],
  revoked_at: '2026-12-20T10:10:00Z',
  last_used_at: null,
}

function stubAPI(options: { me?: unknown; tokens?: Record<string, unknown>[]; agents?: unknown[] } = {}) {
  const state = {
    tokens: [...(options.tokens ?? [OPS_TOKEN, REVOKED_TOKEN])],
  }
  const mock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
    const url = urlOf(input)
    const method = init?.method ?? 'GET'
    if (url.includes('/api/me')) return jsonResponse(options.me ?? ME_ADMIN)
    if (method === 'GET' && url.includes('/api/agents')) {
      return jsonResponse(options.agents ?? AGENTS)
    }
    if (method === 'GET' && url.includes('/api/virtual-tokens')) {
      return jsonResponse(state.tokens)
    }
    if (method === 'POST' && url.includes('/api/virtual-tokens')) {
      const body = JSON.parse(String(init?.body)) as { name: string; agent_ids: string[] }
      const view = {
        id: 'vt_created',
        name: body.name,
        prefix: 'ahubvt_created1',
        agent_ids: body.agent_ids,
        created_at: '2026-12-20T11:00:00Z',
        updated_at: '2026-12-20T11:00:00Z',
        last_used_at: null,
        revoked_at: null,
      }
      state.tokens = [view, ...state.tokens]
      return jsonResponse({
        ...view,
        token: 'ahubvt_created1_secret-value-not-for-storage',
      })
    }
    if (method === 'PATCH' && url.includes('/api/virtual-tokens/')) {
      const id = url.split('/').pop() ?? ''
      const index = state.tokens.findIndex((token) => token.id === id)
      const body = JSON.parse(String(init?.body)) as { name?: string; agent_ids?: string[] }
      const updated = { ...state.tokens[index], ...body, updated_at: '2026-12-20T11:05:00Z' }
      state.tokens[index] = updated
      return jsonResponse(updated)
    }
    if (method === 'DELETE' && url.includes('/api/virtual-tokens/')) {
      const id = url.split('/').pop() ?? ''
      const index = state.tokens.findIndex((token) => token.id === id)
      state.tokens[index] = {
        ...state.tokens[index],
        revoked_at: '2026-12-20T11:10:00Z',
      }
      return jsonResponse({ id, revoked: true })
    }
    throw new Error(`unhandled ${method} ${url}`)
  })
  vi.stubGlobal('fetch', mock)
  return { mock, state }
}

function requestBody(mock: ReturnType<typeof stubAPI>['mock'], method: string): Record<string, unknown> {
  const call = mock.mock.calls.find((entry) => (entry[1]?.method ?? 'GET') === method)
  if (!call) throw new Error(`missing ${method} request`)
  return JSON.parse(String(call[1]?.body)) as Record<string, unknown>
}

describe('VirtualTokensPage', () => {
  it('lists tokens, resolves agents, and shows the A2A-only auth model', async () => {
    stubAPI()
    renderWithProviders(<VirtualTokensPage />)

    expect(await screen.findByText('Ops Webhook')).toBeDefined()
    expect(screen.getByText('Ops Agent')).toBeDefined()
    expect(screen.getByText('Old Webhook')).toBeDefined()
    expect(screen.getByText('已撤销')).toBeDefined()
    expect(screen.getByText('有效')).toBeDefined()
    expect(screen.getAllByText(/ahubvt_/).length).toBeGreaterThan(0)
    expect(screen.getByRole('button', { name: '创建虚拟令牌' })).toBeDefined()
  })

  it('rejects members without loading virtual tokens', async () => {
    const { mock } = stubAPI({ me: ME_MEMBER })
    renderWithProviders(<VirtualTokensPage />)

    expect(await screen.findByText('需要管理员权限')).toBeDefined()
    expect(mock.mock.calls.some((call) => urlOf(call[0]).includes('/api/virtual-tokens'))).toBe(false)
    expect(mock.mock.calls.some((call) => urlOf(call[0]).includes('/api/agents'))).toBe(false)
  })

  it('creates a token with explicit agents and reveals the secret once', async () => {
    const { mock } = stubAPI()
    const { queryClient } = renderWithProviders(<VirtualTokensPage />)

    fireEvent.click(await screen.findByRole('button', { name: '创建虚拟令牌' }))
    const dialog = await screen.findByRole('dialog')
    const nameInput = within(dialog).getByRole('textbox', { name: /名称/ })
    fireEvent.change(nameInput, { target: { value: 'Ops Webhook 1' } })

    fireEvent.click(within(dialog).getByRole('button', { name: '创建虚拟令牌' }))
    expect(await within(dialog).findByText('请至少选择一个 Agent')).toBeDefined()
    expect(mock.mock.calls.some((call) => call[1]?.method === 'POST')).toBe(false)

    fireEvent.click(within(dialog).getByRole('checkbox', { name: /Pending Agent/ }))
    expect(await within(dialog).findByText(/部分 Agent 尚未开启 A2A CLI/)).toBeDefined()
    fireEvent.click(within(dialog).getByRole('checkbox', { name: /Ops Agent/ }))
    fireEvent.click(within(dialog).getByRole('button', { name: '创建虚拟令牌' }))

    await waitFor(() =>
      expect(requestBody(mock, 'POST')).toEqual({
        name: 'Ops Webhook 1',
        agent_ids: ['ag_pending', 'ag_ops'],
      }),
    )
    const reveal = await screen.findByRole('dialog', { name: '虚拟令牌已创建' })
    const secret = within(reveal).getByLabelText('完整虚拟令牌') as HTMLInputElement
    expect(secret.value).toBe('ahubvt_created1_secret-value-not-for-storage')
    const cached = [
      ...queryClient.getQueryCache().getAll().map((query) => query.state.data),
      ...queryClient.getMutationCache().getAll().map((mutation) => mutation.state.data),
    ]
    expect(JSON.stringify(cached)).not.toContain('secret-value-not-for-storage')
    expect(within(reveal).getByText(/Authorization: Bearer/)).toBeDefined()
    expect(within(reveal).queryByText(/MCP 客户端配置/)).toBeNull()

    fireEvent.click(within(reveal).getByRole('button', { name: '我已安全保存，关闭' }))
    await waitFor(() =>
      expect(screen.queryByLabelText('完整虚拟令牌')).toBeNull(),
    )
  })

  it('edits the name and replaces the authorized agents', async () => {
    const { mock } = stubAPI()
    renderWithProviders(<VirtualTokensPage />)

    fireEvent.click(await screen.findByRole('button', { name: '编辑虚拟令牌 Ops Webhook' }))
    const dialog = await screen.findByRole('dialog', { name: '编辑虚拟令牌' })
    const nameInput = within(dialog).getByRole('textbox', { name: /名称/ })
    fireEvent.change(nameInput, { target: { value: 'Ops Webhook v2' } })
    fireEvent.click(within(dialog).getByRole('checkbox', { name: /Pending Agent/ }))
    fireEvent.click(within(dialog).getByRole('button', { name: '保存修改' }))

    await waitFor(() =>
      expect(requestBody(mock, 'PATCH')).toEqual({
        name: 'Ops Webhook v2',
        agent_ids: ['ag_ops', 'ag_pending'],
      }),
    )
    expect(await screen.findByText('虚拟令牌已更新')).toBeDefined()
  })

  it('revokes a token only after confirmation', async () => {
    const { mock } = stubAPI()
    renderWithProviders(<VirtualTokensPage />)

    fireEvent.click(await screen.findByRole('button', { name: '撤销虚拟令牌 Ops Webhook' }))
    const firstDialog = await screen.findByRole('dialog', { name: '撤销虚拟令牌' })
    fireEvent.click(within(firstDialog).getByRole('button', { name: '取消' }))
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    expect(mock.mock.calls.some((call) => call[1]?.method === 'DELETE')).toBe(false)

    fireEvent.click(screen.getByRole('button', { name: '撤销虚拟令牌 Ops Webhook' }))
    const confirmDialog = await screen.findByRole('dialog', { name: '撤销虚拟令牌' })
    fireEvent.click(within(confirmDialog).getByRole('button', { name: '撤销虚拟令牌' }))
    await waitFor(() => expect(mock.mock.calls.some((call) => call[1]?.method === 'DELETE')).toBe(true))
    expect(await screen.findByText('虚拟令牌已撤销')).toBeDefined()
  })
})
