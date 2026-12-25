import { describe, expect, it } from 'vitest'
import { createSseParser, parseTurnEvent, type SseFrame } from './sse'
import { initialTurnState, turnStreamReducer } from './turn-stream'

function collect(chunks: string[]): { frames: SseFrame[]; comments: string[] } {
  const frames: SseFrame[] = []
  const comments: string[] = []
  const parser = createSseParser({
    onEvent: (frame) => frames.push(frame),
    onComment: (comment) => comments.push(comment),
  })
  for (const chunk of chunks) parser.feed(chunk)
  parser.end()
  return { frames, comments }
}

describe('createSseParser', () => {
  it('parses frames split across chunks, CRLF and multi-line data', () => {
    const { frames } = collect([
      'event: delta\ndata: {"text":"你',
      '好"}\n\n',
      'event: usage\r\ndata: {"input_tokens":1,\r\ndata: "total_tokens":3}\r\n\r\n',
      'data: tail\n\n',
    ])
    expect(frames).toEqual([
      { event: 'delta', data: '{"text":"你好"}', id: '' },
      {
        event: 'usage',
        data: '{"input_tokens":1,\n"total_tokens":3}',
        id: '',
      },
      { event: 'message', data: 'tail', id: '' },
    ])
  })

  it('ignores heartbeat comments and exposes them to the caller', () => {
    const { frames, comments } = collect([': ping\n\n', 'event: delta\ndata: {"text":"a"}\n\n', ': ping\n'])
    expect(comments).toEqual(['ping', 'ping'])
    expect(frames).toHaveLength(1)
  })

  it('flushes a trailing event that has no blank line before EOF', () => {
    const { frames } = collect(['event: done\ndata: {"state":"completed"}'])
    expect(frames).toHaveLength(1)
    expect(frames[0].event).toBe('done')
  })
})

describe('parseTurnEvent', () => {
  it('maps turn.start and status frames', () => {
    const start = parseTurnEvent({
      event: 'turn.start',
      data: JSON.stringify({
        turn_id: 'trn_1',
        conversation_id: 'cv_1',
        message_id: 'msg_1',
        trace_id: 'abc123',
      }),
      id: '',
    })
    expect(start).toMatchObject({
      type: 'turn.start',
      turnId: 'trn_1',
      conversationId: 'cv_1',
      messageId: 'msg_1',
      traceId: 'abc123',
    })

    const status = parseTurnEvent({
      event: 'status',
      data: JSON.stringify({ state: 'working', detail: '调用工具中' }),
      id: '',
    })
    expect(status).toEqual({ type: 'status', state: 'working', detail: '调用工具中' })
  })

  it('maps delta text from objects and plain data', () => {
    expect(
      parseTurnEvent({ event: 'delta', data: '{"text":"你好"}', id: '' }),
    ).toEqual({ type: 'delta', text: '你好' })
    expect(parseTurnEvent({ event: 'delta', data: '纯文本', id: '' })).toEqual({
      type: 'delta',
      text: '纯文本',
    })
  })

  it('maps thought frames and keeps tool ids', () => {
    expect(
      parseTurnEvent({ event: 'thought', data: '{"text":"先查服务"}', id: '' }),
    ).toEqual({ type: 'thought', text: '先查服务' })
    expect(
      parseTurnEvent({
        event: 'tool',
        data: '{"id":"call-9","name":"exec","status":"running","source":"agent"}',
        id: '',
      }),
    ).toEqual({
      type: 'tool',
      id: 'call-9',
      name: 'exec',
      status: 'running',
      source: 'agent',
      duration_ms: null,
    })
  })

  it('maps artifact, tool and usage frames', () => {
    expect(
      parseTurnEvent({
        event: 'artifact',
        data: '{"name":"report.md","mime":"text/markdown","text":"# hi"}',
        id: '',
      }),
    ).toMatchObject({ type: 'artifact', name: 'report.md', mime: 'text/markdown' })

    expect(
      parseTurnEvent({
        event: 'tool',
        data: '{"name":"web_search","status":"ok","source":"mcp","duration_ms":120}',
        id: '',
      }),
    ).toEqual({
      type: 'tool',
      id: '',
      name: 'web_search',
      status: 'ok',
      source: 'mcp',
      duration_ms: 120,
    })

    expect(
      parseTurnEvent({
        event: 'usage',
        data: '{"input_tokens":10,"output_tokens":5,"total_tokens":15,"source":"reported"}',
        id: '',
      }),
    ).toEqual({
      type: 'usage',
      input_tokens: 10,
      output_tokens: 5,
      total_tokens: 15,
      source: 'reported',
    })
  })

  it('maps done with usage, tools and final text', () => {
    const event = parseTurnEvent({
      event: 'done',
      data: JSON.stringify({
        turn_id: 'trn_1',
        conversation_id: 'cv_1',
        message_id: 'msg_2',
        state: 'completed',
        text: '最终答案',
        trace_id: 'trace-done',
        usage: { input_tokens: 4, output_tokens: 6, total_tokens: 10, source: 'reported' },
        tools: [{ name: 'search', status: 'ok', source: 'agent', duration_ms: 30 }],
      }),
      id: '',
    })
    expect(event).toMatchObject({
      type: 'done',
      turnId: 'trn_1',
      messageId: 'msg_2',
      state: 'completed',
      text: '最终答案',
      traceId: 'trace-done',
      usage: { total_tokens: 10 },
    })
    if (event?.type === 'done') {
      expect(event.tools).toHaveLength(1)
      expect(event.tools[0].name).toBe('search')
    }
  })

  it('maps error frames and ignores unknown events', () => {
    expect(
      parseTurnEvent({
        event: 'error',
        data: '{"code":1006,"message":"上游超时","trace_id":"t1"}',
        id: '',
      }),
    ).toEqual({ type: 'error', code: 1006, message: '上游超时', traceId: 't1' })
    expect(parseTurnEvent({ event: 'unknown.event', data: '{}', id: '' })).toBeNull()
  })

  it('parses a structured pending input on done', () => {
    const event = parseTurnEvent({
      event: 'done',
      data: JSON.stringify({
        state: 'input_required',
        pending_input: {
          id: 'ir_1',
          turn_id: 'tr_1',
          kind: 'tool_approval',
          hint: '需要确认',
          tools: [{ id: 'tool-1', name: 'kubectl_apply', args: { namespace: 'mystore' } }],
        },
      }),
      id: '',
    })
    expect(event).toMatchObject({
      type: 'done',
      state: 'input_required',
      pendingInput: {
        id: 'ir_1',
        kind: 'tool_approval',
        tools: [{ id: 'tool-1', name: 'kubectl_apply' }],
      },
    })
  })
})

