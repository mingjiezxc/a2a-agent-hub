import { Bot, FileText, Image as ImageIcon, Paperclip } from 'lucide-react'
import type { AttachmentPart, ChatMessage } from '../../lib/schemas'
import { attachmentPartSchema, findHitlPart } from '../../lib/schemas'
import { formatBytes, formatDateTime } from '../../lib/format'
import { cn } from '../../lib/utils'
import { ChatMarkdown } from './Markdown'
import { MessageMeta, TurnActivity } from './MessageParts'
import { InlineAlert } from '../ui/Feedback'
import { ResolvedInputCard } from './ResolvedInputCard'

/** Parses attachment entries out of the loose `parts` payload, ignoring anything malformed. */
function parseAttachmentParts(parts: unknown): AttachmentPart[] {
  if (!Array.isArray(parts)) return []
  const out: AttachmentPart[] = []
  for (const item of parts) {
    if (!item || typeof item !== 'object') continue
    const parsed = attachmentPartSchema.safeParse(item)
    if (parsed.success && parsed.data.id) out.push(parsed.data)
  }
  return out
}

function safeAttachmentHref(att: AttachmentPart): string {
  const fallback = `/api/attachments/${encodeURIComponent(att.id)}/content`
  if (!att.url) return fallback
  if (att.url.startsWith('/api/attachments/') || /^https?:\/\//i.test(att.url)) return att.url
  return fallback
}

function attachmentKindLabel(kind: string): string {
  switch (kind) {
    case 'image':
      return '图片'
    case 'video':
      return '视频'
    case 'video_cover':
      return '视频封面'
    case 'audio':
      return '音频'
    default:
      return '文件'
  }
}

function AttachmentList({ attachments }: { attachments: AttachmentPart[] }) {
  if (!attachments.length) return null
  return (
    <ul className="mt-2 space-y-1.5" aria-label="附件">
      {attachments.map((att) => {
        const href = safeAttachmentHref(att)
        const Icon = att.kind === 'image' || att.kind === 'video_cover' ? ImageIcon : FileText
        return (
          <li
            key={att.id}
            className="flex items-center gap-2 rounded-lg border border-line bg-surface px-2.5 py-1.5 text-xs"
          >
            <Icon aria-hidden className="h-3.5 w-3.5 shrink-0 text-accent" />
            <a
              href={href}
              target="_blank"
              rel="noreferrer noopener"
              className="min-w-0 flex-1 truncate font-medium text-ink underline underline-offset-2 hover:text-accent focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent"
              title={att.name || '附件'}
            >
              {att.name || '附件'}
            </a>
            <span className="shrink-0 text-subtle">{attachmentKindLabel(att.kind)}</span>
            {att.mime ? <span className="hidden shrink-0 font-mono text-subtle sm:inline">{att.mime}</span> : null}
            {att.size_bytes > 0 ? (
              <span className="shrink-0 text-subtle">{formatBytes(att.size_bytes)}</span>
            ) : null}
          </li>
        )
      })}
    </ul>
  )
}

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
    const attachments = parseAttachmentParts(message.parts)
    const hitl = findHitlPart(message.parts)
    if (hitl) {
      return (
        <div className="flex flex-col items-end gap-1">
          <ResolvedInputCard part={hitl} />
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
      <div className="flex flex-col items-end gap-1">
        <div className="max-w-2xl whitespace-pre-wrap break-words rounded-2xl rounded-br-md bg-accent-soft px-4 py-2.5 text-sm leading-6 text-ink">
          {message.content || (attachments.length ? null : '（空消息）')}
          {attachments.length ? (
            <div className="flex items-center gap-1 text-xs font-medium text-muted">
              <Paperclip aria-hidden className="h-3.5 w-3.5" />
              <span>{attachments.length} 个附件</span>
            </div>
          ) : null}
          <AttachmentList attachments={attachments} />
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

  const hasFailure = Boolean(message.error_code || message.error_message)
  const showEmptyReply = !message.content && !hasFailure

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
        ) : null}
        {showEmptyReply ? (
          <p className={cn('text-sm text-subtle')}>（空回复）</p>
        ) : null}
        {hasFailure ? (
          <InlineAlert tone="danger" title="本轮回复失败" className="mt-2">
            {message.error_code ? (
              <p>
                错误码：<code className="font-mono">{message.error_code}</code>
              </p>
            ) : null}
            <p>原因：{message.error_message || '未记录失败原因'}</p>
          </InlineAlert>
        ) : null}
        <TurnActivity thoughts={message.thoughts} tools={message.tools} />
        <MessageMeta usage={message.usage} traceId={message.trace_id} />
      </div>
    </div>
  )
}
