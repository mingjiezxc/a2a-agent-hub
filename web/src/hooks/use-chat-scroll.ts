import { useCallback, useEffect, useLayoutEffect, useRef, useState } from 'react'

export const BOTTOM_TOLERANCE_PX = 32
const TURN_JUMP_OFFSET_PX = 12
const TOP_ANCHOR_PX = 24

export interface ChatScrollOptions {
  resetKey: string
  turnCount: number
}

export interface ChatScrollController {
  scrollRef: (node: HTMLDivElement | null) => void
  contentRef: (node: HTMLDivElement | null) => void
  isAtBottom: boolean
  activeTurnIndex: number
  followNewest: () => void
  scrollToNewest: () => void
  jumpToTurn: (index: number) => void
  focusTranscript: () => void
}

interface ScrollMetrics {
  scrollHeight: number
  scrollTop: number
  clientHeight: number
}

/** True when the viewport is within the bottom tolerance. */
export function isNearBottom({ scrollHeight, scrollTop, clientHeight }: ScrollMetrics): boolean {
  return scrollHeight - scrollTop - clientHeight <= BOTTOM_TOLERANCE_PX
}

/**
 * Resolves which turn owns the reading position. Tops are offsets inside the
 * scroll content; the last turn whose top crossed the reading anchor wins.
 */
export function resolveActiveTurnIndex(
  turnTops: number[],
  scrollTop: number,
  viewportHeight: number,
  atBottom: boolean,
): number {
  const count = turnTops.length
  if (count === 0) return -1
  if (atBottom) return count - 1
  const anchor = scrollTop + Math.min(TOP_ANCHOR_PX, viewportHeight * 0.25)
  let active = 0
  for (let index = 0; index < count; index += 1) {
    const top = turnTops[index]
    if (top <= anchor) active = index
    else break
  }
  return active
}

function readTurnTops(viewport: HTMLDivElement, count: number): number[] {
  const tops = new Array<number>(count).fill(Number.POSITIVE_INFINITY)
  const viewportRect = viewport.getBoundingClientRect()
  const nodes = viewport.querySelectorAll<HTMLElement>('[data-turn-index]')
  for (const node of nodes) {
    const index = Number(node.dataset.turnIndex)
    if (!Number.isInteger(index) || index < 0 || index >= count) continue
    tops[index] = node.getBoundingClientRect().top - viewportRect.top + viewport.scrollTop
  }
  return tops
}

/**
 * Keeps a chat transcript pinned to its newest content only while the user is
 * already at the bottom, and tracks the visible turn for jump navigation.
 */
