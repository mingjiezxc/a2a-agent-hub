import { useState } from 'react'
import { Link, useNavigate, useParams } from 'react-router-dom'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { ArrowLeft, ExternalLink, RefreshCw, Trash2 } from 'lucide-react'
import { apiRequest, describeApiError } from '../lib/api'
import { queryKeys } from '../lib/query-keys'
import {
  associationDetailSchema,
  associationSchema,
  kubeAssociationPath,
  kubeClusterAPI,
  kubeStatusVariant,
  looksClusterLocalControllerURL,
  needsHubReachableControllerURL,
  normalizeControllerURLInput,
  type AssociationDetail,
  type KubeCluster,
} from '../lib/kube'
import { formatRelativeTime } from '../lib/format'
import { Badge, StatusBadge } from '../components/ui/Badge'
import { Button, buttonClasses } from '../components/ui/Button'
import { ConfirmDialog } from '../components/ui/Dialog'
import { Field, Input, Select } from '../components/ui/Field'
import { ErrorState, InlineAlert, Skeleton } from '../components/ui/Feedback'
import { KeyValue, TableWrap } from '../components/ui/Surface'
import { SwitchField } from '../components/ui/Switch'
import { useToast } from '../components/ui/Toast'
import { ResourceTab } from '../components/kube/ResourceTab'
import { ScheduledRunsTab } from '../components/kube/ScheduledRunsTab'
import { useKubeClusterPage } from '../components/kube/KubeClusterContext'

export default function KubeAssociationPage() {
  const { kind = '', id = '' } = useParams()
  const { clusterId } = useKubeClusterPage()
  return <AssociationWorkspace key={`${clusterId}/${kind}/${id}`} kind={kind} id={id} />
}