describe('turnStreamReducer', () => {
  it('accumulates text, tool calls, usage and finishes', () => {
    let state = turnStreamReducer(initialTurnState, { type: 'start', at: 100 })
    state = turnStreamReducer(state, {
      type: 'event',
      event: {
        type: 'turn.start',
        turnId: 'trn_1',
        messageId: '',
        conversationId: 'cv_1',
        traceId: 'trace-1',
        taskId: '',
        contextId: '',
        state: 'submitted',
      },
    })
    state = turnStreamReducer(state, {
      type: 'event',
      event: { type: 'delta', text: '你好，' },
    })
    state = turnStreamReducer(state, {
      type: 'event',
      event: {
        type: 'tool',
        id: 'call-1',
        name: 'search',
        status: 'running',
        source: 'mcp',
        duration_ms: null,
      },
    })
    state = turnStreamReducer(state, {
      type: 'event',
      event: {
        type: 'tool',
        id: 'call-1',
        name: 'search',
        status: 'ok',
        source: 'mcp',
        duration_ms: 120,
      },
    })
    state = turnStreamReducer(state, {
      type: 'event',
      event: {
        type: 'usage',
        input_tokens: 3,
        output_tokens: 4,
        total_tokens: 7,
        source: 'reported',
      },
    })
    state = turnStreamReducer(state, {
      type: 'event',
      event: {
        type: 'done',
        turnId: 'trn_1',
        messageId: 'msg_2',
        traceId: 'trace-1',
        taskId: '',
        contextId: '',
        state: 'completed',
        text: '你好，世界',
        thoughts: '',
        usage: null,
        tools: [],
        pendingInput: null,
      },
    })

    expect(state.phase).toBe('done')
    expect(state.text).toBe('你好，世界')
    expect(state.turnId).toBe('trn_1')
    expect(state.traceId).toBe('trace-1')
    expect(state.usage?.total_tokens).toBe(7)
    expect(state.tools).toHaveLength(1)
    expect(state.tools[0]).toMatchObject({ name: 'search', status: 'ok', duration_ms: 120 })
  })

  it('accumulates thoughts and tracks the queued phase', () => {
    let state = turnStreamReducer(initialTurnState, { type: 'start', at: 100 })
    state = turnStreamReducer(state, {
      type: 'event',
      event: {
        type: 'turn.start',
        turnId: 'trn_q',
        messageId: 'msg_1',
        conversationId: 'cv_1',
        traceId: 'trace-q',
        taskId: '',
        contextId: '',
        state: 'queued',
      },
    })
    expect(state.phase).toBe('queued')
    state = turnStreamReducer(state, {
      type: 'event',
      event: { type: 'status', state: 'queued', detail: '排队中，前面有 1 条' },
    })
    state = turnStreamReducer(state, {
      type: 'event',
      event: { type: 'thought', text: '先' },
    })
    state = turnStreamReducer(state, {
      type: 'event',
      event: { type: 'thought', text: '想一想' },
    })
    expect(state.thoughts).toBe('先想一想')
    state = turnStreamReducer(state, {
      type: 'event',
      event: { type: 'status', state: 'working', detail: '' },
    })
    expect(state.phase).toBe('streaming')
    expect(state.statusDetail).toBe('')
    state = turnStreamReducer(state, {
      type: 'event',
      event: {
        type: 'done',
        turnId: 'trn_q',
        messageId: 'msg_2',
        traceId: 'trace-q',
        taskId: '',
        contextId: '',
        state: 'completed',
        text: '答案',
        thoughts: '先想一想',
        usage: null,
        tools: [],
        pendingInput: null,
      },
    })
    expect(state.thoughts).toBe('先想一想')
  })

  it('merges a running tool call with its completed event by id', () => {
    let state = turnStreamReducer(initialTurnState, { type: 'start' })
    state = turnStreamReducer(state, {
      type: 'event',
      event: {
        type: 'tool',
        id: 'call-1',
        name: 'exec',
        status: 'running',
        source: 'agent',
        duration_ms: null,
      },
    })
    state = turnStreamReducer(state, {
      type: 'event',
      event: {
        type: 'tool',
        id: 'call-1',
        name: 'exec',
        status: 'ok',
        source: 'agent',
        duration_ms: 25,
      },
    })
    expect(state.tools).toEqual([
      { id: 'call-1', name: 'exec', status: 'ok', source: 'agent', duration_ms: 25 },
    ])
  })

  it('keeps distinct tool invocations with different ids as separate rows', () => {
    let state = turnStreamReducer(initialTurnState, { type: 'start' })
    for (const [id, status] of [
      ['call-1', 'ok'],
      ['call-2', 'running'],
    ] as const) {
      state = turnStreamReducer(state, {
        type: 'event',
        event: {
          type: 'tool',
          id,
          name: 'kubectl_get',
          status,
          source: 'agent',
          duration_ms: status === 'ok' ? 15 : null,
        },
      })
    }
    expect(state.tools).toHaveLength(2)
    expect(state.tools.map((tool) => tool.id)).toEqual(['call-1', 'call-2'])
  })

  it('keeps two legacy id-less sequential calls as separate rows', () => {
    let state = turnStreamReducer(initialTurnState, { type: 'start' })
    const event = (status: string, duration_ms: number | null) => ({
      type: 'event' as const,
      event: { type: 'tool' as const, id: '', name: 'kubectl_get', status, source: 'agent', duration_ms },
    })
    for (const input of [
      event('running', null),
      event('ok', 10),
      event('running', null),
      event('ok', 20),
    ]) {
      state = turnStreamReducer(state, input)
    }
    expect(state.tools).toHaveLength(2)
    expect(state.tools.map((tool) => [tool.status, tool.duration_ms])).toEqual([
      ['ok', 10],
      ['ok', 20],
    ])
  })

  it('preserves tool args/result/error across SSE parse and running-to-done merge', () => {
    const running = parseTurnEvent({
      event: 'tool',
      data: JSON.stringify({ id: 'call-9', name: 'run_shell', status: 'running', source: 'agent', args: { cmd: 'echo hi' } }),
      id: '',
    })
    const done = parseTurnEvent({
      event: 'tool',
      data: JSON.stringify({ id: 'call-9', name: 'run_shell', status: 'ok', source: 'agent', result: { stdout: 'hi\n' } }),
      id: '',
    })
    expect(running?.type).toBe('tool')
    expect(done?.type).toBe('tool')
    let state = turnStreamReducer(initialTurnState, { type: 'start' })
    state = turnStreamReducer(state, { type: 'event', event: running! })
    state = turnStreamReducer(state, { type: 'event', event: done! })
    expect(state.tools).toEqual([
      { id: 'call-9', name: 'run_shell', status: 'ok', source: 'agent', duration_ms: null,
        args: { cmd: 'echo hi' }, result: { stdout: 'hi\n' }, error: undefined },
    ])
  })

  it('marks an unterminated stream as disconnected with a reconnect hint', () => {
    let state = turnStreamReducer(initialTurnState, { type: 'start' })
    state = turnStreamReducer(state, {
      type: 'event',
      event: { type: 'delta', text: '部分回复' },
    })
    state = turnStreamReducer(state, { type: 'end' })
    expect(state.phase).toBe('disconnected')
    expect(state.text).toBe('部分回复')
    expect(state.error?.message).toContain('连接已中断')
  })

  it('handles cancels and error events', () => {
    let state = turnStreamReducer(initialTurnState, { type: 'start' })
    state = turnStreamReducer(state, { type: 'cancel' })
    expect(state.phase).toBe('canceled')

    let completed = turnStreamReducer(initialTurnState, { type: 'start' })
    completed = turnStreamReducer(completed, {
      type: 'event',
      event: {
        type: 'done',
        turnId: 'tr_done',
        messageId: '',
        traceId: '',
        taskId: '',
        contextId: '',
        state: 'completed',
        text: '完成',
        thoughts: '',
        usage: null,
        tools: [],
        pendingInput: null,
      },
    })
    completed = turnStreamReducer(completed, { type: 'cancel' })
    expect(completed.phase).toBe('done')

    let errorState = turnStreamReducer(initialTurnState, { type: 'start' })
    errorState = turnStreamReducer(errorState, {
      type: 'event',
      event: { type: 'error', code: 1006, message: '上游失败', traceId: 'trace-err' },
    })
    expect(errorState.phase).toBe('error')
    expect(errorState.error?.traceId).toBe('trace-err')
  })
})
