import { describe, expect, it, vi } from 'vitest'
import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import GroupsPage from './GroupsPage'
import { jsonResponse, renderWithProviders, urlOf } from '../test/harness'

const ME = {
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

const ZHANG = {
  id: 'u_1',
  open_id: 'ou_1',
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

const DEV_GROUP = {
  id: 'grp_dev',
  name: '研发组',
  description: '平台研发',
  is_default: true,
  member_count: 2,
  agent_count: 1,
  members: [ZHANG],
  created_at: '2026-12-01T00:00:00Z',
  updated_at: '2026-12-02T00:00:00Z',
}

const OPS_GROUP = {
  ...DEV_GROUP,
  id: 'grp_ops',
  name: '运维组',
  description: '',
  is_default: false,
  member_count: 0,
  agent_count: 0,
  members: [],
}

function stubApi(initial: unknown[], options: { conflictOnCreate?: boolean } = {}) {
  let groups = [...initial]
  const mock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
    const url = urlOf(input)
    const method = init?.method ?? 'GET'
    if (url.includes('/api/me')) return jsonResponse(ME)
    if (method === 'GET' && /\/api\/groups\/[^/]+$/.test(url)) {
      const id = url.split('/').pop()
      const found = groups.find((group) => (group as { id: string }).id === id)
      return found ? jsonResponse(found) : jsonResponse(null, 404, { code: 1004, message: '用户组不存在' })
    }
    if (method === 'GET' && url.includes('/api/groups')) return jsonResponse({ items: groups })
    if (method === 'GET' && url.includes('/api/users')) return jsonResponse({ items: [ZHANG] })
    if (method === 'POST' && url.includes('/api/groups')) {
      if (options.conflictOnCreate) {
        return jsonResponse(null, 409, { code: 1005, message: '已存在同名用户组' })
      }
      const body = JSON.parse(String(init?.body)) as {
        name: string
        description: string
        is_default: boolean
        member_ids: string[]
      }
      const created = {
        ...DEV_GROUP,
        id: 'grp_new',
        name: body.name,
        description: body.description,
        is_default: body.is_default,
        member_count: body.member_ids.length,
        agent_count: 0,
        members: body.member_ids.length ? [ZHANG] : [],
      }
      groups = [...groups, created]
      return jsonResponse(created, 201)
    }
    if (method === 'PATCH') {
      const body = JSON.parse(String(init?.body)) as Record<string, unknown>
      return jsonResponse({ ...DEV_GROUP, ...body })
    }
    if (method === 'DELETE') return jsonResponse({ deleted: true, agents_affected: 1 })
    throw new Error(`unhandled ${method} ${url}`)
  })
  vi.stubGlobal('fetch', mock)
  return mock
}

function bodyOf(mock: ReturnType<typeof stubApi>, method: string): Record<string, unknown> {
  const call = mock.mock.calls.find((entry) => (entry[1]?.method ?? 'GET') === method)
  if (!call) throw new Error(`missing ${method} request`)
  return JSON.parse(String(call[1]?.body)) as Record<string, unknown>
}

