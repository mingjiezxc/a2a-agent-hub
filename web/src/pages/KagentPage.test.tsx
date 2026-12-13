import { describe, expect, it, vi } from 'vitest'
import { fireEvent, screen, waitFor } from '@testing-library/react'
import KagentPage from './KagentPage'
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

const CONFIG = {
  in_cluster: true,
  default_namespace: 'kagent',
  default_controller_url: 'http://kagent-controller.kagent.svc.cluster.local:8083',
}

const SOURCE = {
  id: 'src_1',
  name: 'kagent 集群',
  kind: 'kagent',
  namespace: 'kagent',
  controller_url: 'http://kagent-controller.kagent.svc.cluster.local:8083',
  sync_interval: 300,
  default_access_mode: 'restricted',
  enabled: true,
  status: 'ok',
  status_detail: '',
  last_synced_at: '2026-12-13T05:00:00Z',
  agent_count: 2,
  missing_count: 0,
  created_at: '2026-12-13T04:00:00Z',
  updated_at: '2026-12-13T05:00:00Z',
}

const ITEM = {
  ref: 'kagent/kagent/test-echo',
  name: 'test-echo',
  template: 'test-echo',
  model: 'OpenAI/deepseek-flash',
  ready: true,
  state: 'active',
  agent_id: 'ag_1',
  agent_name: 'test-echo',
  agent_url: 'http://kagent-controller.kagent.svc.cluster.local:8083/agents/kagent/test-echo',
  agent_status: 'online',
}

const EMPTY_SYNC = {
  scanned: 2, created: 0, adopted: 0, updated: 0, missing: 0, refreshed: 0,
  url_changed: 0, auth_cleared: 0, warnings: [], errors: [],
}

function stubApi(initial: unknown[] = [SOURCE]) {
  let sources = [...initial]
  const mock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
    const url = urlOf(input)
    const method = init?.method ?? 'GET'
    if (url.includes('/api/me')) return jsonResponse(ME)
    if (method === 'GET' && url.includes('/api/kagent/config')) return jsonResponse(CONFIG)
    if (method === 'GET' && /\/api\/kagent\/sources\/[^/]+$/.test(url)) {
      return jsonResponse({ source: SOURCE, items: [ITEM] })
    }
    if (method === 'GET' && url.includes('/api/kagent/sources')) return jsonResponse(sources)
    if (method === 'POST' && url.includes('/sync')) {
      return jsonResponse({ source: SOURCE, sync: EMPTY_SYNC })
    }
    if (method === 'POST' && url.includes('/api/kagent/sources')) {
      const body = JSON.parse(String(init?.body)) as Record<string, unknown>
      const created = { ...SOURCE, id: 'src_new', name: String(body.name) }
      sources = [...sources, created]
      return jsonResponse({ source: created, sync: { ...EMPTY_SYNC, created: 2 } }, 201)
    }
    if (method === 'DELETE') return jsonResponse({ unlinked: 2 })
    throw new Error(`unhandled ${method} ${url}`)
  })
  vi.stubGlobal('fetch', mock)
  return mock
}

function bodyOf(mock: ReturnType<typeof stubApi>, method: string, fragment: string) {
  const call = mock.mock.calls.find(
    (entry) => (entry[1]?.method ?? 'GET') === method && urlOf(entry[0]).includes(fragment),
  )
  if (!call) throw new Error(`missing ${method} ${fragment}`)
  return JSON.parse(String(call[1]?.body)) as Record<string, unknown>
}

describe('KagentPage', () => {
  it('renders sources with status and counts', async () => {
    stubApi()
    renderWithProviders(<KagentPage />)

    expect(await screen.findByText('kagent 集群')).toBeDefined()
    expect(screen.getByText('同步正常')).toBeDefined()
    expect(screen.getByText('2 个')).toBeDefined()
    expect(screen.getByText('ns/kagent')).toBeDefined()
    expect(screen.getByText(/默认受限/)).toBeDefined()
  })

  it('creates a source and sends the sync flag', async () => {
    const mock = stubApi()
    renderWithProviders(<KagentPage />)

    expect(await screen.findByText('kagent 集群')).toBeDefined()
    const addButton = await screen.findByRole('button', { name: '添加关联' })
    await waitFor(() => expect(addButton).toBeEnabled())
    fireEvent.click(addButton)
    expect(await screen.findByRole('dialog')).toBeDefined()
    fireEvent.change(screen.getByLabelText(/关联名称/), { target: { value: '新关联' } })
    fireEvent.click(screen.getByRole('button', { name: '创建并同步' }))

    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    const body = bodyOf(mock, 'POST', '/api/kagent/sources')
    expect(body).toMatchObject({
      name: '新关联',
      namespace: 'kagent',
      controller_url: CONFIG.default_controller_url,
      sync: true,
      default_access_mode: 'restricted',
    })
    expect(await screen.findByText('Kagent 关联已创建')).toBeDefined()
  })

  it('syncs a source and shows the summary', async () => {
    const mock = stubApi()
    renderWithProviders(<KagentPage />)

    fireEvent.click(await screen.findByRole('button', { name: '同步' }))
    await waitFor(() =>
      expect(
        mock.mock.calls.some(
          ([input, init]) =>
            urlOf(input).includes('/api/kagent/sources/src_1/sync') &&
            (init?.method ?? 'GET') === 'POST',
        ),
      ).toBe(true),
    )
    expect(await screen.findByText('Kagent 同步完成')).toBeDefined()
  })

  it('opens the discovered directory', async () => {
    stubApi()
    renderWithProviders(<KagentPage />)

    fireEvent.click(await screen.findByRole('button', { name: '目录' }))
    expect(await screen.findByText('kagent/kagent/test-echo')).toBeDefined()
    expect(screen.getByText('OpenAI/deepseek-flash')).toBeDefined()
  })

  it('deletes a source after confirmation', async () => {
    const mock = stubApi()
    renderWithProviders(<KagentPage />)

    fireEvent.click(await screen.findByRole('button', { name: '删除 Kagent 关联' }))
    fireEvent.click(await screen.findByRole('button', { name: '删除关联' }))
    await waitFor(() =>
      expect(
        mock.mock.calls.some(
          ([input, init]) =>
            /\/api\/kagent\/sources\/src_1$/.test(urlOf(input)) &&
            (init?.method ?? 'GET') === 'DELETE',
        ),
      ).toBe(true),
    )
    expect(await screen.findByText('Kagent 关联已删除')).toBeDefined()
  })
})
