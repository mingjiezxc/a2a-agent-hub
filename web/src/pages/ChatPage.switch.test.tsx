import { fireEvent, screen, waitFor } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import ChatPage from './ChatPage'
import { agentSchema, conversationSchema } from '../lib/schemas'
import { createTestQueryClient, jsonResponse, renderWithProviders, urlOf } from '../test/harness'

const AGENT = agentSchema.parse({ id: 'ag_1', name: 'sre-dev-agent', status: 'online' })
const OTHER_AGENT = agentSchema.parse({ id: 'ag_2', name: 'other-agent', status: 'online' })

const CONVERSATION_A = conversationSchema.parse({
  id: 'cv_a',
  agent_id: 'ag_1',
  agent_name: 'sre-dev-agent',
  title: '会话 A',
})
const CONVERSATION_B = conversationSchema.parse({
  id: 'cv_b',
  agent_id: 'ag_1',
  agent_name: 'sre-dev-agent',
  title: '会话 B',
})

function sseFrames(...frames: Array<[event: string, data: string]>): string {
  return frames.map(([event, data]) => `event: ${event}\ndata: ${data}\n\n`).join('')
}

function completedStream(...frames: Array<[event: string, data: string]>): Response {
  return new Response(sseFrames(...frames), {
    headers: { 'content-type': 'text/event-stream' },
  })
}

function openStream(signal?: AbortSignal | null) {
  const encoder = new TextEncoder()
  let controller: ReadableStreamDefaultController<Uint8Array> | null = null
  const stream = new ReadableStream<Uint8Array>({
    start(next) {
      controller = next
      signal?.addEventListener(
        'abort',
        () => {
          try {
            next.error(new DOMException('Aborted', 'AbortError'))
          } catch {
            // The stream already closed.
          }
        },
        { once: true },
      )
    },
  })
  return {
    response: new Response(stream, { headers: { 'content-type': 'text/event-stream' } }),
    push: (...frames: Array<[event: string, data: string]>) => {
      controller?.enqueue(encoder.encode(sseFrames(...frames)))
    },
  }
}

