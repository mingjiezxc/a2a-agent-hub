import type { Artifact, PendingInput, ToolCall, Usage } from './schemas'
import type { TurnEvent } from './sse'

export type TurnPhase =
  | 'idle'
  | 'connecting'
  | 'streaming'
  | 'queued'
  | 'done'
  | 'error'
  | 'disconnected'
  | 'canceled'

export interface TurnStreamError {
  message: string
  traceId: string
  code: number
}

export interface TurnStreamState {
  phase: TurnPhase
  text: string
  thoughts: string
  status: string
  statusDetail: string
  turnId: string
  messageId: string
  traceId: string
  taskId: string
  contextId: string
  usage: Usage | null
  tools: ToolCall[]
  artifacts: Artifact[]
  pendingInput: PendingInput | null
  error: TurnStreamError | null
  startedAt: number | null
  lastEventAt: number | null
}

export const initialTurnState: TurnStreamState = {
  phase: 'idle',
  text: '',
  thoughts: '',
  status: '',
  statusDetail: '',
  turnId: '',
  messageId: '',
  traceId: '',
  taskId: '',
  contextId: '',
  usage: null,
  tools: [],
  artifacts: [],
  pendingInput: null,
  error: null,
  startedAt: null,
  lastEventAt: null,
}

export type TurnAction =
  | { type: 'start'; at?: number }
  | { type: 'event'; event: TurnEvent; at?: number }
  | { type: 'end' }
  | { type: 'network-error'; message: string }
  | { type: 'cancel' }
  | { type: 'reset' }

function mergeTool(tools: ToolCall[], next: ToolCall): ToolCall[] {
  // Prefer the stable tool call id. An unknown id is a distinct invocation;
  // only legacy id-less events fall back to matching by name+source.
  let index = next.id ? tools.findIndex((tool) => tool.id === next.id) : -1
  if (index === -1 && !next.id) {
    // Legacy events may omit the id on the completion: match only an in-flight
    // row of the same name/source. A terminal row is a different invocation,
    // never overwritten.
    index = tools.findIndex(
      (tool) =>
        tool.name === next.name &&
        tool.source === next.source &&
        tool.status === 'running',
    )
  }
  if (index === -1) return [...tools, next]
  const current = tools[index]
  const updated = [...tools]
  updated[index] = {
    ...current,
    ...next,
    id: next.id || current.id,
    duration_ms: next.duration_ms ?? current.duration_ms,
    status: next.status || current.status,
    args: next.args ?? current.args,
    result: next.result ?? current.result,
    error: next.error || current.error,
  }
  return updated
}

function mergeArtifact(artifacts: Artifact[], next: Artifact): Artifact[] {
  const key = `${next.url}\u0000${next.name}\u0000${next.text}`
  const exists = artifacts.some(
    (item) => `${item.url}\u0000${item.name}\u0000${item.text}` === key,
  )
  return exists ? artifacts : [...artifacts, next]
}

function applyEvent(state: TurnStreamState, event: TurnEvent): TurnStreamState {
  switch (event.type) {
    case 'turn.start':
      return {
        ...state,
        phase: event.state === 'queued' ? 'queued' : 'streaming',
        turnId: event.turnId || state.turnId,
        messageId: event.messageId || state.messageId,
        traceId: event.traceId || state.traceId,
        taskId: event.taskId || state.taskId,
        contextId: event.contextId || state.contextId,
        status: event.state || state.status,
      }
    case 'status': {
      // A detail-less status frame keeps the previous explanatory detail unless
      // it is a state transition that supersedes it.
      const next: TurnStreamState = {
        ...state,
        status: event.state || state.status,
        statusDetail: event.detail || (event.state ? '' : state.statusDetail),
      }
      if (event.state === 'queued') next.phase = 'queued'
      else if (event.state === 'canceled') next.phase = 'canceled'
      else if (event.state === 'working' || event.state === 'submitted') next.phase = 'streaming'
      return next
    }
    case 'delta':
      return {
        ...state,
        phase: state.phase === 'queued' ? 'queued' : 'streaming',
        text: state.text + event.text,
      }
    case 'thought':
      return {
        ...state,
        thoughts: state.thoughts + event.text,
      }
    case 'artifact':
      return { ...state, artifacts: mergeArtifact(state.artifacts, event) }
    case 'tool':
      return {
        ...state,
        tools: mergeTool(state.tools, {
          id: event.id,
          name: event.name,
          status: event.status,
          source: event.source,
          duration_ms: event.duration_ms,
          args: event.args,
          result: event.result,
          error: event.error,
        }),
      }
    case 'usage':
      return {
        ...state,
        usage: {
          input_tokens: event.input_tokens,
          output_tokens: event.output_tokens,
          total_tokens: event.total_tokens,
          source: event.source,
        },
      }
    case 'done': {
      const text = event.text && event.text.length >= state.text.length ? event.text : state.text
      return {
        ...state,
        phase: 'done',
        text,
        thoughts:
          event.thoughts && event.thoughts.length >= state.thoughts.length
            ? event.thoughts
            : state.thoughts,
        status: event.state || 'completed',
        statusDetail: '',
        turnId: event.turnId || state.turnId,
        messageId: event.messageId || state.messageId,
        traceId: event.traceId || state.traceId,
        taskId: event.taskId || state.taskId,
        contextId: event.contextId || state.contextId,
        usage: event.usage ?? state.usage,
        tools: event.tools.length > 0 ? event.tools : state.tools,
        pendingInput: event.pendingInput ?? null,
      }
    }
    case 'error':
      return {
        ...state,
        phase: 'error',
        error: {
          message: event.message,
          traceId: event.traceId || state.traceId,
          code: event.code,
        },
        traceId: event.traceId || state.traceId,
      }
    default:
      return state
  }
}

export function turnStreamReducer(state: TurnStreamState, action: TurnAction): TurnStreamState {
  switch (action.type) {
    case 'start':
      return {
        ...initialTurnState,
        phase: 'connecting',
        startedAt: action.at ?? Date.now(),
        lastEventAt: action.at ?? Date.now(),
      }
    case 'event': {
      if (state.phase === 'idle') return state
      const at = action.at ?? Date.now()
      const next = applyEvent(state, action.event)
      return { ...next, lastEventAt: at }
    }
    case 'end':
      if (state.phase === 'done' || state.phase === 'error' || state.phase === 'canceled') {
        return state
      }
      return {
        ...state,
        phase: 'disconnected',
        error: {
          message: '连接已中断，回复可能不完整。请重新加载对话查看已保存的内容。',
          traceId: state.traceId,
          code: -1,
        },
      }
    case 'network-error':
      if (state.phase === 'canceled') return state
      return {
        ...state,
        phase: 'disconnected',
        error: {
          message: action.message,
          traceId: state.traceId,
          code: -1,
        },
      }
    case 'cancel':
      if (state.phase === 'done' || state.phase === 'error' || state.phase === 'canceled') {
        return state
      }
      return {
        ...state,
        phase: 'canceled',
        status: 'canceled',
        statusDetail: '已请求取消',
        error: null,
      }
    case 'reset':
      return initialTurnState
    default:
      return state
  }
}

export function isTurnActive(phase: TurnPhase): boolean {
  return phase === 'connecting' || phase === 'streaming' || phase === 'queued'
}
