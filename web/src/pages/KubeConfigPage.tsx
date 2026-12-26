import { useMemo, useState } from 'react'
import { Link } from 'react-router-dom'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { KeyRound, Plus, Trash2 } from 'lucide-react'
import { apiRequest, describeApiError } from '../lib/api'
import { queryKeys } from '../lib/query-keys'
import {
  configMapDetailSchema,
  configMapListSchema,
  kubeClusterAPI,
  isSystemSecretType,
  secretDetailSchema,
  secretListSchema,
  type ConfigMapDetail,
  type SecretDetail,
} from '../lib/kube'
import { Badge } from '../components/ui/Badge'
import { Button, buttonClasses } from '../components/ui/Button'
import { ConfirmDialog, Modal } from '../components/ui/Dialog'
import { Checkbox, Field, Input, Select } from '../components/ui/Field'
import { ErrorState, InlineAlert, Skeleton } from '../components/ui/Feedback'
import { useToast } from '../components/ui/Toast'
import { useKubeClusterPage } from '../components/kube/KubeClusterContext'

export default function KubeConfigPage() {
  const { clusterId, overview } = useKubeClusterPage()
  const namespaces = overview.write_namespaces
  const [namespace, setNamespace] = useState('')
  const activeNamespace = namespace || namespaces[0] || ''

  if (!overview.available) {
    return (
      <p className="surface-card p-4 text-xs text-muted">
        集群当前不可用，无法读取或修改 ConfigMap/Secret。请先在「集群」页检查连接并测试通过。
      </p>
    )
  }
  if (!overview.can_write || namespaces.length === 0) {
    return (
      <InlineAlert
        tone="info"
        title="没有可写入的命名空间"
        action={
          <Link
            to={{ pathname: '/kube/clusters', search: `?cluster=${encodeURIComponent(clusterId)}` }}
            className={buttonClasses('secondary', 'sm')}
          >
            编辑集群
          </Link>
        }
      >
        当前集群未配置写入命名空间（write_namespaces 为空），因此为只读模式。请在「集群」页为该集群添加写入命名空间，并在集群侧授予命名空间级
        RBAC 后，再管理 ConfigMap 和 Secret。
      </InlineAlert>
    )
  }

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-end gap-3">
        <Field label="命名空间" htmlFor="kube-config-namespace" className="w-56">
          <Select
            id="kube-config-namespace"
            value={activeNamespace}
            onChange={(event) => setNamespace(event.target.value)}
            options={namespaces.map((ns) => ({ value: ns, label: `ns/${ns}` }))}
          />
        </Field>
        <p className="pb-2 text-xs text-muted">仅显示当前集群写入命名空间 allowlist 中的命名空间。</p>
      </div>
      <ConfigMapsSection
        key={`${clusterId}-cm-${activeNamespace}`}
        clusterId={clusterId}
        namespace={activeNamespace}
      />
      <SecretsSection
        key={`${clusterId}-secret-${activeNamespace}`}
        clusterId={clusterId}
        namespace={activeNamespace}
      />
    </div>
  )
}

