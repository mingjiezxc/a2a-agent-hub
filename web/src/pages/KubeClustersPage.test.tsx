import { describe, expect, it, vi } from 'vitest'
import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import { jsonResponse, urlOf } from '../test/harness'
import {
  makeCluster,
  makeExternalCluster,
  renderKubePage,
} from '../test/kube-harness'
import type { KubeCluster } from '../lib/kube'

const CA_PEM = '-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----'

describe('KubeClustersPage', () => {
  it('lists clusters with namespace semantics and tests a saved connection', async () => {
    let clusters: KubeCluster[] = [
      makeCluster(),
      makeExternalCluster({
        id: 'kcl_prod',
        name: '生产集群',
        write_namespaces: ['app', 'web'],
        discovery_namespaces: ['ops'],
        last_test_status: 'error',
        last_test_detail: 'dial tcp: timeout',
        last_tested_at: '2026-12-15T00:00:00.000Z',
        association_count: 1,
      }),
    ]
    const mock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
      const url = urlOf(input)
      const method = init?.method ?? 'GET'
      if (method === 'GET' && url.endsWith('/api/kube/clusters')) return jsonResponse(clusters)
      if (method === 'POST' && url.includes('/api/kube/clusters/kcl_prod/test')) {
        const result = {
          status: 'ok',
          detail: '连接成功：API Server 可达，凭据有效',
          tested_at: '2026-12-15T01:00:00.000Z',
        }
        clusters = clusters.map((cluster) =>
          cluster.id === 'kcl_prod'
            ? {
                ...cluster,
                last_test_status: 'ok',
                last_test_detail: result.detail,
                last_tested_at: result.tested_at,
              }
            : cluster,
        )
        return jsonResponse(result)
      }
      throw new Error(`unhandled ${method} ${url}`)
    })
    vi.stubGlobal('fetch', mock)
    renderKubePage('/kube/clusters')

    expect(await screen.findByText('生产集群')).toBeDefined()
    expect(screen.getByText('写入：只读（未配置写入命名空间）')).toBeDefined()
    expect(screen.getByText('发现：凭据可见的所有命名空间')).toBeDefined()
    expect(screen.getByText('写入：ns/app、ns/web')).toBeDefined()
    expect(screen.getByText('发现：ns/ops')).toBeDefined()
    expect(screen.getByText('连接失败')).toBeDefined()
    expect(screen.getByText('dial tcp: timeout')).toBeDefined()
    expect(screen.getByText('1 个关联')).toBeDefined()
    expect(screen.getByText('凭据已保存')).toBeDefined()

    fireEvent.click(screen.getByRole('button', { name: '测试连接 生产集群' }))
    await waitFor(() => {
      const call = mock.mock.calls.find(
        ([input, init]) =>
          (init?.method ?? 'GET') === 'POST' &&
          urlOf(input).includes('/api/kube/clusters/kcl_prod/test'),
      )
      expect(call).toBeDefined()
    })
    expect(await screen.findByText('连接正常')).toBeDefined()
    expect(screen.getAllByText('连接成功：API Server 可达，凭据有效').length).toBeGreaterThan(0)
  })

  it('adds an API + Token cluster with a pre-save test, empty write = read-only, and never displays or stores the token', async () => {
    let clusters: KubeCluster[] = [makeCluster()]
    let testBody: Record<string, unknown> | undefined
    let createBody: Record<string, unknown> | undefined
    const mock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
      const url = urlOf(input)
      const method = init?.method ?? 'GET'
      if (method === 'GET' && url.endsWith('/api/kube/clusters')) return jsonResponse(clusters)
      if (method === 'POST' && url.endsWith('/api/kube/clusters/test')) {
        testBody = JSON.parse(String(init?.body)) as Record<string, unknown>
        return jsonResponse({
          status: 'ok',
          detail: '连接成功：API Server 可达，凭据有效',
          tested_at: '2026-12-15T01:00:00.000Z',
        })
      }
      if (method === 'POST' && url.endsWith('/api/kube/clusters')) {
        createBody = JSON.parse(String(init?.body)) as Record<string, unknown>
        const created = makeExternalCluster({
          id: 'kcl_new',
          name: String(createBody.name),
          api_server: String(createBody.api_server),
          discovery_namespaces: createBody.discovery_namespaces as string[],
          write_namespaces: createBody.write_namespaces as string[],
          credential_configured: true,
          last_test_status: 'ok',
          last_test_detail: '连接成功',
          association_count: 0,
        })
        clusters = [...clusters, created]
        return jsonResponse(created, 201)
      }
      throw new Error(`unhandled ${method} ${url}`)
    })
    vi.stubGlobal('fetch', mock)
    const setItemSpy = vi.spyOn(Storage.prototype, 'setItem')
    renderKubePage('/kube/clusters')

    await screen.findByText('当前集群')
    fireEvent.click(screen.getByRole('button', { name: '添加集群' }))
    const dialog = await screen.findByRole('dialog')
    fireEvent.click(within(dialog).getByRole('tab', { name: 'API + Token' }))

    fireEvent.change(within(dialog).getByLabelText(/^集群名称/), {
      target: { value: '预发集群' },
    })
    fireEvent.change(within(dialog).getByLabelText(/^API Server/), {
      target: { value: 'https://api.stage.example.com:6443/' },
    })
    const tokenInput = within(dialog).getByLabelText(/^API Token/) as HTMLInputElement
    expect(tokenInput.type).toBe('password')
    fireEvent.change(tokenInput, {
      target: { value: 'super-secret-token-123' },
    })
    fireEvent.change(within(dialog).getByLabelText('CA 证书 PEM（可选）'), {
      target: { value: CA_PEM },
    })
    fireEvent.change(within(dialog).getByLabelText('发现命名空间（可选）'), {
      target: { value: 'team, ops' },
    })

    fireEvent.click(within(dialog).getByRole('button', { name: '测试连接' }))
    await waitFor(() => expect(testBody).toBeDefined())
    expect(testBody).toEqual({
      auth_type: 'api_token',
      api_server: 'https://api.stage.example.com:6443',
      token: 'super-secret-token-123',
      ca_pem: CA_PEM,
    })
    expect(testBody).not.toHaveProperty('name')
    expect(testBody).not.toHaveProperty('discovery_namespaces')
    expect(await within(dialog).findByText('连接测试通过')).toBeDefined()

    fireEvent.click(within(dialog).getByRole('button', { name: '创建集群' }))
    await waitFor(() => expect(createBody).toBeDefined())
    expect(createBody).toEqual({
      name: '预发集群',
      auth_type: 'api_token',
      api_server: 'https://api.stage.example.com:6443',
      token: 'super-secret-token-123',
      ca_pem: CA_PEM,
      discovery_namespaces: ['ops', 'team'],
      write_namespaces: [],
    })

    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    expect(await screen.findByText('预发集群')).toBeDefined()
    expect(screen.getAllByText(/写入：只读（未配置写入命名空间）/).length).toBeGreaterThan(0)
    expect(document.body.textContent ?? '').not.toContain('super-secret-token-123')
    expect(setItemSpy.mock.calls.flat().join(' ')).not.toContain('super-secret-token-123')
    const stored = [
      ...Array.from({ length: window.localStorage.length }, (_, index) =>
        window.localStorage.getItem(window.localStorage.key(index) ?? ''),
      ),
      ...Array.from({ length: window.sessionStorage.length }, (_, index) =>
        window.sessionStorage.getItem(window.sessionStorage.key(index) ?? ''),
      ),
    ].join('\n')
    expect(stored).not.toContain('super-secret-token-123')
  })

  it('imports several contexts from an uploaded config.yaml with editable names and common namespaces', async () => {
    const yaml = 'apiVersion: v1\nkind: Config\nclusters: []\ncontexts: []\ncurrent-context: prod\n'
    let clusters: KubeCluster[] = [makeCluster()]
    let previewBody: Record<string, unknown> | undefined
    let importBody: Record<string, unknown> | undefined
    const mock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
      const url = urlOf(input)
      const method = init?.method ?? 'GET'
      if (method === 'GET' && url.endsWith('/api/kube/clusters')) return jsonResponse(clusters)
      if (method === 'POST' && url.includes('/api/kube/kubeconfig/preview')) {
        previewBody = JSON.parse(String(init?.body)) as Record<string, unknown>
        return jsonResponse({
          contexts: [
            {
              name: 'prod',
              cluster: 'prod-cluster',
              user: 'prod-user',
              api_server: 'https://api.prod.example.com:6443',
              auth_kind: 'token',
              has_ca: true,
              is_current: true,
            },
            {
              name: 'staging',
              cluster: 'staging-cluster',
              user: 'staging-user',
              api_server: 'https://api.staging.example.com:6443',
              auth_kind: 'client_certificate',
              has_ca: true,
              is_current: false,
            },
            {
              name: 'dev',
              cluster: 'dev-cluster',
              user: 'dev-user',
              api_server: 'https://api.dev.example.com:6443',
              auth_kind: 'token',
              has_ca: false,
              is_current: false,
            },
          ],
        })
      }
      if (method === 'POST' && url.includes('/api/kube/clusters/import-kubeconfig')) {
        importBody = JSON.parse(String(init?.body)) as Record<string, unknown>
        const created = [
          makeExternalCluster({
            id: 'kcl_prod',
            name: '生产集群',
            auth_type: 'kubeconfig',
            api_server: 'https://api.prod.example.com:6443',
            discovery_namespaces: ['ops'],
            write_namespaces: ['app', 'web'],
          }),
          makeExternalCluster({
            id: 'kcl_staging',
            name: '预发集群',
            auth_type: 'kubeconfig',
            api_server: 'https://api.staging.example.com:6443',
            discovery_namespaces: ['ops'],
            write_namespaces: ['app', 'web'],
          }),
        ]
        clusters = [...clusters, ...created]
        return jsonResponse(created, 201)
      }
      throw new Error(`unhandled ${method} ${url}`)
    })
    vi.stubGlobal('fetch', mock)
    renderKubePage('/kube/clusters')

    await screen.findByText('当前集群')
    fireEvent.click(screen.getByRole('button', { name: '添加集群' }))
    const dialog = await screen.findByRole('dialog')
    const file = new File([yaml], 'config.yaml', { type: 'application/yaml' })
    fireEvent.change(within(dialog).getByLabelText('上传 config.yaml 文件'), {
      target: { files: [file] },
    })
    await waitFor(() =>
      expect((within(dialog).getByLabelText('config.yaml 内容') as HTMLTextAreaElement).value).toBe(
        yaml,
      ),
    )

    fireEvent.click(within(dialog).getByRole('button', { name: '解析上下文' }))
    await waitFor(() => expect(previewBody).toEqual({ kubeconfig: yaml }))
    expect(await within(dialog).findByText('prod')).toBeDefined()

    const prodCheckbox = within(dialog).getByLabelText('选择上下文 prod') as HTMLInputElement
    const stagingCheckbox = within(dialog).getByLabelText('选择上下文 staging') as HTMLInputElement
    expect(prodCheckbox.checked).toBe(true)
    expect(stagingCheckbox.checked).toBe(false)

    fireEvent.change(within(dialog).getByLabelText('集群名称（prod）'), {
      target: { value: '生产集群' },
    })
    fireEvent.click(stagingCheckbox)
    fireEvent.change(within(dialog).getByLabelText('集群名称（staging）'), {
      target: { value: '预发集群' },
    })
    fireEvent.change(within(dialog).getByLabelText('共用发现命名空间（可选）'), {
      target: { value: 'ops' },
    })
    fireEvent.change(within(dialog).getByLabelText('共用写入命名空间（可选）'), {
      target: { value: 'app, web' },
    })

    fireEvent.click(within(dialog).getByRole('button', { name: '导入 2 个集群' }))
    await waitFor(() => expect(importBody).toBeDefined())
    expect(importBody).toEqual({
      kubeconfig: yaml,
      contexts: [
        { context: 'prod', name: '生产集群' },
        { context: 'staging', name: '预发集群' },
      ],
      discovery_namespaces: ['ops'],
      write_namespaces: ['app', 'web'],
    })

    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    expect(await screen.findByText('生产集群')).toBeDefined()
    expect(screen.getByText('预发集群')).toBeDefined()
  })

  it('edits metadata and requires a successful credential test before saving a rotated token', async () => {
    let patchBody: Record<string, unknown> | undefined
    const testBodies: Record<string, unknown>[] = []
    const cluster = makeExternalCluster({
      id: 'kcl_prod',
      name: '生产集群',
      discovery_namespaces: ['kagent'],
      write_namespaces: ['team'],
    })
    const mock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
      const url = urlOf(input)
      const method = init?.method ?? 'GET'
      if (method === 'GET' && url.endsWith('/api/kube/clusters')) {
        return jsonResponse([makeCluster(), cluster])
      }
      if (method === 'POST' && url.endsWith('/api/kube/clusters/test')) {
        testBodies.push(JSON.parse(String(init?.body)) as Record<string, unknown>)
        if (testBodies.length === 1) {
          return jsonResponse({
            status: 'error',
            detail: 'x509: certificate signed by unknown authority',
            tested_at: '2026-12-15T01:00:00.000Z',
          })
        }
        return jsonResponse({
          status: 'ok',
          detail: '连接成功：API Server 可达，凭据有效',
          tested_at: '2026-12-15T01:01:00.000Z',
        })
      }
      if (method === 'PATCH' && url.endsWith('/api/kube/clusters/kcl_prod')) {
        patchBody = JSON.parse(String(init?.body)) as Record<string, unknown>
        return jsonResponse({
          ...cluster,
          ...patchBody,
          name: String(patchBody.name),
          write_namespaces: patchBody.write_namespaces,
          discovery_namespaces: patchBody.discovery_namespaces,
        })
      }
      throw new Error(`unhandled ${method} ${url}`)
    })
    vi.stubGlobal('fetch', mock)
    renderKubePage('/kube/clusters')

    await screen.findByText('生产集群')
    fireEvent.click(screen.getByRole('button', { name: '编辑集群 生产集群' }))
    const dialog = await screen.findByRole('dialog')
    expect((within(dialog).getByLabelText(/^集群名称/) as HTMLInputElement).value).toBe('生产集群')
    expect((within(dialog).getByLabelText('写入命名空间（可选）') as HTMLInputElement).value).toBe('team')
    expect((within(dialog).getByLabelText('发现命名空间（可选）') as HTMLInputElement).value).toBe('kagent')

    fireEvent.change(within(dialog).getByLabelText(/^集群名称/), {
      target: { value: '生产集群 2' },
    })
    fireEvent.change(within(dialog).getByLabelText('写入命名空间（可选）'), {
      target: { value: 'team, ops' },
    })
    fireEvent.change(within(dialog).getByLabelText('新 API Token'), {
      target: { value: 'rotated-token' },
    })

    const saveButton = within(dialog).getByRole('button', { name: '保存' })
    expect(saveButton.hasAttribute('disabled')).toBe(true)

    fireEvent.click(within(dialog).getByRole('button', { name: '测试新凭据' }))
    expect(await within(dialog).findByText('新凭据测试失败')).toBeDefined()
    expect(within(dialog).getByText('x509: certificate signed by unknown authority')).toBeDefined()
    expect(saveButton.hasAttribute('disabled')).toBe(true)
    expect(testBodies[0]).toEqual({
      auth_type: 'api_token',
      api_server: 'https://api.prod.example.com:6443',
      token: 'rotated-token',
      cluster_id: 'kcl_prod',
    })

    fireEvent.click(within(dialog).getByRole('button', { name: '测试新凭据' }))
    expect(await within(dialog).findByText('新凭据测试通过')).toBeDefined()
    await waitFor(() => expect(saveButton.hasAttribute('disabled')).toBe(false))

    fireEvent.click(saveButton)
    await waitFor(() => expect(patchBody).toBeDefined())
    expect(patchBody).toEqual({
      name: '生产集群 2',
      discovery_namespaces: ['kagent'],
      write_namespaces: ['ops', 'team'],
      token: 'rotated-token',
    })
    expect(patchBody).not.toHaveProperty('ca_pem')
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    expect(document.body.textContent ?? '').not.toContain('rotated-token')
  })

  it('requires a successful test before saving a rotated config.yaml credential', async () => {
    const yaml = 'apiVersion: v1\nkind: Config\nclusters: []\ncontexts: []\ncurrent-context: prod\n'
    let previewBody: Record<string, unknown> | undefined
    let testBody: Record<string, unknown> | undefined
    let patchBody: Record<string, unknown> | undefined
    const cluster = makeExternalCluster({
      id: 'kcl_kc',
      name: 'Kubeconfig 集群',
      auth_type: 'kubeconfig',
      api_server: 'https://api.kc.example.com:6443',
      write_namespaces: ['team'],
    })
    const mock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
      const url = urlOf(input)
      const method = init?.method ?? 'GET'
      if (method === 'GET' && url.endsWith('/api/kube/clusters')) {
        return jsonResponse([makeCluster(), cluster])
      }
      if (method === 'POST' && url.includes('/api/kube/kubeconfig/preview')) {
        previewBody = JSON.parse(String(init?.body)) as Record<string, unknown>
        return jsonResponse({
          contexts: [
            {
              name: 'prod',
              cluster: 'kc',
              user: 'kc-user',
              api_server: 'https://api.kc.example.com:6443',
              auth_kind: 'token',
              has_ca: true,
              is_current: true,
            },
          ],
        })
      }
      if (method === 'POST' && url.endsWith('/api/kube/clusters/test')) {
        testBody = JSON.parse(String(init?.body)) as Record<string, unknown>
        return jsonResponse({
          status: 'ok',
          detail: '连接成功：API Server 可达，凭据有效',
          tested_at: '2026-12-15T01:00:00.000Z',
        })
      }
      if (method === 'PATCH' && url.endsWith('/api/kube/clusters/kcl_kc')) {
        patchBody = JSON.parse(String(init?.body)) as Record<string, unknown>
        return jsonResponse({ ...cluster, ...patchBody })
      }
      throw new Error(`unhandled ${method} ${url}`)
    })
    vi.stubGlobal('fetch', mock)
    renderKubePage('/kube/clusters')

    await screen.findByText('Kubeconfig 集群')
    fireEvent.click(screen.getByRole('button', { name: '编辑集群 Kubeconfig 集群' }))
    const dialog = await screen.findByRole('dialog')
    expect(within(dialog).getByText('轮换 config.yaml 凭据（可选）')).toBeDefined()

    fireEvent.change(within(dialog).getByLabelText('新的 config.yaml 内容'), {
      target: { value: yaml },
    })
    fireEvent.click(within(dialog).getByRole('button', { name: '解析上下文' }))
    await waitFor(() => expect(previewBody).toEqual({ kubeconfig: yaml }))
    const radio = (await within(dialog).findByLabelText('选择上下文 prod')) as HTMLInputElement
    expect(radio.checked).toBe(true)

    const saveButton = within(dialog).getByRole('button', { name: '保存' })
    expect(saveButton.hasAttribute('disabled')).toBe(true)
    fireEvent.click(within(dialog).getByRole('button', { name: '测试新凭据' }))
    await waitFor(() => expect(testBody).toBeDefined())
    expect(testBody).toEqual({ auth_type: 'kubeconfig', kubeconfig: yaml, context: 'prod' })
    expect(await within(dialog).findByText('新凭据测试通过')).toBeDefined()
    await waitFor(() => expect(saveButton.hasAttribute('disabled')).toBe(false))

    fireEvent.click(saveButton)
    await waitFor(() => expect(patchBody).toBeDefined())
    expect(patchBody).toEqual({
      name: 'Kubeconfig 集群',
      discovery_namespaces: [],
      write_namespaces: ['team'],
      kubeconfig: yaml,
      context: 'prod',
    })
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  })

  it('blocks deleting clusters with associations or built-in, and surfaces server 409 conflicts', async () => {
    const used = makeExternalCluster({
      id: 'kcl_used',
      name: '关联中集群',
      association_count: 2,
    })
    const race = makeExternalCluster({
      id: 'kcl_race',
      name: '竞态集群',
      association_count: 0,
    })
    const mock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
      const url = urlOf(input)
      const method = init?.method ?? 'GET'
      if (method === 'GET' && url.endsWith('/api/kube/clusters')) {
        return jsonResponse([makeCluster(), used, race])
      }
      if (method === 'DELETE' && url.endsWith('/api/kube/clusters/kcl_race')) {
        return jsonResponse(null, 409, {
          code: 1005,
          message: '该集群仍关联了 1 个 Kagent/Agentgateway，请先解除关联',
        })
      }
      throw new Error(`unhandled ${method} ${url}`)
    })
    vi.stubGlobal('fetch', mock)
    renderKubePage('/kube/clusters')

    await screen.findByText('关联中集群')

    fireEvent.click(screen.getByRole('button', { name: '删除集群 当前集群' }))
    let dialog = await screen.findByRole('dialog')
    expect(within(dialog).getByText('内置集群不可删除')).toBeDefined()
    expect(
      (within(dialog).getByRole('button', { name: '删除集群' }) as HTMLButtonElement).disabled,
    ).toBe(true)
    fireEvent.click(within(dialog).getByRole('button', { name: '取消' }))
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())

    fireEvent.click(screen.getByRole('button', { name: '删除集群 关联中集群' }))
    dialog = await screen.findByRole('dialog')
    expect(within(dialog).getByText(/仍有 2 个关联/)).toBeDefined()
    expect(
      (within(dialog).getByRole('button', { name: '删除集群' }) as HTMLButtonElement).disabled,
    ).toBe(true)
    fireEvent.click(within(dialog).getByRole('button', { name: '取消' }))
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    expect(mock.mock.calls.some(([, init]) => (init?.method ?? 'GET') === 'DELETE')).toBe(false)

    fireEvent.click(screen.getByRole('button', { name: '删除集群 竞态集群' }))
    dialog = await screen.findByRole('dialog')
    fireEvent.click(within(dialog).getByRole('button', { name: '删除集群' }))
    await waitFor(() => {
      const call = mock.mock.calls.find(
        ([input, init]) =>
          (init?.method ?? 'GET') === 'DELETE' &&
          urlOf(input).endsWith('/api/kube/clusters/kcl_race'),
      )
      expect(call).toBeDefined()
    })
    expect(
      await within(dialog).findByText('该集群仍关联了 1 个 Kagent/Agentgateway，请先解除关联'),
    ).toBeDefined()
    expect(screen.getByRole('dialog')).toBeDefined()
  })
})