export function useChatScroll({ resetKey, turnCount }: ChatScrollOptions): ChatScrollController {
  const scrollNodeRef = useRef<HTMLDivElement | null>(null)
  const contentNodeRef = useRef<HTMLDivElement | null>(null)
  const pinnedRef = useRef(true)
  const turnCountRef = useRef(turnCount)
  const lastMaxScrollRef = useRef(0)
  const rafRef = useRef<number | null>(null)
  const resizeObserverRef = useRef<ResizeObserver | null>(null)

  const [isAtBottom, setIsAtBottom] = useState(true)
  const [activeTurnIndex, setActiveTurnIndex] = useState(turnCount > 0 ? turnCount - 1 : -1)

  const updateScrollState = useCallback(() => {
    const viewport = scrollNodeRef.current
    if (!viewport) return

    lastMaxScrollRef.current = Math.max(0, viewport.scrollHeight - viewport.clientHeight)
    const nearBottom = isNearBottom(viewport)
    pinnedRef.current = nearBottom
    setIsAtBottom((previous) => (previous === nearBottom ? previous : nearBottom))

    const count = turnCountRef.current
    if (count <= 0) {
      setActiveTurnIndex((previous) => (previous === -1 ? previous : -1))
      return
    }

    const next = nearBottom
      ? count - 1
      : resolveActiveTurnIndex(
          readTurnTops(viewport, count),
          viewport.scrollTop,
          viewport.clientHeight,
          false,
        )
    setActiveTurnIndex((previous) => (previous === next ? previous : next))
  }, [])

  const followNewest = useCallback(() => {
    const viewport = scrollNodeRef.current
    if (!viewport || !pinnedRef.current) return

    const currentMax = Math.max(0, viewport.scrollHeight - viewport.clientHeight)
    const previousMax = lastMaxScrollRef.current
    // Content can render before the browser dispatches the scroll event from a
    // user's upward wheel/touch gesture. Compare against the last known bottom
    // before deciding to snap back.
    const baseline = Math.min(previousMax, currentMax)
    if (viewport.scrollTop < baseline - BOTTOM_TOLERANCE_PX) {
      updateScrollState()
      return
    }

    viewport.scrollTop = viewport.scrollHeight
    lastMaxScrollRef.current = currentMax
    setIsAtBottom(true)
    setActiveTurnIndex(turnCountRef.current > 0 ? turnCountRef.current - 1 : -1)
  }, [updateScrollState])

  const scheduleUpdate = useCallback(() => {
    if (rafRef.current !== null) return
    if (typeof requestAnimationFrame === 'undefined') {
      updateScrollState()
      return
    }
    rafRef.current = requestAnimationFrame(() => {
      rafRef.current = null
      updateScrollState()
    })
  }, [updateScrollState])

  const syncResizeObserver = useCallback(() => {
    const nodes = [scrollNodeRef.current, contentNodeRef.current].filter(
      (node): node is HTMLDivElement => Boolean(node),
    )
    if (typeof ResizeObserver === 'undefined' || nodes.length === 0) {
      resizeObserverRef.current?.disconnect()
      resizeObserverRef.current = null
      return
    }
    if (!resizeObserverRef.current) {
      resizeObserverRef.current = new ResizeObserver(() => {
        followNewest()
        scheduleUpdate()
      })
    }
    const observer = resizeObserverRef.current
    observer.disconnect()
    for (const node of nodes) observer.observe(node)
  }, [followNewest, scheduleUpdate])

  const scrollRef = useCallback(
    (node: HTMLDivElement | null) => {
      const previous = scrollNodeRef.current
      if (previous) previous.removeEventListener('scroll', scheduleUpdate)
      scrollNodeRef.current = node

      if (!node) {
        if (rafRef.current !== null) {
          cancelAnimationFrame(rafRef.current)
          rafRef.current = null
        }
        syncResizeObserver()
        return
      }

      node.addEventListener('scroll', scheduleUpdate, { passive: true })
      if (pinnedRef.current) {
        node.scrollTop = node.scrollHeight
      }
      lastMaxScrollRef.current = Math.max(0, node.scrollHeight - node.clientHeight)
      scheduleUpdate()
      syncResizeObserver()
    },
    [scheduleUpdate, syncResizeObserver],
  )

  const contentRef = useCallback(
    (node: HTMLDivElement | null) => {
      contentNodeRef.current = node
      syncResizeObserver()
    },
    [syncResizeObserver],
  )

  const scrollToNewest = useCallback(() => {
    pinnedRef.current = true
    const viewport = scrollNodeRef.current
    if (viewport) {
      viewport.scrollTop = viewport.scrollHeight
      lastMaxScrollRef.current = Math.max(0, viewport.scrollHeight - viewport.clientHeight)
    }
    setIsAtBottom(true)
    setActiveTurnIndex(turnCountRef.current > 0 ? turnCountRef.current - 1 : -1)
  }, [])

  const jumpToTurn = useCallback(
    (index: number) => {
      const viewport = scrollNodeRef.current
      if (!viewport) return
      const target = viewport.querySelector<HTMLElement>(`[data-turn-index="${index}"]`)
      if (!target) return

      pinnedRef.current = false
      const viewportRect = viewport.getBoundingClientRect()
      const targetTop =
        target.getBoundingClientRect().top -
        viewportRect.top +
        viewport.scrollTop -
        TURN_JUMP_OFFSET_PX
      viewport.scrollTop = Math.max(0, targetTop)
      updateScrollState()
    },
    [updateScrollState],
  )

  const focusTranscript = useCallback(() => {
    scrollNodeRef.current?.focus({ preventScroll: true })
  }, [])

  useLayoutEffect(() => {
    turnCountRef.current = turnCount
  }, [turnCount])

  useLayoutEffect(() => {
    pinnedRef.current = true
    const viewport = scrollNodeRef.current
    if (viewport) {
      viewport.scrollTop = viewport.scrollHeight
      lastMaxScrollRef.current = Math.max(0, viewport.scrollHeight - viewport.clientHeight)
    }
    scheduleUpdate()
  }, [resetKey, scheduleUpdate])

  useLayoutEffect(() => {
    if (pinnedRef.current) {
      const viewport = scrollNodeRef.current
      if (viewport) {
        viewport.scrollTop = viewport.scrollHeight
        lastMaxScrollRef.current = Math.max(0, viewport.scrollHeight - viewport.clientHeight)
      }
    }
    scheduleUpdate()
  }, [turnCount, scheduleUpdate])

  useEffect(() => {
    return () => {
      if (rafRef.current !== null) cancelAnimationFrame(rafRef.current)
      resizeObserverRef.current?.disconnect()
      resizeObserverRef.current = null
      const node = scrollNodeRef.current
      if (node) node.removeEventListener('scroll', scheduleUpdate)
      scrollNodeRef.current = null
      contentNodeRef.current = null
    }
  }, [scheduleUpdate])

  return {
    scrollRef,
    contentRef,
    isAtBottom,
    activeTurnIndex,
    followNewest,
    scrollToNewest,
    jumpToTurn,
    focusTranscript,
  }
}