function ConfigMapsSection({ clusterId, namespace }: { clusterId: string; namespace: string }) {
  const queryClient = useQueryClient()
  const { notify } = useToast()
  const [selected, setSelected] = useState<string | null>(null)
  const [editor, setEditor] = useState<{ open: boolean; name: string }>({ open: false, name: '' })
  const [deleteTarget, setDeleteTarget] = useState<string | null>(null)

  const listQuery = useQuery({
    queryKey: queryKeys.kubeConfigMaps(clusterId, namespace),
    queryFn: ({ signal }) =>
      apiRequest(kubeClusterAPI(clusterId, `configmaps?namespace=${encodeURIComponent(namespace)}`), {
        schema: configMapListSchema,
        signal,
      }),
    enabled: Boolean(namespace),
  })
  const detailQuery = useQuery({
    queryKey: queryKeys.kubeConfigMap(clusterId, namespace, selected ?? ''),
    queryFn: ({ signal }) =>
      apiRequest(
        kubeClusterAPI(
          clusterId,
          `configmaps/${encodeURIComponent(namespace)}/${encodeURIComponent(selected ?? '')}`,
        ),
        { schema: configMapDetailSchema, signal },
      ),
    enabled: Boolean(namespace && selected),
    retry: false,
  })
  const remove = useMutation({
    mutationFn: (name: string) =>
      apiRequest<null>(
        kubeClusterAPI(
          clusterId,
          `configmaps/${encodeURIComponent(namespace)}/${encodeURIComponent(name)}`,
        ),
        { method: 'DELETE' },
      ),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: queryKeys.kubeConfigMaps(clusterId, namespace) })
      setDeleteTarget(null)
      if (selected) setSelected(null)
      notify({ title: 'ConfigMap 已删除', variant: 'success' })
    },
    onError: (error) => notify({ title: '删除失败', description: describeApiError(error), variant: 'error' }),
  })
  return (
    <section className="surface-card p-4">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h2 className="text-sm font-semibold text-ink">ConfigMap</h2>
          <p className="mt-1 text-xs text-muted">ConfigMap 值对管理员可见；敏感内容请放入 Secret。</p>
        </div>
        <Button size="sm" variant="primary" onClick={() => setEditor({ open: true, name: '' })}>
          <Plus aria-hidden className="h-3.5 w-3.5" />
          新建 ConfigMap
        </Button>
      </div>
      <div className="mt-3 grid gap-3 lg:grid-cols-[minmax(0,260px)_minmax(0,1fr)]">
        <div className="rounded-lg border border-line">
          {listQuery.isPending ? (
            <div className="p-3"><Skeleton className="h-10 w-full" /></div>
          ) : listQuery.isError ? (
            <ErrorState compact title="加载失败" message={describeApiError(listQuery.error)} />
          ) : (listQuery.data ?? []).length === 0 ? (
            <p className="px-3 py-5 text-center text-xs text-muted">还没有 ConfigMap。</p>
          ) : (
            <ul className="divide-y divide-line">
              {(listQuery.data ?? []).map((item) => (
                <li key={item.name}>
                  <button
                    className={selected === item.name ? 'w-full bg-accent-soft px-3 py-2 text-left' : 'w-full px-3 py-2 text-left hover:bg-surface-muted'}
                    onClick={() => setSelected(item.name)}
                  >
                    <span className="block truncate font-mono text-xs font-medium text-ink">{item.name}</span>
                    <span className="mt-1 flex flex-wrap gap-1">
                      {item.managed ? (
                        <Badge variant={item.origin === 'adopted' ? 'warning' : 'success'}>
                          Hub {item.origin === 'adopted' ? '已接管' : '创建'}
                        </Badge>
                      ) : (
                        <Badge variant="outline">外部</Badge>
                      )}
                      {item.external_manager ? <Badge variant="warning">Helm/GitOps</Badge> : null}
                    </span>
                  </button>
                </li>
              ))}
            </ul>
          )}
        </div>
        <div className="rounded-lg border border-line p-4">
          {!selected ? (
            <p className="text-xs text-muted">选择一个 ConfigMap 查看或编辑。</p>
          ) : detailQuery.isPending ? (
            <Skeleton className="h-24 w-full" />
          ) : detailQuery.isError ? (
            <ErrorState compact title="读取失败" message={describeApiError(detailQuery.error)} />
          ) : detailQuery.data ? (
            <ConfigMapDetailView
              detail={detailQuery.data}
              onEdit={() => setEditor({ open: true, name: detailQuery.data.name })}
              onDelete={() => setDeleteTarget(detailQuery.data.name)}
            />
          ) : null}
        </div>
      </div>
      {editor.open ? (
        <ConfigMapEditor
          key={`${clusterId}/${namespace}/${editor.name || 'new'}/${detailQuery.data?.resource_version ?? ''}`}
          clusterId={clusterId}
          namespace={namespace}
          name={editor.name}
          detail={editor.name && detailQuery.data?.name === editor.name ? detailQuery.data : undefined}
          onClose={() => setEditor({ open: false, name: '' })}
          onSaved={(savedName) => {
            setEditor({ open: false, name: '' })
            setSelected(savedName)
            void queryClient.invalidateQueries({
              queryKey: queryKeys.kubeConfigMaps(clusterId, namespace),
            })
          }}
        />
      ) : null}
      <ConfirmDialog
        open={Boolean(deleteTarget)}
        onOpenChange={(open) => {
          if (!open) setDeleteTarget(null)
        }}
        title="删除 ConfigMap？"
        description={`将删除 ${namespace}/${deleteTarget ?? ''}。被 MCP 部署引用的 key 会阻止删除。`}
        confirmLabel="删除"
        destructive
        loading={remove.isPending}
        onConfirm={() => {
          if (deleteTarget) remove.mutate(deleteTarget)
        }}
      />
    </section>
  )
}

