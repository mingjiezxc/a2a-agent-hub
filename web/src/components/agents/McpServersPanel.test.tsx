import { describe, expect, it, vi } from 'vitest'
import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import { McpServersPanel } from './McpServersPanel'
import { mcpServerSchema } from '../../lib/schemas'
import { jsonResponse, renderWithProviders, urlOf } from '../../test/harness'

const SERVER = mcpServerSchema.parse({
  id: 'mcp_1',
  agent_id: 'ag_1',
  name: 'search',
  url: 'https://mcp.example.com/mcp',
  enabled: true,
})

const ME_ADMIN = {
  user: {
    id: 'u_admin',
    open_id: 'ou_admin',
    name: '管理员',
    avatar_url: '',
    email: 'admin@example.com',
    role: 'admin',
  },
  csrf_token: 'csrf',
  features: { dev_login: false, oauth_enabled: true },
  version: 'test',
}

function stubFetch(
  handler: (input: RequestInfo | URL, init?: RequestInit) => Promise<Response> | Response,
) {
  const mock = vi.fn(
    async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => handler(input, init),
  )
  vi.stubGlobal('fetch', mock)
  return mock
}

function stubServers(patchHandler: (body: Record<string, unknown>) => Response) {
  return stubFetch((input, init) => {
    const url = urlOf(input)
    const method = init?.method ?? 'GET'
    if (url.includes('/api/me')) return jsonResponse(ME_ADMIN)
    if (method === 'PATCH' && url.includes('/api/mcp-servers/mcp_1')) {
      return patchHandler(JSON.parse(String(init?.body)) as Record<string, unknown>)
    }
    if (url.includes('/api/agents/ag_1/mcp-servers')) return jsonResponse([SERVER])
    return jsonResponse(null)
  })
}

describe('McpServersPanel edit', () => {
  it('edits name, URL and enabled while blank headers keep the stored value', async () => {
    const updated = {
      ...SERVER,
      name: 'search-2',
      url: 'https://mcp.example.com/mcp/v2',
      enabled: false,
    }
    const mock = stubServers(() => jsonResponse(updated))

    renderWithProviders(<McpServersPanel agentId="ag_1" />)
    expect(await screen.findByText('search')).toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: '编辑 search' }))
    const dialog = await screen.findByRole('dialog')
    fireEvent.change(within(dialog).getByLabelText(/名称/), { target: { value: 'search-2' } })
    fireEvent.change(within(dialog).getByLabelText(/MCP Server URL/), {
      target: { value: 'https://mcp.example.com/mcp/v2' },
    })
    fireEvent.click(within(dialog).getByRole('switch'))
    fireEvent.click(within(dialog).getByRole('button', { name: '保存修改' }))

    await waitFor(() => expect(mock.mock.calls.some((call) => call[1]?.method === 'PATCH')).toBe(true))
    const call = mock.mock.calls.find((entry) => entry[1]?.method === 'PATCH')!
    expect(urlOf(call[0])).toContain('/api/mcp-servers/mcp_1')
    expect(JSON.parse(String(call[1]?.body))).toEqual({
      name: 'search-2',
      url: 'https://mcp.example.com/mcp/v2',
      enabled: false,
    })
    expect(await screen.findByText('MCP Server 已更新')).toBeInTheDocument()
  })

  it('does not replace a customized header when an edit only fills the value', async () => {
    const mock = stubServers(() => jsonResponse(SERVER))

    renderWithProviders(<McpServersPanel agentId="ag_1" />)
    expect(await screen.findByText('search')).toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: '编辑 search' }))
    const dialog = await screen.findByRole('dialog')
    // Edit mode starts with both header fields blank so a stored custom header
    // (e.g. X-Api-Key) is never silently rewritten to Authorization.
    expect(within(dialog).getByLabelText('认证 Header（可选）')).toHaveValue('')

    fireEvent.change(within(dialog).getByLabelText('Header 值'), {
      target: { value: 'rotated-secret' },
    })
    fireEvent.click(within(dialog).getByRole('button', { name: '保存修改' }))

    await waitFor(() => expect(mock.mock.calls.some((call) => call[1]?.method === 'PATCH')).toBe(true))
    const call = mock.mock.calls.find((entry) => entry[1]?.method === 'PATCH')!
    const body = JSON.parse(String(call[1]?.body)) as Record<string, unknown>
    expect(body).not.toHaveProperty('headers')
  })

  it('sends new headers only when both name and value are provided', async () => {
    const mock = stubServers(() => jsonResponse(SERVER))

    renderWithProviders(<McpServersPanel agentId="ag_1" />)
    expect(await screen.findByText('search')).toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: '编辑 search' }))
    const dialog = await screen.findByRole('dialog')
    fireEvent.change(within(dialog).getByLabelText('认证 Header（可选）'), {
      target: { value: 'X-API-Key' },
    })
    fireEvent.change(within(dialog).getByLabelText('Header 值'), {
      target: { value: 'secret-value' },
    })
    fireEvent.click(within(dialog).getByRole('button', { name: '保存修改' }))

    await waitFor(() => expect(mock.mock.calls.some((call) => call[1]?.method === 'PATCH')).toBe(true))
    const call = mock.mock.calls.find((entry) => entry[1]?.method === 'PATCH')!
    expect(JSON.parse(String(call[1]?.body))).toEqual({
      name: 'search',
      url: 'https://mcp.example.com/mcp',
      enabled: true,
      headers: { 'X-API-Key': 'secret-value' },
    })
  })
})
