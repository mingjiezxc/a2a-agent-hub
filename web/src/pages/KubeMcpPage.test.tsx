import { describe, expect, it, vi } from 'vitest'
import { fireEvent, screen, waitFor } from '@testing-library/react'
import KubeMcpPage from './KubeMcpPage'
import { jsonResponse, renderWithProviders, urlOf } from '../test/harness'

const OVERVIEW = {
  in_cluster: true,
  can_write: true,
  write_namespaces: ['team'],
  discovery_namespaces: [],
}

describe('KubeMcpPage', () => {
  it('previews manifests before deploying an MCP service', async () => {
    const mock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
      const url = urlOf(input)
      const method = init?.method ?? 'GET'
      if (method === 'GET' && url.includes('/api/kube/overview')) return jsonResponse(OVERVIEW)
      if (method === 'GET' && url.includes('/api/kube/mcp-services')) return jsonResponse([])
      if (method === 'GET' && url.includes('/api/kube/mcp-templates')) {
        return jsonResponse([
          { id: 'streamable-http', name: 'Streamable HTTP', description: '', protocol: 'STREAMABLE_HTTP', port: 8080, path: '/mcp' },
        ])
      }
      if (method === 'POST' && url.includes('/api/kube/mcp-services/preview')) {
        return jsonResponse([
          { kind: 'Service', name: 'demo-mcp', object: { kind: 'Service' } },
          { kind: 'Deployment', name: 'demo-mcp', object: { kind: 'Deployment' } },
        ])
      }
      if (method === 'POST' && url.endsWith('/api/kube/mcp-services')) {
        const body = JSON.parse(String(init?.body)) as Record<string, unknown>
        return jsonResponse({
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
        }, 201)
      }
      throw new Error(`unhandled ${method} ${url}`)
    })
    vi.stubGlobal('fetch', mock)
    renderWithProviders(<KubeMcpPage />)

    await screen.findByText('还没有 Hub 管理的 MCP 部署')
    fireEvent.click(screen.getByRole('button', { name: '部署 MCP 服务' }))
    const deployButton = await screen.findByRole('button', { name: '部署' })
    expect(deployButton.hasAttribute('disabled')).toBe(true)
    fireEvent.change(screen.getByLabelText(/名称/), { target: { value: 'demo-mcp' } })
    fireEvent.change(screen.getByLabelText(/镜像/), { target: { value: 'registry.example.com/mcp:1.0.0' } })
    fireEvent.click(screen.getByRole('button', { name: '预览资源' }))
    expect(await screen.findByText('预览资源（服务端 dry-run 通过）')).toBeDefined()
    expect(deployButton.hasAttribute('disabled')).toBe(false)
    fireEvent.click(deployButton)

    await waitFor(() => {
      const call = mock.mock.calls.find(
        ([input, init]) =>
          (init?.method ?? 'GET') === 'POST' && urlOf(input).endsWith('/api/kube/mcp-services'),
      )
      expect(call).toBeDefined()
    })
    const call = mock.mock.calls.find(
      ([input, init]) =>
        (init?.method ?? 'GET') === 'POST' && urlOf(input).endsWith('/api/kube/mcp-services'),
    )!
    expect(JSON.parse(String(call[1]?.body))).toMatchObject({
      namespace: 'team',
      name: 'demo-mcp',
      image: 'registry.example.com/mcp:1.0.0',
    })
  })
})