function ConfigMapDetailView({
  detail,
  onEdit,
  onDelete,
}: {
  detail: ConfigMapDetail
  onEdit: () => void
  onDelete: () => void
}) {
  const entries = Object.entries(detail.data).sort(([a], [b]) => a.localeCompare(b))
  return (
    <div className="space-y-3">
      <div className="flex flex-wrap items-start justify-between gap-2">
        <div>
          <p className="font-mono text-sm font-semibold text-ink">{detail.name}</p>
          <p className="mt-1 text-xs text-muted">
            {detail.managed ? `Hub ${detail.origin === 'adopted' ? '已接管' : '创建'}` : '外部资源（只读或确认接管）'}
          </p>
        </div>
        <div className="flex gap-2">
          <Button size="sm" onClick={onEdit}>编辑</Button>
          {detail.managed && detail.origin !== 'adopted' ? (
            <Button size="sm" variant="ghost" className="text-danger hover:bg-danger-soft hover:text-danger" onClick={onDelete}>
              <Trash2 aria-hidden className="h-3.5 w-3.5" />
              删除
            </Button>
          ) : null}
        </div>
      </div>
      {entries.length === 0 ? (
        <p className="text-xs text-muted">没有 data key。</p>
      ) : (
        <div className="space-y-2">
          {entries.map(([key, value]) => (
            <div key={key} className="rounded-lg border border-line">
              <p className="border-b border-line bg-surface-muted/50 px-2.5 py-1 font-mono text-xs font-medium text-ink">{key}</p>
              <pre
                tabIndex={0}
                role="region"
                aria-label={`${key} 值`}
                className="scroll-elegant max-h-32 overflow-auto whitespace-pre-wrap break-all px-2.5 py-2 text-xs text-muted"
              >
                {value || '（空）'}
              </pre>
            </div>
          ))}
        </div>
      )}
      {detail.binary_keys.length ? (
        <p className="text-xs text-muted">binaryData（只读保留）：{detail.binary_keys.join('、')}</p>
      ) : null}
    </div>
  )
}

