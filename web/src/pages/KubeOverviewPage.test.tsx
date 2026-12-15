import { describe, expect, it, vi } from 'vitest'
import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import { jsonResponse, urlOf } from '../test/harness'
import {
  makeAssociation,
  makeCluster,
  makeExternalCluster,
  makeOverview,
  renderKubePage,
} from '../test/kube-harness'
import type { Association } from '../lib/kube'

const CONTROLLER_URL = 'http://kagent-controller.kagent.svc.cluster.local:8083'

describe('KubeOverviewPage', () => {
  it('quick-associates an in-cluster kagent candidate and shows cluster context in the list', async () => {
    const cluster = makeCluster({ write_namespaces: ['team'] })
    const existing = makeAssociation({
      id: 'src_existing',
      name: '已有关联',
      cluster_id: 'incluster',
      cluster_name: '当前集群',
    })
    let created: Association | null = null
    const mock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
      const url = urlOf(input)
      const method = init?.method ?? 'GET'
      if (method === 'GET' && url.endsWith('/api/kube/clusters')) return jsonResponse([cluster])
      if (method === 'GET' && url.includes('/api/kube/clusters/incluster/overview')) {
        return jsonResponse(makeOverview(cluster))
      }
      if (method === 'GET' && url.includes('/api/kube/clusters/incluster/discovery')) {
        return jsonResponse({
          kagent: [
            {
              kind: 'kagent',
              namespace: 'kagent',
              name: 'kagent-kagent',
              associable: true,
              detail: 'controller: kagent-controller',
              controller_url: CONTROLLER_URL,
              ready: true,
              agent_count: 2,
            },
          ],
          agentgateway: [],
          warnings: [],
        })
      }
      if (
        method === 'GET' &&
        url.includes('/api/kube/clusters/incluster/associations/kagent/src_new')
      ) {
        return jsonResponse({ association: created, items: [] })
      }
      if (method === 'GET' && url.includes('/api/kube/clusters/incluster/associations')) {
        return jsonResponse([existing])
      }
      if (method === 'POST' && url.includes('/api/kube/clusters/incluster/associations')) {
        const body = JSON.parse(String(init?.body)) as Record<string, unknown>
        created = makeAssociation({
          id: 'src_new',
          kind: 'kagent',
          name: String(body.name),
          namespace: String(body.namespace),
          controller_url: String(body.controller_url ?? ''),
          cluster_id: 'incluster',
          cluster_name: '当前集群',
          agent_count: 0,
        })
        return jsonResponse(created, 201)
      }
      throw new Error(`unhandled ${method} ${url}`)
    })
    vi.stubGlobal('fetch', mock)
    renderKubePage('/kube?cluster=incluster')

    expect(await screen.findByText('kagent-kagent')).toBeDefined()
    expect(screen.getByText('已有关联')).toBeDefined()
    expect(within(screen.getByRole('table')).getByText('当前集群')).toBeDefined()

    fireEvent.click(screen.getByRole('button', { name: '关联' }))
    await waitFor(() => {
      const call = mock.mock.calls.find(
        ([input, init]) =>
          (init?.method ?? 'GET') === 'POST' &&
          urlOf(input).includes('/api/kube/clusters/incluster/associations'),
      )
      expect(call).toBeDefined()
    })
    const call = mock.mock.calls.find(
      ([input, init]) =>
        (init?.method ?? 'GET') === 'POST' &&
        urlOf(input).includes('/api/kube/clusters/incluster/associations'),
    )!
    expect(JSON.parse(String(call[1]?.body))).toMatchObject({
      kind: 'kagent',
      namespace: 'kagent',
      controller_url: CONTROLLER_URL,
      sync: true,
    })
    await waitFor(() => {
      const detailCall = mock.mock.calls.find(
        ([input, init]) =>
          (init?.method ?? 'GET') === 'GET' &&
          urlOf(input).includes('/api/kube/clusters/incluster/associations/kagent/src_new'),
      )
      expect(detailCall).toBeDefined()
    })
  })

  it('asks for a Hub-reachable controller URL for a non-in_cluster kagent candidate', async () => {
    const cluster = makeExternalCluster({
      id: 'kcl_ext',
      name: '生产集群',
      write_namespaces: ['team'],
    })
    let created: Association | null = null
    const mock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
      const url = urlOf(input)
      const method = init?.method ?? 'GET'
      if (method === 'GET' && url.endsWith('/api/kube/clusters')) return jsonResponse([cluster])
      if (method === 'GET' && url.includes('/api/kube/clusters/kcl_ext/overview')) {
        return jsonResponse(makeOverview(cluster))
      }
      if (method === 'GET' && url.includes('/api/kube/clusters/kcl_ext/discovery')) {
        return jsonResponse({
          kagent: [
            {
              kind: 'kagent',
              namespace: 'kagent',
              name: 'kagent-kagent',
              associable: true,
              detail: 'controller: kagent-controller',
              controller_url: CONTROLLER_URL,
              ready: true,
              agent_count: 1,
            },
          ],
          agentgateway: [],
          warnings: [],
        })
      }
      if (
        method === 'GET' &&
        url.includes('/api/kube/clusters/kcl_ext/associations/kagent/src_ext')
      ) {
        return jsonResponse({ association: created, items: [] })
      }
      if (method === 'GET' && url.includes('/api/kube/clusters/kcl_ext/associations')) {
        return jsonResponse([])
      }
      if (method === 'POST' && url.includes('/api/kube/clusters/kcl_ext/associations')) {
        const body = JSON.parse(String(init?.body)) as Record<string, unknown>
        created = makeAssociation({
          id: 'src_ext',
          kind: 'kagent',
          name: String(body.name),
          namespace: String(body.namespace),
          controller_url: String(body.controller_url ?? ''),
          cluster_id: 'kcl_ext',
          cluster_name: '生产集群',
          agent_count: 0,
        })
        return jsonResponse(created, 201)
      }
      throw new Error(`unhandled ${method} ${url}`)
    })
    vi.stubGlobal('fetch', mock)
    renderKubePage('/kube?cluster=kcl_ext')

    expect(await screen.findByText('kagent-kagent')).toBeDefined()
    fireEvent.click(screen.getByRole('button', { name: '关联' }))

    const dialog = await screen.findByRole('dialog')
    expect(within(dialog).getByText(/Hub 可能无法直接访问/)).toBeDefined()
    const input = within(dialog).getByLabelText(
      /Hub 可访问的 Controller URL/,
    ) as HTMLInputElement
    expect(input.value).toBe(CONTROLLER_URL)
    expect(
      mock.mock.calls.some(([, init]) => (init?.method ?? 'GET') === 'POST'),
    ).toBe(false)

    fireEvent.change(input, { target: { value: 'https://kagent.example.com/' } })
    fireEvent.click(within(dialog).getByRole('button', { name: '创建关联' }))

    await waitFor(() => {
      const call = mock.mock.calls.find(
        ([input, init]) =>
          (init?.method ?? 'GET') === 'POST' &&
          urlOf(input).includes('/api/kube/clusters/kcl_ext/associations'),
      )
      expect(call).toBeDefined()
    })
    const call = mock.mock.calls.find(
      ([input, init]) =>
        (init?.method ?? 'GET') === 'POST' &&
        urlOf(input).includes('/api/kube/clusters/kcl_ext/associations'),
    )!
    expect(JSON.parse(String(call[1]?.body))).toMatchObject({
      kind: 'kagent',
      name: 'kagent-kagent',
      namespace: 'kagent',
      controller_url: 'https://kagent.example.com',
      sync: true,
    })
    await waitFor(() => {
      const detailCall = mock.mock.calls.find(
        ([input, init]) =>
          (init?.method ?? 'GET') === 'GET' &&
          urlOf(input).includes('/api/kube/clusters/kcl_ext/associations/kagent/src_ext'),
      )
      expect(detailCall).toBeDefined()
    })
  })
})
