import { describe, expect, it, vi } from 'vitest'
import { fireEvent, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { errorResponse, jsonResponse, urlOf } from '../test/harness'
import { makeExternalCluster, makeOverview, renderKubePage } from '../test/kube-harness'

const cluster = makeExternalCluster({
  id: 'kcl_ext',
  name: '生产集群',
  write_namespaces: ['team'],
})

function makeMcpMock({
  configMaps = [],
  secrets = [],
  configMapKeys = {},
  secretKeys = {},
  listStatus,
  configMapKeyStatus,
}: {
  configMaps?: string[]
  secrets?: string[]
  configMapKeys?: Record<string, string[]>
  secretKeys?: Record<string, string[]>
  listStatus?: number
  configMapKeyStatus?: number
} = {}) {
  return vi.fn(async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
    const url = urlOf(input)
    const method = init?.method ?? 'GET'
    if (method === 'GET' && url.endsWith('/api/kube/clusters')) {
      return jsonResponse([cluster])
    }
    if (method === 'GET' && url.includes('/api/kube/clusters/kcl_ext/overview')) {
      return jsonResponse(makeOverview(cluster))
    }
    if (method === 'GET' && url.includes('/api/kube/clusters/kcl_ext/mcp-services')) {
      return jsonResponse([])
    }
    if (method === 'GET' && url.includes('/api/kube/mcp-templates')) {
      return jsonResponse([
        {
          id: 'streamable-http',
          name: 'Streamable HTTP',
          description: '',
          protocol: 'STREAMABLE_HTTP',
          port: 8080,
          path: '/mcp',
        },
      ])
    }
    if (method === 'GET' && url.includes('/configmaps?namespace=team')) {
      if (listStatus) return errorResponse(listStatus, listStatus, '候选列表不可用')
      return jsonResponse(
        configMaps.map((name) => ({
          name,
          namespace: 'team',
          managed: true,
          origin: 'created',
          external_manager: false,
        })),
      )
    }
    if (method === 'GET' && url.includes('/secrets?namespace=team')) {
      if (listStatus) return errorResponse(listStatus, listStatus, '候选列表不可用')
      return jsonResponse(
        secrets.map((name) => ({
          name,
          namespace: 'team',
          managed: true,
          origin: 'created',
          external_manager: false,
        })),
      )
    }
    const configMapKeyMatch = url.match(/\/configmaps\/team\/([^/?]+)\/keys(?:\?|$)/)
    if (method === 'GET' && configMapKeyMatch) {
      if (configMapKeyStatus) {
        return errorResponse(configMapKeyStatus, configMapKeyStatus, 'key 候选不可用')
      }
      const name = decodeURIComponent(configMapKeyMatch[1])
      const keys = configMapKeys[name]
      if (!keys) return errorResponse(404, 404, 'ConfigMap 不存在')
      return jsonResponse({ name, namespace: 'team', keys })
    }
    const secretKeyMatch = url.match(/\/secrets\/team\/([^/?]+)\/keys(?:\?|$)/)
    if (method === 'GET' && secretKeyMatch) {
      const name = decodeURIComponent(secretKeyMatch[1])
      const keys = secretKeys[name]
      if (!keys) return errorResponse(404, 404, 'Secret 不存在')
      return jsonResponse({
        name,
        namespace: 'team',
        managed: true,
        origin: 'created',
        external_manager: false,
        type: 'Opaque',
        keys,
        resource_version: '1',
      })
    }
    if (method === 'POST' && url.includes('/api/kube/clusters/kcl_ext/mcp-services/preview')) {
      return jsonResponse([
        { kind: 'Service', name: 'demo-mcp', object: { kind: 'Service' } },
        { kind: 'Deployment', name: 'demo-mcp', object: { kind: 'Deployment' } },
      ])
    }
    if (method === 'POST' && url.endsWith('/api/kube/clusters/kcl_ext/mcp-services')) {
      const body = JSON.parse(String(init?.body)) as Record<string, unknown>
      return jsonResponse(
        {
          ...body,
          name: body.name,
          namespace: body.namespace,
          image: body.image,
          path: body.path,
          port: body.port,
          protocol: body.protocol,
          desired_replicas: body.replicas,
          ready_replicas: 0,
          status: 'pending',
          status_detail: '',
          service_url: 'http://demo-mcp.team.svc.cluster.local:8080/mcp',
          resource_version: '1',
          managed: true,
          origin: 'created',
          spec: body,
        },
        201,
      )
    }
    throw new Error(`unhandled ${method} ${url}`)
  })
}

