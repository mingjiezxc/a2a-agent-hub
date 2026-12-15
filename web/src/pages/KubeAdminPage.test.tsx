import { describe, expect, it, vi } from 'vitest'
import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import { jsonResponse, urlOf } from '../test/harness'
import {
  makeCluster,
  makeExternalCluster,
  makeOverview,
  renderKubePage,
} from '../test/kube-harness'

describe('KubeAdminPage', () => {
  it('auto-selects the only cluster and keeps ?cluster on tab links', async () => {
    const cluster = makeExternalCluster({
      id: 'kcl_one',
      name: '唯一集群',
      write_namespaces: ['team'],
    })
    const mock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
      const url = urlOf(input)
      const method = init?.method ?? 'GET'
      if (method === 'GET' && url.endsWith('/api/kube/clusters')) return jsonResponse([cluster])
      if (method === 'GET' && url.includes('/api/kube/clusters/kcl_one/overview')) {
        return jsonResponse(makeOverview(cluster))
      }
      if (method === 'GET' && url.includes('/api/kube/clusters/kcl_one/discovery')) {
        return jsonResponse({ kagent: [], agentgateway: [], warnings: [] })
      }
      if (method === 'GET' && url.includes('/api/kube/clusters/kcl_one/associations')) {
        return jsonResponse([])
      }
      throw new Error(`unhandled ${method} ${url}`)
    })
    vi.stubGlobal('fetch', mock)
    renderKubePage('/kube')

    expect(await screen.findByText(/写入：ns\/team/)).toBeDefined()
    await waitFor(() => {
      expect((screen.getByLabelText('当前集群') as HTMLSelectElement).value).toBe('kcl_one')
      const configTab = screen.getByRole('link', { name: '配置与密钥' })
      expect(configTab.getAttribute('href')).toBe('/kube/config?cluster=kcl_one')
    })
    expect(
      mock.mock.calls.some(([input]) =>
        urlOf(input).includes('/api/kube/clusters/kcl_one/overview'),
      ),
    ).toBe(true)
  })

  it('does not silently default when multiple clusters exist, updates the URL on selection and shows per-cluster read-only notice', async () => {
    const writable = makeExternalCluster({
      id: 'kcl_1',
      name: '集群一',
      write_namespaces: ['team'],
    })
    const readOnly = makeExternalCluster({
      id: 'kcl_2',
      name: '集群二',
      write_namespaces: [],
    })
    const mock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
      const url = urlOf(input)
      const method = init?.method ?? 'GET'
      if (method === 'GET' && url.endsWith('/api/kube/clusters')) {
        return jsonResponse([writable, readOnly])
      }
      if (method === 'GET' && url.includes('/api/kube/clusters/kcl_1/overview')) {
        return jsonResponse(makeOverview(writable))
      }
      if (method === 'GET' && url.includes('/api/kube/clusters/kcl_2/overview')) {
        return jsonResponse(makeOverview(readOnly, { can_write: false }))
      }
      if (method === 'GET' && url.includes('/api/kube/clusters/kcl_1/discovery')) {
        return jsonResponse({ kagent: [], agentgateway: [], warnings: [] })
      }
      if (method === 'GET' && url.includes('/api/kube/clusters/kcl_2/discovery')) {
        return jsonResponse({ kagent: [], agentgateway: [], warnings: [] })
      }
      if (method === 'GET' && /\/api\/kube\/clusters\/kcl_[12]\/associations$/.test(url)) {
        return jsonResponse([])
      }
      throw new Error(`unhandled ${method} ${url}`)
    })
    vi.stubGlobal('fetch', mock)
    renderKubePage('/kube')

    expect(await screen.findByText('请选择要管理的集群')).toBeDefined()
    expect((screen.getByLabelText('当前集群') as HTMLSelectElement).value).toBe('')
    expect(screen.getByRole('link', { name: '配置与密钥' }).getAttribute('href')).toBe('/kube/config')
    expect(
      mock.mock.calls.some(([input]) => urlOf(input).includes('/overview')),
    ).toBe(false)

    fireEvent.change(screen.getByLabelText('当前集群'), { target: { value: 'kcl_2' } })
    expect(await screen.findByText('当前集群为只读模式')).toBeDefined()
    await waitFor(() => {
      expect(screen.getByRole('link', { name: '配置与密钥' }).getAttribute('href')).toBe(
        '/kube/config?cluster=kcl_2',
      )
    })
    expect(
      mock.mock.calls.some(([input]) =>
        urlOf(input).includes('/api/kube/clusters/kcl_2/overview'),
      ),
    ).toBe(true)
    expect(
      mock.mock.calls.some(([input]) =>
        urlOf(input).includes('/api/kube/clusters/kcl_2/discovery'),
      ),
    ).toBe(true)

    fireEvent.change(screen.getByLabelText('当前集群'), { target: { value: 'kcl_1' } })
    await waitFor(() => expect(screen.queryByText('当前集群为只读模式')).toBeNull())
    await waitFor(() => {
      expect(screen.getByRole('link', { name: '配置与密钥' }).getAttribute('href')).toBe(
        '/kube/config?cluster=kcl_1',
      )
    })
    expect(
      mock.mock.calls.some(([input]) =>
        urlOf(input).includes('/api/kube/clusters/kcl_1/overview'),
      ),
    ).toBe(true)
  })

  it('cancels in-flight requests, refetches and resets open drafts when switching clusters', async () => {
    const first = makeExternalCluster({
      id: 'kcl_1',
      name: '集群一',
      write_namespaces: ['team'],
    })
    const second = makeExternalCluster({
      id: 'kcl_2',
      name: '集群二',
      write_namespaces: ['team'],
    })
    let firstSignal: AbortSignal | undefined
    let firstAborted = false
    const mock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
      const url = urlOf(input)
      const method = init?.method ?? 'GET'
      if (method === 'GET' && url.endsWith('/api/kube/clusters')) {
        return jsonResponse([first, second])
      }
      if (method === 'GET' && url.includes('/api/kube/clusters/kcl_1/overview')) {
        return jsonResponse(makeOverview(first))
      }
      if (method === 'GET' && url.includes('/api/kube/clusters/kcl_2/overview')) {
        return jsonResponse(makeOverview(second))
      }
      if (
        method === 'GET' &&
        (url.includes('/api/kube/clusters/kcl_1/configmaps') ||
          url.includes('/api/kube/clusters/kcl_1/secrets'))
      ) {
        if (url.includes('/configmaps')) firstSignal = init?.signal ?? undefined
        return new Promise<Response>((_, reject) => {
          init?.signal?.addEventListener('abort', () => {
            firstAborted = true
            reject(new DOMException('Aborted', 'AbortError'))
          })
        })
      }
      if (
        method === 'GET' &&
        (url.includes('/api/kube/clusters/kcl_2/configmaps') ||
          url.includes('/api/kube/clusters/kcl_2/secrets'))
      ) {
        return jsonResponse([])
      }
      throw new Error(`unhandled ${method} ${url}`)
    })
    vi.stubGlobal('fetch', mock)
    renderKubePage('/kube/config?cluster=kcl_1')

    const addButton = await screen.findByRole('button', { name: '新建 ConfigMap' })
    await waitFor(() => expect(firstSignal).toBeDefined())
    fireEvent.click(addButton)
    const dialog = await screen.findByRole('dialog')
    fireEvent.change(within(dialog).getByLabelText(/^名称/), {
      target: { value: 'draft-configmap' },
    })
    expect((within(dialog).getByLabelText(/^名称/) as HTMLInputElement).value).toBe(
      'draft-configmap',
    )

    fireEvent.change(screen.getByLabelText('当前集群'), { target: { value: 'kcl_2' } })
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    expect(screen.queryByDisplayValue('draft-configmap')).toBeNull()
    expect(document.body.textContent ?? '').not.toContain('draft-configmap')
    await waitFor(() => {
      expect(
        mock.mock.calls.some(([input]) =>
          urlOf(input).includes('/api/kube/clusters/kcl_2/configmaps'),
        ),
      ).toBe(true)
    })
    await waitFor(() => expect(firstAborted).toBe(true))
  })

  it('shows a no-cluster state without querying cluster-scoped endpoints', async () => {
    const mock = vi.fn(async (input: RequestInfo | URL): Promise<Response> => {
      const url = urlOf(input)
      if (url.endsWith('/api/kube/clusters')) return jsonResponse([])
      throw new Error(`unhandled ${url}`)
    })
    vi.stubGlobal('fetch', mock)
    renderKubePage('/kube')

    expect(await screen.findByText('还没有配置集群')).toBeDefined()
    const addLink = screen.getByRole('link', { name: '添加集群' })
    expect(addLink.getAttribute('href')).toBe('/kube/clusters')
    expect(
      mock.mock.calls.some(([input]) => urlOf(input).includes('/overview')),
    ).toBe(false)

    fireEvent.click(addLink)
    expect(await screen.findByText('还没有集群')).toBeDefined()
    expect(screen.getAllByRole('button', { name: '添加集群' }).length).toBeGreaterThan(0)
  })

  it('reports a stale cluster selection instead of switching silently', async () => {
    const cluster = makeCluster()
    const mock = vi.fn(async (input: RequestInfo | URL): Promise<Response> => {
      const url = urlOf(input)
      if (url.endsWith('/api/kube/clusters')) return jsonResponse([cluster])
      throw new Error(`unhandled ${url}`)
    })
    vi.stubGlobal('fetch', mock)
    renderKubePage('/kube?cluster=missing')

    expect(await screen.findByText('未找到所选集群')).toBeDefined()
    expect(screen.getByText(/missing/)).toBeDefined()
    expect(
      mock.mock.calls.some(([input]) => urlOf(input).includes('/overview')),
    ).toBe(false)
  })

  it('shows the unavailable cluster notice and skips discovery for it', async () => {
    const cluster = makeExternalCluster({
      id: 'kcl_bad',
      name: '故障集群',
      write_namespaces: ['team'],
    })
    const mock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
      const url = urlOf(input)
      const method = init?.method ?? 'GET'
      if (method === 'GET' && url.endsWith('/api/kube/clusters')) return jsonResponse([cluster])
      if (method === 'GET' && url.includes('/api/kube/clusters/kcl_bad/overview')) {
        return jsonResponse(
          makeOverview(cluster, {
            available: false,
            availability_error: '凭据解密失败',
            can_write: false,
          }),
        )
      }
      if (method === 'GET' && url.includes('/api/kube/clusters/kcl_bad/associations')) {
        return jsonResponse([])
      }
      throw new Error(`unhandled ${method} ${url}`)
    })
    vi.stubGlobal('fetch', mock)
    renderKubePage('/kube?cluster=kcl_bad')

    expect(await screen.findByText('集群当前不可用')).toBeDefined()
    expect(screen.getByText('凭据解密失败')).toBeDefined()
    expect(screen.getByText(/集群当前不可用，无法自动发现/)).toBeDefined()
    expect(
      mock.mock.calls.some(([input]) => urlOf(input).includes('/discovery')),
    ).toBe(false)
  })
})
