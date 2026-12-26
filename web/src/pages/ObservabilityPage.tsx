import { useState } from 'react'
import { Link } from 'react-router-dom'
import { useQuery } from '@tanstack/react-query'
import {
  Activity,
  Coins,
  ExternalLink,
  Gauge,
  MessageSquare,
  RotateCcw,
  Wrench,
} from 'lucide-react'
import { apiRequest, toApiError } from '../lib/api'
import {
  usageQueryParams,
  usageQueryString,
  type UsageFilterValues,
} from '../lib/audit'
import { queryKeys } from '../lib/query-keys'
import {
  agentListSchema,
  usageEventListSchema,
  usageSummarySchema,
  type UsageEvent,
} from '../lib/schemas'
import {
  endOfDayISO,
  formatCompactNumber,
  formatCoverage,
  formatDateTime,
  formatDuration,
  formatNumber,
  rangeForPreset,
  startOfDayISO,
  toDateInputValue,
} from '../lib/format'
import { getGrafanaBaseURL } from '../lib/local-config'
import { TraceId } from '../components/ui/Copy'
import { Badge } from '../components/ui/Badge'
import { Button, buttonClasses } from '../components/ui/Button'
import { EmptyState, ErrorState, InlineAlert, Skeleton } from '../components/ui/Feedback'
import { Input, Select } from '../components/ui/Field'
import { PageHeader, PageScroll, SectionHeader, StatCard, TableWrap } from '../components/ui/Surface'

type Preset = '24h' | '7d' | '30d' | 'all' | 'custom'

const PRESETS: { value: Preset; label: string }[] = [
  { value: '24h', label: '近 24 小时' },
  { value: '7d', label: '近 7 天' },
  { value: '30d', label: '近 30 天' },
  { value: 'all', label: '全部时间' },
  { value: 'custom', label: '自定义' },
]

// Module-level defaults keep render pure (no Date.now() during render).
const DEFAULT_CUSTOM_TO = toDateInputValue()
const DEFAULT_CUSTOM_FROM = toDateInputValue(new Date(Date.now() - 7 * 86_400_000))
const INITIAL_FILTERS: UsageFilterValues = (() => {
  const range = rangeForPreset('7d')
  return {
    from: range.from ?? '',
    to: range.to ?? '',
    agentId: 'all',
    userId: 'all',
  }
})()

function Bar({ value, max }: { value: number; max: number }) {
  const width = max > 0 ? Math.max(2, Math.round((value / max) * 100)) : 0
  return (
    <div className="h-1.5 w-full min-w-16 overflow-hidden rounded-full bg-surface-muted" aria-hidden>
      <div className="h-full rounded-full bg-accent" style={{ width: `${width}%` }} />
    </div>
  )
}

function eventDescription(event: UsageEvent): { kind: string; detail: string } {
  if (event.tool_name || event.kind === 'tool_call') {
    return {
      kind: '工具调用',
      detail: `${event.tool_name || '工具'} · ${event.status || '—'}${
        event.duration_ms !== null ? ` · ${formatDuration(event.duration_ms)}` : ''
      }`,
    }
  }
  return {
    kind: '对话用量',
    detail: `${formatNumber(event.total_tokens)} tokens（入 ${formatNumber(
      event.input_tokens,
    )} / 出 ${formatNumber(event.output_tokens)}）`,
  }
}

