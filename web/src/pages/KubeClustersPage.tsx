import { useState } from 'react'
import { Link } from 'react-router-dom'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { Pencil, Plus, RefreshCw, Server, Trash2 } from 'lucide-react'
import { apiRequest, describeApiError } from '../lib/api'
import { queryKeys } from '../lib/query-keys'
import {
  discoveryNamespacesSummary,
  kubeAuthTypeLabel,
  kubeClusterAPI,
  kubeTestResultSchema,
  kubeTestStatusLabel,
  kubeTestStatusVariant,
  writeNamespacesSummary,
  type KubeCluster,
} from '../lib/kube'
import { formatRelativeTime } from '../lib/format'
import { Badge, StatusBadge } from '../components/ui/Badge'
import { Button } from '../components/ui/Button'
import { EmptyState, ErrorState, Skeleton } from '../components/ui/Feedback'
import { TableWrap } from '../components/ui/Surface'
import { useToast } from '../components/ui/Toast'
import { ClusterAddDialog } from '../components/kube/ClusterAddDialog'
import { ClusterDeleteDialog } from '../components/kube/ClusterDeleteDialog'
import { ClusterEditDialog } from '../components/kube/ClusterEditDialog'
import { useKubeAdminScope } from '../components/kube/KubeClusterContext'

