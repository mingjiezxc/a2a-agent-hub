import { useState } from 'react'
import { describe, expect, it, vi } from 'vitest'
import { fireEvent, screen, waitFor } from '@testing-library/react'
import { QueryClient } from '@tanstack/react-query'
import { AgentAccessPanel } from './AgentAccessPanel'
import { queryKeys } from '../../lib/query-keys'
import AgentsPage from '../../pages/AgentsPage'
import ChatPage from '../../pages/ChatPage'
import { agentSchema, conversationSchema, type AgentAccess } from '../../lib/schemas'
import { jsonResponse, renderWithProviders, urlOf } from '../../test/harness'

const ZHANG = {
  id: 'u_1',
  open_id: 'ou_zhang',
  union_id: '',
  lark_user_id: '',
  name: '张三',
  email: 'zhangsan@example.com',
  avatar_url: '',
  role: 'member',
  source: 'lark',
  status: 'active',
  created_at: '2026-12-01T00:00:00Z',
  last_login_at: null,
}
const LI = {
  id: 'u_2',
  open_id: 'ou_li',
  union_id: '',
  lark_user_id: '',
  name: '李四',
  email: 'lisi@example.com',
  avatar_url: '',
  role: 'member',
  source: 'lark',
  status: 'active',
  created_at: '2026-12-01T00:00:00Z',
  last_login_at: null,
}
const WANG = {
  id: 'u_3',
  open_id: 'ou_wang',
  union_id: '',
  lark_user_id: '',
  name: '王五',
  email: 'wangwu@example.com',
  avatar_url: '',
  role: 'admin',
  source: 'lark',
  status: 'active',
  created_at: '2026-12-01T00:00:00Z',
  last_login_at: null,
}
const EMAIL_ONLY_USER = {
  id: 'u_4',
  open_id: 'ou_hidden_email',
  union_id: '',
  lark_user_id: '',
  name: '',
  email: 'zhaoliu@example.com',
  avatar_url: '',
  role: 'member',
  source: 'lark',
  status: 'active',
  created_at: '2026-12-01T00:00:00Z',
  last_login_at: null,
}
const UNION_ONLY_USER = {
  id: 'u_5',
  open_id: 'ou_hidden_union',
  union_id: 'on_union_5',
  lark_user_id: 'ou_lark_5',
  name: '',
  email: '',
  avatar_url: '',
  role: 'member',
  source: 'lark',
  status: 'active',
  created_at: '2026-12-01T00:00:00Z',
  last_login_at: null,
}
const LARK_ID_ONLY_USER = {
  id: 'u_6',
  open_id: 'ou_hidden_lark',
  union_id: '',
  lark_user_id: 'ou_lark_6',
  name: '',
  email: '',
  avatar_url: '',
  role: 'member',
  source: 'lark',
  status: 'active',
  created_at: '2026-12-01T00:00:00Z',
  last_login_at: null,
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

const DEV_GROUP = { id: 'grp_dev', name: '研发组', member_count: 3 }
const OPS_GROUP = { id: 'grp_ops', name: '运维组', member_count: 1 }

function stubAccess(initial: {
  mode: string
  allow?: unknown[]
  deny?: unknown[]
  allowGroups?: unknown[]
  denyGroups?: unknown[]
}): ReturnType<typeof stubFetch> {
  return stubFetch((input, init) => {
    const url = urlOf(input)
    const method = init?.method ?? 'GET'
    if (method === 'GET' && url.includes('/api/agents/ag_1/access')) {
      return jsonResponse({
        mode: initial.mode,
        allow: initial.allow ?? [],
        deny: initial.deny ?? [],
        allow_groups: initial.allowGroups ?? [],
        deny_groups: initial.denyGroups ?? [],
      })
    }
    if (method === 'GET' && url.includes('/api/users')) {
      return jsonResponse({ items: [ZHANG, LI, WANG], total: 3 })
    }
    if (method === 'GET' && url.includes('/api/groups')) {
      return jsonResponse({ items: [DEV_GROUP, OPS_GROUP] })
    }
    if (method === 'PUT' && url.includes('/api/agents/ag_1/access')) {
      const body = JSON.parse(String(init?.body)) as { mode: string }
      return jsonResponse({
        mode: body.mode,
        allow: [],
        deny: [],
        allow_groups: [],
        deny_groups: [],
      })
    }
    throw new Error(`unhandled ${method} ${url}`)
  })
}

describe('AgentAccessPanel', () => {
  it('saves the selected mode and both user lists', async () => {
    const mock = stubAccess({ mode: 'open' })
    renderWithProviders(<AgentAccessPanel agentId="ag_1" />)

    fireEvent.click(await screen.findByRole('radio', { name: /受限/ }))

    fireEvent.change(screen.getByLabelText('搜索用户加入白名单'), {
      target: { value: '张' },
    })
    fireEvent.click(await screen.findByRole('button', { name: '添加 张三 到白名单' }))

    fireEvent.change(screen.getByLabelText('搜索用户加入黑名单'), {
      target: { value: '李' },
    })
    fireEvent.click(await screen.findByRole('button', { name: '添加 李四 到黑名单' }))

    fireEvent.click(screen.getByRole('button', { name: '保存访问控制' }))

    await waitFor(() => expect(mock.mock.calls.some((call) => call[1]?.method === 'PUT')).toBe(true))
    expect(bodyOf(mock, 'PUT')).toEqual({
      mode: 'restricted',
      allow_user_ids: ['u_1'],
      deny_user_ids: ['u_2'],
      allow_group_ids: [],
      deny_group_ids: [],
    })
  })

  it('moves a user between the allow and deny lists instead of duplicating them', async () => {
    const mock = stubAccess({ mode: 'restricted', allow: [ZHANG], deny: [LI] })
    renderWithProviders(<AgentAccessPanel agentId="ag_1" />)

    expect(
      await screen.findByRole('button', { name: '移出黑名单 李四' }),
    ).toBeInTheDocument()

    fireEvent.change(screen.getByLabelText('搜索用户加入白名单'), {
      target: { value: '李' },
    })
    fireEvent.click(await screen.findByRole('button', { name: '添加 李四 到白名单' }))
    expect(screen.queryByRole('button', { name: '移出黑名单 李四' })).not.toBeInTheDocument()
    expect(screen.getByRole('button', { name: '移出白名单 李四' })).toBeInTheDocument()

    fireEvent.change(screen.getByLabelText('搜索用户加入黑名单'), {
      target: { value: '张' },
    })
    fireEvent.click(await screen.findByRole('button', { name: '添加 张三 到黑名单' }))
    expect(screen.queryByRole('button', { name: '移出白名单 张三' })).not.toBeInTheDocument()
    expect(screen.getByRole('button', { name: '移出黑名单 张三' })).toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: '保存访问控制' }))
    await waitFor(() => expect(mock.mock.calls.some((call) => call[1]?.method === 'PUT')).toBe(true))
    expect(bodyOf(mock, 'PUT')).toEqual({
      mode: 'restricted',
      allow_user_ids: ['u_2'],
      deny_user_ids: ['u_1'],
      allow_group_ids: [],
      deny_group_ids: [],
    })
  })

  it('assigns groups to the allow and deny lists', async () => {
    const mock = stubAccess({ mode: 'restricted', allowGroups: [DEV_GROUP] })
    renderWithProviders(<AgentAccessPanel agentId="ag_1" />)

    // The stored allow group renders as a chip and is not offered again.
    expect(await screen.findByRole('button', { name: '移出组白名单 研发组' })).toBeInTheDocument()
    fireEvent.change(screen.getByLabelText('搜索用户组加入黑名单'), { target: { value: '运' } })
    fireEvent.click(await screen.findByRole('button', { name: '添加 运维组 到组黑名单' }))

    fireEvent.click(screen.getByRole('button', { name: '保存访问控制' }))
    await waitFor(() => expect(mock.mock.calls.some((call) => call[1]?.method === 'PUT')).toBe(true))
    expect(bodyOf(mock, 'PUT')).toEqual({
      mode: 'restricted',
      allow_user_ids: [],
      deny_user_ids: [],
      allow_group_ids: ['grp_dev'],
      deny_group_ids: ['grp_ops'],
    })
  })

  it('moves a group between the allow and deny lists', async () => {
    stubAccess({ mode: 'restricted', allowGroups: [DEV_GROUP] })
    renderWithProviders(<AgentAccessPanel agentId="ag_1" />)

    fireEvent.change(await screen.findByLabelText('搜索用户组加入黑名单'), {
      target: { value: '不存在的组' },
    })
    expect(await screen.findByText('没有匹配的用户组')).toBeInTheDocument()

    fireEvent.change(screen.getByLabelText('搜索用户组加入黑名单'), { target: { value: '研' } })
    fireEvent.click(await screen.findByRole('button', { name: '添加 研发组 到组黑名单' }))
    expect(screen.queryByRole('button', { name: '移出组白名单 研发组' })).not.toBeInTheDocument()
    expect(screen.getByRole('button', { name: '移出组黑名单 研发组' })).toBeInTheDocument()
  })

  it('resets the form when the agent changes', async () => {
    const queryClient = new QueryClient({
      defaultOptions: {
        queries: {
          retry: false,
          staleTime: Infinity,
          gcTime: Infinity,
          refetchOnWindowFocus: false,
        },
        mutations: { retry: false },
      },
    })
    queryClient.setQueryData<AgentAccess>(queryKeys.agentAccess('ag_1'), {
      mode: 'restricted',
      allow: [ZHANG],
      deny: [],
      allow_groups: [],
      deny_groups: [],
    })
    queryClient.setQueryData<AgentAccess>(queryKeys.agentAccess('ag_2'), {
      mode: 'open',
      allow: [],
      deny: [],
      allow_groups: [],
      deny_groups: [],
    })

    function Harness() {
      const [agentId, setAgentId] = useState('ag_1')
      return (
        <div>
          <AgentAccessPanel agentId={agentId} />
          <button type="button" onClick={() => setAgentId('ag_2')}>
            切换 Agent
          </button>
        </div>
      )
    }

    renderWithProviders(<Harness />, { queryClient })

    expect(await screen.findByRole('radio', { name: /受限/ })).toBeChecked()
    expect(screen.getByRole('button', { name: '移出白名单 张三' })).toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: '切换 Agent' }))

    await waitFor(() => expect(screen.getByRole('radio', { name: /开放/ })).toBeChecked())
    expect(screen.queryByRole('button', { name: '移出白名单 张三' })).not.toBeInTheDocument()
  })

  it('labels users by name, email or union id instead of open_id', async () => {
    stubFetch((input, init) => {
      const url = urlOf(input)
      const method = init?.method ?? 'GET'
      if (method === 'GET' && url.includes('/api/agents/ag_1/access')) {
        return jsonResponse({ mode: 'restricted', allow: [], deny: [], allow_groups: [], deny_groups: [] })
      }
      if (method === 'GET' && url.includes('/api/users')) {
        return jsonResponse({
          items: [EMAIL_ONLY_USER, UNION_ONLY_USER, LARK_ID_ONLY_USER],
          total: 3,
        })
      }
      throw new Error(`unhandled ${method} ${url}`)
    })

    renderWithProviders(<AgentAccessPanel agentId="ag_1" />)

    const allowSearch = await screen.findByLabelText('搜索用户加入白名单')
    expect(allowSearch).toHaveAttribute('placeholder', '姓名 / 邮箱 / Union ID')
    fireEvent.change(allowSearch, { target: { value: 'u' } })

    expect(
      await screen.findByRole('button', { name: '添加 zhaoliu@example.com 到白名单' }),
    ).toBeInTheDocument()
    expect(
      screen.getByRole('button', { name: '添加 on_union_5 到白名单' }),
    ).toBeInTheDocument()
    expect(
      screen.getByRole('button', { name: '添加 ou_lark_6 到白名单' }),
    ).toBeInTheDocument()
    // open_id is no longer treated as an identity anywhere in the picker.
    expect(screen.queryByText('ou_hidden_email')).not.toBeInTheDocument()
    expect(screen.queryByText('ou_hidden_union')).not.toBeInTheDocument()
    expect(screen.queryByText('ou_hidden_lark')).not.toBeInTheDocument()
  })

  it('explains admin bypass, deny precedence and the empty allow list', async () => {
    stubAccess({ mode: 'restricted' })
    renderWithProviders(<AgentAccessPanel agentId="ag_1" />)

    expect(await screen.findByText('管理员始终放行，不受白名单和黑名单限制。')).toBeInTheDocument()
    expect(
      screen.getByText('黑名单优先：加入黑名单会覆盖白名单，个人条目与组条目同理。'),
    ).toBeInTheDocument()
    expect(screen.getByText('组与个人条目取并集；任一处的黑名单都会拒绝。')).toBeInTheDocument()
    expect(
      screen.getByText('受限模式下白名单为空时，除管理员外无人可用。'),
    ).toBeInTheDocument()
  })
})

