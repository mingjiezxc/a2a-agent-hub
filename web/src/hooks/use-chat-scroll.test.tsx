import { act, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import {
  BOTTOM_TOLERANCE_PX,
  isNearBottom,
  resolveActiveTurnIndex,
  useChatScroll,
} from './use-chat-scroll'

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

function GeometryHarness({
  resetKey = 'cv_1',
  turnCount = 3,
}: {
  resetKey?: string
  turnCount?: number
}) {
  const {
    scrollRef,
    contentRef,
    isAtBottom,
    activeTurnIndex,
    followNewest,
    scrollToNewest,
    jumpToTurn,
  } = useChatScroll({ resetKey, turnCount })
  return (
    <div>
      <div data-testid="viewport" ref={scrollRef} tabIndex={0}>
        <div ref={contentRef}>
          {Array.from({ length: turnCount }, (_, index) => (
            <div key={index} data-testid={`turn-${index}`} data-turn-index={index}>
              第 {index + 1} 轮
            </div>
          ))}
        </div>
      </div>
      <output data-testid="state">{`${isAtBottom ? 'bottom' : 'up'}:${activeTurnIndex}`}</output>
      <button type="button" onClick={followNewest}>
        follow
      </button>
      <button type="button" onClick={scrollToNewest}>
        newest
      </button>
      <button type="button" onClick={() => jumpToTurn(1)}>
        jump-1
      </button>
      <button type="button" onClick={() => jumpToTurn(2)}>
        jump-2
      </button>
    </div>
  )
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

function setup(initial: {
  scrollHeight?: number
  clientHeight?: number
  scrollTop?: number
  tops?: number[]
  resetKey?: string
  turnCount?: number
}) {
  const rendered = render(
    <GeometryHarness resetKey={initial.resetKey} turnCount={initial.turnCount} />,
  )
  const viewport = screen.getByTestId('viewport')
  const turnCount = initial.turnCount ?? 3
  const turns = Array.from({ length: turnCount }, (_, index) => screen.getByTestId(`turn-${index}`))
  const geometry = installGeometry(viewport, turns, {
    scrollHeight: initial.scrollHeight ?? 1200,
    clientHeight: initial.clientHeight ?? 400,
    scrollTop: initial.scrollTop ?? 0,
    tops: initial.tops ?? [0, 400, 800],
  })
  fireEvent.scroll(viewport)
  flushRaf()
  return { ...rendered, viewport, turns, geometry }
}

describe('isNearBottom', () => {
  it('treats the exact threshold as bottom', () => {
    expect(
      isNearBottom({
        scrollHeight: 1000,
        scrollTop: 600 - BOTTOM_TOLERANCE_PX,
        clientHeight: 400,
      }),
    ).toBe(true)
  })

  it('treats anything further than the threshold as not bottom', () => {
    expect(
      isNearBottom({
        scrollHeight: 1000,
        scrollTop: 600 - BOTTOM_TOLERANCE_PX - 1,
        clientHeight: 400,
      }),
    ).toBe(false)
  })
})

describe('resolveActiveTurnIndex', () => {
  it('prefers the last turn when at the bottom', () => {
    expect(resolveActiveTurnIndex([0, 400, 800], 0, 400, true)).toBe(2)
  })

  it('returns the last turn whose top crossed the reading anchor', () => {
    expect(resolveActiveTurnIndex([0, 400, 800], 450, 400, false)).toBe(1)
  })

  it('falls back to the first turn near the top and handles no turns', () => {
    expect(resolveActiveTurnIndex([100, 500], 0, 400, false)).toBe(0)
    expect(resolveActiveTurnIndex([], 0, 400, false)).toBe(-1)
  })
})

describe('useChatScroll', () => {
  it('follows new content while pinned and stops following once scrolled up', () => {
    const { viewport, geometry } = setup({
      scrollHeight: 1200,
      scrollTop: 800,
    })
    expect(screen.getByTestId('state')).toHaveTextContent('bottom:2')

    geometry.setScrollHeight(1400)
    fireEvent.click(screen.getByRole('button', { name: 'follow' }))
    expect(geometry.getScrollTop()).toBe(1000)
    expect(screen.getByTestId('state')).toHaveTextContent('bottom:2')

    viewport.scrollTop = 200
    fireEvent.scroll(viewport)
    flushRaf()
    expect(screen.getByTestId('state')).toHaveTextContent('up:0')

    geometry.setScrollHeight(1600)
    fireEvent.click(screen.getByRole('button', { name: 'follow' }))
    expect(geometry.getScrollTop()).toBe(200)
    expect(screen.getByTestId('state')).toHaveTextContent('up:0')
  })

  it('returns to the newest content and resumes following on request', () => {
    const { viewport, geometry } = setup({ scrollHeight: 1200, scrollTop: 200 })
    expect(screen.getByTestId('state')).toHaveTextContent('up:0')

    geometry.setScrollHeight(1600)
    fireEvent.click(screen.getByRole('button', { name: 'newest' }))
    expect(geometry.getScrollTop()).toBe(1200)
    expect(screen.getByTestId('state')).toHaveTextContent('bottom:2')

    geometry.setScrollHeight(1800)
    fireEvent.click(screen.getByRole('button', { name: 'follow' }))
    expect(geometry.getScrollTop()).toBe(1400)

    viewport.scrollTop = 1400
    fireEvent.scroll(viewport)
    flushRaf()
    expect(screen.getByTestId('state')).toHaveTextContent('bottom:2')
  })

  it('resumes following when the user manually returns within the bottom threshold', () => {
    const { viewport, geometry } = setup({
      scrollHeight: 1200,
      scrollTop: 200,
    })
    viewport.scrollTop = 1200 - 400 - 10
    fireEvent.scroll(viewport)
    flushRaf()
    expect(screen.getByTestId('state')).toHaveTextContent('bottom:2')

    geometry.setScrollHeight(1400)
    fireEvent.click(screen.getByRole('button', { name: 'follow' }))
    expect(geometry.getScrollTop()).toBe(1000)
  })

  it('does not snap back when the user scrolled up before the scroll event was handled', () => {
    const { viewport, geometry } = setup({
      scrollHeight: 1200,
      scrollTop: 800,
    })

    viewport.scrollTop = 100
    geometry.setScrollHeight(1400)
    fireEvent.click(screen.getByRole('button', { name: 'follow' }))

    expect(geometry.getScrollTop()).toBe(100)
    expect(screen.getByTestId('state')).toHaveTextContent('up:0')
  })

  it('does not snap back for a same-height update after an unhandled upward scroll', () => {
    const { viewport, geometry } = setup({
      scrollHeight: 1200,
      scrollTop: 800,
    })

    viewport.scrollTop = 100
    fireEvent.click(screen.getByRole('button', { name: 'follow' }))

    expect(geometry.getScrollTop()).toBe(100)
    expect(screen.getByTestId('state')).toHaveTextContent('up:0')
  })

  it('jumps to a turn without being pulled back by later content', () => {
    const { geometry } = setup({
      scrollHeight: 2000,
      scrollTop: 0,
      tops: [0, 400, 800],
    })
    fireEvent.click(screen.getByRole('button', { name: 'jump-1' }))
    expect(geometry.getScrollTop()).toBe(388)
    expect(screen.getByTestId('state')).toHaveTextContent('up:1')

    geometry.setScrollHeight(2200)
    fireEvent.click(screen.getByRole('button', { name: 'follow' }))
    expect(geometry.getScrollTop()).toBe(388)
  })

  it('re-enables following when a turn jump lands at the bottom', () => {
    setup({
      scrollHeight: 1200,
      scrollTop: 0,
      tops: [0, 400, 800],
    })
    fireEvent.click(screen.getByRole('button', { name: 'jump-2' }))
    // The last turn cannot be aligned to the top because there is not enough
    // content below it; the clamp leaves it 12px from the bottom.
    expect(screen.getByTestId('state')).toHaveTextContent('bottom:2')
  })

  it('resets to the bottom when the conversation changes', () => {
    const { viewport, geometry, rerender } = setup({
      resetKey: 'cv_1',
      scrollHeight: 1200,
      scrollTop: 200,
    })
    expect(screen.getByTestId('state')).toHaveTextContent('up:0')

    rerender(<GeometryHarness resetKey="cv_2" />)
    expect(geometry.getScrollTop()).toBe(800)
    flushRaf()
    expect(screen.getByTestId('state')).toHaveTextContent('bottom:2')
    expect(viewport.tabIndex).toBe(0)
  })

  it('scrolls to the bottom when observed content grows while pinned', () => {
    const callbacks: Array<() => void> = []
    class MockResizeObserver {
      observe = vi.fn()
      disconnect = vi.fn()
      constructor(callback: ResizeObserverCallback) {
        callbacks.push(() => callback([], this as unknown as ResizeObserver))
      }
    }
    vi.stubGlobal('ResizeObserver', MockResizeObserver)

    const { geometry } = setup({ scrollHeight: 1200, scrollTop: 800 })
    expect(callbacks.length).toBeGreaterThan(0)

    geometry.setScrollHeight(1400)
    act(() => {
      for (const callback of callbacks) callback()
    })
    flushRaf()
    expect(geometry.getScrollTop()).toBe(1000)
  })
})
