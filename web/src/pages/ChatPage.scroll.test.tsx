import { act, fireEvent, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import ChatPage from './ChatPage'
import { agentSchema, conversationSchema } from '../lib/schemas'
import { jsonResponse, renderWithProviders, urlOf } from '../test/harness'

const AGENT = agentSchema.parse({ id: 'ag_1', name: 'sre-dev-agent', status: 'online' })
const CONVERSATION = conversationSchema.parse({
  id: 'cv_1',
  agent_id: 'ag_1',
  agent_name: 'sre-dev-agent',
  title: '滚动测试',
})

let rafQueue: Array<{ id: number; callback: FrameRequestCallback }> = []
let rafId = 0

beforeEach(() => {
  rafQueue = []
  rafId = 0
  vi.stubGlobal('requestAnimationFrame', (callback: FrameRequestCallback) => {
    const id = ++rafId
    rafQueue.push({ id, callback })
    return id
  })
  vi.stubGlobal('cancelAnimationFrame', (id: number) => {
    rafQueue = rafQueue.filter((item) => item.id !== id)
  })
})

afterEach(() => {
  vi.unstubAllGlobals()
  rafQueue = []
})

function flushRaf() {
  const queue = rafQueue
  rafQueue = []
  act(() => {
    for (const item of queue) item.callback(0)
  })
}

function installGeometry(
  viewport: HTMLElement,
  turnNodes: HTMLElement[],
  {
    scrollHeight,
    clientHeight,
    scrollTop,
    tops,
  }: {
    scrollHeight: number
    clientHeight: number
    scrollTop: number
    tops: number[]
  },
) {
  let top = scrollTop
  let height = scrollHeight

  Object.defineProperty(viewport, 'scrollHeight', {
    configurable: true,
    get: () => height,
  })
  Object.defineProperty(viewport, 'clientHeight', {
    configurable: true,
    get: () => clientHeight,
  })
  Object.defineProperty(viewport, 'scrollTop', {
    configurable: true,
    get: () => top,
    set: (value: number) => {
      top = Math.max(0, Math.min(value, Math.max(0, height - clientHeight)))
    },
  })
  Object.defineProperty(viewport, 'getBoundingClientRect', {
    configurable: true,
    value: () => ({ top: 0 }) as DOMRect,
  })
  turnNodes.forEach((node, index) => {
    Object.defineProperty(node, 'getBoundingClientRect', {
      configurable: true,
      value: () => ({ top: (tops[index] ?? 0) - top }) as DOMRect,
    })
  })

  return {
    setScrollHeight: (value: number) => {
      height = value
    },
    getScrollTop: () => top,
  }
}

type Message = { id: string; role: string; content: string }

function stubChatFetch(messages: Message[], onTurnStream?: () => Response) {
  const mock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
    const url = urlOf(input)
    const method = init?.method ?? 'GET'
    if (url.includes('/api/agents')) return jsonResponse([AGENT])
    if (method === 'POST' && url.includes('/api/conversations/cv_1/turns')) {
      if (onTurnStream) return onTurnStream()
      return jsonResponse(null)
    }
    if (url.includes('/api/conversations/cv_1')) {
      return jsonResponse({ conversation: CONVERSATION, messages })
    }
    if (url.includes('/api/conversations')) return jsonResponse([CONVERSATION])
    return jsonResponse(null)
  })
  vi.stubGlobal('fetch', mock)
  return mock
}

function turnNodes(log: HTMLElement): HTMLElement[] {
  return Array.from(log.querySelectorAll<HTMLElement>('[data-turn-index]'))
}

function sseFrames(...frames: Array<[event: string, data: string]>): string {
  return frames.map(([event, data]) => `event: ${event}\ndata: ${data}\n\n`).join('')
}

