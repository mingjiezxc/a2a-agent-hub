import { useEffect, useMemo, useRef } from 'react'
import { Link, NavLink, Outlet, useLocation, useNavigate, useSearchParams } from 'react-router-dom'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { Server } from 'lucide-react'
import { AdminGate } from '../components/layout/AuthStates'
import {
  KubeAdminScopeContext,
  type KubeAdminScopeValue,
} from '../components/kube/KubeClusterContext'
import { KubeClusterScopeBar } from '../components/kube/KubeClusterScopeBar'
import { buttonClasses } from '../components/ui/Button'
import { EmptyState, ErrorState, InlineAlert, Skeleton } from '../components/ui/Feedback'
import { PageHeader, PageScroll } from '../components/ui/Surface'
import { apiRequest, describeApiError } from '../lib/api'
import { queryKeys } from '../lib/query-keys'
import {
  kubeClusterListSchema,
  kubeClusterOverviewPath,
  kubeOverviewSchema,
} from '../lib/kube'
import { cn } from '../lib/utils'

const TABS = [
  { to: '/kube/clusters', label: '集群', end: true },
  { to: '/kube', label: '总览与关联', end: true },
  { to: '/kube/config', label: '配置与密钥' },
  { to: '/kube/mcp', label: 'MCP 部署' },
]

export default function KubeAdminPage() {
  return (
    <AdminGate>
      <KubeAdminContent />
    </AdminGate>
  )
}

