import { describe, expect, it, vi } from 'vitest'
import { fireEvent, screen, waitFor } from '@testing-library/react'
import { jsonResponse, urlOf } from '../test/harness'
import {
  makeAssociation,
  makeExternalCluster,
  makeOverview,
  renderKubePage,
} from '../test/kube-harness'

function stubAssociationApi(
  options: {
    onPatch?: (body: Record<string, unknown>) => Response
    scheduledRuns?: () => Response
    kagentUi?: Record<string, unknown>
  } = {},
) {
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
      url.includes('/api/kube/clusters/kcl_ext/associations/kagent/src_1/scheduled-runs')
    ) {
      if (options.scheduledRuns) return options.scheduledRuns()
      return jsonResponse({
        runs: [
          {
            id: 'run_1',
            name: 'Daily check',
            creator: 'admin@kagent.dev',
            agent_namespace: 'kagent',
            agent_name: 'alpha',
            schedule: '0 9 * * *',
            time_zone: 'Asia/Shanghai',
            prompt: 'check pods',
            paused: false,
            execution_timeout_seconds: 900,
            next_execution_time: '2026-12-16T01:00:00.000Z',
            created_at: '2026-12-15T00:00:00.000Z',
            updated_at: '2026-12-15T00:00:00.000Z',
            deleted_at: null,
          },
          {
            id: 'run_2',
            name: 'Paused check',
            creator: 'admin@kagent.dev',
            agent_namespace: 'kagent',
            agent_name: 'beta',
            schedule: '0 8 * * *',
            time_zone: 'UTC',
            prompt: 'second prompt',
            paused: true,
            execution_timeout_seconds: 900,
            next_execution_time: null,
            created_at: '2026-12-15T00:00:00.000Z',
            updated_at: '2026-12-15T00:00:00.000Z',
            deleted_at: null,
          },
          {
            id: 'run_3',
            name: 'Deleted check',
            creator: 'admin@kagent.dev',
            agent_namespace: 'kagent',
            agent_name: 'gamma',
            schedule: '0 7 * * *',
            time_zone: 'UTC',
            prompt: 'removed prompt',
            paused: false,
            execution_timeout_seconds: 900,
            next_execution_time: null,
            created_at: '2026-12-15T00:00:00.000Z',
            updated_at: '2026-12-15T00:00:00.000Z',
            deleted_at: '2026-12-14T00:00:00.000Z',
          },
        ],
        read_only: true,
        truncated: false,
        note: 'kagent 定时任务仅只读展示，请在 Kagent UI 的 Schedules 页面配置。',
      })
    }
    if (
      method === 'GET' &&
      url.includes('/api/kube/clusters/kcl_ext/associations/kagent/src_1')
    ) {
      return jsonResponse({ association, items: [], kagent_ui: options.kagentUi ?? null })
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

  it('links the Kagent UI as an independent entry and states that Hub does not proxy it', async () => {
    stubAssociationApi({
      kagentUi: {
        service_name: 'kagent-ui',
        cluster_url: 'http://kagent-ui.kagent.svc.cluster.local:8080',
        external_url: 'https://kagent.example.com',
        ready: true,
        auth_proxy: false,
        helm_managed: true,
        read_only_note:
          'Kagent UI 的 basePath、externalUrl 等运行参数由 Helm 管理；Hub 只读展示并提供独立入口跳转，不代理或内嵌 Kagent UI。',
      },
    })
    renderKubePage('/kube/associations/kagent/src_1?cluster=kcl_ext')

    await screen.findByRole('heading', { name: /kagent-kagent/ })
    expect(
      await screen.findByText(/Hub 只读展示并提供独立入口跳转，不代理或内嵌 Kagent UI/),
    ).toBeDefined()
    const link = screen.getByRole('link', { name: '打开 Kagent UI' })
    expect(link.getAttribute('href')).toBe('https://kagent.example.com')
    expect(link.getAttribute('target')).toBe('_blank')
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

  it('shows kagent scheduled runs as a read-only, cluster-scoped list', async () => {
    const mock = stubAssociationApi()
    renderKubePage('/kube/associations/kagent/src_1?cluster=kcl_ext')

    await screen.findByRole('heading', { name: /kagent-kagent/ })
    fireEvent.click(screen.getByRole('button', { name: '定时任务（只读）' }))

    expect(await screen.findByText('Daily check')).toBeDefined()
    expect(screen.getByText('kagent/alpha')).toBeDefined()
    expect(screen.getByText('0 9 * * *')).toBeDefined()
    expect(screen.getByText('已启用')).toBeDefined()
    expect(screen.getByText('已暂停')).toBeDefined()
    expect(screen.getByText('已删除')).toBeDefined()
    expect(screen.getByText('Paused check')).toBeDefined()
    expect(
      screen.getByText('kagent 定时任务仅只读展示，请在 Kagent UI 的 Schedules 页面配置。'),
    ).toBeDefined()
    expect(screen.queryByRole('button', { name: /新建|编辑|删除|暂停|触发|运行/ })).toBeNull()
    await waitFor(() => {
      const scheduledCalls = mock.mock.calls.filter(([input]) =>
        urlOf(input).includes(
          '/api/kube/clusters/kcl_ext/associations/kagent/src_1/scheduled-runs',
        ),
      )
      expect(scheduledCalls.length).toBeGreaterThan(0)
      expect(
        scheduledCalls.every(([, init]) => (init?.method ?? 'GET') === 'GET'),
      ).toBe(true)
    })
    expect(
      mock.mock.calls.some(([input]) =>
        urlOf(input).includes('/api/kube/associations/kagent/src_1/scheduled-runs'),
      ),
    ).toBe(false)
  })

  it('explains when the kagent controller cannot list schedules', async () => {
    stubAssociationApi({
      scheduledRuns: () =>
        jsonResponse(null, 502, {
          code: 1006,
          message: '当前 kagent 版本不支持读取定时任务（需要 kagent 1.0+）',
        }),
    })
    renderKubePage('/kube/associations/kagent/src_1?cluster=kcl_ext')

    await screen.findByRole('heading', { name: /kagent-kagent/ })
    fireEvent.click(screen.getByRole('button', { name: '定时任务（只读）' }))

    expect(
      await screen.findByText('当前 kagent 版本不支持读取定时任务（需要 kagent 1.0+）'),
    ).toBeDefined()
    expect(screen.getByText('只读')).toBeDefined()
  })

  it('shows an empty state when kagent has no schedules', async () => {
    stubAssociationApi({
      scheduledRuns: () =>
        jsonResponse({
          runs: [],
          read_only: true,
          truncated: false,
          note: 'kagent 定时任务仅只读展示，请在 Kagent UI 的 Schedules 页面配置。',
        }),
    })
    renderKubePage('/kube/associations/kagent/src_1?cluster=kcl_ext')

    await screen.findByRole('heading', { name: /kagent-kagent/ })
    fireEvent.click(screen.getByRole('button', { name: '定时任务（只读）' }))

    expect(await screen.findByText('暂无定时任务')).toBeDefined()
  })
})