function ConfigMapEditor({
  clusterId,
  namespace,
  name,
  detail,
  onClose,
  onSaved,
}: {
  clusterId: string
  namespace: string
  name: string
  detail?: ConfigMapDetail
  onClose: () => void
  onSaved: (name: string) => void
}) {
  const editing = Boolean(name)
  const queryClient = useQueryClient()
  const { notify } = useToast()
  const [cmName, setCmName] = useState(name)
  const [rows, setRows] = useState<{ key: string; value: string; existing: boolean }[]>(() =>
    Object.entries(detail?.data ?? {}).map(([key, value]) => ({ key, value, existing: true })),
  )
  const [adopt, setAdopt] = useState(false)
  const [error, setError] = useState('')
  const canAdopt = editing && detail && !detail.managed && !detail.external_manager
  const blockedExternal = editing && detail?.external_manager === true

  const save = useMutation({
    mutationFn: () => {
      const data: Record<string, string> = Object.create(null)
      for (const row of rows) {
        const key = row.key.trim()
        if (!key) continue
        if (editing && !row.existing && detail && Object.hasOwn(detail.data, key)) {
          throw new Error(`key 已存在: ${key}`)
        }
        if (Object.hasOwn(data, key)) throw new Error(`key 重复: ${key}`)
        data[key] = row.value
      }
      const targetName = cmName.trim()
      if (!targetName) throw new Error('请输入 ConfigMap 名称')
      if (!editing) {
        return apiRequest(kubeClusterAPI(clusterId, 'configmaps'), {
          method: 'POST',
          body: { namespace, name: targetName, data },
          schema: configMapDetailSchema,
        })
      }
      return apiRequest(
        kubeClusterAPI(
          clusterId,
          `configmaps/${encodeURIComponent(namespace)}/${encodeURIComponent(targetName)}`,
        ),
        {
          method: 'PUT',
          body: { data, resource_version: detail?.resource_version ?? '', adopt },
          schema: configMapDetailSchema,
        },
      )
    },
    onSuccess: (saved) => {
      void queryClient.invalidateQueries({ queryKey: queryKeys.kubeConfigMaps(clusterId, namespace) })
      void queryClient.invalidateQueries({
        queryKey: queryKeys.kubeConfigMap(clusterId, namespace, saved.name),
      })
      notify({ title: editing ? 'ConfigMap 已保存' : 'ConfigMap 已创建', variant: 'success' })
      onSaved(saved.name)
    },
    onError: (mutationError) => {
      const message = describeApiError(mutationError)
      setError(message)
      notify({ title: 'ConfigMap 保存失败', description: message, variant: 'error' })
    },
  })

  return (
    <Modal
      open
      onOpenChange={(open) => {
        if (!open && !save.isPending) onClose()
      }}
      title={editing ? `编辑 ConfigMap ${name}` : '新建 ConfigMap'}
      size="lg"
      footer={
        <>
          <Button variant="ghost" disabled={save.isPending} onClick={onClose}>取消</Button>
          <Button
            variant="primary"
            loading={save.isPending}
            disabled={blockedExternal || Boolean(canAdopt && !adopt)}
            onClick={() => save.mutate()}
          >
            {editing ? '保存' : '创建'}
          </Button>
        </>
      }
    >
      <div className="space-y-4">
        {error ? <InlineAlert tone="danger" title="保存失败">{error}</InlineAlert> : null}
        {blockedExternal ? (
          <InlineAlert tone="warning" title="由 Helm/GitOps 外部管理">
            该 ConfigMap 不能被 Hub 接管；请通过对应的 Helm/GitOps 源修改。
          </InlineAlert>
        ) : null}
        <Field label="名称" htmlFor="kube-cm-name" required>
          <Input id="kube-cm-name" value={cmName} disabled={editing} onChange={(e) => setCmName(e.target.value)} />
        </Field>
        {canAdopt ? (
          <Checkbox
            label="接管此 ConfigMap"
            description="该资源当前由外部管理；接管后可编辑 data，但不能由 Hub 删除。"
            checked={adopt}
            onChange={(e) => setAdopt(e.target.checked)}
          />
        ) : null}
        <div className="space-y-2">
          <div className="flex items-center justify-between">
            <p className="text-xs font-medium text-ink">data</p>
            <Button
              size="sm"
              variant="ghost"
              disabled={blockedExternal}
              onClick={() => setRows((current) => [...current, { key: '', value: '', existing: false }])}
            >
              <Plus aria-hidden className="h-3.5 w-3.5" />
              添加 key
            </Button>
          </div>
          {rows.length === 0 ? <p className="text-xs text-muted">暂无 key；可以保存空 ConfigMap。</p> : null}
          {rows.map((row, index) => (
            <div key={index} className="grid gap-2 rounded-lg border border-line p-2 sm:grid-cols-[minmax(0,180px)_minmax(0,1fr)_auto]">
              <Input
                aria-label={`key ${index + 1}`}
                placeholder="key"
                value={row.key}
                disabled={blockedExternal || row.existing}
                onChange={(e) =>
                  setRows((current) => current.map((item, i) => (i === index ? { ...item, key: e.target.value } : item)))
                }
              />
              <Input
                aria-label={`value ${index + 1}`}
                placeholder="value"
                value={row.value}
                disabled={blockedExternal}
                onChange={(e) =>
                  setRows((current) => current.map((item, i) => (i === index ? { ...item, value: e.target.value } : item)))
                }
              />
              <Button
                size="icon-sm"
                variant="ghost"
                aria-label={`移除 key ${index + 1}`}
                disabled={blockedExternal}
                onClick={() => setRows((current) => current.filter((_, i) => i !== index))}
              >
                <Trash2 aria-hidden className="h-3.5 w-3.5" />
              </Button>
            </div>
          ))}
        </div>
        {detail?.binary_keys.length ? (
          <p className="text-xs text-muted">binaryData 由 Hub 原样保留：{detail.binary_keys.join('、')}</p>
        ) : null}
      </div>
    </Modal>
  )
}

