import { describe, expect, it, vi } from 'vitest'
import { render, screen } from '@testing-library/react'
import { QueryClientProvider } from '@tanstack/react-query'
import { MemoryRouter } from 'react-router-dom'
import App from './App'
import { createTestQueryClient, errorResponse, jsonResponse, urlOf } from './test/harness'

function stubRoutes(handlers: { me: () => Response }) {
  vi.stubGlobal(
    'fetch',
    vi.fn(async (input: RequestInfo | URL) => {
      const url = urlOf(input)
      if (url.includes('/api/me')) return handlers.me()
      if (url.includes('/api/auth/config')) {
        return jsonResponse({ dev_login: true, oauth_enabled: true, version: 'test' })
      }
      if (url.includes('/api/agents')) return jsonResponse([])
      if (url.includes('/api/conversations')) return jsonResponse([])
      return jsonResponse(null)
    }),
  )
}

function renderApp() {
  return render(
    <QueryClientProvider client={createTestQueryClient()}>
      <MemoryRouter initialEntries={['/']}>
        <App />
      </MemoryRouter>
    </QueryClientProvider>,
  )
}

describe('App shell', () => {
  it('redirects unauthenticated visitors to the Chinese login page', async () => {
    stubRoutes({ me: () => errorResponse(1002, 401, '请先登录') })
    renderApp()

    expect(
      await screen.findByRole('heading', { name: '登录控制台' }, { timeout: 3000 }),
    ).toBeInTheDocument()
    expect(screen.getByRole('link', { name: /使用飞书登录/ })).toHaveAttribute(
      'href',
      '/api/auth/lark/start?return_to=%2F',
    )
    expect(
      await screen.findByRole('button', { name: /开发登录（本地）/ }),
    ).toBeInTheDocument()
  })

  it('renders the authenticated console shell and chat landing state', async () => {
    stubRoutes({
      me: () =>
        jsonResponse({
          user: {
            id: 'u_1',
            open_id: 'ou_1',
            name: '张三',
            avatar_url: '',
            email: 'zhangsan@example.com',
            role: 'admin',
          },
          csrf_token: 'csrf',
          features: { dev_login: false, oauth_enabled: true },
          version: '0.1.0',
        }),
    })
    renderApp()

    expect(
      await screen.findByRole('heading', { name: '还没有可用的 Agent' }, { timeout: 5000 }),
    ).toBeInTheDocument()
    const nav = screen.getByRole('navigation', { name: '主导航' })
    expect(nav).toHaveTextContent('对话')
    expect(nav).toHaveTextContent('Agents')
    expect(nav).toHaveTextContent('访问令牌')
    expect(screen.getByRole('button', { name: '用户菜单' })).toBeInTheDocument()
  })
})