async function openDeployForm() {
  renderKubePage('/kube/mcp?cluster=kcl_ext')
  await screen.findByText('还没有 Hub 管理的 MCP 部署')
  fireEvent.click(screen.getByRole('button', { name: '部署 MCP 服务' }))
  await screen.findByRole('button', { name: '部署' })
}

async function addEnvRow() {
  fireEvent.click(screen.getByRole('button', { name: '添加环境变量' }))
}

describe('KubeMcpPage', () => {
  it('previews manifests before deploying an MCP service through cluster-scoped endpoints', async () => {
    const mock = makeMcpMock()
    vi.stubGlobal('fetch', mock)
    await openDeployForm()
    const deployButton = screen.getByRole('button', { name: '部署' })
    expect(deployButton.hasAttribute('disabled')).toBe(true)
    fireEvent.change(screen.getByLabelText(/^名称/), { target: { value: 'demo-mcp' } })
    fireEvent.change(screen.getByLabelText(/镜像/), {
      target: { value: 'registry.example.com/mcp:1.0.0' },
    })
    fireEvent.click(screen.getByRole('button', { name: '预览资源' }))
    expect(await screen.findByText('预览资源（服务端 dry-run 通过）')).toBeDefined()
    expect(screen.getByText('预览通过')).toBeDefined()
    expect(deployButton.hasAttribute('disabled')).toBe(false)
    fireEvent.click(deployButton)

    await waitFor(() => {
      const call = mock.mock.calls.find(
        ([input, init]) =>
          (init?.method ?? 'GET') === 'POST' &&
          urlOf(input).endsWith('/api/kube/clusters/kcl_ext/mcp-services'),
      )
      expect(call).toBeDefined()
    })
    const call = mock.mock.calls.find(
      ([input, init]) =>
        (init?.method ?? 'GET') === 'POST' &&
        urlOf(input).endsWith('/api/kube/clusters/kcl_ext/mcp-services'),
    )!
    expect(urlOf(call[0])).not.toBe('/api/kube/mcp-services')
    expect(JSON.parse(String(call[1]?.body))).toMatchObject({
      namespace: 'team',
      name: 'demo-mcp',
      image: 'registry.example.com/mcp:1.0.0',
    })
    const previewCall = mock.mock.calls.find(
      ([input, init]) =>
        (init?.method ?? 'GET') === 'POST' &&
        urlOf(input).includes('/api/kube/clusters/kcl_ext/mcp-services/preview'),
    )
    expect(previewCall).toBeDefined()
  })

  it('offers ConfigMap/Secret candidates and key suggestions without reading Secret values', async () => {
    const user = userEvent.setup()
    const mock = makeMcpMock({
      configMaps: ['mcp-cfg'],
      secrets: ['mcp-secret'],
      configMapKeys: { 'mcp-cfg': ['CONFIG_FILE', 'EXTRA'] },
      secretKeys: { 'mcp-secret': ['TOKEN'] },
    })
    vi.stubGlobal('fetch', mock)
    await openDeployForm()

    await addEnvRow()
    await user.type(screen.getByLabelText('环境变量名 1'), 'CFG')
    await user.selectOptions(screen.getByLabelText('环境变量来源 1'), 'configmap')
    const configMapName = screen.getByRole('combobox', { name: 'ConfigMap 名称 1' })
    await user.click(configMapName)
    await user.click(await screen.findByRole('option', { name: 'mcp-cfg' }))
    expect(configMapName).toHaveValue('mcp-cfg')
    const configMapKey = screen.getByRole('combobox', { name: 'ConfigMap key 1' })
    await user.click(configMapKey)
    await user.click(await screen.findByRole('option', { name: 'CONFIG_FILE' }))
    expect(configMapKey).toHaveValue('CONFIG_FILE')

    await addEnvRow()
    await user.type(screen.getByLabelText('环境变量名 2'), 'TOKEN')
    await user.selectOptions(screen.getByLabelText('环境变量来源 2'), 'secret')
    const secretName = screen.getByRole('combobox', { name: 'Secret 名称 2' })
    await user.click(secretName)
    await user.click(await screen.findByRole('option', { name: 'mcp-secret' }))
    expect(secretName).toHaveValue('mcp-secret')
    const secretKey = screen.getByRole('combobox', { name: 'Secret key 2' })
    await user.click(secretKey)
    await user.click(await screen.findByRole('option', { name: 'TOKEN' }))
    expect(secretKey).toHaveValue('TOKEN')

    await user.type(screen.getByLabelText(/^名称/), 'demo-mcp')
    await user.type(screen.getByLabelText(/镜像/), 'registry.example.com/mcp:1.0.0')
    await user.click(screen.getByRole('button', { name: '预览资源' }))
    await screen.findByText('预览资源（服务端 dry-run 通过）')

    const previewCall = mock.mock.calls.find(
      ([input, init]) =>
        (init?.method ?? 'GET') === 'POST' && urlOf(input).includes('/mcp-services/preview'),
    )!
    const body = JSON.parse(String(previewCall[1]?.body))
    expect(body.env).toEqual(
      expect.arrayContaining([
        expect.objectContaining({
          name: 'CFG',
          config_map_name: 'mcp-cfg',
          config_map_key: 'CONFIG_FILE',
        }),
        expect.objectContaining({
          name: 'TOKEN',
          secret_name: 'mcp-secret',
          secret_key: 'TOKEN',
        }),
      ]),
    )
    const urls = mock.mock.calls.map(([input]) => urlOf(input))
    expect(urls.some((url) => url.includes('/configmaps/team/mcp-cfg/keys'))).toBe(true)
    expect(urls.some((url) => url.includes('/secrets/team/mcp-secret/keys'))).toBe(true)
    expect(
      urls.some(
        (url) => url.includes('/secrets/team/mcp-secret') && !url.endsWith('/keys'),
      ),
    ).toBe(false)
  })

  it('keeps manual ConfigMap input usable when candidate lists fail', async () => {
    const user = userEvent.setup()
    const mock = makeMcpMock({
      listStatus: 500,
      configMapKeys: { 'future-cm': ['CANDIDATE_KEY'] },
    })
    vi.stubGlobal('fetch', mock)
    await openDeployForm()

    await addEnvRow()
    await user.type(screen.getByLabelText('环境变量名 1'), 'CFG')
    await user.selectOptions(screen.getByLabelText('环境变量来源 1'), 'configmap')
    const name = screen.getByRole('combobox', { name: 'ConfigMap 名称 1' })
    await user.click(name)
    expect(
      await screen.findByText('无法加载 ConfigMap 列表，可直接输入名称'),
    ).toBeDefined()
    await user.type(name, 'future-cm')
    const key = screen.getByRole('combobox', { name: 'ConfigMap key 1' })
    await user.click(key)
    expect(await screen.findByRole('option', { name: 'CANDIDATE_KEY' })).toBeDefined()
    await user.type(key, 'CUSTOM_KEY')
    expect(name).toHaveValue('future-cm')
    expect(key).toHaveValue('CUSTOM_KEY')

    await user.type(screen.getByLabelText(/^名称/), 'demo-mcp')
    await user.type(screen.getByLabelText(/镜像/), 'registry.example.com/mcp:1.0.0')
    await user.click(screen.getByRole('button', { name: '预览资源' }))
    await screen.findByText('预览资源（服务端 dry-run 通过）')
    const previewCall = mock.mock.calls.find(
      ([input, init]) =>
        (init?.method ?? 'GET') === 'POST' && urlOf(input).includes('/mcp-services/preview'),
    )!
    expect(JSON.parse(String(previewCall[1]?.body)).env).toEqual(
      expect.arrayContaining([
        expect.objectContaining({
          config_map_name: 'future-cm',
          config_map_key: 'CUSTOM_KEY',
        }),
      ]),
    )
    expect(
      mock.mock.calls.some(([input]) =>
        urlOf(input).includes('/configmaps/team/future-cm/keys'),
      ),
    ).toBe(true)
  })

  it('clears a dependent key when the referenced resource changes', async () => {
    const user = userEvent.setup()
    const mock = makeMcpMock({
      configMaps: ['cm-a', 'cm-b'],
      configMapKeys: { 'cm-a': ['KEY_A'], 'cm-b': ['KEY_B'] },
    })
    vi.stubGlobal('fetch', mock)
    await openDeployForm()

    await addEnvRow()
    await user.selectOptions(screen.getByLabelText('环境变量来源 1'), 'configmap')
    const name = screen.getByRole('combobox', { name: 'ConfigMap 名称 1' })
    await user.click(name)
    await user.click(await screen.findByRole('option', { name: 'cm-a' }))
    const key = screen.getByRole('combobox', { name: 'ConfigMap key 1' })
    await user.click(key)
    await user.click(await screen.findByRole('option', { name: 'KEY_A' }))
    expect(key).toHaveValue('KEY_A')

    await user.click(name)
    await user.click(await screen.findByRole('option', { name: 'cm-b' }))
    expect(name).toHaveValue('cm-b')
    expect(key).toHaveValue('')
  })

  it('surfaces key lookup failures without blocking manual input', async () => {
    const user = userEvent.setup()
    const mock = makeMcpMock({
      configMaps: ['mcp-cfg'],
      configMapKeyStatus: 500,
    })
    vi.stubGlobal('fetch', mock)
    await openDeployForm()

    await addEnvRow()
    await user.selectOptions(screen.getByLabelText('环境变量来源 1'), 'configmap')
    const name = screen.getByRole('combobox', { name: 'ConfigMap 名称 1' })
    await user.click(name)
    await user.click(await screen.findByRole('option', { name: 'mcp-cfg' }))
    const key = screen.getByRole('combobox', { name: 'ConfigMap key 1' })
    await user.click(key)
    expect(await screen.findByText('无法加载 key 列表，可直接输入 key')).toBeDefined()
    await user.type(key, 'MANUAL_KEY')

    await user.type(screen.getByLabelText(/^名称/), 'demo-mcp')
    await user.type(screen.getByLabelText(/镜像/), 'registry.example.com/mcp:1.0.0')
    await user.click(screen.getByRole('button', { name: '预览资源' }))
    await screen.findByText('预览资源（服务端 dry-run 通过）')
    const previewCall = mock.mock.calls.find(
      ([input, init]) =>
        (init?.method ?? 'GET') === 'POST' && urlOf(input).includes('/mcp-services/preview'),
    )!
    expect(JSON.parse(String(previewCall[1]?.body)).env).toEqual(
      expect.arrayContaining([
        expect.objectContaining({
          config_map_name: 'mcp-cfg',
          config_map_key: 'MANUAL_KEY',
        }),
      ]),
    )
  })

  it('closes the candidate list on Escape without closing the deploy dialog', async () => {
    const user = userEvent.setup()
    const mock = makeMcpMock({ configMaps: ['mcp-cfg'] })
    vi.stubGlobal('fetch', mock)
    await openDeployForm()

    await addEnvRow()
    await user.selectOptions(screen.getByLabelText('环境变量来源 1'), 'configmap')
    const name = screen.getByRole('combobox', { name: 'ConfigMap 名称 1' })
    await user.click(name)
    expect(await screen.findByRole('listbox')).toBeDefined()
    await user.keyboard('{Escape}')
    expect(screen.queryByRole('listbox')).toBeNull()
    expect(screen.getByRole('heading', { name: '部署 MCP 服务' })).toBeDefined()
    await user.click(name)
    expect(await screen.findByRole('listbox')).toBeDefined()
    const envName = screen.getByLabelText('环境变量名 1') as HTMLInputElement
    envName.focus()
    expect(screen.getByRole('listbox')).toBeDefined()
    await user.keyboard('{Escape}')
    expect(screen.queryByRole('listbox')).toBeNull()
    expect(screen.getByRole('heading', { name: '部署 MCP 服务' })).toBeDefined()
    expect(name).toHaveValue('')
  })

  it('explains why key suggestions cannot load for an invalid resource name', async () => {
    const user = userEvent.setup()
    vi.stubGlobal('fetch', makeMcpMock())
    await openDeployForm()

    await addEnvRow()
    await user.selectOptions(screen.getByLabelText('环境变量来源 1'), 'configmap')
    const name = screen.getByRole('combobox', { name: 'ConfigMap 名称 1' })
    await user.type(name, 'Invalid.Name')
    const key = screen.getByRole('combobox', { name: 'ConfigMap key 1' })
    await user.click(key)
    expect(
      await screen.findByText('名称不符合 ConfigMap/Secret 命名规则，无法加载 key 候选'),
    ).toBeDefined()
  })

  it('suggests keys for ConfigMap names containing dots', async () => {
    const user = userEvent.setup()
    const mock = makeMcpMock({
      configMaps: ['kube-root-ca.crt'],
      configMapKeys: { 'kube-root-ca.crt': ['ca.crt'] },
    })
    vi.stubGlobal('fetch', mock)
    await openDeployForm()

    await addEnvRow()
    await user.type(screen.getByLabelText('环境变量名 1'), 'CA_BUNDLE')
    await user.selectOptions(screen.getByLabelText('环境变量来源 1'), 'configmap')
    const name = screen.getByRole('combobox', { name: 'ConfigMap 名称 1' })
    await user.click(name)
    await user.click(await screen.findByRole('option', { name: 'kube-root-ca.crt' }))
    const key = screen.getByRole('combobox', { name: 'ConfigMap key 1' })
    await user.click(key)
    await user.click(await screen.findByRole('option', { name: 'ca.crt' }))
    expect(key).toHaveValue('ca.crt')
  })

  it('adds imagePullSecrets from Secret candidates or free text', async () => {
    const user = userEvent.setup()
    const mock = makeMcpMock({ secrets: ['mcp-secret'] })
    vi.stubGlobal('fetch', mock)
    await openDeployForm()

    const pullSecrets = screen.getByRole('combobox', { name: 'imagePullSecrets' })
    await user.click(pullSecrets)
    await user.type(pullSecrets, 'Bad_Name')
    await user.keyboard('{Enter}')
    expect(screen.getByText('名称不符合 ConfigMap/Secret 命名规则')).toBeDefined()
    expect(
      screen.queryByRole('button', { name: '移除 imagePullSecret Bad_Name' }),
    ).toBeNull()
    await user.clear(pullSecrets)
    await user.click(pullSecrets)
    await user.type(pullSecrets, 'docker-pull')
    await user.keyboard('{Enter}')
    expect(screen.getByText('docker-pull')).toBeDefined()

    await user.click(pullSecrets)
    await user.click(await screen.findByRole('option', { name: 'mcp-secret' }))
    expect(screen.getByText('mcp-secret')).toBeDefined()
    await user.click(screen.getByRole('button', { name: '移除 imagePullSecret docker-pull' }))
    expect(screen.queryByText('docker-pull')).toBeNull()

    await user.click(pullSecrets)
    await user.type(pullSecrets, 'typed-pull')
    await user.type(screen.getByLabelText(/^名称/), 'demo-mcp')
    await user.type(screen.getByLabelText(/镜像/), 'registry.example.com/mcp:1.0.0')
    await user.click(screen.getByRole('button', { name: '预览资源' }))
    await screen.findByText('预览资源（服务端 dry-run 通过）')
    const previewCall = mock.mock.calls.find(
      ([input, init]) =>
        (init?.method ?? 'GET') === 'POST' && urlOf(input).includes('/mcp-services/preview'),
    )!
    expect(JSON.parse(String(previewCall[1]?.body)).image_pull_secrets).toEqual([
      'mcp-secret',
      'typed-pull',
    ])
  })
})
