import { useQuery } from '@tanstack/react-query'
import { ExternalLink, RefreshCw } from 'lucide-react'
import { apiRequest, describeApiError } from '../../lib/api'
import { queryKeys } from '../../lib/query-keys'
import {
  kagentScheduledRunsSchema,
  kubeClusterAPI,
  type KagentScheduledRun,
} from '../../lib/kube'
import { formatDateTime } from '../../lib/format'
import type { BadgeVariant } from '../../lib/labels'
import { Badge } from '../ui/Badge'
import { Button, buttonClasses } from '../ui/Button'
import { EmptyState, ErrorState, InlineAlert, Skeleton } from '../ui/Feedback'
import { TableWrap } from '../ui/Surface'

function scheduledRunStatus(run: KagentScheduledRun): { label: string; variant: BadgeVariant } {
  if (run.deleted_at) return { label: '已删除', variant: 'outline' }
  if (run.paused) return { label: '已暂停', variant: 'warning' }
  return { label: '已启用', variant: 'success' }
}

function scheduledRunAgent(run: KagentScheduledRun): string {
  return [run.agent_namespace, run.agent_name].filter(Boolean).join('/')
}

interface ScheduledRunsTabProps {
  clusterId: string
  associationId: string
  consoleUrl?: string
}

export function ScheduledRunsTab({ clusterId, associationId, consoleUrl }: ScheduledRunsTabProps) {
  const query = useQuery({
    queryKey: queryKeys.kubeScheduledRuns(clusterId, associationId),
    queryFn: ({ signal }) =>
      apiRequest(
        kubeClusterAPI(clusterId, `associations/kagent/${encodeURIComponent(associationId)}/scheduled-runs`),
        { schema: kagentScheduledRunsSchema, signal },
      ),
    retry: false,
  })
  const runs = query.data?.runs ?? []
  const note = query.data?.note

  return (
    <div className="space-y-3">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h2 className="text-sm font-semibold text-ink">定时任务</h2>
          <p className="mt-0.5 text-xs text-muted">
            kagent 定时任务（Scheduled runs）的只读视图；Hub 不创建、修改、暂停、触发或删除。
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <Button
            size="sm"
            variant="ghost"
            loading={query.isFetching}
            onClick={() => void query.refetch()}
          >
            <RefreshCw aria-hidden className="h-3.5 w-3.5" />
            刷新
          </Button>
          {consoleUrl ? (
            <a
              href={consoleUrl}
              target="_blank"
              rel="noreferrer"
              className={buttonClasses('secondary', 'sm')}
            >
              <ExternalLink aria-hidden className="h-3.5 w-3.5" />
              打开 Kagent UI
            </a>
          ) : null}
        </div>
      </div>
      <InlineAlert tone="info" title="只读">
        {note ||
          'kagent 定时任务保存在 kagent 自身数据库中，不是 Kubernetes 资源；请在 Kagent UI 的 Schedules 页面配置。'}
      </InlineAlert>
      {query.data?.truncated ? (
        <InlineAlert tone="warning" title="列表已截断">
          定时任务数量超过单次读取上限，当前仅显示前一部分；请在 Kagent UI 的 Schedules 页面查看完整列表。
        </InlineAlert>
      ) : null}
      {query.isPending ? (
        <Skeleton className="h-28 w-full" />
      ) : query.isError ? (
        <ErrorState
          compact
          title="无法读取 kagent 定时任务"
          message={describeApiError(query.error)}
          onRetry={() => void query.refetch()}
        />
      ) : runs.length === 0 ? (
        <EmptyState
          title="暂无定时任务"
          description="当前 kagent 中没有可读取的定时任务。如需创建，请在 Kagent UI 的 Schedules 页面操作。"
        />
      ) : (
        <TableWrap label="定时任务列表">
          <table className="table-shell">
            <thead>
              <tr>
                <th scope="col">名称</th>
                <th scope="col">Agent</th>
                <th scope="col">Cron / 时区</th>
                <th scope="col">状态</th>
                <th scope="col">下次执行（本地时间）</th>
                <th scope="col">创建者</th>
                <th scope="col">Prompt</th>
              </tr>
            </thead>
            <tbody>
              {runs.map((run) => {
                const status = scheduledRunStatus(run)
                const agent = scheduledRunAgent(run)
                return (
                  <tr key={run.id}>
                    <td>
                      <p className="font-medium text-ink">{run.name || run.id}</p>
                      <p className="font-mono text-xs text-muted">{run.id}</p>
                    </td>
                    <td className="text-xs text-muted">{agent || '—'}</td>
                    <td>
                      <p className="font-mono text-xs text-ink">{run.schedule || '—'}</p>
                      <p className="text-xs text-muted">{run.time_zone || 'UTC'}</p>
                    </td>
                    <td>
                      <Badge variant={status.variant}>{status.label}</Badge>
                    </td>
                    <td className="text-xs text-muted">
                      {run.deleted_at ? '—' : formatDateTime(run.next_execution_time)}
                    </td>
                    <td className="text-xs text-muted">{run.creator || '—'}</td>
                    <td className="max-w-72">
                      {run.prompt ? (
                        <details>
                          <summary className="cursor-pointer text-xs text-muted">
                            <span className="line-clamp-2">{run.prompt}</span>
                          </summary>
                          <p className="mt-1 whitespace-pre-wrap break-words text-xs text-muted">
                            {run.prompt}
                          </p>
                        </details>
                      ) : (
                        '—'
                      )}
                    </td>
                  </tr>
                )
              })}
            </tbody>
          </table>
        </TableWrap>
      )}
      {!consoleUrl ? (
        <p className="text-xs text-muted">
          尚未配置 Kagent UI 入口；可在关联的「设置」标签页填写控制台地址。
        </p>
      ) : null}
    </div>
  )
}
