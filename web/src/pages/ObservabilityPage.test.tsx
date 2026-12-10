import { describe, expect, it, vi } from 'vitest'
import { screen, within } from '@testing-library/react'
import ObservabilityPage from './ObservabilityPage'
import { jsonResponse, renderWithProviders, urlOf } from '../test/harness'

function stubFetch(
  handler: (input: RequestInfo | URL, init?: RequestInit) => Promise<Response> | Response,
) {
  const mock = vi.fn(
    async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => handler(input, init),
  )
  vi.stubGlobal('fetch', mock)
  return mock
}

const SUMMARY = {
  turns: 4,
  input_tokens: 100,
  output_tokens: 40,
  total_tokens: 140,
  tool_calls: 1,
  reported_turns: 4,
  by_agent: [],
  by_tool: [],
  by_user: [
    { user_id: 'u_1', user_name: '张三', turns: 3, total_tokens: 120 },
    { user_id: 'u_2', user_name: '', turns: 1, total_tokens: 20 },
  ],
}

const EVENTS = [
  {
    id: 'ev_1',
    kind: 'turn',
    created_at: '2026-12-10T00:00:00Z',
    user_id: 'u_1',
    user_name: '张三',
    agent_id: 'ag_1',
    agent_name: '研究 Agent',
    source: 'web',
    total_tokens: 120,
    input_tokens: 80,
    output_tokens: 40,
    usage_source: 'reported',
    trace_id: 'tr_1',
  },
  {
    id: 'ev_2',
    kind: 'turn',
    created_at: '2026-12-10T01:00:00Z',
    user_id: 'u_2',
    user_name: '',
    agent_id: '',
    agent_name: '',
    source: 'web',
    total_tokens: 20,
    input_tokens: 20,
    output_tokens: 0,
    usage_source: 'reported',
    trace_id: 'tr_2',
  },
]

function stubObservability() {
  return stubFetch((input) => {
    const url = urlOf(input)
    if (url.includes('/api/usage/summary')) return jsonResponse(SUMMARY)
    if (url.includes('/api/usage/events')) return jsonResponse(EVENTS)
    if (url.includes('/api/agents')) return jsonResponse([])
    return jsonResponse(null)
  })
}

describe('ObservabilityPage user identity', () => {
  it('leads with names in the by-user table and drops the separate id column', async () => {
    stubObservability()
    renderWithProviders(<ObservabilityPage />)

    expect(await screen.findByRole('heading', { name: '可观测' })).toBeInTheDocument()
    expect(await screen.findByRole('heading', { name: '按用户' })).toBeInTheDocument()
    expect(screen.queryByRole('columnheader', { name: '用户 ID' })).not.toBeInTheDocument()

    const byUser = screen.getByRole('heading', { name: '按用户' }).closest('section')
    expect(byUser).not.toBeNull()
    expect(within(byUser as HTMLElement).getByText('张三')).toBeInTheDocument()
    // A user without a name stays readable via the id fallback.
    expect(within(byUser as HTMLElement).getByText('u_2')).toBeInTheDocument()
  })

  it('keeps names first and ids as the fallback in the events table', async () => {
    stubObservability()
    renderWithProviders(<ObservabilityPage />)

    const events = (await screen.findByRole('heading', { name: '最近用量事件' })).closest(
      'section',
    )
    expect(events).not.toBeNull()
    const eventsSection = events as HTMLElement
    expect(await within(eventsSection).findByText('张三')).toBeInTheDocument()
    expect(within(eventsSection).getByText('研究 Agent')).toBeInTheDocument()
    expect(within(eventsSection).getByText('u_2')).toBeInTheDocument()
  })
})
