import { describe, expect, it, vi } from 'vitest'
import { fireEvent, screen, waitFor } from '@testing-library/react'
import { jsonResponse, urlOf } from '../test/harness'
import {
  makeAssociation,
  makeExternalCluster,
  makeOverview,
  renderKubePage,
} from '../test/kube-harness'

function stubAssociationApi(options: { onPatch?: (body: Record<string, unknown>) => Response } = {}) {
  const cluster = makeExternalCluster({
    id: 'kcl_ext',
    name: '生产集群',
    write_namespaces: ['team'],
  })
  const association = makeAssociation({
    id: 'src_1',
    name: 'kagent-kagent',
    namespace: 'kagent',
    cluster_id: 'kcl_ext',
    cluster_name: '生产集群',
    controller_url: 'http://kagent-controller.kagent.svc.cluster.local:8083',
  })
  const mock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
    const url = urlOf(input)
    const method = init?.method ?? 'GET'
    if (method === 'GET' && url.endsWith('/api/kube/clusters')) return jsonResponse([cluster])
    if (method === 'GET' && url.includes('/api/kube/clusters/kcl_ext/overview')) {
      return jsonResponse(makeOverview(cluster))
    }
    if (
      method === 'GET' &&
      url.includes('/api/kube/clusters/kcl_ext/associations/kagent/src_1')
    ) {
      return jsonResponse({ association, items: [], kagent_ui: null })
    }
    if (method === 'PATCH' && url.includes('/api/kube/clusters/kcl_ext/associations/kagent/src_1')) {
      const body = JSON.parse(String(init?.body)) as Record<string, unknown>
      if (options.onPatch) return options.onPatch(body)
      return jsonResponse({
        ...association,
        name: String(body.name ?? association.name),
        controller_url: String(body.controller_url ?? association.controller_url),
        console_url: String(body.console_url ?? ''),
      })
    }
    if (
      method === 'GET' &&
      url.includes('/api/kube/clusters/kcl_ext/catalog/kagent.models')
    ) {
      return jsonResponse({
        type: 'kagent.models',
        label: 'Models',
        api_version: 'api.kagent.dev/v1alpha3',
        kind: 'ModelConfig',
        association_kind: 'kagent',
        allowed_keys: ['provider', 'model'],
        required_keys: ['provider', 'model'],
      })
    }
    if (method === 'GET' && url.includes('/api/kube/clusters/kcl_ext/resources/kagent.models')) {
      return jsonResponse([])
    }
    throw new Error(`unhandled ${method} ${url}`)
  })
  vi.stubGlobal('fetch', mock)
  return mock
}

describe('KubeAssociationPage', () => {
  it('shows cluster context and saves a Hub-reachable controller URL for external kagent associations', async () => {
    const mock = stubAssociationApi()
    renderKubePage('/kube/associations/kagent/src_1?cluster=kcl_ext')

    expect(await screen.findByRole('heading', { name: /kagent-kagent/ })).toBeDefined()
    expect(screen.getByText(/集群：生产集群/)).toBeDefined()

    fireEvent.click(screen.getByRole('button', { name: '设置' }))
    const controllerInput = (await screen.findByLabelText(
      /Hub 可访问的 Controller URL/,
    )) as HTMLInputElement
    expect(controllerInput.value).toBe('http://kagent-controller.kagent.svc.cluster.local:8083')

    fireEvent.change(controllerInput, { target: { value: 'https://kagent.example.com/' } })
    fireEvent.click(screen.getByRole('button', { name: '保存设置' }))

    await waitFor(() => {
      const call = mock.mock.calls.find(
        ([input, init]) =>
          (init?.method ?? 'GET') === 'PATCH' &&
          urlOf(input).includes('/api/kube/clusters/kcl_ext/associations/kagent/src_1'),
      )
      expect(call).toBeDefined()
    })
    const call = mock.mock.calls.find(
      ([input, init]) =>
        (init?.method ?? 'GET') === 'PATCH' &&
        urlOf(input).includes('/api/kube/clusters/kcl_ext/associations/kagent/src_1'),
    )!
    expect(urlOf(call[0])).not.toContain('/api/kube/associations/')
    expect(JSON.parse(String(call[1]?.body))).toMatchObject({
      name: 'kagent-kagent',
      controller_url: 'https://kagent.example.com',
      console_url: '',
      sync_interval: 300,
      default_access_mode: 'restricted',
      enabled: true,
      sync: false,
    })
  })

  it('uses cluster-scoped resource endpoints and explains per-namespace read-only state', async () => {
    const mock = stubAssociationApi()
    renderKubePage('/kube/associations/kagent/src_1?cluster=kcl_ext')

    await screen.findByRole('heading', { name: /kagent-kagent/ })
    fireEvent.click(screen.getByRole('button', { name: 'Models' }))

    expect(await screen.findByText('暂无资源')).toBeDefined()
    expect(
      screen.getByText(/当前集群没有把 ns\/kagent 加入写入命名空间/),
    ).toBeDefined()
    await waitFor(() => {
      const catalogCall = mock.mock.calls.find(([input]) =>
        urlOf(input).includes('/api/kube/clusters/kcl_ext/catalog/kagent.models'),
      )
      const resourcesCall = mock.mock.calls.find(([input]) =>
        urlOf(input).includes('/api/kube/clusters/kcl_ext/resources/kagent.models'),
      )
      expect(catalogCall).toBeDefined()
      expect(resourcesCall).toBeDefined()
    })
    expect(
      mock.mock.calls.some(([input]) => urlOf(input) === '/api/kube/catalog/kagent.models'),
    ).toBe(false)
  })
})
