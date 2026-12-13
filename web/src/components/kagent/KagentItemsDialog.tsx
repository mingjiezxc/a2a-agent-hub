import { Link } from 'react-router-dom'
import { useQuery } from '@tanstack/react-query'
import { apiRequest } from '../../lib/api'
import { queryKeys } from '../../lib/query-keys'
import { agentSourceDetailSchema, type AgentSource } from '../../lib/schemas'
import { agentStatus, kagentSourceState } from '../../lib/labels'
import { formatDateTime } from '../../lib/format'
import { Badge, StatusBadge } from '../ui/Badge'
import { Modal } from '../ui/Dialog'
import { EmptyState, ErrorState, Skeleton } from '../ui/Feedback'
import { TableWrap } from '../ui/Surface'

/** Expandable view of the agents a source discovered, linked or missing. */
export function KagentItemsDialog({
  source,
  open,
  onOpenChange,
}: {
  source: AgentSource
  open: boolean
  onOpenChange: (open: boolean) => void
}) {
  const detailQuery = useQuery({
    queryKey: queryKeys.kagentSource(source.id),
    queryFn: ({ signal }) =>
      apiRequest(`/api/kagent/sources/${encodeURIComponent(source.id)}`, {
        schema: agentSourceDetailSchema,
        signal,
      }),
    enabled: open,
  })

  return (
    <Modal
      open={open}
      onOpenChange={onOpenChange}
      title={`${source.name} · Agent 目录`}
      description={`命名空间 ${source.namespace} · 最近同步 ${formatDateTime(source.last_synced_at)}`}
      size="xl"
    >
      {detailQuery.isPending ? (
        <div className="space-y-2">
          <Skeleton className="h-8 w-full" />
          <Skeleton className="h-8 w-full" />
          <Skeleton className="h-8 w-2/3" />
        </div>
      ) : detailQuery.isError ? (
        <ErrorState
          title="无法加载目录"
          message={detailQuery.error instanceof Error ? detailQuery.error.message : '请求失败'}
          onRetry={() => void detailQuery.refetch()}
        />
      ) : detailQuery.data.items.length === 0 ? (
        <EmptyState
          title="还没有发现 Agent"
          description="检查命名空间与 controller 地址，或在 kagent 中创建一个 Agent 后点击“立即同步”。"
        />
      ) : (
        <TableWrap>
          <table className="table-shell">
            <thead>
              <tr>
                <th>Kagent Agent</th>
                <th>模板</th>
                <th className="hidden sm:table-cell">模型</th>
                <th>就绪</th>
                <th>状态</th>
                <th>Hub Agent</th>
              </tr>
            </thead>
            <tbody>
              {detailQuery.data.items.map((item) => {
                const state = kagentSourceState(item.state)
                return (
                  <tr key={item.ref || item.name}>
                    <td>
                      <p className="font-medium text-ink">{item.name || '—'}</p>
                      <p className="font-mono text-xs text-subtle">{item.ref}</p>
                    </td>
                    <td className="text-xs text-muted">{item.template || '—'}</td>
                    <td className="hidden text-xs text-muted sm:table-cell">{item.model || '—'}</td>
                    <td>
                      {item.ready ? (
                        <Badge variant="success">Ready</Badge>
                      ) : (
                        <Badge variant="warning">未就绪</Badge>
                      )}
                    </td>
                    <td>
                      <div className="flex flex-wrap items-center gap-1.5">
                        <StatusBadge label={state.label} variant={state.variant} />
                        {item.agent_status ? (
                          <Badge variant="outline">{agentStatus(item.agent_status).label}</Badge>
                        ) : null}
                      </div>
                    </td>
                    <td>
                      {item.agent_id ? (
                        <Link
                          to={`/agents/${encodeURIComponent(item.agent_id)}`}
                          className="text-xs text-accent hover:text-accent-strong"
                        >
                          {item.agent_name || item.agent_id}
                        </Link>
                      ) : (
                        <span className="text-xs text-subtle">—</span>
                      )}
                    </td>
                  </tr>
                )
              })}
            </tbody>
          </table>
        </TableWrap>
      )}
    </Modal>
  )
}
