import { Fragment, useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { ChevronDown, ChevronLeft, ChevronRight, Download, RotateCcw, ScrollText } from 'lucide-react'
import { apiRequest, toApiError } from '../lib/api'
import {
  auditQueryParams,
  auditQueryString,
  EMPTY_AUDIT_FILTERS,
  auditFiltersActive,
  type AuditFilterValues,
} from '../lib/audit'
import { queryKeys } from '../lib/query-keys'
import { auditPageSchema, type AuditItem } from '../lib/schemas'
import { formatDateTime } from '../lib/format'
import { actorTypeLabel, auditActionLabel, auditOutcome } from '../lib/labels'
import { useCurrentUser } from '../hooks/use-me'
import { AdminGate } from '../components/layout/AuthStates'
import { AuditFilterBar } from '../components/audit/AuditFilterBar'
import { Badge, StatusBadge } from '../components/ui/Badge'
import { Button, buttonClasses } from '../components/ui/Button'
import { TraceId } from '../components/ui/Copy'
import { EmptyState, ErrorState, Skeleton } from '../components/ui/Feedback'
import { PageHeader, PageScroll, TableWrap } from '../components/ui/Surface'

function DetailRow({ item, colSpan }: { item: AuditItem; colSpan: number }) {
  const detail = item.detail
  const detailText =
    detail === undefined || detail === null
      ? ''
      : typeof detail === 'string'
        ? detail
        : JSON.stringify(detail, null, 2)

  return (
    <tr>
      <td colSpan={colSpan} className="bg-surface-muted/50">
        <div className="grid gap-4 p-1 sm:grid-cols-2">
          <dl className="space-y-1.5 text-xs">
            <div className="flex gap-2">
              <dt className="w-24 shrink-0 text-subtle">Actor ID</dt>
              <dd className="break-all font-mono text-ink">{item.actor_user_id || '—'}</dd>
            </div>
            <div className="flex gap-2">
              <dt className="w-24 shrink-0 text-subtle">操作者类型</dt>
              <dd className="text-ink">{actorTypeLabel(item.actor_type)}</dd>
            </div>
            <div className="flex gap-2">
              <dt className="w-24 shrink-0 text-subtle">目标</dt>
              <dd className="break-all text-ink">
                {item.target_type || item.target_id
                  ? `${item.target_type || '—'} / ${item.target_id || '—'}`
                  : '—'}
              </dd>
            </div>
            <div className="flex gap-2">
              <dt className="w-24 shrink-0 text-subtle">原因</dt>
              <dd className="break-all text-ink">{item.reason || '—'}</dd>
            </div>
            <div className="flex gap-2">
              <dt className="w-24 shrink-0 text-subtle">User Agent</dt>
              <dd className="break-all text-muted">{item.user_agent || '—'}</dd>
            </div>
            <div className="flex gap-2">
              <dt className="w-24 shrink-0 text-subtle">Trace</dt>
              <dd>
                <TraceId traceId={item.trace_id} />
              </dd>
            </div>
          </dl>
          <div className="min-w-0">
            <p className="mb-1 text-xs text-subtle">Detail</p>
            {detailText ? (
              <pre
                tabIndex={0}
                role="region"
                aria-label="审计详情"
                className="scroll-elegant max-h-64 overflow-auto rounded-lg border border-line bg-surface p-2 font-mono text-xs leading-5 text-muted"
              >
                {detailText}
              </pre>
            ) : (
              <p className="text-xs text-subtle">无附加详情。</p>
            )}
          </div>
        </div>
      </td>
    </tr>
  )
}

function AuditContent() {
  const { isAdmin } = useCurrentUser()
  const [filters, setFilters] = useState<AuditFilterValues>(EMPTY_AUDIT_FILTERS)
  const [cursors, setCursors] = useState<string[]>([])
  const [cursor, setCursor] = useState('')
  const [expanded, setExpanded] = useState<string | null>(null)

  const queryString = auditQueryString(filters, { limit: 50, cursor })
  const params = auditQueryParams(filters, { limit: 50, cursor })

  const auditQuery = useQuery({
    queryKey: queryKeys.audit(queryString),
    queryFn: ({ signal }) =>
      apiRequest('/api/audit', { schema: auditPageSchema, query: params, signal }),
  })

  const page = auditQuery.data
  const items = page?.items ?? []
  const nextCursor = page?.next_cursor ?? ''
  const pageNumber = cursors.length + 1
  const csvURL = `/api/audit/export.csv?${auditQueryString(filters)}`

  function applyFilters(values: AuditFilterValues) {
    setFilters(values)
    setCursors([])
    setCursor('')
    setExpanded(null)
  }

  function resetFilters() {
    applyFilters(EMPTY_AUDIT_FILTERS)
  }

  function goNext() {
    if (!nextCursor) return
    setCursors((current) => [...current, cursor])
    setCursor(nextCursor)
    setExpanded(null)
  }

  function goPrev() {
    if (cursors.length === 0) return
    const previous = cursors[cursors.length - 1]
    setCursors((current) => current.slice(0, -1))
    setCursor(previous)
    setExpanded(null)
  }

  return (
    <PageScroll>
      <PageHeader
        title="审计日志"
        description="登录、凭据、Agent 与 MCP 操作的全量安全审计。仅管理员可访问。"
        actions={
          <>
            <Button
              variant="secondary"
              onClick={() => void auditQuery.refetch()}
              loading={auditQuery.isFetching && !auditQuery.isPending}
            >
              <RotateCcw aria-hidden className="h-4 w-4" />
              刷新
            </Button>
            <a href={csvURL} download className={buttonClasses('secondary', 'md')}>
              <Download aria-hidden className="h-4 w-4" />
              导出 CSV
            </a>
          </>
        }
      />

      {!isAdmin ? null : (
        <>
          <div className="mt-4">
            <AuditFilterBar
              key={JSON.stringify(filters)}
              value={filters}
              onApply={applyFilters}
              onReset={resetFilters}
              loading={auditQuery.isFetching && !auditQuery.isPending}
            />
          </div>

          <div className="mt-2 flex flex-wrap items-center justify-between gap-2 text-xs text-subtle">
            <span>
              第 {pageNumber} 页 · 本页 {items.length} 条
              {auditFiltersActive(filters) ? ' · 已筛选' : ''}
            </span>
            <span>CSV 导出会应用当前筛选条件</span>
          </div>

          <div className="mt-3">
            {auditQuery.isPending ? (
              <div className="surface-card space-y-3 p-4">
                {Array.from({ length: 6 }, (_, index) => (
                  <div key={index} className="grid grid-cols-6 gap-4">
                    <Skeleton className="h-4" />
                    <Skeleton className="h-4" />
                    <Skeleton className="h-4" />
                    <Skeleton className="h-4" />
                    <Skeleton className="h-4" />
                    <Skeleton className="h-4" />
                  </div>
                ))}
              </div>
            ) : auditQuery.isError ? (
              <ErrorState
                title="无法加载审计日志"
                message={toApiError(auditQuery.error).message}
                traceId={toApiError(auditQuery.error).traceId}
                onRetry={() => void auditQuery.refetch()}
              />
            ) : items.length === 0 ? (
              <div className="surface-card">
                <EmptyState
                  icon={ScrollText}
                  title="没有符合条件的审计事件"
                  description={
                    auditFiltersActive(filters)
                      ? '尝试放宽筛选条件或清空日期范围。'
                      : '目前还没有产生审计记录。'
                  }
                  action={
                    auditFiltersActive(filters) ? (
                      <Button variant="secondary" size="sm" onClick={resetFilters}>
                        清空筛选
                      </Button>
                    ) : undefined
                  }
                />
              </div>
            ) : (
              <TableWrap label="审计日志列表">
                <table className="table-shell">
                  <thead>
                    <tr>
                      <th scope="col">时间</th>
                      <th scope="col">操作者</th>
                      <th scope="col">动作</th>
                      <th scope="col" className="hidden lg:table-cell">对象</th>
                      <th scope="col">结果</th>
                      <th scope="col" className="hidden xl:table-cell">IP</th>
                      <th scope="col" className="hidden md:table-cell">Trace</th>
                      <th scope="col" className="w-16 text-right">详情</th>
                    </tr>
                  </thead>
                  <tbody>
                    {items.map((item) => {
                      const outcome = auditOutcome(item.outcome)
                      const isExpanded = expanded === item.id
                      return (
                        <Fragment key={item.id}>
                          <tr>
                            <td className="whitespace-nowrap text-xs text-muted">
                              {formatDateTime(item.created_at, { seconds: true })}
                            </td>
                            <td>
                              <p className="max-w-40 truncate text-xs font-medium text-ink">
                                {item.actor_name || item.actor_user_id || '系统'}
                              </p>
                              <p className="mt-0.5 text-xs text-subtle">
                                {actorTypeLabel(item.actor_type)}
                              </p>
                            </td>
                            <td>
                              <p className="text-xs font-medium text-ink" title={item.action}>
                                {auditActionLabel(item.action)}
                              </p>
                              <p className="mt-0.5 max-w-48 truncate font-mono text-xs text-subtle">
                                {item.action}
                              </p>
                            </td>
                            <td className="hidden max-w-52 lg:table-cell">
                              <span className="block truncate text-xs text-muted" title={`${item.target_type} ${item.target_id}`}>
                                {item.target_type || item.target_id
                                  ? `${item.target_type || '—'} · ${item.target_id || '—'}`
                                  : '—'}
                              </span>
                            </td>
                            <td>
                              <StatusBadge label={outcome.label} variant={outcome.variant} />
                            </td>
                            <td className="hidden font-mono text-xs text-muted xl:table-cell">
                              {item.ip || '—'}
                            </td>
                            <td className="hidden md:table-cell">
                              <TraceId traceId={item.trace_id} />
                            </td>
                            <td className="text-right">
                              <Button
                                variant="ghost"
                                size="icon-sm"
                                aria-label={isExpanded ? '收起详情' : '展开详情'}
                                aria-expanded={isExpanded}
                                onClick={() => setExpanded(isExpanded ? null : item.id)}
                              >
                                <ChevronDown
                                  aria-hidden
                                  className={`h-3.5 w-3.5 transition-transform ${
                                    isExpanded ? 'rotate-180' : ''
                                  }`}
                                />
                              </Button>
                            </td>
                          </tr>
                          {isExpanded ? (
                            <DetailRow item={item} colSpan={8} />
                          ) : null}
                        </Fragment>
                      )
                    })}
                  </tbody>
                </table>
              </TableWrap>
            )}
          </div>

          <div className="mt-3 flex items-center justify-between">
            <p className="text-xs text-subtle">
              分页每页 50 条，按时间倒序。游标：{cursor ? cursor.slice(0, 12) : '起始'}
            </p>
            <div className="flex items-center gap-2">
              <Button variant="secondary" size="sm" onClick={goPrev} disabled={cursors.length === 0}>
                <ChevronLeft aria-hidden className="h-3.5 w-3.5" />
                上一页
              </Button>
              <span className="text-xs text-muted">第 {pageNumber} 页</span>
              <Button variant="secondary" size="sm" onClick={goNext} disabled={!nextCursor}>
                下一页
                <ChevronRight aria-hidden className="h-3.5 w-3.5" />
              </Button>
            </div>
          </div>

          {items.some((item) => item.actor_type === 'token') ? (
            <p className="mt-2 flex items-center gap-1 text-xs text-subtle">
              <Badge variant="outline">token</Badge>
              表示调用来自个人访问令牌，可通过 Actor ID 关联到令牌前缀。
            </p>
          ) : null}
        </>
      )}
    </PageScroll>
  )
}

export default function AuditPage() {
  return (
    <AdminGate>
      <AuditContent />
    </AdminGate>
  )
}
