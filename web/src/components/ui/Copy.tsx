import { useEffect, useRef, useState } from 'react'
import { Check, Copy, ExternalLink } from 'lucide-react'
import { copyText } from '../../lib/clipboard'
import { truncateMiddle } from '../../lib/format'
import { grafanaTraceURL } from '../../lib/local-config'
import { cn } from '../../lib/utils'
import { useToast } from './Toast'

export function CopyButton({
  value,
  label = '复制',
  copiedLabel = '已复制',
  size = 'icon-sm',
  className,
  showLabel = false,
}: {
  value: string
  label?: string
  copiedLabel?: string
  size?: 'icon-sm' | 'sm'
  className?: string
  showLabel?: boolean
}) {
  const [copied, setCopied] = useState(false)
  const timer = useRef<ReturnType<typeof setTimeout> | null>(null)
  const { notify } = useToast()

  useEffect(() => {
    return () => {
      if (timer.current) clearTimeout(timer.current)
    }
  }, [])

  async function handleCopy() {
    const ok = await copyText(value)
    if (!ok) {
      notify({ title: '复制失败', description: '请手动选择并复制内容', variant: 'error' })
      return
    }
    setCopied(true)
    if (timer.current) clearTimeout(timer.current)
    timer.current = setTimeout(() => setCopied(false), 1800)
  }

  return (
    <button
      type="button"
      onClick={() => void handleCopy()}
      aria-label={copied ? copiedLabel : label}
      title={copied ? copiedLabel : label}
      className={cn(
        'inline-flex items-center justify-center gap-1.5 rounded-md text-muted transition-colors hover:bg-surface-muted hover:text-ink',
        'focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent focus-visible:ring-offset-2 focus-visible:ring-offset-surface',
        size === 'sm' ? 'h-7 px-2 text-xs' : 'h-7 w-7',
        className,
      )}
    >
      {copied ? (
        <Check aria-hidden className="h-3.5 w-3.5 text-success" />
      ) : (
        <Copy aria-hidden className="h-3.5 w-3.5" />
      )}
      {showLabel ? <span>{copied ? copiedLabel : label}</span> : null}
    </button>
  )
}

export function CopyableValue({
  value,
  label,
  className,
  size = 'sm',
}: {
  value: string
  label?: string
  className?: string
  size?: 'sm' | 'md'
}) {
  if (!value) {
    return <span className="text-xs text-subtle">—</span>
  }
  return (
    <span
      className={cn(
        'inline-flex min-w-0 max-w-full items-center gap-1 rounded-md border border-line bg-surface-muted/70 py-0.5 pl-2 pr-1',
        className,
      )}
    >
      <code
        className={cn(
          'min-w-0 truncate font-mono text-muted',
          size === 'sm' ? 'text-xs' : 'text-sm',
        )}
        title={value}
      >
        {value}
      </code>
      <CopyButton value={value} label={label ?? '复制'} />
    </span>
  )
}

export function TraceId({ traceId, className }: { traceId: string; className?: string }) {
  if (!traceId) return <span className="text-xs text-subtle">—</span>
  const url = grafanaTraceURL(traceId)
  return (
    <span className={cn('inline-flex items-center gap-1', className)}>
      <code className="font-mono text-xs text-muted" title={traceId}>
        {truncateMiddle(traceId, 8, 6)}
      </code>
      <CopyButton value={traceId} label="复制 Trace ID" />
      {url ? (
        <a
          href={url}
          target="_blank"
          rel="noreferrer noopener"
          aria-label="在 Grafana 中查看该 Trace"
          title="在 Grafana 中查看该 Trace"
          className="inline-flex h-7 w-7 items-center justify-center rounded-md text-muted transition-colors hover:bg-surface-muted hover:text-ink focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent"
        >
          <ExternalLink aria-hidden className="h-3.5 w-3.5" />
        </a>
      ) : null}
    </span>
  )
}
