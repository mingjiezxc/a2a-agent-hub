import { describe, expect, it, vi } from 'vitest'
import { fireEvent, screen, waitFor } from '@testing-library/react'
import { A2ACLIPanel } from './A2ACLIPanel'
import { jsonResponse, renderWithProviders, urlOf } from '../../test/harness'

const CARD_URL = 'https://hub.example.com/a2a/agents/ag_1/.well-known/agent-card.json'
const RPC_URL = 'https://hub.example.com/a2a/agents/ag_1/rpc'

const DISABLED = {
  enabled: false,
  card_url: CARD_URL,
  rpc_url: RPC_URL,
  required_scopes: ['agents:read', 'chat:write', 'tasks:read'],
}

const ENABLED = { ...DISABLED, enabled: true }

function stubFetch(enabled: boolean) {
  const mock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
    const url = urlOf(input)
    const method = init?.method ?? 'GET'
    if (url.includes('/api/agents/ag_1/a2a-cli')) {
      if (method === 'PUT') return jsonResponse(ENABLED)
      return jsonResponse(enabled ? ENABLED : DISABLED)
    }
    return jsonResponse(null)
  })
  vi.stubGlobal('fetch', mock)
  return mock
}

describe('A2ACLIPanel', () => {
  it('enables the endpoint and shows copyable card URL and commands', async () => {
    const mock = stubFetch(false)
    renderWithProviders(<A2ACLIPanel agentId="ag_1" agentStatus="online" />)

    const toggle = await screen.findByRole('switch', { name: '允许通过 a2a CLI 访问' })
    expect(toggle).not.toBeChecked()
    expect(screen.getByText(/默认开启/)).toBeInTheDocument()
    expect(screen.queryByText(CARD_URL)).not.toBeInTheDocument()

    fireEvent.click(toggle)

    await waitFor(() => expect(mock.mock.calls.some((call) => call[1]?.method === 'PUT')).toBe(true))
    const call = mock.mock.calls.find((entry) => entry[1]?.method === 'PUT')!
    expect(urlOf(call[0])).toContain('/api/agents/ag_1/a2a-cli')
    expect(JSON.parse(String(call[1]?.body))).toEqual({ enabled: true })

    expect(await screen.findByText(CARD_URL)).toBeInTheDocument()
    expect(screen.getByText(RPC_URL)).toBeInTheDocument()
    expect(screen.getByText(/a2a card get -a/)).toBeInTheDocument()
    expect(screen.getByText(/a2a send -a/)).toBeInTheDocument()
    expect(screen.getAllByText(/\$A2A_TOKEN/).length).toBeGreaterThan(0)
    expect(screen.getByText('已开启 A2A CLI 接入')).toBeInTheDocument()
    expect(screen.queryByText(/ahub_/)).not.toBeInTheDocument()
  })

  it('shows the endpoints and warnings for an enabled agent with a broken card', async () => {
    stubFetch(true)
    renderWithProviders(<A2ACLIPanel agentId="ag_1" agentStatus="error" />)

    expect(await screen.findByText(CARD_URL)).toBeInTheDocument()
    expect(screen.getByRole('switch', { name: '允许通过 a2a CLI 访问' })).toBeChecked()
    expect(screen.getByText(/Agent 当前卡片解析异常/)).toBeInTheDocument()
    expect(screen.getByText('agents:read')).toBeInTheDocument()
    expect(screen.getByText('chat:write')).toBeInTheDocument()
    expect(screen.getByText('tasks:read')).toBeInTheDocument()
  })

  it('does not claim the CLI can connect while the endpoint is disabled', async () => {
    stubFetch(false)
    renderWithProviders(<A2ACLIPanel agentId="ag_1" agentStatus="error" />)

    expect(await screen.findByRole('switch', { name: '允许通过 a2a CLI 访问' })).not.toBeChecked()
    expect(screen.queryByText(/Agent 当前卡片解析异常/)).not.toBeInTheDocument()
  })
})
