import { useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { Link, useSearchParams } from 'react-router-dom'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import {
  Bot,
  MessageSquarePlus,
  PanelLeft,
  Plus,
  RefreshCw,
  Sparkles,
  StopCircle,
} from 'lucide-react'
import { apiRequest, describeApiError, toApiError } from '../lib/api'
import {
  agentListSchema,
  conversationDetailSchema,
  conversationListSchema,
  conversationSchema,
  findHitlPart,
  type Conversation,
  type HitlPart,
  type InputDecisionPayload,
  type PendingInput,
} from '../lib/schemas'
import { queryKeys } from '../lib/query-keys'
import { formatDateTime } from '../lib/format'
import { agentStatus } from '../lib/labels'
import { useTurnStream } from '../hooks/use-turn-stream'
import { useChatScroll } from '../hooks/use-chat-scroll'
import { buildChatTurns, chatPreview } from '../lib/chat-turns'
import { cn } from '../lib/utils'
import { useToast } from '../components/ui/Toast'
import { Badge, StatusBadge } from '../components/ui/Badge'
import { Button } from '../components/ui/Button'
import { Modal, ConfirmDialog } from '../components/ui/Dialog'
import { ErrorState, InlineAlert, Skeleton, Spinner } from '../components/ui/Feedback'
import { Select } from '../components/ui/Field'
import { TraceId } from '../components/ui/Copy'
import { PageScroll } from '../components/ui/Surface'
import { ConversationPanel } from '../components/chat/ConversationPanel'
import { ChatScrollNav } from '../components/chat/ChatScrollNav'
import { Composer } from '../components/chat/Composer'
import { ChatMarkdown } from '../components/chat/Markdown'
import { MessageItem } from '../components/chat/MessageItem'
import { InputRequestCard } from '../components/chat/InputRequestCard'
import { ResolvedInputCard } from '../components/chat/ResolvedInputCard'
import { ArtifactList, MessageMeta, TurnActivity } from '../components/chat/MessageParts'

interface PendingTurn {
  key: number
  conversationId: string
  text: string
  startedAt: number
  /** Optimistic HITL record shown until the persisted decision message loads. */
  resolvedHitl?: HitlPart
}

const SUGGESTIONS = ['介绍一下你能做什么', '帮我梳理一个实现方案', '总结一段内容并给出要点']
// Poll interval while a turn runs or waits outside this tab's SSE stream.
const QUEUE_POLL_MS = 2500

function normalizedCardText(value: string): string {
  return value.replace(/\s+/g, ' ').trim()
}

function decisionSummary(request: PendingInput, decision: InputDecisionPayload): string {
  const note = decision.note?.trim()
  const suffix = note ? `\n备注：${note}` : ''
  if (decision.kind === 'tool_approval') {
    const names = new Map(request.tools.map((tool) => [tool.id, tool.name || tool.id]))
    return (
      (decision.approvals ?? [])
        .map((approval) => {
          const name = names.get(approval.id) ?? approval.id
          if (approval.approved) return `已批准工具：${name}`
          const reason = approval.rejection_reason?.trim()
          return `已拒绝工具：${name}${reason ? `（原因：${reason}）` : ''}`
        })
        .join('\n') + suffix
    )
  }
  return '已提交对 Agent 提问的回答' + suffix
}

function optimisticHitlPart(
  request: PendingInput,
  decision: InputDecisionPayload,
): HitlPart {
  return {
    type: 'hitl',
    status: 'answered',
    request,
    decision: {
      kind: decision.kind,
      approvals: decision.approvals ?? [],
      answers: decision.answers ?? [],
      note: decision.note?.trim() ?? '',
    },
    answered_at: null,
  }
}

function pendingStatusText(phase: string, detail: string): string {
  if (phase === 'queued') return detail || '排队中，等待当前回合完成后自动开始'
  if (phase === 'connecting') return '正在连接 Agent…'
  return detail || '已提交，等待 Agent 返回内容…'
}

function phaseLabel(phase: string): {
  label: string
  variant: 'accent' | 'success' | 'neutral' | 'danger' | 'warning'
} {
  switch (phase) {
    case 'connecting':
      return { label: '连接中', variant: 'accent' }
    case 'queued':
      return { label: '排队中', variant: 'warning' }
    case 'streaming':
      return { label: '生成中', variant: 'accent' }
    case 'done':
      return { label: '已完成', variant: 'success' }
    case 'canceled':
      return { label: '已取消', variant: 'neutral' }
    case 'error':
    case 'disconnected':
      return { label: '已中断', variant: 'danger' }
    default:
      return { label: '待发送', variant: 'neutral' }
  }
}

export default function ChatPage() {
  const [searchParams, setSearchParams] = useSearchParams()
  const queryClient = useQueryClient()
  const { notify } = useToast()
  const stream = useTurnStream()
  const pendingCounter = useRef(0)
  const handledSyncRef = useRef('')
  const attachAttemptRef = useRef('')
  // attachRequestRef invalidates late attach outcomes from a conversation the
  // reader already left; attachedConversationRef records which session the
  // attached stream belongs to for browser back/forward navigation.
  const attachRequestRef = useRef(0)
  const attachedConversationRef = useRef('')

  const activeId = searchParams.get('c') ?? ''
  const agentParam = searchParams.get('agent') ?? ''

  const [draft, setDraft] = useState('')
  const [pending, setPending] = useState<PendingTurn | null>(null)
  // A turn started elsewhere (Lark, MCP or another tab) that this page is
  // following over its attachable SSE stream.
  const [attachedTurnId, setAttachedTurnId] = useState('')
  const [submitting, setSubmitting] = useState(false)
  const [cancellingInput, setCancellingInput] = useState(false)
  const [cancelling, setCancelling] = useState(false)
  const [cancellingTurnId, setCancellingTurnId] = useState('')
  const [syncing, setSyncing] = useState(false)
  const [mobileListOpen, setMobileListOpen] = useState(false)
  const [deleteTarget, setDeleteTarget] = useState<Conversation | null>(null)

  const agentsQuery = useQuery({
    queryKey: queryKeys.agents,
    queryFn: ({ signal }) => apiRequest('/api/agents', { schema: agentListSchema, signal }),
  })

  const conversationsQuery = useQuery({
    queryKey: queryKeys.conversations(''),
    queryFn: ({ signal }) =>
      apiRequest('/api/conversations', { schema: conversationListSchema, signal }),
  })

  const conversationQuery = useQuery({
    queryKey: queryKeys.conversation(activeId),
    queryFn: ({ signal }) =>
      apiRequest(`/api/conversations/${encodeURIComponent(activeId)}`, {
        schema: conversationDetailSchema,
        signal,
      }),
    enabled: Boolean(activeId),
    retry: false,
    refetchInterval: (query) => {
      // A locally streamed turn already arrives over SSE; poll only when the
      // running/queued turn is driven elsewhere (Lark or another tab).
      if (pending || stream.isActive) return false
      const data = query.state.data
      return data?.active_turn || (data?.queued_turns?.length ?? 0) > 0 ? QUEUE_POLL_MS : false
    },
  })

  const agents = useMemo(() => agentsQuery.data ?? [], [agentsQuery.data])
  const conversations = conversationsQuery.data ?? []
  const messages = useMemo(() => conversationQuery.data?.messages ?? [], [conversationQuery.data])

  const listConversation = conversations.find((item) => item.id === activeId)
  const activeConversation = conversationQuery.data ?? listConversation ?? null

  const effectiveAgentId =
    activeConversation?.agent_id ||
    (agentParam && agents.some((agent) => agent.id === agentParam) ? agentParam : '') ||
    agents[0]?.id ||
    ''
  const effectiveAgent = agents.find((agent) => agent.id === effectiveAgentId)
  const agentName = activeConversation?.agent_name || effectiveAgent?.name || ''
  // The agent list is already ACL-filtered by the server: a conversation whose
  // agent is missing was revoked (or deleted) for this user.
  const agentRevoked = Boolean(
    activeConversation?.agent_id &&
    !agentsQuery.isPending &&
    !agents.some((agent) => agent.id === activeConversation.agent_id),
  )

  const refetchConversations = conversationsQuery.refetch
  const refetchConversation = conversationQuery.refetch
  const attachStream = stream.attach
  const resetStream = stream.reset

  // Re-read a conversation whenever the reader navigates to it so an
  // in-flight server turn (started here or elsewhere) is discovered and
  // attached even while the cached detail is still fresh.
  const previousConversationIdRef = useRef<string | null>(null)
  useEffect(() => {
    if (previousConversationIdRef.current === activeId) return
    previousConversationIdRef.current = activeId
    if (activeId) {
      void queryClient.invalidateQueries({ queryKey: queryKeys.conversation(activeId) })
    }
  }, [activeId, queryClient])

  const { phase } = stream.state
  // includes queued: a queued local turn can still be canceled from here and a
  // second local stream would race the single-stream hook; follow-up messages
  // can be enqueued from another tab or after reload via the server queue.
  const streamIsActive = stream.isActive
  const conversationPendingInput = conversationQuery.data?.pending_input ?? null
  const visiblePendingInput =
    pending || streamIsActive ? null : (stream.state.pendingInput ?? conversationPendingInput)
  // Hide the echoed agent status while either the open form or the optimistic
  // resolved record already shows the same question.
  const hiddenEchoRequest = visiblePendingInput ?? pending?.resolvedHitl?.request ?? null
  // A structured pause persists the agent status message as the last
  // assistant message. That message is usually the same text as the pending
  // confirmation card, so hide the echo while the card is open.
  const displayedMessages = useMemo(() => {
    let base = messages
    if (hiddenEchoRequest && base.length > 0) {
      const last = base[base.length - 1]
      if (last.role === 'assistant') {
        const lastText = normalizedCardText(last.content)
        const requestTexts = [
          hiddenEchoRequest.text,
          ...hiddenEchoRequest.questions.map((question) => question.question),
        ]
          .map(normalizedCardText)
          .filter(Boolean)
        if (lastText && requestTexts.includes(lastText)) base = base.slice(0, -1)
      }
    }
    // A resolved HITL record already renders the question and decision, so
    // hide the immediately preceding assistant echo of the same prompt.
    const hidden = new Set<string>()
    for (let i = 1; i < base.length; i++) {
      const message = base[i]
      if (message.role !== 'user') continue
      const hitl = findHitlPart(message.parts)
      if (!hitl) continue
      const previous = base[i - 1]
      if (previous.role !== 'assistant') continue
      const previousText = normalizedCardText(previous.content)
      if (!previousText) continue
      const requestTexts = [
        hitl.request.text,
        ...hitl.request.questions.map((question) => question.question),
      ]
        .map(normalizedCardText)
        .filter(Boolean)
      if (requestTexts.includes(previousText)) hidden.add(previous.id)
    }
    return hidden.size > 0 ? base.filter((message) => !hidden.has(message.id)) : base
  }, [messages, hiddenEchoRequest])
  const pendingResolvedHitl = pending?.resolvedHitl ?? null
  const pendingResolvedPersisted = Boolean(
    pendingResolvedHitl &&
      messages.some(
        (message) =>
          message.role === 'user' &&
          findHitlPart(message.parts)?.request.id === pendingResolvedHitl.request.id,
      ),
  )
  const groupedMessages = useMemo(() => buildChatTurns(displayedMessages), [displayedMessages])
  const navTurns = useMemo(() => {
    const persisted = groupedMessages.turns.map((turn) => ({
      index: turn.index,
      preview: turn.preview,
    }))
    if (!pending) return persisted
    return [...persisted, { index: persisted.length, preview: chatPreview(pending.text) }]
  }, [groupedMessages, pending])
  const turnCount = navTurns.length
  const showTurnNav = turnCount >= 2
  const {
    scrollRef,
    contentRef,
    isAtBottom,
    activeTurnIndex,
    followNewest,
    scrollToNewest,
    jumpToTurn,
    focusTranscript,
  } = useChatScroll({ resetKey: activeId, turnCount })
  const waitingForText = Boolean(
    !visiblePendingInput &&
    !pending &&
    !streamIsActive &&
    conversationQuery.data?.waiting_for_input,
  )
  const rawActiveTurn = conversationQuery.data?.active_turn ?? null
  const rawQueuedTurns = conversationQuery.data?.queued_turns ?? []
  const activeServerTurnId = rawActiveTurn?.turn_id ?? ''
  const showServerQueue = !pending && !streamIsActive && !attachedTurnId
  const serverActiveTurn = showServerQueue ? rawActiveTurn : null
  const serverQueuedTurns = showServerQueue ? rawQueuedTurns : []

  // Once a turn completes (or is canceled), reload persisted messages and drop
  // the optimistic exchange so the transcript stays authoritative.
  const streamErrorMessage = stream.state.error?.message ?? ''
  useEffect(() => {
    if (!pending) return
    const terminal = phase === 'done' || phase === 'canceled'
    // A rejected or interrupted HITL submit must not leave the optimistic
    // 「已提交」 record behind: reload state so either the persisted decision or
    // the still-open confirmation form is shown.
    const failedHitl = Boolean(pending.resolvedHitl) && (phase === 'error' || phase === 'disconnected')
    if (!terminal && !failedHitl) return
    const key = `${pending.key}:${phase}`
    if (handledSyncRef.current === key) return
    handledSyncRef.current = key
    if (failedHitl) {
      notify({
        title: '确认提交未完成',
        description: streamErrorMessage || '请检查确认内容后重试',
        variant: 'error',
      })
    }
    let alive = true
    void (async () => {
      try {
        await Promise.all([refetchConversations(), refetchConversation()])
        if (alive) {
          setPending(null)
          resetStream()
        }
      } catch (error) {
        if (alive) {
          notify({
            title: '同步对话失败',
            description: describeApiError(error, '回复可能尚未显示，请刷新页面'),
            variant: 'error',
          })
        }
      }
    })()
    return () => {
      alive = false
    }
  }, [
    pending,
    phase,
    streamErrorMessage,
    refetchConversations,
    refetchConversation,
    resetStream,
    notify,
  ])

  // Follow a turn started elsewhere so the Web console shows the same live
  // answer, reasoning and tool activity as a locally initiated turn.
  useEffect(() => {
    if (!activeId || pending || streamIsActive || attachedTurnId || !activeServerTurnId) return
    const attemptKey = `${activeId}:${activeServerTurnId}`
    if (attachAttemptRef.current === attemptKey) return
    attachAttemptRef.current = attemptKey
    const attempt = ++attachRequestRef.current
    attachedConversationRef.current = activeId
    setAttachedTurnId(activeServerTurnId)
    void attachStream(activeServerTurnId).then((outcome) => {
      if (attachRequestRef.current !== attempt) return
      if (outcome === 'busy') {
        // Another stream still owns the hook; leave it alone and fall back to
        // the server-queue view instead of aborting it.
        setAttachedTurnId('')
        attachedConversationRef.current = ''
        return
      }
      if (outcome !== 'failed' && outcome !== 'aborted') return
      setAttachedTurnId('')
      attachedConversationRef.current = ''
      // Keep attachAttemptRef so a failed attach is not retried in a loop;
      // switching conversations or reloading clears it.
      resetStream()
      void refetchConversation()
    })
  }, [
    activeId,
    pending,
    streamIsActive,
    attachedTurnId,
    activeServerTurnId,
    attachStream,
    resetStream,
    refetchConversation,
  ])

  // Once an attached turn completes (or is canceled), reload persisted
  // messages and release the local stream state.
  useEffect(() => {
    if (!attachedTurnId) return
    if (phase !== 'done' && phase !== 'canceled') return
    const key = `attach:${attachedTurnId}:${phase}`
    if (handledSyncRef.current === key) return
    handledSyncRef.current = key
    let alive = true
    void (async () => {
      try {
        await Promise.all([refetchConversations(), refetchConversation()])
        if (alive) {
          setAttachedTurnId('')
          attachedConversationRef.current = ''
          resetStream()
        }
      } catch (error) {
        if (alive) {
          notify({
            title: '同步对话失败',
            description: describeApiError(error, '回复可能尚未显示，请刷新页面'),
            variant: 'error',
          })
        }
      }
    })()
    return () => {
      alive = false
    }
  }, [attachedTurnId, phase, refetchConversations, refetchConversation, resetStream, notify])

  // Browser back/forward (or a link that changes ?c=) can move to another
  // conversation without going through openConversation. Detach state that
  // belongs to the conversation just left; the server keeps its turn running.
  useEffect(() => {
    const pendingElsewhere = Boolean(pending && pending.conversationId !== activeId)
    const attachedElsewhere = Boolean(
      attachedTurnId && attachedConversationRef.current !== activeId,
    )
    if (!pendingElsewhere && !attachedElsewhere) return
    attachRequestRef.current += 1
    resetStream()
    setPending(null)
    setAttachedTurnId('')
    attachedConversationRef.current = ''
    attachAttemptRef.current = ''
  }, [activeId, pending, attachedTurnId, resetStream])

  // Keep the transcript pinned only while the reader is already at the bottom.
  useLayoutEffect(() => {
    followNewest()
  }, [
    followNewest,
    displayedMessages.length,
    pending,
    visiblePendingInput?.id,
    serverActiveTurn?.turn_id,
    serverQueuedTurns.length,
    stream.state.text,
    stream.state.thoughts,
    stream.state.tools.length,
    stream.state.status,
    stream.state.artifacts.length,
  ])

  const renameMutation = useMutation({
    mutationFn: ({ id, title }: { id: string; title: string }) =>
      apiRequest(`/api/conversations/${encodeURIComponent(id)}`, {
        method: 'PATCH',
        body: { title },
        schema: conversationSchema,
      }),
    onSuccess: (updated) => {
      void queryClient.invalidateQueries({ queryKey: ['conversations'] })
      void queryClient.invalidateQueries({ queryKey: queryKeys.conversation(updated.id) })
      notify({ title: '会话已重命名', variant: 'success' })
    },
    onError: (error) => {
      notify({
        title: '重命名失败',
        description: describeApiError(error),
        variant: 'error',
      })
    },
  })

  async function handleRename(conversation: Conversation, title: string): Promise<boolean> {
    try {
      await renameMutation.mutateAsync({ id: conversation.id, title })
      return true
    } catch {
      // The mutation already surfaced a toast; keep the inline editor open.
      return false
    }
  }

  const deleteMutation = useMutation({
    mutationFn: (id: string) =>
      apiRequest<null>(`/api/conversations/${encodeURIComponent(id)}`, { method: 'DELETE' }),
    onSuccess: async (_data, id) => {
      await queryClient.invalidateQueries({ queryKey: ['conversations'] })
      if (activeId === id) {
        startNewChat(effectiveAgentId)
      }
      setDeleteTarget(null)
      notify({ title: '会话已删除', variant: 'success' })
    },
    onError: (error) => {
      notify({
        title: '删除会话失败',
        description: describeApiError(error),
        variant: 'error',
      })
    },
  })

  // Leaving a conversation only drops this page's subscription and optimistic
  // state; the server-side turn keeps running in its own session.
  function detachLocalStream() {
    attachRequestRef.current += 1
    resetStream()
    setPending(null)
    setAttachedTurnId('')
    attachedConversationRef.current = ''
    attachAttemptRef.current = ''
    setDraft('')
  }

  function startNewChat(agentId?: string) {
    scrollToNewest()
    detachLocalStream()
    const next = new URLSearchParams()
    const id = agentId ?? effectiveAgentId
    if (id) next.set('agent', id)
    setSearchParams(next)
    setMobileListOpen(false)
  }

  function openConversation(conversation: Conversation) {
    if (conversation.id === activeId) {
      setMobileListOpen(false)
      return
    }
    scrollToNewest()
    detachLocalStream()
    const next = new URLSearchParams()
    next.set('c', conversation.id)
    next.set('agent', conversation.agent_id)
    setSearchParams(next)
    setMobileListOpen(false)
  }

  async function handleSend() {
    const text = draft.trim()
    if (!text || submitting || streamIsActive) return
    if (visiblePendingInput) {
      notify({
        title: '请先处理上方确认',
        description: 'Agent 正在等待你在确认卡片中提交决定，或取消该任务。',
        variant: 'error',
      })
      return
    }
    if (agentRevoked) {
      notify({
        title: '无法继续该会话',
        description: '该会话所属的 Agent 已被撤销访问权限，请联系管理员恢复授权。',
        variant: 'error',
      })
      return
    }
    if (!effectiveAgentId) {
      notify({
        title: '请先选择 Agent',
        description: agents.length
          ? '在顶部选择一个 Agent。'
          : '还没有注册 Agent，请联系管理员添加。',
        variant: 'error',
      })
      return
    }

    if (pending) {
      try {
        await Promise.all([refetchConversation(), refetchConversations()])
      } catch {
        // Continue; the new turn is authoritative.
      }
      setPending(null)
      resetStream()
    }

    setSubmitting(true)
    try {
      let conversationId = activeId
      if (!conversationId) {
        const created = await apiRequest('/api/conversations', {
          method: 'POST',
          body: { agent_id: effectiveAgentId },
          schema: conversationSchema,
        })
        conversationId = created.id
        const next = new URLSearchParams(searchParams)
        next.set('c', created.id)
        next.set('agent', created.agent_id || effectiveAgentId)
        setSearchParams(next)
        void queryClient.invalidateQueries({ queryKey: ['conversations'] })
      }

      scrollToNewest()
      pendingCounter.current += 1
      setPending({
        key: pendingCounter.current,
        conversationId,
        text,
        startedAt: Date.now(),
      })
      setDraft('')
      void stream.start(conversationId, text)
    } catch (error) {
      notify({
        title: '发送失败',
        description: describeApiError(error),
        variant: 'error',
      })
    } finally {
      setSubmitting(false)
    }
  }

  async function handleCancel() {
    if (cancelling) return
    setCancelling(true)
    const result = await stream.cancel()
    setCancelling(false)
    if (!result.ok && result.message) {
      notify({ title: '取消回复', description: result.message, variant: 'error' })
    }
  }

  async function handleCancelServerTurn(turnId: string) {
    if (!turnId || cancellingTurnId) return
    setCancellingTurnId(turnId)
    try {
      await apiRequest(`/api/turns/${encodeURIComponent(turnId)}/cancel`, { method: 'POST' })
      await Promise.all([refetchConversation(), refetchConversations()])
    } catch (error) {
      const apiError = toApiError(error)
      if (apiError.status === 409 || apiError.isNotFound) {
        await Promise.all([refetchConversation(), refetchConversations()])
      }
      notify({
        title: '取消回合失败',
        description: describeApiError(error),
        variant: 'error',
      })
    } finally {
      setCancellingTurnId('')
    }
  }

  async function handleInputSubmit(decision: InputDecisionPayload) {
    const request = visiblePendingInput
    if (!request || streamIsActive || submitting) return
    if (request.kind !== 'tool_approval' && request.kind !== 'ask_user') return
    const conversationId = activeId || request.conversation_id
    if (!conversationId) return
    scrollToNewest()
    pendingCounter.current += 1
    setPending({
      key: pendingCounter.current,
      conversationId,
      text: decisionSummary(request, decision),
      startedAt: Date.now(),
      resolvedHitl: optimisticHitlPart(request, decision),
    })
    setDraft('')
    void stream.answer(request.id, decision)
  }

  async function handleCancelInput() {
    const request = visiblePendingInput
    if (!request || cancellingInput) return
    setCancellingInput(true)
    try {
      await apiRequest(`/api/input-requests/${encodeURIComponent(request.id)}/cancel`, {
        method: 'POST',
      })
      await Promise.all([refetchConversation(), refetchConversations()])
      notify({ title: '已取消等待', variant: 'success' })
    } catch (error) {
      const apiError = toApiError(error)
      if (apiError.status === 409 || apiError.isNotFound) {
        await Promise.all([refetchConversation(), refetchConversations()])
      }
      notify({
        title: '取消失败',
        description: describeApiError(error),
        variant: 'error',
      })
    } finally {
      setCancellingInput(false)
    }
  }

  async function handleReload() {
    setSyncing(true)
    try {
      await Promise.all([refetchConversation(), refetchConversations()])
      setPending(null)
      attachRequestRef.current += 1
      setAttachedTurnId('')
      attachedConversationRef.current = ''
      attachAttemptRef.current = ''
      resetStream()
    } catch (error) {
      notify({
        title: '重新加载失败',
        description: describeApiError(error),
        variant: 'error',
      })
    } finally {
      setSyncing(false)
    }
  }

  function dismissPending() {
    setPending(null)
    attachRequestRef.current += 1
    setAttachedTurnId('')
    attachedConversationRef.current = ''
    attachAttemptRef.current = ''
    resetStream()
    void Promise.all([refetchConversation(), refetchConversations()]).catch(() => undefined)
  }

  function requestDelete(conversation: Conversation) {
    const currentTurnActive =
      streamIsActive ||
      Boolean(attachedTurnId) ||
      Boolean(rawActiveTurn) ||
      rawQueuedTurns.length > 0
    if (conversation.id === activeId && currentTurnActive) {
      notify({
        title: '请先停止当前回复',
        description: '当前会话的回复仍在进行，暂时不能删除该会话。',
        variant: 'error',
      })
      return
    }
    setDeleteTarget(conversation)
  }

  const handleRetryConversation = () => {
    void conversationQuery.refetch()
  }

  const agentOptions = useMemo(
    () =>
      agents.map((agent) => ({
        value: agent.id,
        label: agent.name,
      })),
    [agents],
  )

  const welcome = (
    <div className="flex flex-col items-center py-6 text-center sm:py-12">
      <span className="mb-4 flex h-12 w-12 items-center justify-center rounded-2xl bg-accent-soft text-accent">
        <Sparkles aria-hidden className="h-5 w-5" />
      </span>
      <h2 className="text-lg font-semibold text-ink">
        {agents.length ? '开始一段新对话' : '还没有可用的 Agent'}
      </h2>
      <p className="mt-2 max-w-lg text-sm leading-6 text-muted">
        {agents.length
          ? effectiveAgent
            ? `当前将发送给 ${effectiveAgent.name}。描述你的任务，Hub 会实时展示回复、工具链与 Token 用量。`
            : '在顶部选择一个 Agent，然后开始对话。'
          : '没有可用的 Agent；请联系管理员授权或添加 Agent'}
      </p>

      {effectiveAgent && effectiveAgent.skills.length ? (
        <div className="mt-4 flex flex-wrap justify-center gap-1.5">
          {effectiveAgent.skills.slice(0, 6).map((skill) => (
            <Badge key={skill.id || skill.name} variant="outline">
              {skill.name || skill.id}
            </Badge>
          ))}
        </div>
      ) : null}

      {agents.length ? (
        <div className="mt-6 grid w-full max-w-xl gap-2 sm:grid-cols-3">
          {SUGGESTIONS.map((suggestion) => (
            <button
              key={suggestion}
              type="button"
              onClick={() => setDraft(suggestion)}
              className="rounded-lg border border-line bg-surface px-3 py-2.5 text-left text-xs leading-5 text-muted transition-colors hover:border-line-strong hover:bg-surface-muted hover:text-ink focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent"
            >
              {suggestion}
            </button>
          ))}
        </div>
      ) : (
        <Link
          to="/agents"
          className="mt-5 inline-flex h-9 items-center rounded-lg border border-line-strong bg-surface px-3.5 text-sm font-medium text-ink hover:bg-surface-muted focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent"
        >
          查看 Agents
        </Link>
      )}
      {!agents.length ? (
        <p className="mt-3 text-xs text-subtle">普通成员请联系管理员添加 Agent。</p>
      ) : null}
    </div>
  )

  const streamingBlock =
    pending || attachedTurnId ? (
      <div className="space-y-5">
        {pending ? (
          pending.resolvedHitl ? (
            pendingResolvedPersisted ? null : (
              <div className="flex flex-col items-end gap-1">
                <ResolvedInputCard part={pending.resolvedHitl} />
                <time className="text-xs text-subtle">
                  {formatDateTime(new Date(pending.startedAt))}
                </time>
              </div>
            )
          ) : (
            <div className="flex flex-col items-end gap-1">
              <div className="max-w-2xl whitespace-pre-wrap break-words rounded-2xl rounded-br-md bg-accent-soft px-4 py-2.5 text-sm leading-6 text-ink">
                {pending.text}
              </div>
              <time className="text-xs text-subtle">
                {formatDateTime(new Date(pending.startedAt))}
              </time>
            </div>
          )
        ) : null}

        <div className="flex gap-3">
          <span
            aria-hidden
            className="mt-0.5 flex h-7 w-7 shrink-0 items-center justify-center rounded-lg bg-accent-soft text-accent"
          >
            <Bot className="h-3.5 w-3.5" />
          </span>
          <div className="min-w-0 flex-1">
            <div className="mb-1.5 flex flex-wrap items-center gap-2">
              <span className="text-xs font-medium text-ink">{agentName || 'Agent'}</span>
              <StatusBadge label={phaseLabel(phase).label} variant={phaseLabel(phase).variant} />
              {stream.state.traceId ? <TraceId traceId={stream.state.traceId} /> : null}
            </div>

            {stream.state.text ? (
              <div>
                <ChatMarkdown content={stream.state.text} />
                {streamIsActive ? <span aria-hidden className="stream-cursor" /> : null}
              </div>
            ) : streamIsActive ? (
              <div className="space-y-2 py-1" role="status" aria-live="polite">
                <div className="flex items-center gap-2 text-xs text-muted">
                  <Spinner label="Agent 正在处理" />
                  {pendingStatusText(phase, stream.state.statusDetail)}
                </div>
                <Skeleton className="h-3 w-4/5" />
                <Skeleton className="h-3 w-3/5" />
              </div>
            ) : null}

            <TurnActivity
              thoughts={stream.state.thoughts}
              tools={stream.state.tools}
              live={streamIsActive}
            />
            <ArtifactList artifacts={stream.state.artifacts} />

            {phase === 'error' || phase === 'disconnected' ? (
              <InlineAlert
                tone="danger"
                title={phase === 'disconnected' ? '连接已中断' : 'Agent 执行失败'}
                className="mt-2"
              >
                {stream.state.error && stream.state.error.code > 0 ? (
                  <p>
                    错误码：<code className="font-mono">{stream.state.error.code}</code>
                  </p>
                ) : null}
                <p>{stream.state.error?.message || '回复失败，请稍后重试。'}</p>
                {stream.state.error?.traceId ? (
                  <p className="mt-1 flex items-center gap-1">
                    <span>Trace</span>
                    <TraceId traceId={stream.state.error.traceId} />
                  </p>
                ) : null}
                <p className="mt-1">
                  本轮回复可能未完整保存。重新加载对话可查看服务端已保存的内容；也可以关闭提示后重新发送。
                </p>
                <div className="mt-2 flex flex-wrap gap-2">
                  <Button
                    size="sm"
                    variant="secondary"
                    onClick={() => void handleReload()}
                    loading={syncing}
                  >
                    <RefreshCw aria-hidden className="h-3.5 w-3.5" />
                    重新加载对话
                  </Button>
                  <Button size="sm" variant="ghost" onClick={dismissPending}>
                    关闭提示
                  </Button>
                </div>
              </InlineAlert>
            ) : phase === 'canceled' ? (
              <InlineAlert tone="info" className="mt-2">
                已请求取消本轮回复，正在同步已保存的内容…
              </InlineAlert>
            ) : null}

            <MessageMeta usage={stream.state.usage} />
            {streamIsActive ? (
              <p className="mt-2 flex items-center gap-1 text-xs text-subtle">
                <StopCircle aria-hidden className="h-3.5 w-3.5" />
                回复进行中，可点击「停止」中断。
              </p>
            ) : null}
          </div>
        </div>
      </div>
    ) : null

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <h1 className="sr-only">对话</h1>
      <header className="flex h-12 shrink-0 items-center gap-2 border-b border-line bg-surface px-2 sm:px-4">
        <Button
          variant="ghost"
          size="icon-sm"
          className="lg:hidden"
          aria-label="打开会话列表"
          onClick={() => setMobileListOpen(true)}
        >
          <PanelLeft aria-hidden className="h-4 w-4" />
        </Button>

        <div className="flex min-w-0 items-center gap-1.5">
          <Bot aria-hidden className="hidden h-4 w-4 shrink-0 text-accent sm:block" />
          <label htmlFor="chat-agent" className="sr-only">
            选择 Agent
          </label>
          <Select
            id="chat-agent"
            aria-label="选择 Agent"
            value={effectiveAgentId}
            onChange={(event) => startNewChat(event.target.value)}
            disabled={!agents.length}
            placeholder={agents.length ? undefined : '暂无 Agent'}
            options={agentOptions}
            className="h-8 w-44 pl-2.5 pr-8 text-xs sm:w-56"
          />
          {effectiveAgent ? (
            <span className="hidden sm:inline">
              <StatusBadge
                label={agentStatus(effectiveAgent.status).label}
                variant={agentStatus(effectiveAgent.status).variant}
              />
            </span>
          ) : null}
        </div>

        {activeConversation ? (
          <div className="ml-2 hidden min-w-0 flex-1 md:block">
            <p className="truncate text-xs text-muted">{activeConversation.title}</p>
          </div>
        ) : (
          <div className="min-w-0 flex-1" />
        )}

        <div className="ml-auto flex items-center gap-1">
          <Button
            variant="secondary"
            size="sm"
            onClick={() => startNewChat()}
            disabled={agents.length === 0}
            title="新建对话"
          >
            <Plus aria-hidden className="h-3.5 w-3.5" />
            <span className="hidden sm:inline">新对话</span>
          </Button>
        </div>
      </header>

      <div className="flex min-h-0 flex-1">
        <aside className="hidden w-72 shrink-0 border-r border-line bg-surface lg:block">
          <ConversationPanel
            conversations={conversations}
            activeId={activeId}
            isLoading={conversationsQuery.isPending}
            error={conversationsQuery.isError ? toApiError(conversationsQuery.error).message : null}
            onRetry={() => void refetchConversations()}
            onSelect={openConversation}
            onNew={() => startNewChat()}
            onDelete={requestDelete}
            onRename={handleRename}
          />
        </aside>

        <section className="flex min-w-0 flex-1 flex-col">
          {agentRevoked ? (
            <div className="mx-auto w-full max-w-3xl px-4 pt-3 sm:px-6">
              <InlineAlert tone="danger" title="无法继续该会话">
                该会话所属的 Agent
                已被撤销访问权限，历史消息仍可查看，但无法继续发送。请联系管理员恢复授权。
              </InlineAlert>
            </div>
          ) : null}

          {agentsQuery.isError ? (
            <PageScroll>
              <ErrorState
                title="Agent 列表加载失败"
                message={toApiError(agentsQuery.error).message}
                onRetry={() => void agentsQuery.refetch()}
              />
            </PageScroll>
          ) : agentsQuery.isPending ? (
            <div className="mx-auto w-full max-w-3xl space-y-4 px-4 py-8">
              <Skeleton className="h-6 w-1/3" />
              <Skeleton className="h-3 w-4/5" />
              <Skeleton className="h-3 w-3/5" />
              <div className="surface-card h-24" />
            </div>
          ) : (
            <>
              <div className="relative flex min-h-0 flex-1 flex-col">
                <div
                  ref={scrollRef}
                  className="scroll-elegant min-h-0 flex-1 overflow-y-auto focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-accent"
                  aria-label="对话消息"
                  role="log"
                  aria-live="polite"
                  tabIndex={0}
                >
                  <div
                    ref={contentRef}
                    className={cn(
                      'mx-auto w-full max-w-3xl px-4 py-6 pb-16 sm:px-6',
                      showTurnNav && 'pr-12 sm:pr-14',
                    )}
                  >
                    {activeId && conversationQuery.isError ? (
                      <ErrorState
                        title="无法加载会话"
                        message={toApiError(conversationQuery.error).message}
                        traceId={toApiError(conversationQuery.error).traceId}
                        onRetry={handleRetryConversation}
                        retryLabel="重新加载"
                      />
                    ) : activeId && conversationQuery.isPending && !pending ? (
                      <div className="space-y-5" role="status" aria-label="会话加载中">
                        <div className="flex justify-end">
                          <Skeleton className="h-14 w-2/5" />
                        </div>
                        <div className="flex gap-3">
                          <Skeleton className="h-7 w-7 rounded-lg" />
                          <div className="flex-1 space-y-2">
                            <Skeleton className="h-3 w-1/4" />
                            <Skeleton className="h-3 w-full" />
                            <Skeleton className="h-3 w-5/6" />
                            <Skeleton className="h-3 w-2/3" />
                          </div>
                        </div>
                      </div>
                    ) : messages.length === 0 &&
                      !pending &&
                      !attachedTurnId &&
                      !serverActiveTurn &&
                      serverQueuedTurns.length === 0 ? (
                      welcome
                    ) : (
                      <div className="space-y-6">
                        {groupedMessages.leadingMessages.map((message) => (
                          <MessageItem key={message.id} message={message} agentName={agentName} />
                        ))}
                        {groupedMessages.turns.map((turn) => (
                          <div key={turn.key} data-turn-index={turn.index} className="space-y-6">
                            {turn.messages.map((message) => (
                              <MessageItem
                                key={message.id}
                                message={message}
                                agentName={agentName}
                              />
                            ))}
                          </div>
                        ))}
                        {serverActiveTurn || serverQueuedTurns.length > 0 ? (
                          <div
                            role="group"
                            className="rounded-xl border border-line bg-surface-muted/50 p-3"
                            aria-label="回合队列"
                          >
                            <p className="text-xs font-medium text-muted">当前会话回合队列</p>
                            <ul className="mt-2 space-y-1.5">
                              {serverActiveTurn ? (
                                <li className="flex items-center gap-2 text-xs">
                                  <StatusBadge label="生成中" variant="accent" />
                                  <span className="min-w-0 flex-1 truncate text-ink">
                                    {serverActiveTurn.text || '（无文本）'}
                                  </span>
                                  <Button
                                    size="sm"
                                    variant="ghost"
                                    loading={cancellingTurnId === serverActiveTurn.turn_id}
                                    onClick={() =>
                                      void handleCancelServerTurn(serverActiveTurn.turn_id)
                                    }
                                  >
                                    停止
                                  </Button>
                                </li>
                              ) : null}
                              {serverQueuedTurns.map((item) => (
                                <li key={item.turn_id} className="flex items-center gap-2 text-xs">
                                  <StatusBadge
                                    label={`排队第 ${item.queue_position} 位`}
                                    variant="warning"
                                  />
                                  <span className="min-w-0 flex-1 truncate text-ink">
                                    {item.text || '（无文本）'}
                                  </span>
                                  <Button
                                    size="sm"
                                    variant="ghost"
                                    loading={cancellingTurnId === item.turn_id}
                                    onClick={() => void handleCancelServerTurn(item.turn_id)}
                                  >
                                    取消
                                  </Button>
                                </li>
                              ))}
                            </ul>
                          </div>
                        ) : null}
                        {pending ? (
                          <div data-turn-index={groupedMessages.turns.length} className="space-y-6">
                            {streamingBlock}
                          </div>
                        ) : (
                          streamingBlock
                        )}
                      </div>
                    )}
                  </div>
                </div>
                <ChatScrollNav
                  turns={navTurns}
                  activeTurnIndex={activeTurnIndex}
                  showBackToBottom={!isAtBottom}
                  onJumpToTurn={jumpToTurn}
                  onBackToBottom={() => {
                    scrollToNewest()
                    focusTranscript()
                  }}
                />
              </div>

              {visiblePendingInput ? (
                <div className="mx-auto w-full max-w-3xl px-4 pb-3 sm:px-6">
                  <InputRequestCard
                    key={visiblePendingInput.id}
                    request={visiblePendingInput}
                    busy={submitting || cancellingInput || streamIsActive}
                    onSubmit={handleInputSubmit}
                    onCancel={handleCancelInput}
                  />
                </div>
              ) : waitingForText ? (
                <div className="mx-auto w-full max-w-3xl px-4 pb-3 sm:px-6">
                  <InlineAlert tone="warning" title="Agent 正在等待你的补充输入">
                    直接在下方回复即可继续同一任务。若不想继续，可以发送
                    `/cancel`（Lark）或删除会话。
                  </InlineAlert>
                </div>
              ) : null}

              <Composer
                value={draft}
                onChange={setDraft}
                onSend={() => void handleSend()}
                onCancel={() => void handleCancel()}
                disabled={
                  !effectiveAgentId || submitting || agentRevoked || Boolean(visiblePendingInput)
                }
                streaming={streamIsActive}
                canCancel={Boolean(stream.state.turnId)}
                cancelling={cancelling}
                agentName={agentName}
                placeholder={
                  visiblePendingInput
                    ? '请先在上方提交确认，或取消任务'
                    : waitingForText
                      ? `回复 ${agentName || 'Agent'} 补充信息…`
                      : effectiveAgentId
                        ? `发送给 ${agentName || 'Agent'}，按 Enter 发送`
                        : '暂无可用 Agent'
                }
              />
            </>
          )}
        </section>
      </div>

      <Modal
        open={mobileListOpen}
        onOpenChange={setMobileListOpen}
        title="会话"
        description="选择已有会话，或新建一段对话。"
        size="md"
        footer={
          <Button
            variant="primary"
            size="sm"
            onClick={() => startNewChat()}
            disabled={agents.length === 0}
          >
            <MessageSquarePlus aria-hidden className="h-3.5 w-3.5" />
            新建对话
          </Button>
        }
      >
        <div className="h-96">
          <ConversationPanel
            conversations={conversations}
            activeId={activeId}
            isLoading={conversationsQuery.isPending}
            error={conversationsQuery.isError ? toApiError(conversationsQuery.error).message : null}
            onRetry={() => void refetchConversations()}
            onSelect={openConversation}
            onNew={() => {
              setMobileListOpen(false)
              startNewChat()
            }}
            onDelete={requestDelete}
            onRename={handleRename}
            showHeader={false}
          />
        </div>
      </Modal>

      <ConfirmDialog
        open={Boolean(deleteTarget)}
        onOpenChange={(open) => {
          if (!open) setDeleteTarget(null)
        }}
        title="删除会话"
        description={`确定删除「${deleteTarget?.title ?? ''}」吗？该会话及其消息将被永久删除，且无法恢复。`}
        confirmLabel="删除"
        destructive
        loading={deleteMutation.isPending}
        onConfirm={() => {
          if (deleteTarget) deleteMutation.mutate(deleteTarget.id)
        }}
      />
    </div>
  )
}
