import { useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link2, Pencil, Plus, RefreshCw, Trash2 } from 'lucide-react'
import { apiRequest, describeApiError, toApiError } from '../lib/api'
import { queryKeys } from '../lib/query-keys'
import {
  agentSourceListSchema,
  kagentConfigSchema,
  kagentSourceResponseSchema,
  type AgentSource,
} from '../lib/schemas'
import { formatDateTime, formatRelativeTime } from '../lib/format'
import { invalidateKagentData, syncSummary } from '../lib/kagent'
import { kagentSourceStatus } from '../lib/labels'
import { AdminGate } from '../components/layout/AuthStates'
import { KagentItemsDialog } from '../components/kagent/KagentItemsDialog'
import { KagentSourceDialog } from '../components/kagent/KagentSourceDialog'
import { Badge, StatusBadge } from '../components/ui/Badge'
import { Button } from '../components/ui/Button'
import { ConfirmDialog } from '../components/ui/Dialog'
import { EmptyState, ErrorState, InlineAlert, Skeleton } from '../components/ui/Feedback'
import { PageHeader, PageScroll, TableWrap } from '../components/ui/Surface'
import { useToast } from '../components/ui/Toast'

export default function KagentPage() {
  return (
    <AdminGate>
      <KagentContent />
    </AdminGate>
  )
}