describe('GroupsPage', () => {
  it('renders groups with the default badge, counts and switches', async () => {
    stubApi([DEV_GROUP, OPS_GROUP])
    renderWithProviders(<GroupsPage />)

    expect(await screen.findByText('研发组')).toBeDefined()
    expect(screen.getByText('运维组')).toBeDefined()
    expect(screen.getByText('平台研发')).toBeDefined()
    expect(screen.getByText('默认')).toBeDefined()
    expect(screen.getByRole('switch', { name: '新用户默认加入 研发组' })).toBeChecked()
    expect(screen.getByRole('switch', { name: '新用户默认加入 运维组' })).not.toBeChecked()
  })

  it('creates a group with the default flag and the selected members', async () => {
    const mock = stubApi([DEV_GROUP])
    renderWithProviders(<GroupsPage />)

    fireEvent.click(await screen.findByRole('button', { name: '新建用户组' }))
    fireEvent.change(screen.getByLabelText(/名称/), { target: { value: '新组' } })
    fireEvent.change(screen.getByLabelText('描述'), { target: { value: '说明' } })
    fireEvent.click(screen.getByLabelText('新用户默认加入'))
    fireEvent.change(screen.getByLabelText('搜索成员'), { target: { value: '张' } })
    fireEvent.click(await screen.findByRole('button', { name: '添加 张三' }))
    fireEvent.click(screen.getByRole('button', { name: '保存' }))

    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    expect(bodyOf(mock, 'POST')).toEqual({
      name: '新组',
      description: '说明',
      is_default: true,
      member_ids: ['u_1'],
    })
    expect(await screen.findByText('用户组已创建')).toBeDefined()
  })

  it('renames a group without rewriting its member set', async () => {
    const mock = stubApi([DEV_GROUP])
    renderWithProviders(<GroupsPage />)

    fireEvent.click(await screen.findByRole('button', { name: '编辑用户组 研发组' }))
    const nameInput = (await screen.findByLabelText(/名称/)) as HTMLInputElement
    await waitFor(() => expect(nameInput.value).toBe('研发组'))
    fireEvent.change(nameInput, { target: { value: '研发中心' } })
    fireEvent.click(screen.getByRole('button', { name: '保存' }))

    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    const body = bodyOf(mock, 'PATCH')
    expect(body.name).toBe('研发中心')
    // member_ids is omitted so a >500-member default group can still be renamed.
    expect(body.member_ids).toBeUndefined()
  })

  it('sends the member set only when the members changed', async () => {
    const mock = stubApi([DEV_GROUP])
    renderWithProviders(<GroupsPage />)

    fireEvent.click(await screen.findByRole('button', { name: '编辑用户组 研发组' }))
    await waitFor(() =>
      expect((screen.getByLabelText(/名称/) as HTMLInputElement).value).toBe('研发组'),
    )
    fireEvent.click(screen.getByRole('button', { name: '移除成员 张三' }))
    fireEvent.click(screen.getByRole('button', { name: '保存' }))

    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    expect(bodyOf(mock, 'PATCH').member_ids).toEqual([])
  })

  it('toggles the default flag from the table', async () => {
    const mock = stubApi([DEV_GROUP])
    renderWithProviders(<GroupsPage />)

    const toggle = await screen.findByRole('switch', { name: '新用户默认加入 研发组' })
    fireEvent.click(toggle)
    await waitFor(() => expect(bodyOf(mock, 'PATCH')).toEqual({ is_default: false }))
    expect(await screen.findByText('已取消默认用户组')).toBeDefined()
  })

  it('deletes a group and warns about the referenced agents', async () => {
    const mock = stubApi([DEV_GROUP])
    renderWithProviders(<GroupsPage />)

    fireEvent.click(await screen.findByRole('button', { name: '删除用户组 研发组' }))
    const dialog = await screen.findByRole('dialog')
    expect(within(dialog).getAllByText(/1 个 Agent/).length).toBeGreaterThan(0)
    fireEvent.click(within(dialog).getByRole('button', { name: '删除' }))

    await waitFor(() =>
      expect(mock.mock.calls.some((entry) => (entry[1]?.method ?? '') === 'DELETE')).toBe(true),
    )
  })

  it('surfaces a duplicate name conflict from the API', async () => {
    stubApi([DEV_GROUP], { conflictOnCreate: true })
    renderWithProviders(<GroupsPage />)

    fireEvent.click(await screen.findByRole('button', { name: '新建用户组' }))
    fireEvent.change(screen.getByLabelText(/名称/), { target: { value: '研发组' } })
    fireEvent.click(screen.getByRole('button', { name: '保存' }))

    expect(await screen.findByText('已存在同名用户组')).toBeDefined()
    expect(screen.getByRole('dialog')).toBeDefined()
  })
})