function SecretsSection({ clusterId, namespace }: { clusterId: string; namespace: string }) {
  const queryClient = useQueryClient()
  const { notify } = useToast()
  const [selected, setSelected] = useState<string | null>(null)
  const [editor, setEditor] = useState<{ open: boolean; name: string }>({ open: false, name: '' })
  const [deleteOpen, setDeleteOpen] = useState(false)

  const listQuery = useQuery({
    queryKey: queryKeys.kubeSecrets(clusterId, namespace),
    queryFn: ({ signal }) =>
      apiRequest(kubeClusterAPI(clusterId, `secrets?namespace=${encodeURIComponent(namespace)}`), {
        schema: secretListSchema,
        signal,
      }),
    enabled: Boolean(namespace),
  })
  const keysQuery = useQuery({
    queryKey: queryKeys.kubeSecretKeys(clusterId, namespace, selected ?? ''),
    queryFn: ({ signal }) =>
      apiRequest(
        kubeClusterAPI(
          clusterId,
          `secrets/${encodeURIComponent(namespace)}/${encodeURIComponent(selected ?? '')}/keys`,
        ),
        { schema: secretDetailSchema, signal },
      ),
    enabled: Boolean(namespace && selected),
    retry: false,
  })

  const remove = useMutation({
    mutationFn: (name: string) =>
      apiRequest<null>(
        kubeClusterAPI(
          clusterId,
          `secrets/${encodeURIComponent(namespace)}/${encodeURIComponent(name)}`,
        ),
        { method: 'DELETE' },
      ),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: queryKeys.kubeSecrets(clusterId, namespace) })
      setDeleteOpen(false)
      setSelected(null)
      notify({ title: 'Secret 已删除', variant: 'success' })
    },
    onError: (error) => notify({ title: '删除失败', description: describeApiError(error), variant: 'error' }),
  })
  const selectedSecret = keysQuery.data
  const selectedSecretIsSystem = selectedSecret ? isSystemSecretType(selectedSecret.type) : false

  return (
    <section className="surface-card p-4">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h2 className="text-sm font-semibold text-ink">Secret</h2>
          <p className="mt-1 text-xs text-muted">
            只展示 key 名称和类型，值只写不读；任何 API 响应都不会返回值。
          </p>
        </div>
        <Button size="sm" variant="primary" onClick={() => setEditor({ open: true, name: '' })}>
          <KeyRound aria-hidden className="h-3.5 w-3.5" />
          新建 Secret
        </Button>
      </div>
      <div className="mt-3 grid gap-3 lg:grid-cols-[minmax(0,260px)_minmax(0,1fr)]">
        <div className="rounded-lg border border-line">
          {listQuery.isPending ? (
            <div className="p-3"><Skeleton className="h-10 w-full" /></div>
          ) : listQuery.isError ? (
            <ErrorState compact title="加载失败" message={describeApiError(listQuery.error)} />
          ) : (listQuery.data ?? []).length === 0 ? (
            <p className="px-3 py-5 text-center text-xs text-muted">当前命名空间还没有 Secret。</p>
          ) : (
            <ul className="divide-y divide-line">
              {(listQuery.data ?? []).map((item) => (
                <li key={item.name}>
                  <button
                    className={selected === item.name ? 'w-full bg-accent-soft px-3 py-2 text-left' : 'w-full px-3 py-2 text-left hover:bg-surface-muted'}
                    onClick={() => setSelected(item.name)}
                  >
                    <span className="block truncate font-mono text-xs font-medium text-ink">{item.name}</span>
                    <span className="mt-1 flex flex-wrap gap-1">
                      {item.managed ? (
                        <Badge variant={item.origin === 'adopted' ? 'warning' : 'success'}>
                          Hub {item.origin === 'adopted' ? '已接管' : '创建'}
                        </Badge>
                      ) : (
                        <Badge variant="outline">外部</Badge>
                      )}
                      {item.external_manager ? <Badge variant="warning">Helm/GitOps</Badge> : null}
                    </span>
                  </button>
                </li>
              ))}
            </ul>
          )}
        </div>
        <div className="rounded-lg border border-line p-4">
          {!selected ? (
            <p className="text-xs text-muted">选择一个 Secret 查看 key 名称。</p>
          ) : keysQuery.isPending ? (
            <Skeleton className="h-24 w-full" />
          ) : keysQuery.isError ? (
            <ErrorState compact title="读取 key 失败" message={describeApiError(keysQuery.error)} />
          ) : keysQuery.data ? (
            <div className="space-y-3">
              <div className="flex flex-wrap items-start justify-between gap-2">
                <div>
                  <p className="font-mono text-sm font-semibold text-ink">{keysQuery.data.name}</p>
                  <p className="mt-1 text-xs text-muted">
                    类型 {keysQuery.data.type} · 值不可见
                  </p>
                </div>
                <div className="flex gap-2">
                  {selectedSecretIsSystem ? (
                    <Badge variant="outline">系统管理 · 只读</Badge>
                  ) : (
                    <Button size="sm" onClick={() => setEditor({ open: true, name: keysQuery.data.name })}>
                      编辑 key / 值
                    </Button>
                  )}
                  {!selectedSecretIsSystem && keysQuery.data.managed && keysQuery.data.origin !== 'adopted' ? (
                    <Button
                      size="sm"
                      variant="ghost"
                      className="text-danger hover:bg-danger-soft hover:text-danger"
                      onClick={() => setDeleteOpen(true)}
                    >
                      <Trash2 aria-hidden className="h-3.5 w-3.5" />
                      删除
                    </Button>
                  ) : null}
                </div>
              </div>
              {keysQuery.data.keys.length === 0 ? (
                <p className="text-xs text-muted">Secret 没有 data key。</p>
              ) : (
                <div className="flex flex-wrap gap-1.5">
                  {keysQuery.data.keys.map((key) => (
                    <Badge key={key} variant="outline" className="font-mono">{key}</Badge>
                  ))}
                </div>
              )}
            </div>
          ) : null}
        </div>
      </div>
      {editor.open ? (
        <SecretEditor
          key={`${clusterId}/${namespace}/${editor.name || 'new'}/${keysQuery.data?.resource_version ?? ''}`}
          clusterId={clusterId}
          namespace={namespace}
          name={editor.name}
          detail={editor.name && keysQuery.data?.name === editor.name ? keysQuery.data : undefined}
          onClose={() => setEditor({ open: false, name: '' })}
          onSaved={(savedName) => {
            setEditor({ open: false, name: '' })
            setSelected(savedName)
            void queryClient.invalidateQueries({
              queryKey: queryKeys.kubeSecrets(clusterId, namespace),
            })
            void queryClient.invalidateQueries({
              queryKey: queryKeys.kubeSecretKeys(clusterId, namespace, savedName),
            })
          }}
        />
      ) : null}
      <ConfirmDialog
        open={deleteOpen}
        onOpenChange={setDeleteOpen}
        title="删除 Secret？"
        description={`将删除 ${namespace}/${selected ?? ''}。被 MCP 部署引用时会被阻断；其他外部引用不会自动检查。`}
        confirmLabel="删除 Secret"
        destructive
        loading={remove.isPending}
        onConfirm={() => {
          if (selected) remove.mutate(selected)
        }}
      />
    </section>
  )
}

