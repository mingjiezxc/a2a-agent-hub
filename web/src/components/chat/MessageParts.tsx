import { Coins, ChevronDown, FileText, Lightbulb, Wrench } from 'lucide-react'
import type { Artifact, ToolCall, Usage } from '../../lib/schemas'
import { formatDateTime, formatDuration, formatNumber } from '../../lib/format'
import { toolSource, toolStatus, usageSourceLabel } from '../../lib/labels'
import { cn } from '../../lib/utils'
import { Badge, StatusBadge } from '../ui/Badge'
import { TraceId } from '../ui/Copy'

type ToolPayload = ToolCall['args']

function formatToolPayload(payload: ToolPayload): string | null {
  if (payload === undefined || payload === null) return null
  if (typeof payload === 'string') return payload
  try {
    return JSON.stringify(payload, null, 2)
  } catch {
    return String(payload)
  }
}

function ToolPayloadBlock({ label, payload }: { label: string; payload: ToolPayload }) {
  const text = formatToolPayload(payload)
  if (text === null || text === '') return null
  return (
    <div className="mt-1.5">
      <p className="text-[11px] font-medium text-subtle">{label}</p>
      <pre
        tabIndex={0}
        role="region"
        aria-label={`${label}内容`}
        className="mt-1 max-h-96 overflow-auto whitespace-pre-wrap break-words rounded-md bg-surface p-2 font-mono text-xs leading-5 text-muted"
      >
        {text}
      </pre>
    </div>
  )
}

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

function ToolList({ tools }: { tools: ToolCall[] }) {
  return (
    <ul className="space-y-0 divide-y divide-line border-t border-line">
      {tools.map((tool, index) => {
        const status = toolStatus(tool.status)
        return (
          <li key={tool.id || `${tool.name}-${index}`} className="text-xs">
            <div className="flex flex-wrap items-center gap-2 px-3 py-2">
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
            </div>
            <ToolDetail tool={tool} />
          </li>
        )
      })}
    </ul>
  )
}

// Native details keeps collapsed reasoning and tool payloads searchable by
// "Find in page" and accessible to assistive technology (search-hidden-content).
function ToolDetail({ tool }: { tool: ToolCall }) {
  const hasArgs = Boolean(formatToolPayload(tool.args))
  const hasResult = Boolean(formatToolPayload(tool.result))
  const hasError = Boolean(tool.error)
  if (!hasArgs && !hasResult && !hasError) return null
  return (
    <details className="border-t border-line bg-surface-muted/30">
      <summary className="cursor-pointer list-none px-3 py-1.5 text-[11px] font-medium text-subtle hover:text-ink [&::-webkit-details-marker]:hidden">
        查看入参与结果
      </summary>
      <div className="px-3 pb-2">
        <ToolPayloadBlock label="入参" payload={tool.args} />
        <ToolPayloadBlock label="结果" payload={tool.result} />
        {hasError ? (
          <div className="mt-1.5">
            <p className="text-[11px] font-medium text-danger">错误</p>
            <pre
              tabIndex={0}
              role="region"
              aria-label="工具调用错误"
              className="mt-1 max-h-96 overflow-auto whitespace-pre-wrap break-words rounded-md bg-surface p-2 font-mono text-xs leading-5 text-danger"
            >
              {tool.error}
            </pre>
          </div>
        ) : null}
      </div>
    </details>
  )
}

/**
 * Process panel showing the agent's full reasoning stream and tool calls. It
 * starts collapsed both live and in history (the live badge marks streaming
 * activity) so running tools do not push the answer down; readers can expand
 * it to inspect the same information. Unlike the Lark card, the web console
 * applies no byte or item budget to the reasoning stream or the number of tool
 * rows.
 */
export function TurnActivity({
  thoughts,
  tools,
  live = false,
}: {
  thoughts?: string
  tools: ToolCall[]
  live?: boolean
}) {
  const hasThoughts = Boolean(thoughts?.trim())
  const hasTools = tools.length > 0
  if (!hasThoughts && !hasTools) return null
  let summary: string
  if (hasThoughts && hasTools) {
    summary = `思考与工具过程 · ${tools.length} 个工具`
  } else if (hasThoughts) {
    summary = '思考过程'
  } else {
    summary = `工具调用 · ${tools.length}`
  }
  return (
    <details
      className="group my-2 rounded-lg border border-line bg-surface-muted/50"
    >
      <summary className="flex cursor-pointer list-none items-center gap-2 rounded-lg px-3 py-2 text-xs font-medium text-muted hover:text-ink focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent [&::-webkit-details-marker]:hidden">
        <Lightbulb aria-hidden className="h-3.5 w-3.5" />
        {summary}
        {live ? <StatusBadge label="实时" variant="accent" dot={false} /> : null}
        <ChevronDown
          aria-hidden
          className="ml-auto h-3.5 w-3.5 transition-transform group-open:rotate-180"
        />
      </summary>
      {hasThoughts ? (
        <div className="border-t border-line px-3 py-2">
          <p className="mb-1 flex items-center gap-1 text-[11px] font-medium text-subtle">
            <Lightbulb aria-hidden className="h-3 w-3" />
            思考
          </p>
          <p className="whitespace-pre-wrap break-words text-xs leading-5 text-muted">
            {thoughts}
          </p>
        </div>
      ) : null}
      {hasTools ? (
        <div className={hasThoughts ? 'border-t border-line' : ''}>
          <p className="flex items-center gap-1 px-3 pt-2 text-[11px] font-medium text-subtle">
            <Wrench aria-hidden className="h-3 w-3" />
            工具调用 · {tools.length}
          </p>
          <ToolList tools={tools} />
        </div>
      ) : null}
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
            <pre
              tabIndex={0}
              role="region"
              aria-label={`产物 ${artifact.name || '内容'}`}
              className="mt-2 max-h-64 overflow-auto whitespace-pre-wrap break-words rounded-md bg-surface-muted p-2 font-mono text-xs text-muted"
            >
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
