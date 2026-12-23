import { describe, expect, it, vi } from 'vitest'
import { fireEvent, screen, waitFor } from '@testing-library/react'
import ChatPage from './ChatPage'
import { agentSchema, conversationSchema } from '../lib/schemas'
import { jsonResponse, renderWithProviders, urlOf } from '../test/harness'

function stubFetch(
  handler: (input: RequestInfo | URL, init?: RequestInit) => Promise<Response> | Response,
) {
  const mock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> =>
    handler(input, init),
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
        tools: [
          {
            id: 'tool-1',
            call_id: 'call-1',
            name: 'kubectl_apply',
            args: { namespace: 'mystore' },
          },
        ],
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
    fireEvent.change(screen.getByLabelText('备注（可选）'), {
      target: { value: '先灰度' },
    })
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
        note: '先灰度',
      })
    })
  })
})

describe('ChatPage HITL duplication', () => {
  it('hides the assistant question echo while the confirmation card shows it', async () => {
    const agent = agentSchema.parse({ id: 'ag_1', name: 'sre-dev-agent', status: 'online' })
    const base = conversationSchema.parse({
      id: 'cv_dup',
      agent_id: 'ag_1',
      agent_name: 'sre-dev-agent',
      title: '重复问题',
    })
    const question =
      '诊断结论：请核对变更范围后确认是否继续执行，并核对 kubectl diff 结果后确认是否执行。'
    const pending = {
      ...base,
      pending_input: {
        id: 'ir_dup',
        turn_id: 'tr_dup',
        conversation_id: 'cv_dup',
        kind: 'ask_user',
        text: question,
        questions: [{ question, choices: ['确认执行', '取消'] }],
      },
      waiting_for_input: true,
    }
    stubFetch((input) => {
      const url = urlOf(input)
      if (url.includes('/api/conversations/cv_dup')) {
        return jsonResponse({
          conversation: pending,
          messages: [
            {
              id: 'msg_echo',
              conversation_id: 'cv_dup',
              role: 'assistant',
              content: question,
              trace_id: 'trace-echo',
              created_at: 1_700_000_000_000,
            },
          ],
        })
      }
      if (url.includes('/api/conversations')) return jsonResponse([pending])
      if (url.includes('/api/agents')) return jsonResponse([agent])
      return jsonResponse(null)
    })

    renderWithProviders(<ChatPage />, { route: '/?c=cv_dup&agent=ag_1' })

    expect(await screen.findByText('Agent 需要你的补充信息')).toBeInTheDocument()
    expect(screen.getAllByText(question)).toHaveLength(1)
  })
})