function KubeAdminContent() {
  const queryClient = useQueryClient()
  const location = useLocation()
  const navigate = useNavigate()
  const [searchParams, setSearchParams] = useSearchParams()
  const rawClusterParam = searchParams.get('cluster') ?? ''
  const normalizedPath = location.pathname.replace(/\/+$/, '') || '/'
  const isClustersRoute = normalizedPath === '/kube/clusters'

  const clustersQuery = useQuery({
    queryKey: queryKeys.kubeClusters,
    queryFn: ({ signal }) =>
      apiRequest('/api/kube/clusters', { schema: kubeClusterListSchema, signal }),
  })
  const clusters = useMemo(() => clustersQuery.data ?? [], [clustersQuery.data])

  // Selection lives in ?cluster=. Exactly one cluster is auto-selected; multiple
  // clusters never silently fall back to the first one, and a stale URL id is
  // reported instead of being replaced.
  const selectedCluster = useMemo(() => {
    if (!rawClusterParam) return clusters.length === 1 ? clusters[0] : null
    return clusters.find((cluster) => cluster.id === rawClusterParam) ?? null
  }, [clusters, rawClusterParam])
  const selectedClusterId = selectedCluster?.id ?? ''

  useEffect(() => {
    if (!clustersQuery.isSuccess || clusters.length !== 1 || rawClusterParam) return
    setSearchParams(
      (previous) => {
        const next = new URLSearchParams(previous)
        next.set('cluster', clusters[0].id)
        return next
      },
      { replace: true },
    )
  }, [clustersQuery.isSuccess, clusters, rawClusterParam, setSearchParams])

  // Switching clusters cancels in-flight work for the old cluster, drops its
  // cached overview/pages, and remounts the page via the keyed <Outlet> so
  // in-progress drafts and modals never leak across clusters.
  const previousClusterRef = useRef('')
  useEffect(() => {
    if (previousClusterRef.current === selectedClusterId) return
    const previous = previousClusterRef.current
    previousClusterRef.current = selectedClusterId
    if (!previous) return
    void queryClient.cancelQueries({ queryKey: queryKeys.kubeCluster(previous) })
    queryClient.removeQueries({ queryKey: queryKeys.kubeCluster(previous) })
  }, [selectedClusterId, queryClient])

  const overviewQuery = useQuery({
    queryKey: queryKeys.kubeOverview(selectedClusterId),
    queryFn: ({ signal }) =>
      apiRequest(kubeClusterOverviewPath(selectedClusterId), { schema: kubeOverviewSchema, signal }),
    enabled: Boolean(selectedClusterId) && !isClustersRoute,
  })

  const selectCluster = (clusterId: string) => {
    // Switching away from a loaded association returns to the new cluster's
    // overview; a bare association deep link without ?cluster can be resolved
    // by picking its cluster in place.
    if (location.pathname.startsWith('/kube/associations/') && selectedClusterId) {
      navigate({
        pathname: '/kube',
        search: clusterId ? `?cluster=${encodeURIComponent(clusterId)}` : '',
      })
      return
    }
    setSearchParams((previous) => {
      const next = new URLSearchParams(previous)
      if (clusterId) next.set('cluster', clusterId)
      else next.delete('cluster')
      return next
    })
  }

  const scopeValue: KubeAdminScopeValue = {
    clusters,
    clustersPending: clustersQuery.isPending,
    clustersError: clustersQuery.isError ? clustersQuery.error : null,
    refetchClusters: () => {
      void clustersQuery.refetch()
    },
    selectedCluster,
    selectedClusterId,
    selectCluster,
    overview: overviewQuery.data ?? null,
    overviewPending: overviewQuery.isPending,
    overviewError: overviewQuery.isError ? overviewQuery.error : null,
    refetchOverview: () => {
      void overviewQuery.refetch()
    },
  }

  const rawSearch = rawClusterParam ? `?cluster=${encodeURIComponent(rawClusterParam)}` : ''
  const overview = overviewQuery.data ?? null

  return (
    <KubeAdminScopeContext.Provider value={scopeValue}>
      <PageScroll>
        <PageHeader
          title="Kube Admin"
          description="管理多个 Kubernetes 集群连接，发现并关联 Kagent 与 Agentgateway，管理配置、密钥和 MCP 服务。凭据只保存在服务端，不会回显。"
        />
        <nav aria-label="Kube Admin 分区" className="mt-4 flex flex-wrap gap-1 border-b border-line pb-2">
          {TABS.map((tab) => (
            <NavLink
              key={tab.to}
              to={{ pathname: tab.to, search: rawSearch }}
              end={tab.end}
              className={({ isActive }) =>
                cn(
                  'rounded-lg px-3 py-1.5 text-sm font-medium transition-colors',
                  isActive ? 'bg-accent-soft text-accent' : 'text-muted hover:bg-surface-muted hover:text-ink',
                )
              }
            >
              {tab.label}
            </NavLink>
          ))}
        </nav>
        <div className="mt-4 space-y-4">
          {isClustersRoute ? (
            <Outlet />
          ) : clustersQuery.isPending ? (
            <Skeleton className="h-40 w-full" />
          ) : clustersQuery.isError && clusters.length === 0 ? (
            <ErrorState
              title="无法加载集群列表"
              message={describeApiError(clustersQuery.error)}
              onRetry={() => void clustersQuery.refetch()}
            />
          ) : clusters.length === 0 ? (
            <EmptyState
              icon={Server}
              title="还没有配置集群"
              description="添加 config.yaml（kubeconfig）或 API + Token 集群连接后，即可在这里发现资源、管理配置与部署 MCP 服务。"
              action={
                <Link to="/kube/clusters" className={buttonClasses('primary', 'sm')}>
                  添加集群
                </Link>
              }
            />
          ) : (
            <>
              {clustersQuery.isError ? (
                <InlineAlert tone="warning" title="刷新集群列表失败，正在显示上次加载的数据">
                  {describeApiError(clustersQuery.error)}
                </InlineAlert>
              ) : null}
              <KubeClusterScopeBar
                clusters={clusters}
                selectedCluster={selectedCluster}
                overview={overview}
                onSelect={selectCluster}
              />
              {!selectedCluster ? (
                <EmptyState
                  icon={Server}
                  title={rawClusterParam ? '未找到所选集群' : '请选择要管理的集群'}
                  description={
                    rawClusterParam
                      ? `URL 中的集群「${rawClusterParam}」不存在或已被删除，请在上方选择器中重新选择。`
                      : '当前有多个集群，请在上方选择要查看和管理的集群；也可以前往「集群」页新增或编辑连接。'
                  }
                  action={
                    <Link to={{ pathname: '/kube/clusters', search: rawSearch }} className={buttonClasses('primary', 'sm')}>
                      管理集群
                    </Link>
                  }
                />
              ) : overviewQuery.isPending ? (
                <Skeleton className="h-40 w-full" />
              ) : overviewQuery.isError && !overview ? (
                <ErrorState
                  title="无法加载集群状态"
                  message={describeApiError(overviewQuery.error)}
                  onRetry={() => void overviewQuery.refetch()}
                />
              ) : overview ? (
                <>
                  {overviewQuery.isError ? (
                    <InlineAlert tone="warning" title="刷新集群状态失败，正在显示上次加载的数据">
                      {describeApiError(overviewQuery.error)}
                    </InlineAlert>
                  ) : null}
                  {!overview.available ? (
                    <InlineAlert
                      tone="warning"
                      title="集群当前不可用"
                      action={
                        <Link
                          to={{ pathname: '/kube/clusters', search: rawSearch }}
                          className={buttonClasses('secondary', 'sm')}
                        >
                          管理集群
                        </Link>
                      }
                    >
                      {overview.availability_error ||
                        'Hub 无法建立到该集群的连接；请检查凭据、CA 与网络，或在「集群」页更新连接后重新测试。'}
                    </InlineAlert>
                  ) : null}
                  {overview.available && !overview.can_write ? (
                    <InlineAlert tone="info" title="当前集群为只读模式">
                      该集群未配置写入命名空间（为空）。发现、关联与解除关联仍可用；资源配置、ConfigMap/Secret 与 MCP 部署不可用。可在「集群」页编辑该集群的写入命名空间。
                    </InlineAlert>
                  ) : null}
                  <Outlet key={selectedClusterId} />
                </>
              ) : null}
            </>
          )}
        </div>
      </PageScroll>
    </KubeAdminScopeContext.Provider>
  )
}
