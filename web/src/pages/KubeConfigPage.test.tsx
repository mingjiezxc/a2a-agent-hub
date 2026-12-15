import { describe, expect, it, vi } from 'vitest'
import { fireEvent, screen, waitFor } from '@testing-library/react'
import { jsonResponse, urlOf } from '../test/harness'
import {
  makeExternalCluster,
  makeOverview,
  renderKubePage,
} from '../test/kube-harness'

function stubApi() {
  const cluster = makeExternalCluster({
    id: 'kcl_ext',
    name: '生产集群',
    write_namespaces: ['team'],
  })
  let keys = ['API_KEY']
  let resourceVersion = '7'
  const mock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
    const url = urlOf(input)
    const method = init?.method ?? 'GET'
    if (method === 'GET' && url.endsWith('/api/kube/clusters')) return jsonResponse([cluster])
    if (method === 'GET' && url.includes('/api/kube/clusters/kcl_ext/overview')) {
      return jsonResponse(makeOverview(cluster))
    }
    if (method === 'GET' && url.includes('/api/kube/clusters/kcl_ext/configmaps')) {
      return jsonResponse([])
    }
    if (method === 'GET' && url.includes('/api/kube/clusters/kcl_ext/secrets?')) {
      return jsonResponse([
        { name: 'app-secret', namespace: 'team', managed: true, origin: 'created', external_manager: false },
      ])
    }
    if (
      method === 'GET' &&
      url.includes('/api/kube/clusters/kcl_ext/secrets/team/app-secret/keys')
    ) {
      return jsonResponse({
        name: 'app-secret',
        namespace: 'team',
        type: 'Opaque',
        keys,
        resource_version: resourceVersion,
        managed: true,
        origin: 'created',
        external_manager: false,
      })
    }
    if (
      method === 'PATCH' &&
      url.includes('/api/kube/clusters/kcl_ext/secrets/team/app-secret')
    ) {
      const body = JSON.parse(String(init?.body)) as { set: Record<string, string>; remove: string[] }
      keys = Array.from(
        new Set([...keys.filter((key) => !body.remove.includes(key)), ...Object.keys(body.set)]),
      )
      resourceVersion = '8'
      return jsonResponse({
        name: 'app-secret',
        namespace: 'team',
        type: 'Opaque',
        keys,
        resource_version: resourceVersion,
        managed: true,
        origin: 'created',
        external_manager: false,
      })
    }
    throw new Error(`unhandled ${method} ${url}`)
  })
  vi.stubGlobal('fetch', mock)
  return mock
}

describe('KubeConfigPage', () => {
  it('shows Secret key names and rotates values without prefilling them', async () => {
    const mock = stubApi()
    renderKubePage('/kube/config?cluster=kcl_ext')

    await screen.findByText('app-secret')
    fireEvent.click(screen.getByText('app-secret'))
    expect(await screen.findByText('API_KEY')).toBeDefined()
    expect(screen.getByText(/值不可见/)).toBeDefined()

    fireEvent.click(screen.getByRole('button', { name: '编辑 key / 值' }))
    const rotate = await screen.findByLabelText('API_KEY 的新值')
    expect((rotate as HTMLInputElement).value).toBe('')
    expect((rotate as HTMLInputElement).type).toBe('password')

    fireEvent.change(rotate, { target: { value: 'not-a-real-secret' } })
    fireEvent.click(screen.getByRole('button', { name: '添加 key' }))
    fireEvent.change(screen.getByLabelText('新 key 1'), { target: { value: 'NEW_KEY' } })
    fireEvent.change(screen.getByLabelText('新值 1'), { target: { value: 'new-test-value' } })
    fireEvent.click(screen.getByRole('button', { name: '保存' }))

    await waitFor(() => {
      const call = mock.mock.calls.find(
        ([input, init]) =>
          (init?.method ?? 'GET') === 'PATCH' &&
          urlOf(input).includes('/api/kube/clusters/kcl_ext/secrets/team/app-secret'),
      )
      expect(call).toBeDefined()
    })
    const call = mock.mock.calls.find(
      ([input, init]) =>
        (init?.method ?? 'GET') === 'PATCH' &&
        urlOf(input).includes('/api/kube/clusters/kcl_ext/secrets/team/app-secret'),
    )!
    expect(urlOf(call[0])).not.toContain('/api/kube/secrets/team/app-secret')
    const body = JSON.parse(String(call[1]?.body)) as {
      set: Record<string, string>
      remove: string[]
      resource_version: string
    }
    expect(body.set).toEqual({ API_KEY: 'not-a-real-secret', NEW_KEY: 'new-test-value' })
    expect(body.remove).toEqual([])
    expect(body.resource_version).toBe('7')
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  })

  it('treats empty write namespaces as read-only and does not query ConfigMap/Secret endpoints', async () => {
    const cluster = makeExternalCluster({
      id: 'kcl_ro',
      name: '只读集群',
      write_namespaces: [],
    })
    const mock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
      const url = urlOf(input)
      const method = init?.method ?? 'GET'
      if (method === 'GET' && url.endsWith('/api/kube/clusters')) return jsonResponse([cluster])
      if (method === 'GET' && url.includes('/api/kube/clusters/kcl_ro/overview')) {
        return jsonResponse(makeOverview(cluster, { can_write: false }))
      }
      throw new Error(`unhandled ${method} ${url}`)
    })
    vi.stubGlobal('fetch', mock)
    renderKubePage('/kube/config?cluster=kcl_ro')

    expect(await screen.findByText('没有可写入的命名空间')).toBeDefined()
    expect(screen.getByText('当前集群为只读模式')).toBeDefined()
    expect(screen.getByText(/write_namespaces 为空/)).toBeDefined()
    expect(
      mock.mock.calls.some(([input]) => urlOf(input).includes('/configmaps')),
    ).toBe(false)
    expect(
      mock.mock.calls.some(([input]) => urlOf(input).includes('/secrets')),
    ).toBe(false)
  })
})
