import { useState } from 'react'
import { Link, useNavigate } from 'react-router-dom'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Boxes, Link2, RefreshCw, ScanSearch, Trash2 } from 'lucide-react'
import { apiRequest, describeApiError } from '../lib/api'
import { queryKeys } from '../lib/query-keys'
import {
  associationSchema,
  associationListSchema,
  discoverySchema,
  kubeOverviewSchema,
  kubeAssociationPath,
  kubeStatusVariant,
  type Association,
  type DiscoveryCandidate,
} from '../lib/kube'
import { Badge, StatusBadge } from '../components/ui/Badge'
import { Button } from '../components/ui/Button'
import { ConfirmDialog } from '../components/ui/Dialog'
import { EmptyState, ErrorState, InlineAlert, Skeleton } from '../components/ui/Feedback'
import { TableWrap } from '../components/ui/Surface'
import { useToast } from '../components/ui/Toast'

export default function KubeOverviewPage() {
  const queryClient = useQueryClient()
  const navigate = useNavigate()
  const { notify } = useToast()
  const [deleteTarget, setDeleteTarget] = useState<Association | null>(null)

  const overviewQuery = useQuery({
    queryKey: queryKeys.kubeOverview,
    queryFn: ({ signal }) => apiRequest('/api/kube/overview', { schema: kubeOverviewSchema, signal }),
  })
  const discoveryQuery = useQuery({
    queryKey: queryKeys.kubeDiscovery,
    queryFn: ({ signal }) => apiRequest('/api/kube/discovery', { schema: discoverySchema, signal }),
  })
  const associationsQuery = useQuery({
    queryKey: queryKeys.kubeAssociations,
    queryFn: ({ signal }) => apiRequest('/api/kube/associations', { schema: associationListSchema, signal }),
  })

  const associate = useMutation({
    mutationFn: (candidate: DiscoveryCandidate) => {
      const body =
        candidate.kind === 'kagent'
          ? {
              kind: 'kagent',
              name: candidate.name,
              namespace: candidate.namespace,
              controller_url: candidate.controller_url,
              sync: true,
            }
          : {
              kind: 'agentgateway',
              name: `gateway-${candidate.namespace}-${candidate.gateway_name}`,
              namespace: candidate.namespace,
              gateway_name: candidate.gateway_name,
            }
      return apiRequest<Association>('/api/kube/associations', {
        method: 'POST',
        body,
        schema: associationSchema,
      })
    },
    onSuccess: (created) => {
      void queryClient.invalidateQueries({ queryKey: queryKeys.kubeAssociations })
      void queryClient.invalidateQueries({ queryKey: queryKeys.kubeDiscovery })
      notify({ title: '关联已创建', description: `${created.name} · ns/${created.namespace}`, variant: 'success' })
      navigate(kubeAssociationPath(created.kind, created.id))
    },
    onError: (error) => notify({ title: '关联失败', description: describeApiError(error), variant: 'error' }),
  })

  const remove = useMutation({
    mutationFn: (association: Association) =>
      apiRequest<null>(`/api/kube/associations/${association.kind}/${encodeURIComponent(association.id)}`, {
        method: 'DELETE',
      }),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: queryKeys.kubeAssociations })
      void queryClient.invalidateQueries({ queryKey: queryKeys.kubeDiscovery })
      setDeleteTarget(null)
      notify({ title: '已解除关联', description: '集群资源和 Hub 中的 Agent 行都会保留。', variant: 'success' })
    },
    onError: (error) => notify({ title: '解除关联失败', description: describeApiError(error), variant: 'error' }),
  })

  const overview = overviewQuery.data
  const discovery = discoveryQuery.data
  const associations = associationsQuery.data ?? []
  const associated = new Set(associations.map((a) => `${a.kind}/${a.id}`))

  return (
    <div className="space-y-4">
      {overviewQuery.isError ? (
        <InlineAlert tone="danger" title="无法加载 Kube Admin 配置">
          {describeApiError(overviewQuery.error)}
        </InlineAlert>
      ) : null}
      {overview && !overview.in_cluster ? (
        <InlineAlert tone="warning" title="当前实例不在 Kubernetes 集群内">
          自动发现与所有 Kube Admin 操作都需要集群内 ServiceAccount；非集群实例只能查看说明。
        </InlineAlert>
      ) : null}
      {overview && overview.in_cluster && !overview.can_write ? (
        <InlineAlert tone="info" title="当前为只读模式">
          未配置 KUBE_WRITE_NAMESPACES，资源配置、ConfigMap/Secret 与 MCP 部署不可用；发现、关联和解除关联仍可用（受读 RBAC 限制）。
        </InlineAlert>
      ) : null}
      {overview && overview.can_write ? (
        <p className="text-xs text-muted">
          写入命名空间：{overview.write_namespaces.map((ns) => `ns/${ns}`).join('、')}
        </p>
      ) : null}

      <section className="surface-card p-4">
        <div className="flex flex-wrap items-start justify-between gap-3">
          <div>
            <h2 className="flex items-center gap-2 text-sm font-semibold text-ink">
              <ScanSearch aria-hidden className="h-4 w-4 text-accent" />
              自动发现
            </h2>
            <p className="mt-1 text-xs text-muted">
              自动搜索 kagent-controller / kagent-ui 以及 agentgateway Gateway。发现不代表写入，需逐个确认关联。
            </p>
          </div>
          <Button
            size="sm"
            loading={discoveryQuery.isFetching}
            onClick={() => {
              void discoveryQuery.refetch()
              void associationsQuery.refetch()
            }}
          >
            <RefreshCw aria-hidden className="h-3.5 w-3.5" />
            重新扫描
          </Button>
        </div>

        {discoveryQuery.isPending ? (
          <div className="mt-4 space-y-2">
            <Skeleton className="h-12 w-full" />
            <Skeleton className="h-12 w-full" />
          </div>
        ) : discoveryQuery.isError ? (
          <ErrorState
            compact
            className="mt-4"
            title="扫描失败"
            message={describeApiError(discoveryQuery.error)}
            onRetry={() => void discoveryQuery.refetch()}
          />
        ) : (
          <div className="mt-4 grid gap-4 lg:grid-cols-2">
            <CandidateGroup
              title="Kagent"
              candidates={discovery?.kagent ?? []}
              associated={associated}
              pending={associate.isPending}
              onAssociate={(candidate) => associate.mutate(candidate)}
            />
            <CandidateGroup
              title="Agentgateway"
              candidates={discovery?.agentgateway ?? []}
              associated={associated}
              pending={associate.isPending}
              onAssociate={(candidate) => associate.mutate(candidate)}
            />
          </div>
        )}
        {discovery?.warnings.length ? (
          <InlineAlert tone="warning" title="部分发现请求不可用" className="mt-3">
            {discovery.warnings.join('；')}
          </InlineAlert>
        ) : null}
      </section>

      <section className="surface-card p-4">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div>
            <h2 className="flex items-center gap-2 text-sm font-semibold text-ink">
              <Link2 aria-hidden className="h-4 w-4 text-accent" />
              已关联
            </h2>
            <p className="mt-1 text-xs text-muted">关联只登记来源；解除关联不会删除集群资源、Agent、会话或 ACL。</p>
          </div>
          <Button size="sm" variant="ghost" onClick={() => void associationsQuery.refetch()}>
            <RefreshCw aria-hidden className="h-3.5 w-3.5" />
            刷新
          </Button>
        </div>
        <div className="mt-3">
          {associationsQuery.isPending ? (
            <Skeleton className="h-14 w-full" />
          ) : associationsQuery.isError ? (
            <ErrorState
              compact
              title="无法加载关联"
              message={describeApiError(associationsQuery.error)}
              onRetry={() => void associationsQuery.refetch()}
            />
          ) : associations.length === 0 ? (
            <EmptyState
              icon={Boxes}
              title="还没有关联"
              description="先在上方扫描结果中确认并关联一个 Kagent 或 Agentgateway。"
            />
          ) : (
            <TableWrap>
              <table className="table-shell">
                <thead>
                  <tr>
                    <th>关联</th>
                    <th>类型 / 目标</th>
                    <th>状态</th>
                    <th>操作</th>
                  </tr>
                </thead>
                <tbody>
                  {associations.map((item) => (
                    <tr key={`${item.kind}/${item.id}`}>
                      <td>
                        <p className="font-medium text-ink">{item.name}</p>
                        <p className="text-xs text-muted">
                          {item.kind === 'kagent' ? `${item.agent_count} 个 Agent` : `Gateway ${item.gateway_name}`}
                        </p>
                      </td>
                      <td>
                        <Badge variant={item.kind === 'kagent' ? 'accent' : 'outline'}>{item.kind}</Badge>
                        <p className="mt-1 font-mono text-xs text-muted">ns/{item.namespace}</p>
                      </td>
                      <td>
                        <StatusBadge
                          label={item.status || 'unknown'}
                          variant={kubeStatusVariant(item.status)}
                        />
                        {item.status_detail ? (
                          <p className="mt-1 max-w-52 truncate text-xs text-muted" title={item.status_detail}>
                            {item.status_detail}
                          </p>
                        ) : null}
                      </td>
                      <td>
                        <div className="flex flex-wrap gap-1">
                          <Link
                            to={kubeAssociationPath(item.kind, item.id)}
                            className="inline-flex h-8 items-center rounded-lg px-3 text-xs font-medium text-accent hover:bg-accent-soft"
                          >
                            管理工作区
                          </Link>
                          <Button
                            size="icon-sm"
                            variant="ghost"
                            aria-label="解除关联"
                            className="text-danger hover:bg-danger-soft hover:text-danger"
                            onClick={() => setDeleteTarget(item)}
                          >
                            <Trash2 aria-hidden className="h-3.5 w-3.5" />
                          </Button>
                        </div>
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </TableWrap>
          )}
        </div>
      </section>

      <ConfirmDialog
        open={Boolean(deleteTarget)}
        onOpenChange={(open) => {
          if (!open) setDeleteTarget(null)
        }}
        title="解除关联？"
        description={`将解除 ${deleteTarget?.name ?? ''} 与 Hub 的关联；集群资源、已发现的 Agent、会话与 ACL 都会保留。`}
        confirmLabel="解除关联"
        destructive
        loading={remove.isPending}
        onConfirm={() => {
          if (deleteTarget) remove.mutate(deleteTarget)
        }}
      />
    </div>
  )
}

function CandidateGroup({
  title,
  candidates,
  associated,
  pending,
  onAssociate,
}: {
  title: string
  candidates: DiscoveryCandidate[]
  associated: Set<string>
  pending: boolean
  onAssociate: (candidate: DiscoveryCandidate) => void
}) {
  return (
    <div className="rounded-lg border border-line">
      <div className="border-b border-line bg-surface-muted/50 px-3 py-2 text-xs font-semibold text-ink">{title}</div>
      {candidates.length === 0 ? (
        <p className="px-3 py-6 text-center text-xs text-muted">没有发现可关联的安装。</p>
      ) : (
        <ul className="divide-y divide-line">
          {candidates.map((candidate) => {
            const key = `${candidate.kind}/${candidate.associated_id}`
            const isAssociated = Boolean(candidate.associated_id) && associated.has(key)
            return (
              <li key={`${candidate.namespace}/${candidate.name}`} className="flex flex-wrap items-center gap-3 px-3 py-3">
                <div className="min-w-0 flex-1">
                  <p className="text-sm font-medium text-ink">{candidate.name}</p>
                  <p className="mt-0.5 text-xs text-muted">
                    ns/{candidate.namespace} · {candidate.detail || '—'}
                  </p>
                  {candidate.kind === 'agentgateway' && candidate.gateway_class ? (
                    <p className="text-xs text-subtle">GatewayClass {candidate.gateway_class}</p>
                  ) : null}
                </div>
                <div className="flex items-center gap-2">
                  <Badge variant={candidate.associable ? 'success' : 'warning'}>
                    {candidate.associable ? '可关联' : '不可关联'}
                  </Badge>
                  {candidate.associated_id ? (
                    <Link
                      to={kubeAssociationPath(candidate.kind, candidate.associated_id)}
                      className="text-xs font-medium text-accent hover:text-accent-strong"
                    >
                      {isAssociated ? '管理' : '查看关联'}
                    </Link>
                  ) : (
                    <Button
                      size="sm"
                      variant="primary"
                      disabled={!candidate.associable || pending}
                      onClick={() => onAssociate(candidate)}
                    >
                      关联
                    </Button>
                  )}
                </div>
              </li>
            )
          })}
        </ul>
      )}
    </div>
  )
}
