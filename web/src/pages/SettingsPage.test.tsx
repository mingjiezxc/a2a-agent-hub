import { describe, expect, it, vi } from 'vitest'
import { screen } from '@testing-library/react'
import SettingsPage from './SettingsPage'
import { meSchema, userSummarySchema } from '../lib/schemas'
import { jsonResponse, renderWithProviders, urlOf } from '../test/harness'

function stubFetch(
  handler: (input: RequestInfo | URL, init?: RequestInit) => Promise<Response> | Response,
) {
  const mock = vi.fn(
    async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => handler(input, init),
  )
  vi.stubGlobal('fetch', mock)
  return mock
}

function stubSettings(me: unknown) {
  return stubFetch((input) => {
    const url = urlOf(input)
    if (url.includes('/api/me')) return jsonResponse(me)
    if (url.includes('/api/auth/config')) {
      return jsonResponse({ dev_login: true, oauth_enabled: true, version: 'test' })
    }
    if (url.includes('/healthz') || url.includes('/readyz')) {
      return jsonResponse({ status: 'ok' })
    }
    return jsonResponse(null)
  })
}

function meWith(user: Record<string, unknown>) {
  return {
    user,
    csrf_token: 'csrf',
    features: { dev_login: true, oauth_enabled: true },
    version: '0.1.0',
  }
}

describe('user identity schema defaults', () => {
  it('defaults the new identity fields instead of leaving them undefined', () => {
    const me = meSchema.parse({ user: { id: 'u_1' } })
    expect(me.user.union_id).toBe('')
    expect(me.user.user_id).toBe('')

    const summary = userSummarySchema.parse({ id: 'u_1' })
    expect(summary.union_id).toBe('')
    expect(summary.lark_user_id).toBe('')
    // open_id stays for API compatibility.
    expect(summary.open_id).toBe('')
  })
})

describe('SettingsPage identity fields', () => {
  it('shows the Lark union id and user id without the open id', async () => {
    stubSettings(
      meWith({
        id: 'u_1',
        open_id: 'ou_should_not_render',
        union_id: 'on_union_1',
        user_id: 'ou_lark_user_1',
        name: '张三',
        avatar_url: '',
        email: 'zhangsan@example.com',
        role: 'admin',
      }),
    )

    renderWithProviders(<SettingsPage />)

    expect(await screen.findByText('飞书 Union ID')).toBeInTheDocument()
    expect(screen.getByText('飞书 User ID')).toBeInTheDocument()
    expect(await screen.findByText('on_union_1')).toBeInTheDocument()
    expect(screen.getByText('ou_lark_user_1')).toBeInTheDocument()
    expect(screen.queryByText('飞书 Open ID')).not.toBeInTheDocument()
    expect(screen.queryByText('ou_should_not_render')).not.toBeInTheDocument()
    expect(screen.getByText('A2A CLI 接入')).toBeInTheDocument()
    expect(
      screen.getByText(/\/a2a\/agents\/<agent-id>\/\.well-known\/agent-card\.json$/),
    ).toBeInTheDocument()
  })

  it('falls back to an em dash when the identity fields are absent', async () => {
    stubSettings(
      meWith({
        id: 'u_2',
        open_id: 'ou_legacy',
        name: '李四',
        avatar_url: '',
        email: '',
        role: 'member',
      }),
    )

    renderWithProviders(<SettingsPage />)

    const unionRow = (await screen.findByText('飞书 Union ID')).closest('div')
    expect(unionRow).not.toBeNull()
    expect(unionRow).toHaveTextContent('—')

    const userRow = screen.getByText('飞书 User ID').closest('div')
    expect(userRow).not.toBeNull()
    expect(userRow).toHaveTextContent('—')
    expect(screen.queryByText('ou_legacy')).not.toBeInTheDocument()
  })
})
