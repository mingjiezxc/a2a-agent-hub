import { Bot } from 'lucide-react'
import type { ChatMessage } from '../../lib/schemas'
import { formatDateTime } from '../../lib/format'
import { cn } from '../../lib/utils'
import { ChatMarkdown } from './Markdown'
import { MessageMeta, ToolTimeline } from './MessageParts'

export function MessageItem({
  message,
  agentName,
}: {
  message: ChatMessage
  agentName: string
}) {
  if (message.role === 'system') {
    return (
      <div className="flex justify-center">
        <p className="rounded-full bg-surface-muted px-3 py-1 text-xs text-muted">
          {message.content}
        </p>
      </div>
    )
  }

  if (message.role === 'user') {
    return (
      <div className="flex flex-col items-end gap-1">
        <div className="max-w-2xl whitespace-pre-wrap break-words rounded-2xl rounded-br-md bg-accent-soft px-4 py-2.5 text-sm leading-6 text-ink">
          {message.content || '（空消息）'}
        </div>
        <time
          dateTime={message.created_at ?? undefined}
          className="text-xs text-subtle"
        >
          {formatDateTime(message.created_at)}
        </time>
      </div>
    )
  }

  return (
    <div className="flex gap-3">
      <span
        aria-hidden
        className="mt-0.5 flex h-7 w-7 shrink-0 items-center justify-center rounded-lg bg-accent-soft text-accent"
      >
        <Bot className="h-3.5 w-3.5" />
      </span>
      <div className="min-w-0 flex-1">
        <div className="mb-1.5 flex items-center gap-2">
          <span className="truncate text-xs font-medium text-ink">
            {agentName || 'Agent'}
          </span>
          <time dateTime={message.created_at ?? undefined} className="text-xs text-subtle">
            {formatDateTime(message.created_at)}
          </time>
        </div>
        {message.content ? (
          <ChatMarkdown content={message.content} />
        ) : (
          <p className={cn('text-sm text-subtle')}>（空回复）</p>
        )}
        <ToolTimeline tools={message.tools} />
        <MessageMeta usage={message.usage} traceId={message.trace_id} />
      </div>
    </div>
  )
}