function KagentContent() {
  const queryClient = useQueryClient()
  const { notify } = useToast()

  const [dialog, setDialog] = useState<{ open: boolean; source?: AgentSource }>({ open: false })
  const [itemsSource, setItemsSource] = useState<AgentSource | null>(null)
  const [deleteTarget, setDeleteTarget] = useState<AgentSource | null>(null)

  const configQuery = useQuery({
    queryKey: queryKeys.kagentConfig,
    queryFn: ({ signal }) => apiRequest('/api/kagent/config', { schema: kagentConfigSchema, signal }),
  })
  const sourcesQuery = useQuery({
    queryKey: queryKeys.kagentSources,
    queryFn: ({ signal }) =>
      apiRequest('/api/kagent/sources', { schema: agentSourceListSchema, signal }),
  })

  const syncMutation = useMutation({
    mutationFn: (source: AgentSource) =>
      apiRequest(`/api/kagent/sources/${encodeURIComponent(source.id)}/sync`, {
        method: 'POST',
        // The sync endpoint returns the updated source plus the run summary.
        schema: kagentSourceResponseSchema,
      }),
    onSuccess: (data) => {
      invalidateKagentData(queryClient, data.source.id)
      const failed = data.source.status === 'error' || (data.sync?.errors.length ?? 0) > 0
      const warned = (data.sync?.warnings.length ?? 0) > 0
      notify({
        title: 'Kagent 同步完成',
        description: failed ? data.source.status_detail || syncSummary(data.sync) : syncSummary(data.sync),
        variant: failed ? 'error' : warned ? 'default' : 'success',
      })
    },
    onError: (error) => {
      void queryClient.invalidateQueries({ queryKey: queryKeys.kagentSources })
      notify({ title: '同步失败', description: describeApiError(error), variant: 'error' })
    },
  })

  const deleteMutation = useMutation({
    mutationFn: (source: AgentSource) =>
      apiRequest<null>(`/api/kagent/sources/${encodeURIComponent(source.id)}`, {
        method: 'DELETE',
      }),
    onSuccess: () => {
      invalidateKagentData(queryClient)
      setDeleteTarget(null)
      notify({ title: 'Kagent 关联已删除', description: '已发现的 Agent 行保留，仅解除来源关联。' })
    },
    onError: (error) => {
      notify({ title: '删除失败', description: describeApiError(error), variant: 'error' })
    },
  })

  // "Unknown" must not be treated as in-cluster: otherwise an out-of-cluster or
  // failed config request leaves the add button enabled until the server 400s.
  const inCluster = configQuery.data?.in_cluster === true
  const sources = sourcesQuery.data ?? []

  return (
    <PageScroll>
      <PageHeader
        title="Kagent 关联"
        description="关联一个集群内 kagent 目录，自动发现/接管 Agent，并展示模板、模型与 MCP 工具。"
        actions={
          <Button
            variant="primary"
            disabled={!inCluster || configQuery.isPending || sourcesQuery.isPending}
            onClick={() => setDialog({ open: true })}
          >
            <Plus aria-hidden className="h-4 w-4" />
            添加关联
          </Button>
        }
      />

      {configQuery.isError ? (
        <InlineAlert tone="danger" title="无法加载 Kagent 配置" className="mt-4">
          {toApiError(configQuery.error).message}
        </InlineAlert>
      ) : null}

      {configQuery.isSuccess && !inCluster ? (
        <InlineAlert tone="warning" title="当前实例不在 Kubernetes 集群内" className="mt-4">
          发现 kagent 需要集群内 ServiceAccount；只有部署在 kagent 同集群的实例才能添加关联。
        </InlineAlert>
      ) : null}

      <div className="mt-4">
        {sourcesQuery.isPending ? (
          <div className="space-y-2">
            <Skeleton className="h-14 w-full" />
            <Skeleton className="h-14 w-full" />
          </div>
        ) : sourcesQuery.isError ? (
          <ErrorState
            title="无法加载 Kagent 关联"
            message={toApiError(sourcesQuery.error).message}
            traceId={toApiError(sourcesQuery.error).traceId}
            onRetry={() => void sourcesQuery.refetch()}
          />
        ) : sources.length === 0 ? (
          <div className="surface-card">
            <EmptyState
              icon={Link2}
              title="还没有 Kagent 关联"
              description="添加关联后，Hub 会通过集群内 kube API 读取 Agent 目录，并自动注册其中的 Agent。"
              action={
                inCluster ? (
                  <Button variant="primary" onClick={() => setDialog({ open: true })}>
                    <Plus aria-hidden className="h-4 w-4" />
                    添加第一个关联
                  </Button>
                ) : undefined
              }
            />
          </div>
        ) : (
          <TableWrap>
            <table className="table-shell">
              <thead>
                <tr>
                  <th>关联</th>
                  <th>目标</th>
                  <th>状态</th>
                  <th>Agent</th>
                  <th className="hidden lg:table-cell">同步间隔</th>
                  <th className="hidden sm:table-cell">最近同步</th>
                  <th className="text-right">操作</th>
                </tr>
              </thead>
              <tbody>
                {sources.map((source) => {
                  const status = kagentSourceStatus(source.status)
                  const syncing = syncMutation.isPending && syncMutation.variables?.id === source.id
                  return (
                    <tr key={source.id}>
                      <td>
                        <p className="font-medium text-ink">{source.name}</p>
                        <p className="text-xs text-subtle">
                          {source.enabled ? '已启用' : '后台同步已关闭'} · 默认
                          {source.default_access_mode === 'restricted' ? '受限' : '开放'}
                        </p>
                      </td>
                      <td>
                        <p className="font-mono text-xs text-muted">ns/{source.namespace}</p>
                        <p className="max-w-64 truncate font-mono text-xs text-subtle" title={source.controller_url}>
                          {source.controller_url}
                        </p>
                      </td>
                      <td>
                        <StatusBadge label={status.label} variant={status.variant} />
                        {source.status_detail ? (
                          <p
                            className="mt-1 max-w-48 truncate text-xs text-muted"
                            title={source.status_detail}
                          >
                            {source.status_detail}
                          </p>
                        ) : null}
                      </td>
                      <td>
                        <div className="flex flex-wrap items-center gap-1.5">
                          <Badge variant="success">{source.agent_count} 个</Badge>
                          {source.missing_count > 0 ? (
                            <Badge variant="warning">{source.missing_count} 个源端缺失</Badge>
                          ) : null}
                        </div>
                      </td>
                      <td className="hidden text-xs text-muted lg:table-cell">
                        {source.sync_interval} 秒
                      </td>
                      <td className="hidden text-xs text-muted sm:table-cell">
                        {source.last_synced_at ? (
                          <span title={formatDateTime(source.last_synced_at)}>
                            {formatRelativeTime(source.last_synced_at)}
                          </span>
                        ) : (
                          '未同步'
                        )}
                      </td>
                      <td>
                        <div className="flex flex-wrap items-center justify-end gap-1">
                          <Button
                            size="sm"
                            variant="ghost"
                            onClick={() => setItemsSource(source)}
                            title="查看 Agent 目录"
                          >
                            目录
                          </Button>
                          <Button
                            size="sm"
                            variant="ghost"
                            loading={syncing}
                            onClick={() => syncMutation.mutate(source)}
                          >
                            <RefreshCw aria-hidden className="h-3.5 w-3.5" />
                            同步
                          </Button>
                          <Button
                            size="icon-sm"
                            variant="ghost"
                            aria-label="编辑关联"
                            onClick={() => setDialog({ open: true, source })}
                          >
                            <Pencil aria-hidden className="h-3.5 w-3.5" />
                          </Button>
                          <Button
                            size="icon-sm"
                            variant="ghost"
                            aria-label="删除 Kagent 关联"
                            className="text-danger hover:bg-danger-soft hover:text-danger"
                            onClick={() => setDeleteTarget(source)}
                          >
                            <Trash2 aria-hidden className="h-3.5 w-3.5" />
                          </Button>
                        </div>
                      </td>
                    </tr>
                  )
                })}
              </tbody>
            </table>
          </TableWrap>
        )}
      </div>

      <KagentSourceDialog
        open={dialog.open}
        source={dialog.source}
        config={configQuery.data}
        onOpenChange={(open) => setDialog({ open, source: open ? dialog.source : undefined })}
      />

      {itemsSource ? (
        <KagentItemsDialog
          source={itemsSource}
          open
          onOpenChange={(open) => {
            if (!open) setItemsSource(null)
          }}
        />
      ) : null}

      <ConfirmDialog
        open={Boolean(deleteTarget)}
        onOpenChange={(open) => {
          if (!open) setDeleteTarget(null)
        }}
        title="删除 Kagent 关联？"
        description={`将解除 ${deleteTarget?.name ?? ''} 发现的 Agent 来源关联；Agent、会话与访问控制保留。`}
        confirmLabel="删除关联"
        destructive
        loading={deleteMutation.isPending}
        onConfirm={() => {
          if (deleteTarget) deleteMutation.mutate(deleteTarget)
        }}
      />
    </PageScroll>
  )
}
