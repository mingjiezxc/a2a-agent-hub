import { act, renderHook, waitFor } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { useTurnStream } from './use-turn-stream'

function sseFrames(...frames: Array<[event: string, data: string]>): string {
  return frames.map(([event, data]) => `event: ${event}\ndata: ${data}\n\n`).join('')
}

describe('useTurnStream reset', () => {
  it('releases the active stream immediately so a new stream can start', async () => {
    let calls = 0
    let rejectFirst!: (reason?: unknown) => void
    const first = new Promise<Response>((_resolve, reject) => {
      rejectFirst = reject
    })
    const fetchMock = vi.fn(() => {
      calls += 1
      if (calls === 1) return first
      return Promise.resolve(
        new Response(
          sseFrames(
            ['turn.start', '{"turn_id":"tr_b","conversation_id":"cv_b","state":"working"}'],
            ['done', '{"turn_id":"tr_b","conversation_id":"cv_b","state":"completed","text":"B","usage":null,"tools":[]}'],
          ),
          { headers: { 'content-type': 'text/event-stream' } },
        ),
      )
    })
    vi.stubGlobal('fetch', fetchMock)

    const { result } = renderHook(() => useTurnStream())
    act(() => result.current.start('cv_a', 'first'))
    expect(fetchMock).toHaveBeenCalledTimes(1)

    act(() => result.current.reset())
    act(() => result.current.start('cv_b', 'second'))
    expect(fetchMock).toHaveBeenCalledTimes(2)

    await waitFor(() => expect(result.current.state.phase).toBe('done'))
    expect(result.current.state.text).toBe('B')

    // A late failure from the abandoned first stream must not overwrite the
    // state of the stream that replaced it.
    await act(async () => {
      rejectFirst(new Error('late failure'))
      await Promise.resolve()
    })
    expect(result.current.state.phase).toBe('done')
    expect(result.current.state.text).toBe('B')
  })
})