export default function ObservabilityPage() {
  const [preset, setPreset] = useState<Preset>('7d')
  const [filters, setFilters] = useState<UsageFilterValues>(INITIAL_FILTERS)
  const [customFrom, setCustomFrom] = useState(DEFAULT_CUSTOM_FROM)
  const [customTo, setCustomTo] = useState(DEFAULT_CUSTOM_TO)

  const agentsQuery = useQuery({
    queryKey: queryKeys.agents,
    queryFn: ({ signal }) => apiRequest('/api/agents', { schema: agentListSchema, signal }),
  })

  const summaryQueryString = usageQueryString(filters)
  const summaryParams = usageQueryParams(filters)
  const summaryQuery = useQuery({
    queryKey: queryKeys.usageSummary(summaryQueryString),
    queryFn: ({ signal }) =>
      apiRequest('/api/usage/summary', {
        schema: usageSummarySchema,
        query: summaryParams,
        signal,
      }),
  })

  const eventsParams = usageQueryParams(filters, { limit: 50 })
  const eventsQueryString = usageQueryString(filters, { limit: 50 })
  const eventsQuery = useQuery({
    queryKey: queryKeys.usageEvents(eventsQueryString),
    queryFn: ({ signal }) =>
      apiRequest('/api/usage/events', {
        schema: usageEventListSchema,
        query: eventsParams,
        signal,
      }),
  })

  const summary = summaryQuery.data
  const events = eventsQuery.data ?? []
  const agents = agentsQuery.data ?? []
  const grafanaBase = getGrafanaBaseURL()

  const agentOptions = [
    { value: 'all', label: '全部 Agent' },
    ...agents.map((agent) => ({ value: agent.id, label: agent.name || agent.id })),
  ]

  function applyPreset(next: Preset) {
    setPreset(next)
    if (next === 'custom') return
    const range = rangeForPreset(next)
    setFilters({
      from: range.from ?? '',
      to: range.to ?? '',
      agentId: filters.agentId,
      userId: 'all',
    })
  }

  function applyCustomRange() {
    setFilters({
      from: startOfDayISO(customFrom) ?? '',
      to: endOfDayISO(customTo) ?? '',
      agentId: filters.agentId,
      userId: 'all',
    })
  }

  function changeAgent(agentId: string) {
    setFilters((current) => ({ ...current, agentId }))
  }

  const coverage = summary ? formatCoverage(summary.reported_turns, summary.turns) : '—'
  const maxAgentTurns = Math.max(1, ...(summary?.by_agent.map((row) => row.turns) ?? [0]))
  const maxToolCalls = Math.max(1, ...(summary?.by_tool.map((row) => row.calls) ?? [0]))

  return (
    <PageScroll>
      <PageHeader
        title="可观测"
        description="按 Agent、用户与工具聚合对话轮次、Token 用量与工具调用。数据来自 OTLP 与 Agent 上报。"
        actions={
          <>
            {grafanaBase ? (
              <a
                href={grafanaBase}
                target="_blank"
                rel="noreferrer noopener"
                className={buttonClasses('secondary', 'md')}
              >
                <ExternalLink aria-hidden className="h-4 w-4" />
                Grafana
              </a>
            ) : (
              <Link to="/settings" className={buttonClasses('secondary', 'md')}>
                配置 Grafana
              </Link>
            )}
            <Button
              variant="secondary"
              onClick={() => {
                void summaryQuery.refetch()
                void eventsQuery.refetch()
              }}
              loading={
                (summaryQuery.isFetching || eventsQuery.isFetching) &&
                !summaryQuery.isPending &&
                !eventsQuery.isPending
              }
            >
              <RotateCcw aria-hidden className="h-4 w-4" />
              刷新
            </Button>
          </>
        }
      />

      <div className="surface-card mt-4 p-3">
        <div className="flex flex-wrap items-end gap-3">
          <div>
            <p className="mb-1 text-xs text-subtle">时间范围</p>
            <div className="flex flex-wrap gap-1" role="group" aria-label="时间范围">
              {PRESETS.map((item) => (
                <button
                  key={item.value}
                  type="button"
                  aria-pressed={preset === item.value}
                  onClick={() => applyPreset(item.value)}
                  className={
                    preset === item.value
                      ? 'rounded-md border border-accent bg-accent-soft px-2.5 py-1.5 text-xs font-medium text-accent focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent'
                      : 'rounded-md border border-line bg-surface px-2.5 py-1.5 text-xs text-muted hover:border-line-strong hover:text-ink focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent'
                  }
                >
                  {item.label}
                </button>
              ))}
            </div>
          </div>

          <div className="w-48">
            <label htmlFor="usage-agent" className="mb-1 block text-xs text-subtle">
              Agent
            </label>
            <Select
              id="usage-agent"
              value={filters.agentId}
              onChange={(event) => changeAgent(event.target.value)}
              options={agentOptions}
              className="h-8 text-xs"
            />
          </div>

          {preset === 'custom' ? (
            <>
              <div>
                <label htmlFor="usage-from" className="mb-1 block text-xs text-subtle">
                  开始日期
                </label>
                <Input
                  id="usage-from"
                  type="date"
                  value={customFrom}
                  max={customTo}
                  onChange={(event) => setCustomFrom(event.target.value)}
                  className="h-8 w-36 text-xs"
                />
              </div>
              <div>
                <label htmlFor="usage-to" className="mb-1 block text-xs text-subtle">
                  结束日期
                </label>
                <Input
                  id="usage-to"
                  type="date"
                  value={customTo}
                  min={customFrom}
                  onChange={(event) => setCustomTo(event.target.value)}
                  className="h-8 w-36 text-xs"
                />
              </div>
              <Button variant="secondary" size="sm" onClick={applyCustomRange}>
                应用日期
              </Button>
            </>
          ) : null}

          <p className="ml-auto text-xs text-subtle">
            {filters.from ? `从 ${formatDateTime(filters.from)}` : '不限起始'} ·{' '}
            {filters.to ? `至 ${formatDateTime(filters.to)}` : '至今'}
          </p>
        </div>
      </div>

      {!grafanaBase ? (
        <InlineAlert tone="info" className="mt-3">
          未配置 Grafana 地址，Trace ID 只能复制。可在「设置」中填写 Grafana 地址以启用 Trace 跳转。
        </InlineAlert>
      ) : null}

      {summaryQuery.isPending ? (
        <div className="mt-4 grid gap-3 sm:grid-cols-2 xl:grid-cols-4">
          {Array.from({ length: 4 }, (_, index) => (
            <div key={index} className="surface-card space-y-3 p-4">
              <Skeleton className="h-3 w-1/3" />
              <Skeleton className="h-7 w-1/2" />
              <Skeleton className="h-3 w-2/3" />
            </div>
          ))}
        </div>
      ) : summaryQuery.isError ? (
        <ErrorState
          title="无法加载用量汇总"
          message={toApiError(summaryQuery.error).message}
          traceId={toApiError(summaryQuery.error).traceId}
          onRetry={() => void summaryQuery.refetch()}
          className="mt-4"
        />
      ) : summary ? (
        <>
          <div className="mt-4 grid gap-3 sm:grid-cols-2 xl:grid-cols-4">
            <StatCard
              label="对话轮次"
              value={formatNumber(summary.turns)}
              hint={`已上报用量 ${formatNumber(summary.reported_turns)} 轮`}
              icon={MessageSquare}
            />
            <StatCard
              label="Token 总量"
              value={formatCompactNumber(summary.total_tokens)}
              hint={`输入 ${formatNumber(summary.input_tokens)} · 输出 ${formatNumber(
                summary.output_tokens,
              )}`}
              icon={Coins}
              tone="success"
            />
            <StatCard
              label="工具调用"
              value={formatNumber(summary.tool_calls)}
              hint={`覆盖 ${summary.by_tool.length} 种工具`}
              icon={Wrench}
              tone="warning"
            />
            <StatCard
              label="用量覆盖率"
              value={coverage}
              hint="按 Agent 上报的轮次占比"
              icon={Gauge}
              tone="neutral"
            />
          </div>

          <div className="mt-4 grid gap-4 xl:grid-cols-2">
            <section className="surface-card p-4">
              <SectionHeader title="按 Agent" description="轮次、Token 与工具调用。" />
              {summary.by_agent.length === 0 ? (
                <p className="mt-3 text-xs text-subtle">所选范围内没有用量记录。</p>
              ) : (
                <TableWrap label="按 Agent 用量" className="mt-3">
                  <table className="table-shell">
                    <thead>
                      <tr>
                        <th scope="col">Agent</th>
                        <th scope="col">轮次</th>
                        <th scope="col">Token</th>
                        <th scope="col" className="hidden sm:table-cell">工具</th>
                      </tr>
                    </thead>
                    <tbody>
                      {summary.by_agent.map((row) => (
                        <tr key={row.agent_id}>
                          <td>
                            <p className="max-w-48 truncate font-medium text-ink">
                              {row.agent_name || row.agent_id || '未知 Agent'}
                            </p>
                            <div className="mt-1.5 max-w-48">
                              <Bar value={row.turns} max={maxAgentTurns} />
                            </div>
                          </td>
                          <td className="text-xs text-muted">{formatNumber(row.turns)}</td>
                          <td className="text-xs text-muted">{formatNumber(row.total_tokens)}</td>
                          <td className="hidden text-xs text-muted sm:table-cell">
                            {formatNumber(row.tool_calls)}
                          </td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </TableWrap>
              )}
            </section>

            <section className="surface-card p-4">
              <SectionHeader title="按工具" description="MCP 或 Agent 上报的工具调用次数。" />
              {summary.by_tool.length === 0 ? (
                <p className="mt-3 text-xs text-subtle">所选范围内没有工具调用记录。</p>
              ) : (
                <TableWrap label="按工具用量" className="mt-3">
                  <table className="table-shell">
                    <thead>
                      <tr>
                        <th scope="col">工具</th>
                        <th scope="col">调用次数</th>
                        <th scope="col" className="w-1/3">占比</th>
                      </tr>
                    </thead>
                    <tbody>
                      {summary.by_tool.map((row) => (
                        <tr key={row.tool}>
                          <td>
                            <code className="font-mono text-xs text-ink">{row.tool || '未知工具'}</code>
                          </td>
                          <td className="text-xs text-muted">{formatNumber(row.calls)}</td>
                          <td>
                            <Bar value={row.calls} max={maxToolCalls} />
                          </td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </TableWrap>
              )}
            </section>
          </div>

          {summary.by_user.length > 0 ? (
            <section className="surface-card mt-4 p-4">
              <SectionHeader
                title="按用户"
                description="管理员可查看全部用户；普通成员仅看到自己的用量。"
              />
              <TableWrap label="按用户用量" className="mt-3">
                <table className="table-shell">
                  <thead>
                    <tr>
                      <th scope="col">用户</th>
                      <th scope="col">轮次</th>
                      <th scope="col">Token</th>
                    </tr>
                  </thead>
                  <tbody>
                    {summary.by_user.map((row) => (
                      <tr key={row.user_id}>
                        <td
                          className="font-medium text-ink"
                          title={row.user_name ? row.user_id : undefined}
                        >
                          {row.user_name || row.user_id || '未知用户'}
                        </td>
                        <td className="text-xs text-muted">{formatNumber(row.turns)}</td>
                        <td className="text-xs text-muted">{formatNumber(row.total_tokens)}</td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </TableWrap>
            </section>
          ) : null}
        </>
      ) : null}

      <section className="mt-4">
        <div className="surface-card p-4">
          <SectionHeader
            title="最近用量事件"
            description="最近的对话用量与工具调用（最多 50 条）。"
            icon={Activity}
            actions={
              <Badge variant="outline">{formatNumber(events.length)} 条记录</Badge>
            }
          />
          <div className="mt-3">
            {eventsQuery.isPending ? (
              <div className="space-y-2">
                {Array.from({ length: 4 }, (_, index) => (
                  <Skeleton key={index} className="h-9" />
                ))}
              </div>
            ) : eventsQuery.isError ? (
              <ErrorState
                title="无法加载最近事件"
                message={toApiError(eventsQuery.error).message}
                onRetry={() => void eventsQuery.refetch()}
                compact
              />
            ) : events.length === 0 ? (
              <EmptyState
                icon={Activity}
                title="没有用量事件"
                description="发起一次对话，或让 Agent 上报 usage / tools 后即可在这里看到记录。"
                className="py-8"
              />
            ) : (
              <TableWrap label="用量事件列表">
                <table className="table-shell">
                  <thead>
                    <tr>
                      <th scope="col">时间</th>
                      <th scope="col">类型</th>
                      <th scope="col">用户</th>
                      <th scope="col" className="hidden md:table-cell">Agent</th>
                      <th scope="col">详情</th>
                      <th scope="col" className="hidden lg:table-cell">来源</th>
                      <th scope="col" className="hidden sm:table-cell">Trace</th>
                    </tr>
                  </thead>
                  <tbody>
                    {events.map((event, index) => {
                      const description = eventDescription(event)
                      return (
                        <tr key={event.id || `${event.created_at}-${index}`}>
                          <td className="whitespace-nowrap text-xs text-muted">
                            {formatDateTime(event.created_at)}
                          </td>
                          <td>
                            <Badge variant={description.kind === '工具调用' ? 'warning' : 'accent'}>
                              {description.kind}
                            </Badge>
                          </td>
                          <td
                            className="max-w-32 truncate text-xs text-muted"
                            title={event.user_name ? event.user_id : undefined}
                          >
                            {event.user_name || event.user_id || '—'}
                          </td>
                          <td
                            className="hidden max-w-32 truncate text-xs text-muted md:table-cell"
                            title={event.agent_name ? event.agent_id : undefined}
                          >
                            {event.agent_name || event.agent_id || '—'}
                          </td>
                          <td className="max-w-64">
                            <span className="block truncate text-xs text-ink" title={description.detail}>
                              {description.detail}
                            </span>
                          </td>
                          <td className="hidden lg:table-cell">
                            <Badge variant="outline">{event.source || '—'}</Badge>
                          </td>
                          <td className="hidden sm:table-cell">
                            <TraceId traceId={event.trace_id} />
                          </td>
                        </tr>
                      )
                    })}
                  </tbody>
                </table>
              </TableWrap>
            )}
          </div>
        </div>
      </section>

      <p className="mt-3 text-xs leading-5 text-subtle">
        用量只记录 Agent 上报的 Token；未上报的轮次记为 unknown，Hub 不做估算。指标与 Trace 的字段约定见
        OTLP 规范。
      </p>
    </PageScroll>
  )
}
