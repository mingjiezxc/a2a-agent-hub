import { useMemo, useState } from 'react'
import { Check, MessageSquarePlus, Pencil, Search, Trash2, X } from 'lucide-react'
import type { Conversation } from '../../lib/schemas'
import { formatRelativeTime } from '../../lib/format'
import { sourceLabel } from '../../lib/labels'
import { cn } from '../../lib/utils'
import { Button } from '../ui/Button'
import { EmptyState, Skeleton } from '../ui/Feedback'
import { InlineAlert } from '../ui/Feedback'

export function ConversationPanel({
  conversations,
  activeId,
  isLoading,
  error,
  onRetry,
  onSelect,
  onNew,
  onDelete,
  onRename,
  showHeader = true,
}: {
  conversations: Conversation[]
  activeId: string
  isLoading: boolean
  error: string | null
  onRetry: () => void
  onSelect: (conversation: Conversation) => void
  onNew: () => void
  onDelete: (conversation: Conversation) => void
  /** Resolves true when the rename was persisted; false keeps the editor open. */
  onRename: (conversation: Conversation, title: string) => Promise<boolean>
  showHeader?: boolean
}) {
  const [query, setQuery] = useState('')
  const [renamingId, setRenamingId] = useState<string | null>(null)
  const [renameDraft, setRenameDraft] = useState('')
  const [renameError, setRenameError] = useState('')
  const [renaming, setRenaming] = useState(false)

  function startRename(conversation: Conversation) {
    setRenamingId(conversation.id)
    setRenameDraft(conversation.title)
    setRenameError('')
  }

  function cancelRename() {
    setRenamingId(null)
    setRenameDraft('')
    setRenameError('')
  }

  async function commitRename(conversation: Conversation) {
    const title = renameDraft.trim()
    if (!title) {
      setRenameError('请输入会话标题')
      return
    }
    if (title === conversation.title) {
      cancelRename()
      return
    }
    setRenaming(true)
    const ok = await onRename(conversation, title)
    setRenaming(false)
    if (ok) cancelRename()
  }

  const filtered = useMemo(() => {
    const keyword = query.trim().toLowerCase()
    if (!keyword) return conversations
    return conversations.filter((conversation) => {
      const haystack = `${conversation.title} ${conversation.agent_name} ${conversation.last_message}`.toLowerCase()
      return haystack.includes(keyword)
    })
  }, [conversations, query])

  return (
    <div className="flex h-full min-h-0 flex-col">
      {showHeader ? (
        <div className="flex h-12 shrink-0 items-center justify-between gap-2 border-b border-line px-3">
          <p className="text-sm font-semibold text-ink">会话</p>
          <Button size="icon-sm" variant="ghost" aria-label="新建对话" onClick={onNew}>
            <MessageSquarePlus aria-hidden className="h-4 w-4" />
          </Button>
        </div>
      ) : null}

      <div className="shrink-0 px-3 py-2.5">
        <div className="relative">
          <Search
            aria-hidden
            className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-subtle"
          />
          <input
            type="search"
            value={query}
            onChange={(event) => setQuery(event.target.value)}
            placeholder="搜索会话"
            aria-label="搜索会话"
            className="field-input h-8 pl-8 pr-2 text-xs"
          />
        </div>
      </div>

      <div className="scroll-elegant min-h-0 flex-1 overflow-y-auto px-2 pb-3">
        {isLoading ? (
          <div className="space-y-2 p-1" role="status" aria-label="会话加载中">
            {Array.from({ length: 5 }, (_, index) => (
              <div key={index} className="space-y-2 rounded-lg p-2.5">
                <Skeleton className="h-3.5 w-4/5" />
                <Skeleton className="h-3 w-1/2" />
              </div>
            ))}
          </div>
        ) : error ? (
          <InlineAlert
            tone="danger"
            className="m-1"
            action={
              <Button size="sm" variant="secondary" onClick={onRetry}>
                重试
              </Button>
            }
          >
            {error}
          </InlineAlert>
        ) : filtered.length === 0 ? (
          <EmptyState
            icon={MessageSquarePlus}
            title={query ? '没有匹配的会话' : '还没有会话'}
            description={query ? '换个关键词试试。' : '选择 Agent 开始第一段对话。'}
            action={
              query ? undefined : (
                <Button size="sm" variant="primary" onClick={onNew}>
                  新建对话
                </Button>
              )
            }
            className="px-2 py-8"
          />
        ) : (
          <ul className="space-y-0.5">
            {filtered.map((conversation) => {
              const selected = conversation.id === activeId
              const isRenaming = renamingId === conversation.id
              return (
                <li key={conversation.id} className="group relative">
                  {isRenaming ? (
                    <div className="rounded-lg bg-accent-soft px-2 py-2">
                      <input
                        autoFocus
                        value={renameDraft}
                        onChange={(event) => {
                          setRenameDraft(event.target.value)
                          setRenameError('')
                        }}
                        onKeyDown={(event) => {
                          if (event.key === 'Enter') {
                            event.preventDefault()
                            if (
                              event.nativeEvent.isComposing ||
                              event.nativeEvent.keyCode === 229
                            ) {
                              return
                            }
                            void commitRename(conversation)
                          } else if (event.key === 'Escape') {
                            if (
                              event.nativeEvent.isComposing ||
                              event.nativeEvent.keyCode === 229
                            ) {
                              return
                            }
                            event.preventDefault()
                            cancelRename()
                          }
                        }}
                        aria-label="会话标题"
                        aria-invalid={Boolean(renameError)}
                        disabled={renaming}
                        className="field-input h-8 w-full text-sm"
                      />
                      <div className="mt-1 flex items-center gap-1">
                        <button
                          type="button"
                          aria-label="保存重命名"
                          onClick={() => void commitRename(conversation)}
                          disabled={renaming}
                          className="inline-flex h-6 w-6 items-center justify-center rounded-md text-accent transition-colors hover:bg-surface focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent"
                        >
                          <Check aria-hidden className="h-3.5 w-3.5" />
                        </button>
                        <button
                          type="button"
                          aria-label="取消重命名"
                          onClick={cancelRename}
                          disabled={renaming}
                          className="inline-flex h-6 w-6 items-center justify-center rounded-md text-muted transition-colors hover:bg-surface hover:text-ink focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent"
                        >
                          <X aria-hidden className="h-3.5 w-3.5" />
                        </button>
                        {renameError ? (
                          <span role="alert" className="text-xs text-danger">
                            {renameError}
                          </span>
                        ) : null}
                      </div>
                    </div>
                  ) : (
                    <>
                      <button
                        type="button"
                        onClick={() => onSelect(conversation)}
                        className={cn(
                          'w-full rounded-lg px-2.5 py-2.5 pr-16 text-left transition-colors',
                          'focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent',
                          selected
                            ? 'bg-accent-soft text-ink'
                            : 'text-ink hover:bg-surface-muted',
                        )}
                        aria-current={selected ? 'true' : undefined}
                      >
                        <span className="block truncate text-sm font-medium">
                          {conversation.title}
                        </span>
                        <span className="mt-1 flex items-center gap-1.5 text-xs text-subtle">
                          <span className="truncate">{conversation.agent_name || '未知 Agent'}</span>
                          <span aria-hidden>·</span>
                          <time dateTime={conversation.updated_at ?? undefined}>
                            {formatRelativeTime(conversation.updated_at)}
                          </time>
                        </span>
                        {conversation.active_turn || conversation.queued_turns.length > 0 ? (
                          <span className="mt-1 flex flex-wrap items-center gap-1 text-[11px]">
                            {conversation.active_turn ? (
                              <span className="rounded-full bg-accent-soft px-1.5 py-0.5 text-accent">
                                生成中
                              </span>
                            ) : null}
                            {conversation.queued_turns.length > 0 ? (
                              <span className="rounded-full bg-warning-soft px-1.5 py-0.5 text-warning">
                                排队 {conversation.queued_turns.length}
                              </span>
                            ) : null}
                          </span>
                        ) : null}
                        {conversation.last_message ? (
                          <span className="mt-1 block truncate text-xs text-muted">
                            {conversation.last_message}
                          </span>
                        ) : null}
                        {conversation.source !== 'web' ? (
                          <span className="sr-only">来源：{sourceLabel(conversation.source)}</span>
                        ) : null}
                      </button>
                      <button
                        type="button"
                        onClick={(event) => {
                          event.stopPropagation()
                          startRename(conversation)
                        }}
                        aria-label={`重命名会话：${conversation.title}`}
                        title="重命名会话"
                        className="absolute right-8 top-2 inline-flex h-7 w-7 items-center justify-center rounded-md text-subtle opacity-100 transition-opacity hover:bg-surface-muted hover:text-ink focus-visible:opacity-100 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent sm:opacity-0 sm:group-hover:opacity-100"
                      >
                        <Pencil aria-hidden className="h-3.5 w-3.5" />
                      </button>
                      <button
                        type="button"
                        onClick={(event) => {
                          event.stopPropagation()
                          onDelete(conversation)
                        }}
                        aria-label={`删除会话：${conversation.title}`}
                        title="删除会话"
                        className="absolute right-1.5 top-2 inline-flex h-7 w-7 items-center justify-center rounded-md text-subtle opacity-100 transition-opacity hover:bg-danger-soft hover:text-danger focus-visible:opacity-100 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-danger sm:opacity-0 sm:group-hover:opacity-100"
                      >
                        <Trash2 aria-hidden className="h-3.5 w-3.5" />
                      </button>
                    </>
                  )}
                </li>
              )
            })}
          </ul>
        )}
      </div>
    </div>
  )
}
