import { useCallback, useEffect, useReducer, useRef } from 'react'
import {
  ApiError,
  apiRequest,
  describeApiError,
  isAbortError,
  openEventStream,
  toApiError,
} from '../lib/api'
import type { InputDecisionPayload } from '../lib/schemas'
import { createSseParser, parseTurnEvent } from '../lib/sse'
import {
  initialTurnState,
  isTurnActive,
  turnStreamReducer,
  type TurnStreamState,
} from '../lib/turn-stream'

export interface CancelResult {
  ok: boolean
  message?: string
}

export type AttachOutcome = 'ended' | 'failed' | 'aborted' | 'busy'

export interface TurnStreamController {
  state: TurnStreamState
  isActive: boolean
  start: (conversationId: string, text: string) => void
  answer: (requestId: string, decision: InputDecisionPayload) => void
  attach: (turnId: string) => Promise<AttachOutcome>
  cancel: () => Promise<CancelResult>
  reset: () => void
}

/**
 * Drives one streaming A2A turn over `POST /api/conversations/{id}/turns`.
 *
 * The hook owns the AbortController, parses SSE frames incrementally, keeps the
 * partial assistant text and exposes cancel via `POST /api/turns/{id}/cancel`.
 */
export function useTurnStream(): TurnStreamController {
  const [state, dispatch] = useReducer(turnStreamReducer, initialTurnState)
  const stateRef = useRef(state)
  const abortRef = useRef<AbortController | null>(null)
  const runningRef = useRef(false)
  const cancelledRef = useRef(false)

  useEffect(() => {
    stateRef.current = state
  }, [state])

  useEffect(() => {
    return () => {
      cancelledRef.current = true
      abortRef.current?.abort()
    }
  }, [])

  const runStream = useCallback(
    async (
      path: string,
      body: unknown,
      method: 'GET' | 'POST' = 'POST',
    ): Promise<AttachOutcome> => {
      if (runningRef.current) return 'busy'
      runningRef.current = true
      cancelledRef.current = false
      const controller = new AbortController()
      abortRef.current = controller
      dispatch({ type: 'start' })
      let opened = false

      try {
        const response = await openEventStream(path, body, { signal: controller.signal, method })
        opened = true
        const reader = response.body?.getReader()
        if (!reader) {
          throw new ApiError({ code: -1, status: 0, message: '响应不包含可读取的事件流' })
        }

        const decoder = new TextDecoder()
        let terminal = false
        const parser = createSseParser({
          onEvent: (frame) => {
            const event = parseTurnEvent(frame)
            if (!event) return
            dispatch({ type: 'event', event })
            if (event.type === 'done' || event.type === 'error') terminal = true
          },
        })

        while (!terminal) {
          const { done, value } = await reader.read()
          if (done) break
          parser.feed(decoder.decode(value, { stream: true }))
        }

        if (!terminal) {
          parser.feed(decoder.decode())
          parser.end()
        }
        void reader.cancel().catch(() => undefined)
        dispatch({ type: 'end' })
        return 'ended'
      } catch (error) {
        if (isAbortError(error)) {
          // A user cancel already dispatched the canceled state; an unmount abort
          // must not overwrite anything.
          return 'aborted'
        }
        dispatch({
          type: 'network-error',
          message: describeApiError(error, '对话连接中断，请检查网络后重试'),
        })
        // A failure after the stream opened is a mid-turn disconnect that the UI
        // shows in place; only a failure to attach at all lets the caller fall
        // back to polling.
        return opened ? 'ended' : 'failed'
      } finally {
        runningRef.current = false
        abortRef.current = null
      }
    },
    [],
  )

  const start = useCallback(
    (conversationId: string, text: string) => {
      void runStream(`/api/conversations/${encodeURIComponent(conversationId)}/turns`, { text })
    },
    [runStream],
  )

  const answer = useCallback(
    (requestId: string, decision: InputDecisionPayload) => {
      void runStream(`/api/input-requests/${encodeURIComponent(requestId)}/answer`, decision)
    },
    [runStream],
  )

  const attach = useCallback(
    (turnId: string) =>
      runStream(`/api/turns/${encodeURIComponent(turnId)}/stream`, undefined, 'GET'),
    [runStream],
  )

  const cancel = useCallback(async (): Promise<CancelResult> => {
    const current = stateRef.current
    if (!isTurnActive(current.phase)) {
      return { ok: false, message: '当前没有进行中的回复' }
    }
    cancelledRef.current = true
    let failure: string | undefined

    if (current.turnId) {
      try {
        await apiRequest(`/api/turns/${encodeURIComponent(current.turnId)}/cancel`, {
          method: 'POST',
        })
      } catch (error) {
        const apiError = toApiError(error)
        if (!apiError.isNotFound) {
          failure = describeApiError(error, '取消请求失败，已断开本地连接')
        }
      }
    }

    abortRef.current?.abort()
    dispatch({ type: 'cancel' })
    return failure ? { ok: false, message: failure } : { ok: true }
  }, [])

  const reset = useCallback(() => {
    abortRef.current?.abort()
    dispatch({ type: 'reset' })
  }, [])

  return {
    state,
    isActive: isTurnActive(state.phase),
    start,
    answer,
    attach,
    cancel,
    reset,
  }
}
