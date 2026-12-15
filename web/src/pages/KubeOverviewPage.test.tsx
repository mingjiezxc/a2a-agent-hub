import { describe, expect, it, vi } from 'vitest'
import { fireEvent, screen, waitFor } from '@testing-library/react'
import KubeOverviewPage from './KubeOverviewPage'
import { jsonResponse, renderWithProviders, urlOf } from '../test/harness'

const OVERVIEW = {
  in_cluster: true,
  can_write: true,
  write_namespaces: ['team'],
  discovery_namespaces: [],
}

describe('KubeOverviewPage', () => {
  it('associates a discovered kagent candidate without asking for a controller URL', async () => {
    const mock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
      const url = urlOf(input)
      const method = init?.method ?? 'GET'
      if (method === 'GET' && url.includes('/api/kube/overview')) return jsonResponse(OVERVIEW)
      if (method === 'GET' && url.includes('/api/kube/discovery')) {
        return jsonResponse({
          kagent: [
            {
              kind: 'kagent',
              namespace: 'kagent',
              name: 'kagent-kagent',
              associable: true,
              detail: 'controller: kagent-controller',
              controller_url: 'http://kagent-controller.kagent.svc.cluster.local:8083',
              ready: true,
              agent_count: 2,
            },
          ],
          agentgateway: [],
          warnings: [],
        })
      }
      if (method === 'GET' && url.includes('/api/kube/associations')) return jsonResponse([])
      if (method === 'POST' && url.includes('/api/kube/associations')) {
        const body = JSON.parse(String(init?.body)) as Record<string, unknown>
        return jsonResponse({
          id: 'src_new', kind: body.kind, name: body.name, namespace: body.namespace,
          status: 'ok', status_detail: '', enabled: true,
          controller_url: body.controller_url, console_url: '',
          sync_interval: 300, default_access_mode: 'restricted',
          agent_count: 0, missing_count: 0, last_synced_at: null,
          created_at: '2026-12-15T00:00:00Z', updated_at: '2026-12-15T00:00:00Z',
        }, 201)
      }
      throw new Error(`unhandled ${method} ${url}`)
    })
    vi.stubGlobal('fetch', mock)
    renderWithProviders(<KubeOverviewPage />)

    expect(await screen.findByText('kagent-kagent')).toBeDefined()
    fireEvent.click(screen.getByRole('button', { name: '关联' }))
    await waitFor(() => {
      const call = mock.mock.calls.find(
        ([input, init]) =>
          (init?.method ?? 'GET') === 'POST' && urlOf(input).includes('/api/kube/associations'),
      )
      expect(call).toBeDefined()
    })
    const call = mock.mock.calls.find(
      ([input, init]) =>
        (init?.method ?? 'GET') === 'POST' && urlOf(input).includes('/api/kube/associations'),
    )!
    expect(JSON.parse(String(call[1]?.body))).toMatchObject({
      kind: 'kagent',
      namespace: 'kagent',
      controller_url: 'http://kagent-controller.kagent.svc.cluster.local:8083',
      sync: true,
    })
  })
})
