import { describe, expect, it, vi } from 'vitest'
import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import UsersPage from './UsersPage'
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

function userRow(overrides: Record<string, unknown>) {
  return {
    id: 'u_x',
    open_id: 'ou_x',
    union_id: '',
    lark_user_id: '',
    name: '',
    email: '',
    avatar_url: '',
    role: 'member',
    source: 'lark',
    status: 'active',
    created_at: '2026-12-01T00:00:00Z',
    last_login_at: '2026-12-05T00:00:00Z',
    ...overrides,
  }
}

const ADMIN_ROW = userRow({ id: 'u_admin', name: '管理员', role: 'admin' })
const ZHANG = userRow({ id: 'u_1', name: '张三', email: 'zhangsan@example.com' })
const LI = userRow({ id: 'u_2', name: '李四', status: 'disabled' })

function stubUsers(
  rows: ReturnType<typeof userRow>[],
  options: { lastAdminError?: boolean } = {},
) {
  const mock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
    const url = urlOf(input)
    const method = init?.method ?? 'GET'
    if (url.includes('/api/me')) return jsonResponse(ME)
    if (method === 'GET' && url.includes('/api/users')) {
      const query = new URL(url, 'http://localhost').searchParams.get('q') ?? ''
      const keyword = query.trim().toLowerCase()
      const items = keyword
        ? rows.filter((row) =>
            [row.name, row.email, row.union_id, row.lark_user_id]
              .filter(Boolean)
              .some((value) => String(value).toLowerCase().includes(keyword)),
          )
        : rows
      return jsonResponse({ items })
    }
    if (method === 'PATCH' && url.includes('/api/users/')) {
      if (options.lastAdminError) {
        return jsonResponse(null, 400, { code: 1001, message: '至少保留一名启用状态的管理员' })
      }
      const id = url.split('/').pop()
      const target = rows.find((row) => row.id === id) ?? rows[0]
      const body = JSON.parse(String(init?.body)) as Record<string, unknown>
      return jsonResponse({ ...target, ...body })
    }
    throw new Error(`unhandled ${method} ${url}`)
  })
  vi.stubGlobal('fetch', mock)
  return mock
}

function bodyOf(mock: ReturnType<typeof stubUsers>): Record<string, unknown> {
  const call = mock.mock.calls.find((entry) => (entry[1]?.method ?? 'GET') === 'PATCH')
  if (!call) throw new Error('missing PATCH request')
  return JSON.parse(String(call[1]?.body)) as Record<string, unknown>
}

describe('UsersPage', () => {
  it('lists users with role and status and protects the current admin', async () => {
    stubUsers([ADMIN_ROW, ZHANG, LI])
    renderWithProviders(<UsersPage />)

    expect(await screen.findByText('张三')).toBeDefined()
    expect(screen.getByText('李四')).toBeDefined()
    expect(screen.getByText('已禁用')).toBeDefined()
    expect(screen.getByText('本人')).toBeDefined()

    expect(screen.getByRole('button', { name: '设为成员 管理员' })).toBeDisabled()
    expect(screen.getByRole('button', { name: '禁用用户 管理员' })).toBeDisabled()
  })

  it('promotes a member to admin', async () => {
    const mock = stubUsers([ADMIN_ROW, ZHANG])
    renderWithProviders(<UsersPage />)

    fireEvent.click(await screen.findByRole('button', { name: '设为管理员 张三' }))
    await waitFor(() => expect(bodyOf(mock)).toEqual({ role: 'admin' }))
    expect(await screen.findByText('用户角色已更新')).toBeDefined()
  })

  it('disables a user after confirmation', async () => {
    const mock = stubUsers([ADMIN_ROW, ZHANG])
    renderWithProviders(<UsersPage />)

    fireEvent.click(await screen.findByRole('button', { name: '禁用用户 张三' }))
    const dialog = await screen.findByRole('dialog')
    fireEvent.click(within(dialog).getByRole('button', { name: '禁用' }))
    await waitFor(() => expect(bodyOf(mock)).toEqual({ status: 'disabled' }))
    expect(await screen.findByText('用户状态已更新')).toBeDefined()
  })

  it('enables a disabled user without a confirmation', async () => {
    const mock = stubUsers([ADMIN_ROW, LI])
    renderWithProviders(<UsersPage />)

    fireEvent.click(await screen.findByRole('button', { name: '启用用户 李四' }))
    await waitFor(() => expect(bodyOf(mock)).toEqual({ status: 'active' }))
  })

  it('searches the directory through the API so accounts beyond the cap are reachable', async () => {
    const mock = stubUsers([ADMIN_ROW, ZHANG, LI])
    renderWithProviders(<UsersPage />)

    expect(await screen.findByText('张三')).toBeDefined()
    fireEvent.change(screen.getByLabelText('搜索用户'), { target: { value: '李' } })

    await waitFor(() => {
      const call = mock.mock.calls.find((entry) => {
        const url = new URL(String(urlOf(entry[0])), 'http://localhost')
        return url.pathname === '/api/users' && url.searchParams.get('q') === '李'
      })
      expect(call).toBeTruthy()
    })
    await waitFor(() => expect(screen.queryByText('张三')).not.toBeInTheDocument())
    expect(screen.getByText('李四')).toBeDefined()
  })

  it('surfaces the last-admin protection from the API', async () => {
    stubUsers([ADMIN_ROW, ZHANG], { lastAdminError: true })
    renderWithProviders(<UsersPage />)

    fireEvent.click(await screen.findByRole('button', { name: '设为管理员 张三' }))
    expect(await screen.findByText('至少保留一名启用状态的管理员')).toBeDefined()
  })
})