function SecretEditor({
  clusterId,
  namespace,
  name,
  detail,
  onClose,
  onSaved,
}: {
  clusterId: string
  namespace: string
  name: string
  detail?: SecretDetail
  onClose: () => void
  onSaved: (name: string) => void
}) {
  const editing = Boolean(name)
  const queryClient = useQueryClient()
  const { notify } = useToast()
  const [secretName, setSecretName] = useState(name)
  const [secretType, setSecretType] = useState(detail?.type || 'Opaque')
  const [newRows, setNewRows] = useState<{ key: string; value: string }[]>([])
  const [rotations, setRotations] = useState<Map<string, string>>(new Map())
  const [removed, setRemoved] = useState<Set<string>>(new Set())
  const [adopt, setAdopt] = useState(false)
  const [error, setError] = useState('')
  const existingKeys = useMemo(() => detail?.keys ?? [], [detail?.keys])
  const blockedExternal = editing && detail?.external_manager === true
  const systemSecret = editing && isSystemSecretType(detail?.type ?? '')
  const canAdopt = editing && detail && !detail.managed && !detail.external_manager && !systemSecret
  const typeOptions = [
    { value: 'Opaque', label: 'Opaque' },
    { value: 'kubernetes.io/tls', label: 'kubernetes.io/tls' },
    { value: 'kubernetes.io/dockerconfigjson', label: 'kubernetes.io/dockerconfigjson' },
  ]
  if (detail?.type && !typeOptions.some((option) => option.value === detail.type)) {
    typeOptions.push({ value: detail.type, label: detail.type })
  }

  const save = useMutation({
    mutationFn: () => {
      const values: Record<string, string> = Object.create(null)
      for (const row of newRows) {
        const key = row.key.trim()
        if (!key) continue
        if (existingKeys.includes(key)) throw new Error(`key 已存在，请使用现有 key 的替换输入: ${key}`)
        if (removed.has(key)) throw new Error(`key 已标记删除: ${key}`)
        if (Object.hasOwn(values, key)) throw new Error(`key 重复: ${key}`)
        values[key] = row.value
      }
      const targetName = secretName.trim()
      if (!targetName) throw new Error('请输入 Secret 名称')
      if (!editing) {
        if (Object.keys(values).length === 0) throw new Error('至少添加一个 key')
        return apiRequest(kubeClusterAPI(clusterId, 'secrets'), {
          method: 'POST',
          body: { namespace, name: targetName, type: secretType, data: values },
          schema: secretDetailSchema,
        })
      }
      const set: Record<string, string> = Object.create(null)
      for (const key of Object.keys(values)) {
        set[key] = values[key]
      }
      for (const [key, value] of rotations) {
        if (value !== '' && !removed.has(key)) set[key] = value
      }
      const remove = [...removed]
      if (Object.keys(set).length === 0 && remove.length === 0) {
        throw new Error('没有要新增、替换或删除的 key')
      }
      return apiRequest(
        kubeClusterAPI(
          clusterId,
          `secrets/${encodeURIComponent(namespace)}/${encodeURIComponent(targetName)}`,
        ),
        {
          method: 'PATCH',
          body: { set, remove, resource_version: detail?.resource_version ?? '', adopt },
          schema: secretDetailSchema,
        },
      )
    },
    onSuccess: (saved) => {
      // Clear write-only inputs before leaving the dialog.
      setNewRows([])
      setRotations(new Map())
      void queryClient.invalidateQueries({ queryKey: queryKeys.kubeSecrets(clusterId, namespace) })
      void queryClient.invalidateQueries({
        queryKey: queryKeys.kubeSecretKeys(clusterId, namespace, saved.name),
      })
      notify({ title: editing ? 'Secret 已保存' : 'Secret 已创建', description: '值已写入，但不会回显。', variant: 'success' })
      onSaved(saved.name)
    },
    onError: (mutationError) => {
      const message = describeApiError(mutationError)
      setError(message)
      notify({ title: 'Secret 保存失败', description: message, variant: 'error' })
    },
  })

  return (
    <Modal
      open
      onOpenChange={() => {
        if (save.isPending) return
        setNewRows([])
        setRotations(new Map())
        onClose()
      }}
      title={editing ? `编辑 Secret ${name}` : '新建 Secret'}
      description="已有值永远不会发送到浏览器。留空表示保持当前值；填写则替换。"
      size="lg"
      footer={
        <>
          <Button variant="ghost" disabled={save.isPending} onClick={onClose}>取消</Button>
          <Button
            variant="primary"
            loading={save.isPending}
            disabled={blockedExternal || systemSecret || Boolean(canAdopt && !adopt)}
            onClick={() => save.mutate()}
          >
            {editing ? '保存' : '创建'}
          </Button>
        </>
      }
    >
      <div className="space-y-4">
        {error ? <InlineAlert tone="danger" title="保存失败">{error}</InlineAlert> : null}
        {systemSecret ? (
          <InlineAlert tone="warning" title="系统管理的 Secret">
            此 Secret 类型由 Kubernetes 管理，Hub 不修改其值或 key。
          </InlineAlert>
        ) : null}
        {blockedExternal ? (
          <InlineAlert tone="warning" title="由 Helm/GitOps 外部管理">
            该 Secret 不能被 Hub 接管；请通过对应的 Helm/GitOps 源修改。
          </InlineAlert>
        ) : null}
        <Field label="名称" htmlFor="kube-secret-name" required>
          <Input id="kube-secret-name" value={secretName} disabled={editing} onChange={(e) => setSecretName(e.target.value)} />
        </Field>
        <Field label="类型" htmlFor="kube-secret-type" hint="类型创建后不可修改；service-account-token 等系统类型拒绝创建。">
          <Select
            id="kube-secret-type"
            value={secretType}
            disabled={editing}
            onChange={(e) => setSecretType(e.target.value)}
            options={typeOptions}
          />
        </Field>
        {canAdopt ? (
          <Checkbox
            label="接管此 Secret"
            description="接管后可增删/替换 key，但不能由 Hub 删除该 Secret。"
            checked={adopt}
            onChange={(e) => setAdopt(e.target.checked)}
          />
        ) : null}
        {editing ? (
          <div className="space-y-2">
            <p className="text-xs font-medium text-ink">现有 key（{existingKeys.length}）</p>
            {existingKeys.length === 0 ? <p className="text-xs text-muted">没有 data key。</p> : null}
            {existingKeys.map((key) => (
              <div key={key} className="grid gap-2 rounded-lg border border-line p-2 sm:grid-cols-[minmax(0,160px)_minmax(0,1fr)_auto] sm:items-center">
                <span className="truncate font-mono text-xs text-ink" title={key}>{key}</span>
                <Input
                  type="password"
                  autoComplete="new-password"
                  aria-label={`${key} 的新值`}
                  placeholder={removed.has(key) ? '将删除' : '输入新值以替换（留空不改）'}
                  value={rotations.get(key) ?? ''}
                  disabled={removed.has(key) || blockedExternal || systemSecret}
                  onChange={(e) => {
                    const value = e.target.value
                    setRotations((current) => {
                      const next = new Map(current)
                      next.set(key, value)
                      return next
                    })
                  }}
                />
                <label className="flex items-center gap-1.5 text-xs text-muted">
                  <input
                    type="checkbox"
                    className="h-3.5 w-3.5 accent-danger"
                    checked={removed.has(key)}
                    disabled={blockedExternal || systemSecret}
                    aria-label={`删除 key ${key}`}
                    onChange={(e) => {
                      const checked = e.target.checked
                      setRemoved((current) => {
                        const next = new Set(current)
                        if (checked) next.add(key)
                        else next.delete(key)
                        return next
                      })
                    }}
                  />
                  删除
                </label>
              </div>
            ))}
          </div>
        ) : null}
        <div className="space-y-2">
          <div className="flex items-center justify-between">
            <p className="text-xs font-medium text-ink">{editing ? '新增 key' : 'data key / 值'}</p>
            <Button
              size="sm"
              variant="ghost"
              disabled={blockedExternal || systemSecret}
              onClick={() => setNewRows((current) => [...current, { key: '', value: '' }])}
            >
              <Plus aria-hidden className="h-3.5 w-3.5" />
              添加 key
            </Button>
          </div>
          {newRows.length === 0 ? <p className="text-xs text-muted">尚无新增 key。</p> : null}
          {newRows.map((row, index) => (
            <div key={index} className="grid gap-2 rounded-lg border border-line p-2 sm:grid-cols-[minmax(0,180px)_minmax(0,1fr)_auto]">
              <Input
                aria-label={`新 key ${index + 1}`}
                placeholder="KEY_NAME"
                value={row.key}
                disabled={blockedExternal || systemSecret}
                onChange={(e) => setNewRows((current) => current.map((item, i) => (i === index ? { ...item, key: e.target.value } : item)))}
              />
              <Input
                type="password"
                autoComplete="new-password"
                aria-label={`新值 ${index + 1}`}
                placeholder="只写值"
                value={row.value}
                disabled={blockedExternal || systemSecret}
                onChange={(e) => setNewRows((current) => current.map((item, i) => (i === index ? { ...item, value: e.target.value } : item)))}
              />
              <Button
                size="icon-sm"
                variant="ghost"
                aria-label={`移除新 key ${index + 1}`}
                disabled={blockedExternal || systemSecret}
                onClick={() => setNewRows((current) => current.filter((_, i) => i !== index))}
              >
                <Trash2 aria-hidden className="h-3.5 w-3.5" />
              </Button>
            </div>
          ))}
        </div>
      </div>
    </Modal>
  )
}