function AssociationWorkspace({ kind, id }: { kind: string; id: string }) {
  const queryClient = useQueryClient()
  const navigate = useNavigate()
  const { notify } = useToast()
  const { cluster, clusterId, overview } = useKubeClusterPage()
  const [tab, setTab] = useState('overview')
  const [deleteOpen, setDeleteOpen] = useState(false)

  const detailQuery = useQuery({
    queryKey: queryKeys.kubeAssociation(clusterId, kind, id),
    queryFn: ({ signal }) =>
      apiRequest(
        kubeClusterAPI(
          clusterId,
          `associations/${encodeURIComponent(kind)}/${encodeURIComponent(id)}`,
        ),
        { schema: associationDetailSchema, signal },
      ),
  })
  const associationsQuery = useQuery({
    queryKey: queryKeys.kubeAssociations(clusterId),
    queryFn: ({ signal }) =>
      apiRequest(kubeClusterAPI(clusterId, 'associations'), {
        schema: associationSchema.array(),
        signal,
      }),
    enabled: kind === 'agentgateway' && tab === 'egress',
  })

  const sync = useMutation({
    mutationFn: () =>
      apiRequest(
        kubeClusterAPI(
          clusterId,
          `associations/${encodeURIComponent(kind)}/${encodeURIComponent(id)}/sync`,
        ),
        { method: 'POST', schema: associationSchema },
      ),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: queryKeys.kubeAssociation(clusterId, kind, id) })
      void queryClient.invalidateQueries({ queryKey: queryKeys.kubeAssociations(clusterId) })
      void queryClient.invalidateQueries({ queryKey: queryKeys.kubeDiscovery(clusterId) })
      void queryClient.invalidateQueries({ queryKey: queryKeys.kubeClusters })
      notify({ title: '同步完成', variant: 'success' })
    },
    onError: (error) => notify({ title: '同步失败', description: describeApiError(error), variant: 'error' }),
  })

  const remove = useMutation({
    mutationFn: () =>
      apiRequest<null>(
        kubeClusterAPI(
          clusterId,
          `associations/${encodeURIComponent(kind)}/${encodeURIComponent(id)}`,
        ),
        { method: 'DELETE' },
      ),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: queryKeys.kubeAssociations(clusterId) })
      void queryClient.invalidateQueries({ queryKey: queryKeys.kubeDiscovery(clusterId) })
      void queryClient.invalidateQueries({ queryKey: queryKeys.kubeClusters })
      notify({ title: '已解除关联', variant: 'success' })
      navigate(`/kube?cluster=${encodeURIComponent(clusterId)}`)
    },
    onError: (error) => notify({ title: '解除关联失败', description: describeApiError(error), variant: 'error' }),
  })

  if (detailQuery.isPending) return <Skeleton className="h-40 w-full" />
  if (detailQuery.isError) {
    return (
      <ErrorState
        title="无法加载关联"
        message={describeApiError(detailQuery.error)}
        onRetry={() => void detailQuery.refetch()}
      />
    )
  }
  const detail = detailQuery.data
  const assoc = detail.association
  const canWriteNamespace =
    overview.available && overview.can_write && overview.write_namespaces.includes(assoc.namespace)
  const canEditAssociation = overview.available

  const tabs =
    kind === 'kagent'
      ? [
          { key: 'overview', label: '概览与 UI' },
          { key: 'agents', label: `Agents (${detail.items.length})` },
          { key: 'models', label: 'Models' },
          { key: 'tools', label: 'MCP 工具' },
          { key: 'egress', label: 'Egress 策略' },
          { key: 'scheduled-runs', label: '定时任务（只读）' },
          { key: 'settings', label: '设置' },
        ]
      : [
          { key: 'overview', label: '概览' },
          { key: 'models', label: 'Models' },
          { key: 'routers', label: 'Routers' },
          { key: 'rules', label: 'Rules' },
          { key: 'vmcps', label: 'vMCP' },
          { key: 'egress', label: 'Egress 策略' },
          { key: 'settings', label: '设置' },
        ]

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="min-w-0">
          <Link
            to={{ pathname: '/kube', search: `?cluster=${encodeURIComponent(clusterId)}` }}
            className="inline-flex items-center gap-1 text-xs font-medium text-muted hover:text-ink"
          >
            <ArrowLeft aria-hidden className="h-3.5 w-3.5" />
            返回 Kube Admin
          </Link>
          <h2 className="mt-1 flex flex-wrap items-center gap-2 text-lg font-semibold text-ink">
            {assoc.name}
            <Badge variant={kind === 'kagent' ? 'accent' : 'outline'}>{kind}</Badge>
            <StatusBadge
              label={assoc.status || 'unknown'}
              variant={kubeStatusVariant(assoc.status)}
            />
          </h2>
          <p className="mt-1 flex flex-wrap items-center gap-x-2 gap-y-0.5 text-xs text-muted">
            <span>集群：{assoc.cluster_name || cluster.name}</span>
            <span>· ns/{assoc.namespace}</span>
            {assoc.last_synced_at ? (
              <span>· 最近同步 {formatRelativeTime(assoc.last_synced_at)}</span>
            ) : null}
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <button
            className={buttonClasses('secondary', 'sm')}
            disabled={sync.isPending || !overview.available}
            onClick={() => sync.mutate()}
          >
            <RefreshCw aria-hidden className="h-3.5 w-3.5" />
            刷新同步
          </button>
        </div>
      </div>
      {assoc.status_detail ? <InlineAlert tone="warning">{assoc.status_detail}</InlineAlert> : null}

      <div className="flex flex-wrap gap-1 border-b border-line pb-2">
        {tabs.map((item) => (
          <button
            key={item.key}
            className={
              item.key === tab
                ? 'rounded-lg bg-accent-soft px-3 py-1.5 text-xs font-medium text-accent'
                : 'rounded-lg px-3 py-1.5 text-xs font-medium text-muted hover:bg-surface-muted hover:text-ink'
            }
            onClick={() => setTab(item.key)}
          >
            {item.label}
          </button>
        ))}
      </div>

      {tab === 'overview' && kind === 'kagent' ? (
        <KagentOverview detail={detail} canWrite={canEditAssociation} />
      ) : null}
      {tab === 'overview' && kind === 'agentgateway' ? (
        <div className="grid gap-4 lg:grid-cols-2">
          <section className="surface-card p-4">
            <h3 className="text-sm font-semibold text-ink">Gateway 关联</h3>
            <div className="mt-3 space-y-2">
              <KeyValue label="集群">{assoc.cluster_name || cluster.name}</KeyValue>
              <KeyValue label="Gateway">ns/{assoc.namespace} / {assoc.gateway_name || '—'}</KeyValue>
              <KeyValue label="GatewayClass">{assoc.gateway_class || '—'}</KeyValue>
              <KeyValue label="状态">{assoc.enabled ? '已启用' : '已停用'}</KeyValue>
            </div>
          </section>
          <section className="surface-card p-4">
            <h3 className="text-sm font-semibold text-ink">可配置资源</h3>
            <p className="mt-2 text-xs leading-5 text-muted">
              使用 Models、Routers、Rules、vMCP 标签页管理 CR。Gateway 本身只读，HTTPRoute 的 parentRefs 会自动固定为当前 Gateway。
              EgressPolicy 属于 kagent API，请在 Egress 策略标签页中跳转到 kagent 关联。
            </p>
          </section>
        </div>
      ) : null}

      {tab === 'agents' && kind === 'kagent' ? (
        <section className="surface-card p-4">
          <h3 className="text-sm font-semibold text-ink">Kagent Agent 目录</h3>
          {detail.items.length === 0 ? (
            <p className="mt-3 text-xs text-muted">这个关联还没有发现 Agent。</p>
          ) : (
            <TableWrap label="Kagent Agent 目录" className="mt-3">
              <table className="table-shell">
                <thead>
                  <tr>
                    <th scope="col">Agent</th>
                    <th scope="col">模板</th>
                    <th scope="col">模型</th>
                    <th scope="col">状态</th>
                    <th scope="col">操作</th>
                  </tr>
                </thead>
                <tbody>
                  {detail.items.map((item) => (
                    <tr key={item.ref}>
                      <td>
                        <p className="font-medium text-ink">{item.name}</p>
                        <p className="font-mono text-xs text-muted">{item.ref}</p>
                      </td>
                      <td className="text-xs text-muted">{item.template || '—'}</td>
                      <td className="text-xs text-muted">{item.model || '—'}</td>
                      <td>
                        <Badge variant={item.ready ? 'success' : 'warning'}>{item.ready ? 'Ready' : '未就绪'}</Badge>
                        <p className="mt-1 text-xs text-muted">{item.state || item.agent_status || '—'}</p>
                      </td>
                      <td>
                        {item.agent_id ? (
                          <Link to={`/agents/${item.agent_id}`} className="text-xs font-medium text-accent">
                            在 Agents 中查看
                          </Link>
                        ) : (
                          <span className="text-xs text-muted">—</span>
                        )}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </TableWrap>
          )}
        </section>
      ) : null}

      {tab === 'models' && kind === 'kagent' ? (
        <ResourceTab
          clusterId={clusterId}
          type="kagent.models"
          association={id}
          namespace={assoc.namespace}
          canWrite={canWriteNamespace}
        />
      ) : null}
      {tab === 'tools' && kind === 'kagent' ? (
        <ResourceTab
          clusterId={clusterId}
          type="kagent.tools"
          association={id}
          namespace={assoc.namespace}
          canWrite={canWriteNamespace}
        />
      ) : null}
      {tab === 'scheduled-runs' && kind === 'kagent' ? (
        <ScheduledRunsTab
          clusterId={clusterId}
          associationId={assoc.id}
          consoleUrl={assoc.console_url || detail.kagent_ui?.external_url || ''}
        />
      ) : null}

      {tab === 'egress' && kind === 'kagent' ? (
        <ResourceTab
          clusterId={clusterId}
          type="kagent.egress"
          association={id}
          namespace={assoc.namespace}
          canWrite={canWriteNamespace}
        />
      ) : null}

      {kind === 'agentgateway' && ['models', 'routers', 'rules', 'vmcps'].includes(tab) ? (
        <ResourceTab
          clusterId={clusterId}
          type={`gateway.${tab}`}
          association={id}
          namespace={assoc.namespace}
          canWrite={canWriteNamespace}
        />
      ) : null}
      {tab === 'egress' && kind === 'agentgateway' ? (
        <div className="surface-card p-4">
          <h3 className="text-sm font-semibold text-ink">EgressPolicy 属于 Kagent</h3>
          <p className="mt-2 text-xs leading-5 text-muted">
            EgressPolicy 使用 api.kagent.dev/v1alpha3，由 Kagent 关联管理。请在下方进入一个 kagent 关联的「Egress 策略」标签页。
          </p>
          <div className="mt-3 flex flex-wrap gap-2">
            {(associationsQuery.data ?? [])
              .filter((a) => a.kind === 'kagent')
              .map((a) => (
                <Link
                  key={a.id}
                  to={kubeAssociationPath('kagent', a.id, clusterId)}
                  className={buttonClasses('secondary', 'sm')}
                >
                  {a.name}
                </Link>
              ))}
            {associationsQuery.isSuccess &&
            (associationsQuery.data ?? []).filter((a) => a.kind === 'kagent').length === 0 ? (
              <span className="text-xs text-muted">还没有 kagent 关联；请先在 Kube Admin 总览中关联。</span>
            ) : null}
          </div>
        </div>
      ) : null}

      {tab === 'settings' ? (
        <AssociationSettings
          key={assoc.id}
          clusterId={clusterId}
          cluster={cluster}
          kind={kind}
          detail={detail}
          canWrite={canEditAssociation}
          onDelete={() => setDeleteOpen(true)}
        />
      ) : null}

      <ConfirmDialog
        open={deleteOpen}
        onOpenChange={setDeleteOpen}
        title="解除关联？"
        description="只解除 Hub 关联，不会删除集群资源、Agent、会话或 ACL。"
        confirmLabel="解除关联"
        destructive
        loading={remove.isPending}
        onConfirm={() => remove.mutate()}
      />
    </div>
  )
}

function KagentOverview({ detail, canWrite }: { detail: AssociationDetail; canWrite: boolean }) {
  const assoc = detail.association
  const ui = detail.kagent_ui
  const external = assoc.console_url || ui?.external_url || ''
  return (
    <div className="grid gap-4 lg:grid-cols-2">
      <section className="surface-card p-4">
        <h3 className="text-sm font-semibold text-ink">Kagent 关联</h3>
        <div className="mt-3 space-y-2">
          <KeyValue label="集群">{assoc.cluster_name || assoc.cluster_id}</KeyValue>
          <KeyValue label="Controller">
            <span className="block break-all font-mono text-xs text-muted">{assoc.controller_url || '—'}</span>
          </KeyValue>
          <KeyValue label="Agent 数量">
            {assoc.agent_count} 个，源端缺失 {assoc.missing_count} 个
          </KeyValue>
          <KeyValue label="同步间隔">{assoc.sync_interval} 秒</KeyValue>
          <KeyValue label="默认权限">{assoc.default_access_mode === 'open' ? '开放' : '受限'}</KeyValue>
          <KeyValue label="后台同步">{assoc.enabled ? '已启用' : '已关闭'}</KeyValue>
        </div>
      </section>
      <section className="surface-card p-4">
        <h3 className="text-sm font-semibold text-ink">Kagent UI</h3>
        {ui ? (
          <div className="mt-3 space-y-2">
            <div className="flex flex-wrap items-center gap-2">
              <Badge variant={ui.ready ? 'success' : 'warning'}>{ui.ready ? 'UI Ready' : 'UI 未就绪或未发现'}</Badge>
              {ui.auth_proxy ? <Badge variant="accent">oauth2-proxy</Badge> : null}
              {ui.helm_managed ? <Badge variant="outline">Helm 管理</Badge> : null}
            </div>
            <KeyValue label="Service">
              <span className="block break-all font-mono text-xs text-muted">{ui.service_name || '未发现'}</span>
            </KeyValue>
            <KeyValue label="集群内地址">
              <span className="block break-all font-mono text-xs text-muted">{ui.cluster_url || '—'}</span>
            </KeyValue>
            <KeyValue label="外部入口">
              <span className="block break-all font-mono text-xs text-muted">{external || '未配置或未发现'}</span>
            </KeyValue>
            {external ? (
              <a
                href={external}
                target="_blank"
                rel="noreferrer"
                className={buttonClasses('primary', 'sm') + ' mt-1'}
              >
                <ExternalLink aria-hidden className="h-3.5 w-3.5" />
                打开 Kagent UI
              </a>
            ) : null}
            <InlineAlert tone="info" className="mt-3">
              {ui.read_only_note}
            </InlineAlert>
            {!canWrite ? (
              <p className="text-xs text-muted">当前集群不可用，关联设置暂时只读；请先在「集群」页修复连接。</p>
            ) : null}
          </div>
        ) : (
          <p className="mt-3 text-xs text-muted">当前集群或 Hub 无法读取 kagent UI 信息。</p>
        )}
      </section>
    </div>
  )
}

function AssociationSettings({
  clusterId,
  cluster,
  kind,
  detail,
  canWrite,
  onDelete,
}: {
  clusterId: string
  cluster: KubeCluster
  kind: string
  detail: AssociationDetail
  canWrite: boolean
  onDelete: () => void
}) {
  const assoc = detail.association
  const queryClient = useQueryClient()
  const { notify } = useToast()
  const [name, setName] = useState(assoc.name)
  const [syncInterval, setSyncInterval] = useState(String(assoc.sync_interval || 300))
  const [defaultAccess, setDefaultAccess] = useState(assoc.default_access_mode || 'restricted')
  const [consoleURL, setConsoleURL] = useState(assoc.console_url || '')
  const [controllerURL, setControllerURL] = useState(assoc.controller_url || '')
  const [enabled, setEnabled] = useState(assoc.enabled)
  const [fieldErrors, setFieldErrors] = useState<Record<string, string>>({})
  const requiresControllerURL = kind === 'kagent' && needsHubReachableControllerURL(cluster)

  const save = useMutation({
    mutationFn: (body: Record<string, unknown>) =>
      apiRequest(
        kubeClusterAPI(
          clusterId,
          `associations/${encodeURIComponent(kind)}/${encodeURIComponent(assoc.id)}`,
        ),
        {
          method: 'PATCH',
          body,
          schema: associationSchema,
        },
      ),
    onSuccess: () => {
      void queryClient.invalidateQueries({
        queryKey: queryKeys.kubeAssociation(clusterId, kind, assoc.id),
      })
      void queryClient.invalidateQueries({ queryKey: queryKeys.kubeAssociations(clusterId) })
      notify({ title: '设置已保存', variant: 'success' })
    },
    onError: (error) => notify({ title: '保存失败', description: describeApiError(error), variant: 'error' }),
  })

  const clearFieldError = (field: string) => {
    setFieldErrors((current) => (current[field] ? { ...current, [field]: '' } : current))
  }

  const submit = () => {
    const errors: Record<string, string> = {}
    const trimmedName = name.trim()
    if (!trimmedName || [...trimmedName].length > 64) {
      errors.name = '关联名称不能为空且不超过 64 个字符'
    }
    const interval = Number(syncInterval)
    if (
      kind === 'kagent' &&
      (!Number.isInteger(interval) || interval < 60 || interval > 86400)
    ) {
      errors.syncInterval = '同步间隔必须是 60 到 86400 的整数秒'
    }
    const trimmedConsole = consoleURL.trim()
    if (kind === 'kagent' && trimmedConsole) {
      let validConsole = false
      try {
        const url = new URL(trimmedConsole)
        validConsole =
          (url.protocol === 'http:' || url.protocol === 'https:') &&
          Boolean(url.host) &&
          !url.username &&
          !url.password &&
          !/\s/.test(trimmedConsole)
      } catch {
        // Invalid URL: validConsole remains false.
      }
      if (!validConsole) errors.consoleURL = 'Kagent UI 地址必须是 http(s) 绝对地址'
    }
    let normalizedController = ''
    if (requiresControllerURL) {
      const normalized = normalizeControllerURLInput(controllerURL)
      if (normalized.error) errors.controllerURL = normalized.error
      else normalizedController = normalized.value
    }
    setFieldErrors(errors)
    if (Object.keys(errors).length > 0) return
    const body: Record<string, unknown> =
      kind === 'kagent'
        ? {
            name: trimmedName,
            console_url: trimmedConsole,
            sync_interval: interval,
            default_access_mode: defaultAccess,
            enabled,
            sync: false,
            ...(requiresControllerURL ? { controller_url: normalizedController } : {}),
          }
        : {
            name: trimmedName,
            enabled,
          }
    save.mutate(body)
  }

  const canEdit = canWrite

  return (
    <section className="surface-card max-w-2xl space-y-4 p-4">
      <div>
        <h3 className="text-sm font-semibold text-ink">关联设置</h3>
        <p className="mt-1 text-xs text-muted">
          集群：{assoc.cluster_name || cluster.name}（{assoc.cluster_id || clusterId}）
        </p>
      </div>
      {!canWrite ? (
        <InlineAlert tone="info">
          当前集群不可用，关联设置暂时不可编辑；请先在「集群」页修复连接。
        </InlineAlert>
      ) : null}
      <Field label="关联名称" htmlFor="kube-assoc-name" required error={fieldErrors.name}>
        <Input
          id="kube-assoc-name"
          value={name}
          disabled={!canEdit}
          onChange={(e) => {
            setName(e.target.value)
            clearFieldError('name')
          }}
        />
      </Field>
      {kind === 'kagent' ? (
        <>
          {requiresControllerURL ? (
            <>
              <Field
                label="Hub 可访问的 Controller URL"
                htmlFor="kube-assoc-controller-url"
                required
                error={fieldErrors.controllerURL}
                hint="外部集群必须填写 Hub 可访问的 http(s) 地址；保存为关联的 controller_url。"
              >
                <Input
                  id="kube-assoc-controller-url"
                  className="font-mono text-xs"
                  value={controllerURL}
                  disabled={!canEdit}
                  placeholder="https://kagent.example.com"
                  onChange={(e) => {
                    setControllerURL(e.target.value)
                    clearFieldError('controllerURL')
                  }}
                />
              </Field>
              {looksClusterLocalControllerURL(controllerURL) ? (
                <p className="text-xs text-warning">
                  当前地址看起来是集群内地址（.svc.cluster.local / localhost），Hub 通常无法访问。
                </p>
              ) : null}
            </>
          ) : null}
          <Field
            label="Kagent UI 控制台地址"
            htmlFor="kube-console-url"
            error={fieldErrors.consoleURL}
            hint="可选，Hub 用它显示「打开 Kagent UI」；不会修改 kagent UI 自身配置。"
          >
            <Input
              id="kube-console-url"
              value={consoleURL}
              disabled={!canEdit}
              placeholder="https://kagent.example.com"
              onChange={(e) => {
                setConsoleURL(e.target.value)
                clearFieldError('consoleURL')
              }}
            />
          </Field>
          <div className="grid gap-4 sm:grid-cols-2">
            <Field
              label="同步间隔（秒）"
              htmlFor="kube-sync-interval"
              error={fieldErrors.syncInterval}
              hint="60–86400"
            >
              <Input
                id="kube-sync-interval"
                type="number"
                value={syncInterval}
                disabled={!canEdit}
                onChange={(e) => {
                  setSyncInterval(e.target.value)
                  clearFieldError('syncInterval')
                }}
              />
            </Field>
            <Field label="新 Agent 默认权限" htmlFor="kube-default-access">
              <Select
                id="kube-default-access"
                value={defaultAccess}
                disabled={!canEdit}
                onChange={(e) => setDefaultAccess(e.target.value)}
                options={[
                  { value: 'restricted', label: '受限（仅授权用户/组）' },
                  { value: 'open', label: '开放（所有用户）' },
                ]}
              />
            </Field>
          </div>
        </>
      ) : (
        <div className="text-xs text-muted">
          Gateway：ns/{assoc.namespace} / {assoc.gateway_name} · class {assoc.gateway_class || '—'}
        </div>
      )}
      <SwitchField
        id="kube-association-enabled"
        label={kind === 'kagent' ? '启用后台同步' : '启用关联'}
        description={kind === 'kagent' ? '关闭后仍可手动同步。' : '停用只影响 Hub 展示与刷新，不会删除集群资源。'}
        checked={enabled}
        onCheckedChange={setEnabled}
        disabled={!canEdit}
      />
      <div className="flex flex-wrap gap-2">
        <Button variant="primary" loading={save.isPending} disabled={!canEdit} onClick={submit}>
          保存设置
        </Button>
        <Button variant="danger" onClick={onDelete}>
          <Trash2 aria-hidden className="h-3.5 w-3.5" />
          解除关联
        </Button>
      </div>
    </section>
  )
}