describe('ChatPage transcript scrolling', () => {
  it('follows streaming text only while at the bottom and shows the return button when scrolled up', async () => {
    const encoder = new TextEncoder()
    let streamController: ReadableStreamDefaultController<Uint8Array> | null = null
    const stream = new ReadableStream<Uint8Array>({
      start(controller) {
        streamController = controller
      },
    })
    const streamResponse = new Response(stream, {
      headers: { 'content-type': 'text/event-stream' },
    })

    stubChatFetch(
      [
        { id: 'm1', role: 'user', content: '历史问题' },
        { id: 'm2', role: 'assistant', content: '历史回答' },
      ],
      () => streamResponse,
    )

    renderWithProviders(<ChatPage />, { route: '/?c=cv_1&agent=ag_1' })
    expect(await screen.findByText('历史回答')).toBeInTheDocument()

    const log = screen.getByRole('log')
    expect(log).toHaveAttribute('tabindex', '0')
    const geo = installGeometry(log, turnNodes(log), {
      scrollHeight: 1000,
      clientHeight: 400,
      scrollTop: 600,
      tops: [0, 500],
    })
    fireEvent.scroll(log)
    flushRaf()
    expect(screen.queryByRole('button', { name: '回到最下面' })).not.toBeInTheDocument()

    log.scrollTop = 100
    fireEvent.scroll(log)
    flushRaf()
    expect(await screen.findByRole('button', { name: '回到最下面' })).toBeInTheDocument()

    fireEvent.change(screen.getByLabelText('输入消息'), { target: { value: '新问题' } })
    fireEvent.click(screen.getByRole('button', { name: '发送消息' }))

    await waitFor(() => expect(streamController).not.toBeNull())
    await waitFor(() => expect(geo.getScrollTop()).toBe(600))
    await waitFor(() =>
      expect(screen.queryByRole('button', { name: '回到最下面' })).not.toBeInTheDocument(),
    )
    expect(await screen.findByRole('button', { name: '第 2 轮：新问题' })).toBeInTheDocument()

    geo.setScrollHeight(1200)
    await act(async () => {
      streamController!.enqueue(
        encoder.encode(
          sseFrames(
            ['turn.start', '{"turn_id":"tr_1","conversation_id":"cv_1"}'],
            ['delta', '{"text":"第一段"}'],
          ),
        ),
      )
      await Promise.resolve()
    })
    expect(await screen.findByText('第一段')).toBeInTheDocument()
    await waitFor(() => expect(geo.getScrollTop()).toBe(800))
    expect(screen.queryByRole('button', { name: '回到最下面' })).not.toBeInTheDocument()

    log.scrollTop = 200
    fireEvent.scroll(log)
    flushRaf()
    expect(await screen.findByRole('button', { name: '回到最下面' })).toBeInTheDocument()

    geo.setScrollHeight(1400)
    await act(async () => {
      streamController!.enqueue(encoder.encode(sseFrames(['delta', '{"text":"第二段"}'])))
      await Promise.resolve()
    })
    expect(await screen.findByText(/第二段/)).toBeInTheDocument()
    expect(geo.getScrollTop()).toBe(200)
    expect(screen.getByRole('button', { name: '回到最下面' })).toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: '回到最下面' }))
    await waitFor(() => expect(geo.getScrollTop()).toBe(1000))
    await waitFor(() =>
      expect(screen.queryByRole('button', { name: '回到最下面' })).not.toBeInTheDocument(),
    )
    expect(log).toHaveFocus()

    geo.setScrollHeight(1600)
    await act(async () => {
      streamController!.enqueue(encoder.encode(sseFrames(['delta', '{"text":"第三段"}'])))
      await Promise.resolve()
    })
    expect(await screen.findByText(/第三段/)).toBeInTheDocument()
    await waitFor(() => expect(geo.getScrollTop()).toBe(1200))

    await act(async () => {
      streamController!.close()
      await Promise.resolve()
    })
  })

  it('renders numbered turn navigation for multiple turns and jumps between them', async () => {
    stubChatFetch([
      { id: 'm1', role: 'user', content: '第一问' },
      { id: 'm2', role: 'assistant', content: '第一答' },
      { id: 'm3', role: 'user', content: '第二问' },
      { id: 'm4', role: 'assistant', content: '第二答' },
      { id: 'm5', role: 'user', content: '第三问' },
      { id: 'm6', role: 'assistant', content: '第三答' },
    ])

    renderWithProviders(<ChatPage />, { route: '/?c=cv_1&agent=ag_1' })
    expect(await screen.findByText('第三答')).toBeInTheDocument()

    const log = screen.getByRole('log')
    const geo = installGeometry(log, turnNodes(log), {
      scrollHeight: 1200,
      clientHeight: 400,
      scrollTop: 800,
      tops: [0, 400, 800],
    })
    fireEvent.scroll(log)
    flushRaf()

    expect(screen.getByRole('navigation', { name: '对话轮次' })).toBeInTheDocument()
    const first = screen.getByRole('button', { name: '第 1 轮：第一问' })
    const second = screen.getByRole('button', { name: '第 2 轮：第二问' })
    const third = screen.getByRole('button', { name: '第 3 轮：第三问' })
    expect(third).toHaveAttribute('aria-current', 'true')

    fireEvent.click(first)
    expect(geo.getScrollTop()).toBe(0)
    expect(first).toHaveAttribute('aria-current', 'true')
    expect(await screen.findByRole('button', { name: '回到最下面' })).toBeInTheDocument()

    fireEvent.click(second)
    expect(geo.getScrollTop()).toBe(388)
    expect(second).toHaveAttribute('aria-current', 'true')

    fireEvent.click(screen.getByRole('button', { name: '回到最下面' }))
    await waitFor(() => expect(geo.getScrollTop()).toBe(800))
    expect(third).toHaveAttribute('aria-current', 'true')
    expect(log).toHaveFocus()
    expect(screen.queryByRole('button', { name: '回到最下面' })).not.toBeInTheDocument()
  })
})