describe('ChatPage queued turns', () => {
  it('shows queued turns from the conversation and cancels a queued turn', async () => {
    const agent = agentSchema.parse({ id: 'ag_1', name: 'sre-dev-agent', status: 'online' })
    const base = conversationSchema.parse({
      id: 'cv_q',
      agent_id: 'ag_1',
      agent_name: 'sre-dev-agent',
      title: '排队会话',
      queued_turns: [
        {
          turn_id: 'tr_queued',
          state: 'queued',
          text: '第二条消息',
          queue_position: 1,
          created_at: 1_700_000_001_000,
        },
      ],
    })
    let canceled = false
    const mock = stubFetch((input, init) => {
      const url = urlOf(input)
      const method = init?.method ?? 'GET'
      if (method === 'POST' && url.includes('/api/turns/tr_queued/cancel')) {
        canceled = true
        return jsonResponse({ canceled: true, turn_id: 'tr_queued' })
      }
      if (url.includes('/api/conversations/cv_q')) {
        return jsonResponse({
          conversation: canceled ? { ...base, queued_turns: [] } : base,
          messages: [],
        })
      }
      if (url.includes('/api/conversations')) {
        return jsonResponse([canceled ? { ...base, queued_turns: [] } : base])
      }
      if (url.includes('/api/agents')) return jsonResponse([agent])
      return jsonResponse(null)
    })

    renderWithProviders(<ChatPage />, { route: '/?c=cv_q&agent=ag_1' })

    expect(await screen.findByText('第二条消息')).toBeInTheDocument()
    expect(screen.getByText('排队第 1 位')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: '取消' }))
    await waitFor(() => {
      const call = mock.mock.calls.find(
        ([input, init]) =>
          urlOf(input).includes('/api/turns/tr_queued/cancel') && init?.method === 'POST',
      )
      expect(call).toBeTruthy()
    })
  })

  it('attaches to a running turn started elsewhere and streams its process', async () => {
    const agent = agentSchema.parse({ id: 'ag_1', name: 'sre-dev-agent', status: 'online' })
    const base = conversationSchema.parse({
      id: 'cv_attach',
      agent_id: 'ag_1',
      agent_name: 'sre-dev-agent',
      title: '飞书发起的回合',
      active_turn: {
        turn_id: 'tr_active',
        state: 'running',
        text: '帮我检查网关',
        created_at: 1_700_000_000_000,
      },
    })
    const mock = stubFetch((input, init) => {
      const url = urlOf(input)
      const method = init?.method ?? 'GET'
      if (method === 'GET' && url.includes('/api/turns/tr_active/stream')) {
        return new Response(
          [
            'event: turn.start',
            'data: {"turn_id":"tr_active","conversation_id":"cv_attach","message_id":"msg_1","trace_id":"trace-live","state":"working"}',
            '',
            'event: thought',
            'data: {"text":"先检查 MCP 配置"}',
            '',
            'event: tool',
            'data: {"id":"call-1","name":"gitlab_search","status":"running","source":"agent"}',
            '',
            'event: tool',
            'data: {"id":"call-1","name":"gitlab_search","status":"ok","source":"agent","duration_ms":120,"result":{"ok":true}}',
            '',
            'event: delta',
            'data: {"text":"正在分析"}',
            '',
          ].join('\n'),
          { headers: { 'content-type': 'text/event-stream' } },
        )
      }
      if (url.includes('/api/conversations/cv_attach')) {
        return jsonResponse({ conversation: base, messages: [] })
      }
      if (url.includes('/api/conversations')) return jsonResponse([base])
      if (url.includes('/api/agents')) return jsonResponse([agent])
      return jsonResponse(null)
    })

    renderWithProviders(<ChatPage />, { route: '/?c=cv_attach&agent=ag_1' })

    await waitFor(() => {
      const call = mock.mock.calls.find(
        ([input, init]) =>
          urlOf(input).includes('/api/turns/tr_active/stream') && (init?.method ?? 'GET') === 'GET',
      )
      expect(call).toBeTruthy()
    })
    expect(await screen.findByText('先检查 MCP 配置')).toBeInTheDocument()
    expect(screen.getByText('思考与工具过程 · 1 个工具')).toBeInTheDocument()
    expect(screen.getByText('gitlab_search')).toBeInTheDocument()
    expect(screen.getByText('正在分析')).toBeInTheDocument()
    expect(screen.queryByText('当前会话回合队列')).not.toBeInTheDocument()
  })
})

describe('ChatPage HITL history', () => {
  it('renders the persisted question/decision record and hides the duplicate assistant echo', async () => {
    const agent = agentSchema.parse({ id: 'ag_1', name: 'sre-dev-agent', status: 'online' })
    const base = conversationSchema.parse({
      id: 'cv_hist',
      agent_id: 'ag_1',
      agent_name: 'sre-dev-agent',
      title: '确认历史',
    })
    const question = 'Which region?'
    stubFetch((input) => {
      const url = urlOf(input)
      if (url.includes('/api/conversations/cv_hist')) {
        return jsonResponse({
          conversation: base,
          messages: [
            {
              id: 'msg_q',
              conversation_id: 'cv_hist',
              role: 'assistant',
              content: question,
              created_at: 1_700_000_000_000,
            },
            {
              id: 'msg_hitl',
              conversation_id: 'cv_hist',
              role: 'user',
              content: 'Which region?：us-east-1',
              created_at: 1_700_000_001_000,
              parts: [
                {
                  type: 'hitl',
                  status: 'answered',
                  request: {
                    id: 'ir_1',
                    kind: 'ask_user',
                    text: question,
                    questions: [
                      { question, choices: ['us-east-1', 'eu-west-1'] },
                    ],
                  },
                  decision: { kind: 'ask_user', answers: [['us-east-1']] },
                  answered_at: 1_700_000_001_000,
                },
              ],
            },
            {
              id: 'msg_a',
              conversation_id: 'cv_hist',
              role: 'assistant',
              content: '已执行',
              created_at: 1_700_000_002_000,
            },
          ],
        })
      }
      if (url.includes('/api/conversations')) return jsonResponse([base])
      if (url.includes('/api/agents')) return jsonResponse([agent])
      return jsonResponse(null)
    })

    renderWithProviders(<ChatPage />, { route: '/?c=cv_hist&agent=ag_1' })

    expect(await screen.findByText(/确认记录/)).toBeInTheDocument()
    expect(screen.getAllByText(question)).toHaveLength(1)
    expect(screen.getByText('us-east-1')).toBeInTheDocument()
    expect(screen.getByText('已执行')).toBeInTheDocument()
  })
})
