import { describe, expect, it, vi } from 'vitest'
import { fireEvent, screen, waitFor } from '@testing-library/react'
import ChatPage from './ChatPage'
import { agentSchema, conversationSchema } from '../lib/schemas'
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

describe('ChatPage HITL confirmation', () => {
  it('shows the pending form, disables the composer and answers the request', async () => {
    const agent = agentSchema.parse({ id: 'ag_1', name: 'sre-dev-agent', status: 'online' })
    const base = conversationSchema.parse({
      id: 'cv_1',
      agent_id: 'ag_1',
      agent_name: 'sre-dev-agent',
      title: '镜像升级',
    })
    const pending = {
      ...base,
      pending_input: {
        id: 'ir_1',
        turn_id: 'tr_1',
        conversation_id: 'cv_1',
        kind: 'tool_approval',
        hint: '需要批准集群变更',
        tools: [{ id: 'tool-1', call_id: 'call-1', name: 'kubectl_apply', args: { namespace: 'mystore' } }],
      },
      waiting_for_input: true,
    }
    let answered = false
    const mock = stubFetch((input, init) => {
      const url = urlOf(input)
      const method = init?.method ?? 'GET'
      if (method === 'POST' && url.includes('/api/input-requests/ir_1/answer')) {
        answered = true
        return new Response(
          [
            'event: turn.start',
            'data: {"turn_id":"tr_2","conversation_id":"cv_1"}',
            '',
            'event: done',
            'data: {"turn_id":"tr_2","conversation_id":"cv_1","state":"completed","text":"已执行","usage":null,"tools":[],"pending_input":null}',
            '',
          ].join('\n'),
          { headers: { 'content-type': 'text/event-stream' } },
        )
      }
      if (url.includes('/api/conversations/cv_1')) {
        return jsonResponse({
          conversation: answered ? base : pending,
          messages: [],
        })
      }
      if (url.includes('/api/conversations')) return jsonResponse([answered ? base : pending])
      if (url.includes('/api/agents')) return jsonResponse([agent])
      return jsonResponse(null)
    })

    renderWithProviders(<ChatPage />, { route: '/?c=cv_1&agent=ag_1' })

    expect(await screen.findByText('需要你确认后执行')).toBeInTheDocument()
    const composer = screen.getByLabelText('输入消息')
    expect(composer).toBeDisabled()
    expect(composer).toHaveAttribute('placeholder', '请先在上方提交确认，或取消任务')

    fireEvent.click(screen.getByRole('button', { name: '全部批准' }))
    fireEvent.click(screen.getByRole('button', { name: '提交决定' }))

    await waitFor(() => {
      const call = mock.mock.calls.find(
        ([input, init]) =>
          urlOf(input).includes('/api/input-requests/ir_1/answer') && init?.method === 'POST',
      )
      expect(call).toBeTruthy()
      expect(JSON.parse(String(call![1]?.body))).toEqual({
        kind: 'tool_approval',
        approvals: [{ id: 'tool-1', approved: true }],
      })
    })
  })
})