describe('ChatPage session switching while streaming', () => {
  it('switches sessions, sends in the other session, and reattaches when returning', async () => {
    let aStarted = false
    let aActive = false
    let bStarted = false
    const cancelCalls: string[] = []

    const mock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
      const url = urlOf(input)
      const method = init?.method ?? 'GET'
      if (url.includes('/api/agents')) return jsonResponse([AGENT, OTHER_AGENT])
      if (method === 'POST' && url.includes('/api/conversations/cv_a/turns')) {
        aStarted = true
        aActive = true
        const stream = openStream(init?.signal)
        stream.push(
          ['turn.start', '{"turn_id":"tr_a","conversation_id":"cv_a","state":"working"}'],
          ['delta', '{"text":"A 正在生成"}'],
        )
        return stream.response
      }
      if (method === 'POST' && url.includes('/api/conversations/cv_b/turns')) {
        bStarted = true
        return completedStream(
          ['turn.start', '{"turn_id":"tr_b","conversation_id":"cv_b","state":"working"}'],
          ['delta', '{"text":"B 的新回复"}'],
          [
            'done',
            '{"turn_id":"tr_b","conversation_id":"cv_b","state":"completed","text":"B 的新回复","usage":null,"tools":[]}',
          ],
        )
      }
      if (method === 'GET' && url.includes('/api/turns/tr_a/stream')) {
        const stream = openStream(init?.signal)
        stream.push(
          ['turn.start', '{"turn_id":"tr_a","conversation_id":"cv_a","state":"working"}'],
          ['delta', '{"text":"A 续播内容"}'],
        )
        return stream.response
      }
      if (method === 'POST' && url.includes('/api/turns/') && url.endsWith('/cancel')) {
        cancelCalls.push(url)
        return jsonResponse({ canceled: true })
      }
      if (url.includes('/api/conversations/cv_a')) {
        return jsonResponse({
          conversation: aActive
            ? {
                ...CONVERSATION_A,
                active_turn: {
                  turn_id: 'tr_a',
                  state: 'running',
                  text: 'A 的任务',
                  created_at: 1_700_000_000_000,
                },
              }
            : CONVERSATION_A,
          messages: aStarted
            ? [
                {
                  id: 'm_a_user',
                  conversation_id: 'cv_a',
                  role: 'user',
                  content: 'A 的任务',
                  created_at: 1_700_000_000_000,
                },
                ...(aActive
                  ? []
                  : [
                      {
                        id: 'm_a_reply',
                        conversation_id: 'cv_a',
                        role: 'assistant',
                        content: 'A 续播内容',
                        created_at: 1_700_000_001_000,
                      },
                    ]),
              ]
            : [],
        })
      }
      if (url.includes('/api/conversations/cv_b')) {
        return jsonResponse({
          conversation: CONVERSATION_B,
          messages: [
            {
              id: 'm_b_hist',
              conversation_id: 'cv_b',
              role: 'assistant',
              content: 'B 的历史回答',
              created_at: 1_700_000_000_000,
            },
            ...(bStarted
              ? [
                  {
                    id: 'm_b_user',
                    conversation_id: 'cv_b',
                    role: 'user',
                    content: 'B 的任务',
                    created_at: 1_700_000_001_000,
                  },
                  {
                    id: 'm_b_reply',
                    conversation_id: 'cv_b',
                    role: 'assistant',
                    content: 'B 的新回复',
                    created_at: 1_700_000_002_000,
                  },
                ]
              : []),
          ],
        })
      }
      if (url.includes('/api/conversations')) return jsonResponse([CONVERSATION_A, CONVERSATION_B])
      return jsonResponse(null)
    })
    vi.stubGlobal('fetch', mock)
    const queryClient = createTestQueryClient()
    queryClient.setDefaultOptions({
      queries: { retry: false, gcTime: 0, staleTime: 60_000, refetchOnWindowFocus: false },
    })

    renderWithProviders(<ChatPage />, { route: '/?c=cv_a&agent=ag_1', queryClient })

    expect(await screen.findByLabelText('输入消息')).toBeInTheDocument()
    fireEvent.change(screen.getByLabelText('输入消息'), { target: { value: 'A 的任务' } })
    fireEvent.click(screen.getByRole('button', { name: '发送消息' }))
    expect(await screen.findByText('A 正在生成')).toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: /^会话 B/ }))
    expect(screen.queryByText('当前回复仍在生成')).not.toBeInTheDocument()
    expect(await screen.findByText('B 的历史回答')).toBeInTheDocument()

    fireEvent.change(screen.getByLabelText('输入消息'), { target: { value: 'B 的任务' } })
    fireEvent.click(screen.getByRole('button', { name: '发送消息' }))
    expect(await screen.findByText('B 的新回复')).toBeInTheDocument()
    expect(cancelCalls).toEqual([])

    fireEvent.click(screen.getByRole('button', { name: /^会话 A/ }))
    await waitFor(() => {
      const attach = mock.mock.calls.find(
        ([input, init]) =>
          urlOf(input).includes('/api/turns/tr_a/stream') && (init?.method ?? 'GET') === 'GET',
      )
      expect(attach).toBeTruthy()
    })
    expect(await screen.findByText('A 续播内容')).toBeInTheDocument()
    expect(screen.queryByText('当前回复仍在生成')).not.toBeInTheDocument()
    expect(cancelCalls).toEqual([])
  })

  it('allows switching the Agent and starting a new chat while a reply is streaming', async () => {
    const cancelCalls: string[] = []
    const mock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
      const url = urlOf(input)
      const method = init?.method ?? 'GET'
      if (url.includes('/api/agents')) return jsonResponse([AGENT, OTHER_AGENT])
      if (method === 'POST' && url.includes('/api/conversations/cv_a/turns')) {
        const stream = openStream(init?.signal)
        stream.push(
          ['turn.start', '{"turn_id":"tr_a","conversation_id":"cv_a","state":"working"}'],
          ['delta', '{"text":"A 正在生成"}'],
        )
        return stream.response
      }
      if (method === 'POST' && url.includes('/api/turns/') && url.endsWith('/cancel')) {
        cancelCalls.push(url)
        return jsonResponse({ canceled: true })
      }
      if (url.includes('/api/conversations/cv_a')) {
        return jsonResponse({ conversation: CONVERSATION_A, messages: [] })
      }
      if (url.includes('/api/conversations')) return jsonResponse([CONVERSATION_A])
      return jsonResponse(null)
    })
    vi.stubGlobal('fetch', mock)

    renderWithProviders(<ChatPage />, { route: '/?c=cv_a&agent=ag_1' })
    expect(await screen.findByLabelText('输入消息')).toBeInTheDocument()
    fireEvent.change(screen.getByLabelText('输入消息'), { target: { value: 'A 的任务' } })
    fireEvent.click(screen.getByRole('button', { name: '发送消息' }))
    expect(await screen.findByText('A 正在生成')).toBeInTheDocument()

    const select = screen.getByLabelText('选择 Agent')
    expect(select).not.toBeDisabled()
    const newChat = screen.getByRole('button', { name: '新对话' })
    expect(newChat).not.toBeDisabled()

    fireEvent.change(select, { target: { value: 'ag_2' } })
    expect(screen.queryByText('当前回复仍在生成')).not.toBeInTheDocument()
    await waitFor(() => expect(select).toHaveValue('ag_2'))
    expect(await screen.findByText(/当前将发送给 other-agent/)).toBeInTheDocument()

    // The old session's turn is still server-side; only the local subscription
    // was dropped, so no cancel request was sent.
    expect(cancelCalls).toEqual([])
  })

  it('allows starting a new chat while a reply is streaming', async () => {
    const cancelCalls: string[] = []
    const mock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
      const url = urlOf(input)
      const method = init?.method ?? 'GET'
      if (url.includes('/api/agents')) return jsonResponse([AGENT])
      if (method === 'POST' && url.includes('/api/conversations/cv_a/turns')) {
        const stream = openStream(init?.signal)
        stream.push(
          ['turn.start', '{"turn_id":"tr_a","conversation_id":"cv_a","state":"working"}'],
          ['delta', '{"text":"A 正在生成"}'],
        )
        return stream.response
      }
      if (method === 'POST' && url.includes('/api/turns/') && url.endsWith('/cancel')) {
        cancelCalls.push(url)
        return jsonResponse({ canceled: true })
      }
      if (url.includes('/api/conversations/cv_a')) {
        return jsonResponse({ conversation: CONVERSATION_A, messages: [] })
      }
      if (url.includes('/api/conversations')) return jsonResponse([CONVERSATION_A])
      return jsonResponse(null)
    })
    vi.stubGlobal('fetch', mock)

    renderWithProviders(<ChatPage />, { route: '/?c=cv_a&agent=ag_1' })
    expect(await screen.findByLabelText('输入消息')).toBeInTheDocument()
    fireEvent.change(screen.getByLabelText('输入消息'), { target: { value: 'A 的任务' } })
    fireEvent.click(screen.getByRole('button', { name: '发送消息' }))
    expect(await screen.findByText('A 正在生成')).toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: '新对话' }))
    expect(screen.queryByText('当前回复仍在生成')).not.toBeInTheDocument()
    expect(await screen.findByText('开始一段新对话')).toBeInTheDocument()
    expect(screen.getByLabelText('输入消息')).toBeEnabled()
    expect(cancelCalls).toEqual([])
  })

  it('allows deleting another session while the current reply is streaming', async () => {
    let deleted = false
    const mock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
      const url = urlOf(input)
      const method = init?.method ?? 'GET'
      if (url.includes('/api/agents')) return jsonResponse([AGENT])
      if (method === 'POST' && url.includes('/api/conversations/cv_a/turns')) {
        const stream = openStream(init?.signal)
        stream.push(
          ['turn.start', '{"turn_id":"tr_a","conversation_id":"cv_a","state":"working"}'],
          ['delta', '{"text":"A 正在生成"}'],
        )
        return stream.response
      }
      if (method === 'DELETE' && url.includes('/api/conversations/cv_b')) {
        deleted = true
        return jsonResponse({ deleted: true })
      }
      if (url.includes('/api/conversations/cv_a')) {
        return jsonResponse({ conversation: CONVERSATION_A, messages: [] })
      }
      if (url.includes('/api/conversations')) {
        return jsonResponse(deleted ? [CONVERSATION_A] : [CONVERSATION_A, CONVERSATION_B])
      }
      return jsonResponse(null)
    })
    vi.stubGlobal('fetch', mock)

    renderWithProviders(<ChatPage />, { route: '/?c=cv_a&agent=ag_1' })
    expect(await screen.findByLabelText('输入消息')).toBeInTheDocument()
    fireEvent.change(screen.getByLabelText('输入消息'), { target: { value: 'A 的任务' } })
    fireEvent.click(screen.getByRole('button', { name: '发送消息' }))
    expect(await screen.findByText('A 正在生成')).toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: '删除会话：会话 B' }))
    expect(screen.queryByText('请先停止当前回复')).not.toBeInTheDocument()
    expect(await screen.findByText('删除会话')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: '删除' }))
    await waitFor(() => expect(deleted).toBe(true))
  })

  it('rediscovers a running turn when the chat page remounts within the cache window', async () => {
    let activeTurn = false
    const mock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
      const url = urlOf(input)
      const method = init?.method ?? 'GET'
      if (url.includes('/api/agents')) return jsonResponse([AGENT])
      if (method === 'GET' && url.includes('/api/turns/tr_remount/stream')) {
        const stream = openStream(init?.signal)
        stream.push(
          ['turn.start', '{"turn_id":"tr_remount","conversation_id":"cv_a","state":"working"}'],
          ['delta', '{"text":"重挂载后的续播内容"}'],
        )
        return stream.response
      }
      if (url.includes('/api/conversations/cv_a')) {
        return jsonResponse({
          conversation: activeTurn
            ? {
                ...CONVERSATION_A,
                active_turn: {
                  turn_id: 'tr_remount',
                  state: 'running',
                  text: '后台任务',
                  created_at: 1_700_000_000_000,
                },
              }
            : CONVERSATION_A,
          messages: [],
        })
      }
      if (url.includes('/api/conversations')) return jsonResponse([CONVERSATION_A])
      return jsonResponse(null)
    })
    vi.stubGlobal('fetch', mock)
    const queryClient = createTestQueryClient()
    queryClient.setDefaultOptions({
      queries: { retry: false, gcTime: 60_000, staleTime: 60_000, refetchOnWindowFocus: false },
    })

    const first = renderWithProviders(<ChatPage />, {
      route: '/?c=cv_a&agent=ag_1',
      queryClient,
    })
    expect(await screen.findByLabelText('输入消息')).toBeInTheDocument()
    first.unmount()
    activeTurn = true

    renderWithProviders(<ChatPage />, { route: '/?c=cv_a&agent=ag_1', queryClient })
    await waitFor(() => {
      const attach = mock.mock.calls.find(
        ([input, init]) =>
          urlOf(input).includes('/api/turns/tr_remount/stream') &&
          (init?.method ?? 'GET') === 'GET',
      )
      expect(attach).toBeTruthy()
    })
    expect(await screen.findByText('重挂载后的续播内容')).toBeInTheDocument()
  })
})
