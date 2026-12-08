import { Coins, ChevronDown, FileText, Wrench } from 'lucide-react'
import type { Artifact, ToolCall, Usage } from '../../lib/schemas'
import { formatDateTime, formatDuration, formatNumber } from '../../lib/format'
import { toolSource, toolStatus, usageSourceLabel } from '../../lib/labels'
import { cn } from '../../lib/utils'
import { Badge, StatusBadge } from '../ui/Badge'
import { TraceId } from '../ui/Copy'

export function UsageBadge({ usage }: { usage: Usage | null }) {
  if (!usage) return null
  const unknown = usage.source !== 'reported' || usage.total_tokens === 0
  return (
    <Badge
      variant={unknown ? 'neutral' : 'accent'}
      title={`输入 ${formatNumber(usage.input_tokens)} · 输出 ${formatNumber(
        usage.output_tokens,
      )} · 来源：${usageSourceLabel(usage.source)}`}
    >
      <Coins aria-hidden className="h-3 w-3" />
      {unknown ? '用量未上报' : `${formatNumber(usage.total_tokens)} tokens`}
    </Badge>
  )
}

export function ToolTimeline({
  tools,
  live = false,
}: {
  tools: ToolCall[]
  live?: boolean
}) {
  if (!tools.length) return null
  return (
    <details
      className="group my-2 rounded-lg border border-line bg-surface-muted/50"
      open={live || undefined}
    >
      <summary className="flex cursor-pointer list-none items-center gap-2 rounded-lg px-3 py-2 text-xs font-medium text-muted hover:text-ink focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent [&::-webkit-details-marker]:hidden">
        <Wrench aria-hidden className="h-3.5 w-3.5" />
        工具调用 · {tools.length}
        <ChevronDown
          aria-hidden
          className="ml-auto h-3.5 w-3.5 transition-transform group-open:rotate-180"
        />
      </summary>
      <ul className="space-y-0 divide-y divide-line border-t border-line">
        {tools.map((tool, index) => {
          const status = toolStatus(tool.status)
          return (
            <li
              key={`${tool.name}-${index}`}
              className="flex flex-wrap items-center gap-2 px-3 py-2 text-xs"
            >
              <span
                aria-hidden
                className={cn(
                  'h-1.5 w-1.5 shrink-0 rounded-full',
                  status.variant === 'success'
                    ? 'bg-success'
                    : status.variant === 'danger'
                      ? 'bg-danger'
                      : status.variant === 'accent'
                        ? 'bg-accent'
                        : 'bg-subtle',
                )}
              />
              <code className="font-mono font-medium text-ink">{tool.name}</code>
              {tool.source ? <Badge variant="outline">{toolSource(tool.source)}</Badge> : null}
              <StatusBadge label={status.label} variant={status.variant} dot={false} />
              {tool.duration_ms !== null ? (
                <span className="text-subtle">{formatDuration(tool.duration_ms)}</span>
              ) : null}
            </li>
          )
        })}
      </ul>
    </details>
  )
}

export function ArtifactList({ artifacts }: { artifacts: Artifact[] }) {
  if (!artifacts.length) return null
  return (
    <ul className="my-2 space-y-2">
      {artifacts.map((artifact, index) => (
        <li
          key={`${artifact.name}-${artifact.url}-${index}`}
          className="rounded-lg border border-line bg-surface px-3 py-2"
        >
          <div className="flex items-center gap-2 text-xs font-medium text-ink">
            <FileText aria-hidden className="h-3.5 w-3.5 text-accent" />
            {artifact.name || '产物'}
            {artifact.mime ? <Badge variant="outline">{artifact.mime}</Badge> : null}
          </div>
          {artifact.text ? (
            <pre className="mt-2 max-h-64 overflow-auto whitespace-pre-wrap break-words rounded-md bg-surface-muted p-2 font-mono text-xs text-muted">
              {artifact.text}
            </pre>
          ) : null}
          {artifact.url ? (
            <a
              href={artifact.url}
              target="_blank"
              rel="noreferrer noopener"
              className="mt-1 inline-flex break-all text-xs text-accent underline underline-offset-2 hover:text-accent-strong focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent"
            >
              {artifact.url}
            </a>
          ) : null}
        </li>
      ))}
    </ul>
  )
}

export function MessageMeta({
  usage,
  traceId,
  createdAt,
  className,
}: {
  usage?: Usage | null
  traceId?: string
  createdAt?: string | null
  className?: string
}) {
  return (
    <div
      className={cn(
        'mt-2 flex flex-wrap items-center gap-x-3 gap-y-1.5 text-xs text-subtle',
        className,
      )}
    >
      {usage ? <UsageBadge usage={usage} /> : null}
      {traceId ? <TraceId traceId={traceId} /> : null}
      {createdAt ? (
        <time dateTime={createdAt} className="text-subtle" title={createdAt}>
          {formatDateTime(createdAt)}
        </time>
      ) : null}
    </div>
  )
}