describe('AgentsPage access badge', () => {
  it('marks restricted agents with a 受限 badge', async () => {
    const restricted = agentSchema.parse({
      id: 'ag_restricted',
      name: '受限 Agent',
      status: 'online',
      access_mode: 'restricted',
    })
    const open = agentSchema.parse({
      id: 'ag_open',
      name: '开放 Agent',
      status: 'online',
      access_mode: 'open',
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
      if (url.includes('/api/agents')) return jsonResponse([restricted, open])
      return jsonResponse(null)
    })

    renderWithProviders(<AgentsPage />)

    expect(await screen.findByRole('heading', { name: 'Agents' })).toBeInTheDocument()
    expect(await screen.findByText('受限 Agent')).toBeInTheDocument()
    expect(screen.getAllByText('受限')).toHaveLength(1)
  })
})

describe('ChatPage access denials', () => {
  it('warns and disables the composer for a conversation whose agent was revoked', async () => {
    const allowed = agentSchema.parse({ id: 'ag_allowed', name: '可用 Agent', status: 'online' })
    const revokedConversation = conversationSchema.parse({
      id: 'conv_1',
      agent_id: 'ag_revoked',
      agent_name: '被撤销 Agent',
      title: '旧会话',
      last_message: '你好',
    })
    stubFetch((input) => {
      const url = urlOf(input)
      if (url.includes('/api/conversations/conv_1')) {
        return jsonResponse({ ...revokedConversation, messages: [] })
      }
      if (url.includes('/api/conversations')) return jsonResponse([revokedConversation])
      if (url.includes('/api/agents')) return jsonResponse([allowed])
      return jsonResponse(null)
    })

    renderWithProviders(<ChatPage />, { route: '/?c=conv_1&agent=ag_revoked' })

    expect(await screen.findByText(/已被撤销访问权限/)).toBeInTheDocument()
    expect(screen.getByLabelText('输入消息')).toBeDisabled()
  })

  it('explains that no agent is available when the user has no access', async () => {
    stubFetch((input) => {
      const url = urlOf(input)
      if (url.includes('/api/conversations')) return jsonResponse([])
      if (url.includes('/api/agents')) return jsonResponse([])
      return jsonResponse(null)
    })

    renderWithProviders(<ChatPage />)

    expect(
      await screen.findByText('没有可用的 Agent；请联系管理员授权或添加 Agent'),
    ).toBeInTheDocument()
    expect(screen.getByLabelText('输入消息')).toBeDisabled()
  })
})