export default function KubeClustersPage() {
  const queryClient = useQueryClient()
  const { notify } = useToast()
  const { clusters, clustersPending, clustersError, refetchClusters } = useKubeAdminScope()
  const [addOpen, setAddOpen] = useState(false)
  const [editTarget, setEditTarget] = useState<KubeCluster | null>(null)
  const [deleteTarget, setDeleteTarget] = useState<KubeCluster | null>(null)

  const testMutation = useMutation({
    mutationFn: (cluster: KubeCluster) =>
      apiRequest(kubeClusterAPI(cluster.id, 'test'), {
        method: 'POST',
        schema: kubeTestResultSchema,
      }),
    onSuccess: (result, cluster) => {
      queryClient.setQueryData<KubeCluster[]>(queryKeys.kubeClusters, (current) =>
        current?.map((item) =>
          item.id === cluster.id
            ? {
                ...item,
                last_test_status: result.status,
                last_test_detail: result.detail,
                last_tested_at: result.tested_at,
              }
            : item,
        ),
      )
      void queryClient.invalidateQueries({ queryKey: queryKeys.kubeClusters })
      if (result.status === 'ok') {
        notify({
          title: '连接测试通过',
          description: result.detail || `${cluster.name} 可正常访问`,
          variant: 'success',
        })
      } else {
        notify({
          title: '连接测试失败',
          description: result.detail || `${cluster.name} 无法连接`,
          variant: 'error',
        })
      }
    },
    onError: (mutationError, cluster) =>
      notify({
        title: `测试连接失败：${cluster.name}`,
        description: describeApiError(mutationError),
        variant: 'error',
      }),
  })

  return (
    <section className="surface-card p-4">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h2 className="flex items-center gap-2 text-sm font-semibold text-ink">
            <Server aria-hidden className="h-4 w-4 text-accent" />
            集群连接
          </h2>
          <p className="mt-1 max-w-3xl text-xs leading-5 text-muted">
            内置集群使用 Hub Pod 的 ServiceAccount；外部集群支持 config.yaml（kubeconfig）与 API + Token。凭据只保存在服务端，不会回显，也不会写入浏览器存储。
          </p>
        </div>
        <div className="flex items-center gap-2">
          <Button size="sm" variant="ghost" onClick={refetchClusters}>
            <RefreshCw aria-hidden className="h-3.5 w-3.5" />
            刷新
          </Button>
          <Button size="sm" variant="primary" onClick={() => setAddOpen(true)}>
            <Plus aria-hidden className="h-3.5 w-3.5" />
            添加集群
          </Button>
        </div>
      </div>

      <div className="mt-4">
        {clustersPending ? (
          <div className="space-y-2">
            <Skeleton className="h-12 w-full" />
            <Skeleton className="h-12 w-full" />
          </div>
        ) : clustersError ? (
          <ErrorState
            compact
            title="无法加载集群列表"
            message={describeApiError(clustersError)}
            onRetry={refetchClusters}
          />
        ) : clusters.length === 0 ? (
          <EmptyState
            icon={Server}
            title="还没有集群"
            description="添加 config.yaml（kubeconfig）或 API + Token 集群连接后，即可开始发现资源与部署 MCP 服务。"
            action={
              <Button variant="primary" size="sm" onClick={() => setAddOpen(true)}>
                <Plus aria-hidden className="h-3.5 w-3.5" />
                添加集群
              </Button>
            }
          />
        ) : (
          <>
            <TableWrap label="集群连接列表">
              <table className="table-shell">
                <thead>
                  <tr>
                    <th scope="col">集群</th>
                    <th scope="col">认证 / API Server</th>
                    <th scope="col">命名空间</th>
                    <th scope="col">连接状态</th>
                    <th scope="col">关联</th>
                    <th scope="col" className="text-right">操作</th>
                  </tr>
                </thead>
                <tbody>
                  {clusters.map((cluster) => {
                    const builtIn = cluster.built_in
                    const deleteHint = builtIn
                      ? '内置集群不可删除'
                      : cluster.association_count > 0
                        ? `仍有 ${cluster.association_count} 个关联，无法删除`
                        : '删除集群'
                    return (
                      <tr key={cluster.id}>
                        <td>
                          <p className="flex flex-wrap items-center gap-1.5 font-medium text-ink">
                            {cluster.name}
                            {builtIn ? <Badge variant="accent">内置</Badge> : null}
                          </p>
                          <p className="mt-0.5 font-mono text-[11px] text-subtle">{cluster.id}</p>
                        </td>
                        <td>
                          <Badge variant={builtIn ? 'accent' : 'outline'}>
                            {kubeAuthTypeLabel(cluster.auth_type)}
                          </Badge>
                          <p className="mt-1 max-w-56 break-all font-mono text-[11px] text-muted">
                            {builtIn ? 'Hub Pod ServiceAccount' : cluster.api_server || '—'}
                          </p>
                        </td>
                        <td>
                          <p className="text-xs text-muted">
                            写入：{writeNamespacesSummary(cluster.write_namespaces)}
                          </p>
                          <p className="mt-0.5 text-xs text-muted">
                            发现：{discoveryNamespacesSummary(cluster.discovery_namespaces)}
                          </p>
                        </td>
                        <td>
                          <div className="flex flex-wrap items-center gap-1.5">
                            <StatusBadge
                              label={kubeTestStatusLabel(cluster.last_test_status)}
                              variant={kubeTestStatusVariant(cluster.last_test_status)}
                            />
                            {!builtIn ? (
                              cluster.credential_configured ? (
                                <span className="text-[11px] text-subtle">凭据已保存</span>
                              ) : (
                                <Badge variant="warning">凭据未配置</Badge>
                              )
                            ) : null}
                          </div>
                          {cluster.last_test_detail ? (
                            <p
                              className="mt-1 max-w-60 truncate text-xs text-muted"
                              title={cluster.last_test_detail}
                            >
                              {cluster.last_test_detail}
                            </p>
                          ) : null}
                          <p className="mt-0.5 text-[11px] text-subtle">
                            {cluster.last_tested_at
                              ? `测试于 ${formatRelativeTime(cluster.last_tested_at)}`
                              : '尚未测试'}
                          </p>
                        </td>
                        <td>
                          <p className="text-xs text-muted">{cluster.association_count} 个关联</p>
                          <Link
                            to={{
                              pathname: '/kube',
                              search: `?cluster=${encodeURIComponent(cluster.id)}`,
                            }}
                            className="mt-1 inline-flex text-xs font-medium text-accent hover:text-accent-strong"
                          >
                            在总览中管理
                          </Link>
                        </td>
                        <td>
                          <div className="flex flex-wrap items-center justify-end gap-1">
                            <Button
                              size="sm"
                              variant="ghost"
                              aria-label={`测试连接 ${cluster.name}`}
                              loading={
                                testMutation.isPending &&
                                testMutation.variables?.id === cluster.id
                              }
                              disabled={testMutation.isPending}
                              onClick={() => testMutation.mutate(cluster)}
                            >
                              测试连接
                            </Button>
                            <Button
                              size="sm"
                              variant="ghost"
                              aria-label={`编辑集群 ${cluster.name}`}
                              onClick={() => setEditTarget(cluster)}
                            >
                              <Pencil aria-hidden className="h-3.5 w-3.5" />
                              编辑
                            </Button>
                            <Button
                              size="sm"
                              variant="ghost"
                              className="text-danger hover:bg-danger-soft hover:text-danger"
                              aria-label={`删除集群 ${cluster.name}`}
                              title={deleteHint}
                              onClick={() => setDeleteTarget(cluster)}
                            >
                              <Trash2 aria-hidden className="h-3.5 w-3.5" />
                              删除
                            </Button>
                          </div>
                        </td>
                      </tr>
                    )
                  })}
                </tbody>
              </table>
            </TableWrap>
            <p className="mt-2 text-xs text-muted">
              写入命名空间留空表示只读；发现命名空间留空表示使用凭据可见的所有命名空间。仍有 Kagent/Agentgateway
              关联的集群不能删除，需先解除关联。
            </p>
          </>
        )}
      </div>

      {addOpen ? <ClusterAddDialog onClose={() => setAddOpen(false)} /> : null}
      {editTarget ? (
        <ClusterEditDialog cluster={editTarget} onClose={() => setEditTarget(null)} />
      ) : null}
      {deleteTarget ? (
        <ClusterDeleteDialog cluster={deleteTarget} onClose={() => setDeleteTarget(null)} />
      ) : null}
    </section>
  )
}
