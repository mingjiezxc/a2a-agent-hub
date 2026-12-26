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
  kubeAssociationPath,
  kubeClusterAPI,
  kubeStatusVariant,
  looksClusterLocalControllerURL,
  needsHubReachableControllerURL,
  normalizeControllerURLInput,
  type Association,
  type DiscoveryCandidate,
} from '../lib/kube'
import { Badge, StatusBadge } from '../components/ui/Badge'
import { Button } from '../components/ui/Button'
import { ConfirmDialog, Modal } from '../components/ui/Dialog'
import { Field, Input } from '../components/ui/Field'
import { EmptyState, ErrorState, InlineAlert, Skeleton } from '../components/ui/Feedback'
import { TableWrap } from '../components/ui/Surface'
import { useToast } from '../components/ui/Toast'
import { useKubeClusterPage } from '../components/kube/KubeClusterContext'

type AssociationCreateBody =
  | {
      kind: 'kagent'
      name: string
      namespace: string
      controller_url: string
      sync: boolean
    }
  | {
      kind: 'agentgateway'
      name: string
      namespace: string
      gateway_name: string
    }

export default function KubeOverviewPage() {
  const queryClient = useQueryClient()
  const navigate = useNavigate()
  const { notify } = useToast()
  const { cluster, clusterId, overview } = useKubeClusterPage()
  const [deleteTarget, setDeleteTarget] = useState<Association | null>(null)
  const [kagentTarget, setKagentTarget] = useState<DiscoveryCandidate | null>(null)
  const [associateError, setAssociateError] = useState('')

  const discoveryQuery = useQuery({
    queryKey: queryKeys.kubeDiscovery(clusterId),
    queryFn: ({ signal }) =>
      apiRequest(kubeClusterAPI(clusterId, 'discovery'), { schema: discoverySchema, signal }),
    enabled: overview.available,
  })
  const associationsQuery = useQuery({
    queryKey: queryKeys.kubeAssociations(clusterId),
    queryFn: ({ signal }) =>
      apiRequest(kubeClusterAPI(clusterId, 'associations'), {
        schema: associationListSchema,
        signal,
      }),
  })

  const associate = useMutation({
    mutationFn: (body: AssociationCreateBody) =>
      apiRequest<Association>(kubeClusterAPI(clusterId, 'associations'), {
        method: 'POST',
        body,
        schema: associationSchema,
      }),
    onSuccess: (created) => {
      setKagentTarget(null)
      setAssociateError('')
      void queryClient.invalidateQueries({ queryKey: queryKeys.kubeAssociations(clusterId) })
      void queryClient.invalidateQueries({ queryKey: queryKeys.kubeDiscovery(clusterId) })
      void queryClient.invalidateQueries({ queryKey: queryKeys.kubeClusters })
      notify({
        title: '关联已创建',
        description: `${created.name} · ns/${created.namespace}`,
        variant: 'success',
      })
      navigate(kubeAssociationPath(created.kind, created.id, clusterId))
    },
    onError: (error) => {
      const message = describeApiError(error)
      setAssociateError(message)
      notify({ title: '关联失败', description: message, variant: 'error' })
    },
  })

  const remove = useMutation({
    mutationFn: (association: Association) =>
      apiRequest<null>(
        kubeClusterAPI(
          clusterId,
          `associations/${association.kind}/${encodeURIComponent(association.id)}`,
        ),
        { method: 'DELETE' },
      ),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: queryKeys.kubeAssociations(clusterId) })
      void queryClient.invalidateQueries({ queryKey: queryKeys.kubeDiscovery(clusterId) })
      void queryClient.invalidateQueries({ queryKey: queryKeys.kubeClusters })
      setDeleteTarget(null)
      notify({
        title: '已解除关联',
        description: '集群资源和 Hub 中的 Agent 行都会保留。',
        variant: 'success',
      })
    },
    onError: (error) =>
      notify({ title: '解除关联失败', description: describeApiError(error), variant: 'error' }),
  })

  const discovery = discoveryQuery.data
  const associations = associationsQuery.data ?? []
  const associated = new Set(associations.map((a) => `${a.kind}/${a.id}`))

  const handleAssociate = (candidate: DiscoveryCandidate) => {
    setAssociateError('')
    if (candidate.kind === 'kagent') {
      if (needsHubReachableControllerURL(cluster)) {
        setKagentTarget(candidate)
        return
      }
      associate.mutate({
        kind: 'kagent',
        name: candidate.name,
        namespace: candidate.namespace,
        controller_url: candidate.controller_url,
        sync: true,
      })
      return
    }
    associate.mutate({
      kind: 'agentgateway',
      name: `gateway-${candidate.namespace}-${candidate.gateway_name}`,
      namespace: candidate.namespace,
      gateway_name: candidate.gateway_name,
    })
  }

  return (
    <div className="space-y-4">
      <section className="surface-card p-4">
        <div className="flex flex-wrap items-start justify-between gap-3">
          <div>
            <h2 className="flex items-center gap-2 text-sm font-semibold text-ink">
              <ScanSearch aria-hidden className="h-4 w-4 text-accent" />
              自动发现
            </h2>
            <p className="mt-1 text-xs text-muted">
              自动搜索 kagent-controller / kagent-ui 以及 agentgateway Gateway。发现不代表写入，需逐个确认关联；外部集群的 kagent Controller 需填写 Hub 可访问地址。
            </p>
          </div>
          <Button
            size="sm"
            loading={discoveryQuery.isFetching}
            disabled={!overview.available}
            onClick={() => {
              void discoveryQuery.refetch()
              void associationsQuery.refetch()
            }}
          >
            <RefreshCw aria-hidden className="h-3.5 w-3.5" />
            重新扫描
          </Button>
        </div>

        {!overview.available ? (
          <p className="mt-4 rounded-lg border border-line bg-surface-muted/50 px-3 py-6 text-center text-xs text-muted">
            集群当前不可用，无法自动发现。请先在「集群」页检查凭据与网络并测试连接。
          </p>
        ) : discoveryQuery.isPending ? (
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
              clusterId={clusterId}
              onAssociate={handleAssociate}
            />
            <CandidateGroup
              title="Agentgateway"
              candidates={discovery?.agentgateway ?? []}
              associated={associated}
              pending={associate.isPending}
              clusterId={clusterId}
              onAssociate={handleAssociate}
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
            <p className="mt-1 text-xs text-muted">
              当前集群：{cluster.name}。关联只登记来源；解除关联不会删除集群资源、Agent、会话或 ACL。
            </p>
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
            <TableWrap label="Kube 关联列表">
              <table className="table-shell">
                <thead>
                  <tr>
                    <th scope="col">关联</th>
                    <th scope="col">集群</th>
                    <th scope="col">类型 / 目标</th>
                    <th scope="col">状态</th>
                    <th scope="col">操作</th>
                  </tr>
                </thead>
                <tbody>
                  {associations.map((item) => (
                    <tr key={`${item.kind}/${item.id}`}>
                      <td>
                        <p className="font-medium text-ink">{item.name}</p>
                        <p className="text-xs text-muted">
                          {item.kind === 'kagent'
                            ? `${item.agent_count} 个 Agent`
                            : `Gateway ${item.gateway_name}`}
                        </p>
                      </td>
                      <td>
                        <p className="text-xs font-medium text-ink">
                          {item.cluster_name || cluster.name}
                        </p>
                        <p className="font-mono text-[11px] text-subtle">
                          {item.cluster_id || clusterId}
                        </p>
                      </td>
                      <td>
                        <Badge variant={item.kind === 'kagent' ? 'accent' : 'outline'}>
                          {item.kind}
                        </Badge>
                        <p className="mt-1 font-mono text-xs text-muted">ns/{item.namespace}</p>
                      </td>
                      <td>
                        <StatusBadge
                          label={item.status || 'unknown'}
                          variant={kubeStatusVariant(item.status)}
                        />
                        {item.status_detail ? (
                          <p
                            className="mt-1 max-w-52 truncate text-xs text-muted"
                            title={item.status_detail}
                          >
                            {item.status_detail}
                          </p>
                        ) : null}
                      </td>
                      <td>
                        <div className="flex flex-wrap gap-1">
                          <Link
                            to={kubeAssociationPath(item.kind, item.id, clusterId)}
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

      {kagentTarget ? (
        <KagentAssociateDialog
          candidate={kagentTarget}
          pending={associate.isPending}
          error={associateError}
          onClose={() => {
            if (associate.isPending) return
            setKagentTarget(null)
            setAssociateError('')
          }}
          onSubmit={(controllerURL) => {
            if (!kagentTarget) return
            setAssociateError('')
            associate.mutate({
              kind: 'kagent',
              name: kagentTarget.name,
              namespace: kagentTarget.namespace,
              controller_url: controllerURL,
              sync: true,
            })
          }}
        />
      ) : null}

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

function KagentAssociateDialog({
  candidate,
  pending,
  error,
  onClose,
  onSubmit,
}: {
  candidate: DiscoveryCandidate
  pending: boolean
  error: string
  onClose: () => void
  onSubmit: (controllerURL: string) => void
}) {
  const [controllerURL, setControllerURL] = useState(candidate.controller_url || '')
  const [fieldError, setFieldError] = useState('')

  const submit = () => {
    const normalized = normalizeControllerURLInput(controllerURL)
    if (normalized.error) {
      setFieldError(normalized.error)
      return
    }
    setFieldError('')
    onSubmit(normalized.value)
  }

  return (
    <Modal
      open
      onOpenChange={(open) => {
        if (!open) onClose()
      }}
      title="关联 Kagent"
      description={`将 ${candidate.name}（ns/${candidate.namespace}）关联到当前集群。`}
      size="md"
      footer={
        <>
          <Button variant="ghost" onClick={onClose} disabled={pending}>
            取消
          </Button>
          <Button variant="primary" loading={pending} onClick={submit}>
            创建关联
          </Button>
        </>
      }
    >
      <div className="space-y-4">
        {error ? (
          <InlineAlert tone="danger" title="关联失败">
            {error}
          </InlineAlert>
        ) : null}
        <InlineAlert tone="warning" title="需要 Hub 可访问的 Controller 地址">
          当前集群不是 Hub 内置集群。自动发现的地址{' '}
          <span className="break-all font-mono">{candidate.controller_url || '（无）'}</span>{' '}
          通常是集群内 Service 地址，Hub 可能无法直接访问。请填写 Hub 可访问的地址（如 Ingress、NodePort
          或隧道），并确认它指向 kagent-controller。
        </InlineAlert>
        <Field
          label="Hub 可访问的 Controller URL"
          htmlFor="kube-kagent-controller-url"
          required
          error={fieldError}
          hint="必须是 http(s) 绝对地址；保存为关联的 controller_url，可在关联设置中修改。"
        >
          <Input
            id="kube-kagent-controller-url"
            className="font-mono text-xs"
            value={controllerURL}
            placeholder="https://kagent.example.com"
            onChange={(event) => {
              setControllerURL(event.target.value)
              setFieldError('')
            }}
          />
        </Field>
        {looksClusterLocalControllerURL(controllerURL) ? (
          <p className="text-xs text-warning">
            当前地址看起来是集群内地址（.svc.cluster.local / localhost），Hub 通常无法访问。
          </p>
        ) : null}
        <p className="text-xs text-muted">关联会使用此地址同步 Agent；不会修改集群内资源。</p>
      </div>
    </Modal>
  )
}

function CandidateGroup({
  title,
  candidates,
  associated,
  pending,
  clusterId,
  onAssociate,
}: {
  title: string
  candidates: DiscoveryCandidate[]
  associated: Set<string>
  pending: boolean
  clusterId: string
  onAssociate: (candidate: DiscoveryCandidate) => void
}) {
  return (
    <div className="rounded-lg border border-line">
      <div className="border-b border-line bg-surface-muted/50 px-3 py-2 text-xs font-semibold text-ink">
        {title}
      </div>
      {candidates.length === 0 ? (
        <p className="px-3 py-6 text-center text-xs text-muted">没有发现可关联的安装。</p>
      ) : (
        <ul className="divide-y divide-line">
          {candidates.map((candidate) => {
            const key = `${candidate.kind}/${candidate.associated_id}`
            const isAssociated = Boolean(candidate.associated_id) && associated.has(key)
            return (
              <li
                key={`${candidate.namespace}/${candidate.name}`}
                className="flex flex-wrap items-center gap-3 px-3 py-3"
              >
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
                      to={kubeAssociationPath(candidate.kind, candidate.associated_id, clusterId)}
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
