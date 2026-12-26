import { useState } from 'react'
import { Link } from 'react-router-dom'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Pencil, Plus, RefreshCw, Trash2 } from 'lucide-react'
import { apiRequest, describeApiError } from '../../lib/api'
import { queryKeys } from '../../lib/query-keys'
import {
  catalogEntrySchema,
  kubeClusterAPI,
  resourceDetailSchema,
  resourceListSchema,
  resourcePreviewSchema,
  KUBE_RESOURCE_TYPES,
  type ResourceDetail,
  type ResourcePreview,
  type ResourceSummary,
} from '../../lib/kube'
import { Badge } from '../ui/Badge'
import { Button, buttonClasses } from '../ui/Button'
import { ConfirmDialog, Modal } from '../ui/Dialog'
import { Checkbox, Field, Textarea } from '../ui/Field'
import { EmptyState, ErrorState, InlineAlert, Skeleton } from '../ui/Feedback'
import { TableWrap } from '../ui/Surface'
import { useToast } from '../ui/Toast'

interface ResourceTabProps {
  clusterId: string
  type: string
  association: string
  namespace: string
  canWrite: boolean
}

export function ResourceTab({ clusterId, type, association, namespace, canWrite }: ResourceTabProps) {
  const queryClient = useQueryClient()
  const { notify } = useToast()
  const meta = KUBE_RESOURCE_TYPES[type]
  const [editor, setEditor] = useState<{ open: boolean; name: string }>({
    open: false,
    name: '',
  })
  const [deleteTarget, setDeleteTarget] = useState<ResourceSummary | null>(null)

  const catalogQuery = useQuery({
    queryKey: queryKeys.kubeCatalog(clusterId, type),
    queryFn: ({ signal }) =>
      apiRequest(kubeClusterAPI(clusterId, `catalog/${type}`), {
        schema: catalogEntrySchema,
        signal,
      }),
    retry: false,
  })
  const listQuery = useQuery({
    queryKey: queryKeys.kubeResources(clusterId, type, association),
    queryFn: ({ signal }) =>
      apiRequest(
        kubeClusterAPI(clusterId, `resources/${type}?association=${encodeURIComponent(association)}`),
        { schema: resourceListSchema, signal },
      ),
    enabled: catalogQuery.isSuccess,
    retry: false,
  })

  const remove = useMutation({
    mutationFn: (name: string) =>
      apiRequest<null>(
        kubeClusterAPI(
          clusterId,
          `resources/${type}/${encodeURIComponent(namespace)}/${encodeURIComponent(name)}?association=${encodeURIComponent(association)}`,
        ),
        { method: 'DELETE' },
      ),
    onSuccess: () => {
      void queryClient.invalidateQueries({
        queryKey: queryKeys.kubeResources(clusterId, type, association),
      })
      setDeleteTarget(null)
      notify({ title: '资源已删除', variant: 'success' })
    },
    onError: (error) => notify({ title: '删除失败', description: describeApiError(error), variant: 'error' }),
  })

  if (catalogQuery.isPending) return <Skeleton className="h-28 w-full" />
  if (catalogQuery.isError) {
    return (
      <InlineAlert tone="warning" title={`${meta?.label ?? type} 当前不可用`}>
        {describeApiError(catalogQuery.error)}。这通常表示集群未安装对应的 CRD，或当前 ServiceAccount 无权读取 discovery。
      </InlineAlert>
    )
  }

  const catalog = catalogQuery.data
  const resources = listQuery.data ?? []

  return (
    <div className="space-y-3">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h2 className="text-sm font-semibold text-ink">{meta?.label ?? type}</h2>
          <p className="mt-0.5 text-xs text-muted">
            {meta?.description ?? ''} 目标：{catalog.api_version} {catalog.kind}，命名空间 ns/{namespace}。
          </p>
        </div>
        <div className="flex items-center gap-2">
          <Button size="sm" variant="ghost" onClick={() => void listQuery.refetch()}>
            <RefreshCw aria-hidden className="h-3.5 w-3.5" />
            刷新
          </Button>
          <Button
            size="sm"
            variant="primary"
            disabled={!canWrite}
            onClick={() => setEditor({ open: true, name: '' })}
          >
            <Plus aria-hidden className="h-3.5 w-3.5" />
            新建
          </Button>
        </div>
      </div>
      {!canWrite ? (
        <InlineAlert
          tone="info"
          title="只读"
          action={
            <Link
              to={{
                pathname: '/kube/clusters',
                search: `?cluster=${encodeURIComponent(clusterId)}`,
              }}
              className={buttonClasses('secondary', 'sm')}
            >
              编辑集群
            </Link>
          }
        >
          当前集群没有把 ns/{namespace} 加入写入命名空间，因此只能查看。可在「集群」页编辑该集群的写入命名空间，并在集群侧授予写 RBAC。
        </InlineAlert>
      ) : null}
      {listQuery.isPending ? (
        <Skeleton className="h-14 w-full" />
      ) : listQuery.isError ? (
        <ErrorState
          compact
          title="无法加载资源"
          message={describeApiError(listQuery.error)}
          onRetry={() => void listQuery.refetch()}
        />
      ) : resources.length === 0 ? (
        <EmptyState title="暂无资源" description="在当前命名空间中还没有发现此类资源。" />
      ) : (
        <TableWrap label="Kubernetes 资源列表">
          <table className="table-shell">
            <thead>
              <tr>
                <th scope="col">名称</th>
                <th scope="col">归属</th>
                <th scope="col">状态</th>
                <th scope="col" className="text-right">操作</th>
              </tr>
            </thead>
            <tbody>
              {resources.map((item) => (
                <tr key={item.name}>
                  <td>
                    <p className="font-mono text-xs font-medium text-ink">{item.name}</p>
                  </td>
                  <td>
                    {item.managed ? (
                      <Badge variant={item.origin === 'adopted' ? 'warning' : 'success'}>
                        Hub {item.origin === 'adopted' ? '已接管' : '创建'}
                      </Badge>
                    ) : (
                      <Badge variant="outline">外部资源</Badge>
                    )}
                    {item.external_manager ? <Badge variant="warning" className="ml-1">Helm/GitOps</Badge> : null}
                  </td>
                  <td className="max-w-80 text-xs text-muted">
                    {item.status ? (
                      <Badge variant={item.status === 'ok' ? 'success' : 'warning'}>{item.status}</Badge>
                    ) : (
                      '—'
                    )}
                    {item.conditions?.length ? (
                      <p className="mt-1 line-clamp-2" title={item.conditions.join('\n')}>
                        {item.conditions[0]}
                      </p>
                    ) : null}
                  </td>
                  <td>
                    <div className="flex justify-end gap-1">
                      <Button
                        size="sm"
                        variant="ghost"
                        onClick={() => setEditor({ open: true, name: item.name })}
                      >
                        <Pencil aria-hidden className="h-3.5 w-3.5" />
                        查看
                      </Button>
                      {item.managed && item.origin !== 'adopted' ? (
                        <Button
                          size="icon-sm"
                          variant="ghost"
                          aria-label="删除资源"
                          className="text-danger hover:bg-danger-soft hover:text-danger"
                          disabled={!canWrite}
                          onClick={() => setDeleteTarget(item)}
                        >
                          <Trash2 aria-hidden className="h-3.5 w-3.5" />
                        </Button>
                      ) : null}
                    </div>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </TableWrap>
      )}

      {editor.open ? (
        <ResourceEditor
          key={`${clusterId}/${type}/${editor.name || 'new'}`}
          clusterId={clusterId}
          type={type}
          association={association}
          namespace={namespace}
          name={editor.name}
          kind={catalog.kind}
          allowedKeys={catalog.allowed_keys}
          requiredKeys={catalog.required_keys}
          canWrite={canWrite}
          onClose={() => setEditor({ open: false, name: '' })}
          onSaved={() => {
            setEditor({ open: false, name: '' })
            void queryClient.invalidateQueries({
              queryKey: queryKeys.kubeResources(clusterId, type, association),
            })
          }}
        />
      ) : null}

      <ConfirmDialog
        open={Boolean(deleteTarget)}
        onOpenChange={(open) => {
          if (!open) setDeleteTarget(null)
        }}
        title="删除 Hub 创建的资源？"
        description={`将从集群删除 ${deleteTarget?.name ?? ''}。该操作不可撤销。`}
        confirmLabel="删除资源"
        destructive
        loading={remove.isPending}
        onConfirm={() => {
          if (deleteTarget) remove.mutate(deleteTarget.name)
        }}
      />
    </div>
  )
}

interface ResourceEditorProps {
  clusterId: string
  type: string
  association: string
  namespace: string
  name: string
  kind: string
  allowedKeys: string[]
  requiredKeys: string[]
  canWrite: boolean
  onClose: () => void
  onSaved: () => void
}

function ResourceEditor(props: ResourceEditorProps) {
  const editing = Boolean(props.name)
  const detailQuery = useQuery({
    queryKey: queryKeys.kubeResource(
      props.clusterId,
      props.type,
      props.association,
      props.namespace,
      props.name,
    ),
    queryFn: ({ signal }) =>
      apiRequest(
        kubeClusterAPI(
          props.clusterId,
          `resources/${props.type}/${encodeURIComponent(props.namespace)}/${encodeURIComponent(props.name)}?association=${encodeURIComponent(props.association)}`,
        ),
        { schema: resourceDetailSchema, signal },
      ),
    enabled: editing,
    retry: false,
    refetchOnMount: 'always',
  })
  if (editing && detailQuery.isPending) {
    return (
      <Modal open onOpenChange={props.onClose} title="加载资源…" size="xl">
        <Skeleton className="h-40 w-full" />
      </Modal>
    )
  }
  if (editing && detailQuery.isError) {
    return (
      <Modal open onOpenChange={props.onClose} title="无法加载资源" size="xl">
        <ErrorState compact title="加载失败" message={describeApiError(detailQuery.error)} />
      </Modal>
    )
  }
  return (
    <ResourceEditorForm
      key={detailQuery.data?.resource_version ?? 'new'}
      {...props}
      detail={detailQuery.data}
    />
  )
}

function ResourceEditorForm({
  clusterId,
  type,
  association,
  namespace,
  name,
  kind,
  allowedKeys,
  requiredKeys,
  canWrite,
  onClose,
  onSaved,
  detail,
}: ResourceEditorProps & { detail?: ResourceDetail }) {
  const editing = Boolean(name)
  const { notify } = useToast()
  const queryClient = useQueryClient()
  const meta = KUBE_RESOURCE_TYPES[type]
  const [resourceName, setResourceName] = useState(name)
  const [specText, setSpecText] = useState(() =>
    JSON.stringify(detail?.spec ?? meta?.example(kind) ?? {}, null, 2),
  )
  const [resourceVersion] = useState(detail?.resource_version ?? '')
  const [managed] = useState(detail?.managed ?? true)
  const [adopt, setAdopt] = useState(false)
  const [preview, setPreview] = useState<ResourcePreview | null>(null)
  const [error, setError] = useState('')

  const previewMutation = useMutation({
    mutationFn: () => {
      const spec = parseSpec(specText)
      const targetName = resourceName.trim()
      if (!targetName) throw new Error('请输入资源名称')
      return apiRequest(
        kubeClusterAPI(
          clusterId,
          `resources/${type}/preview?namespace=${encodeURIComponent(namespace)}&name=${encodeURIComponent(targetName)}`,
        ),
        {
          method: 'POST',
          body: { association, spec, resource_version: resourceVersion, adopt },
          schema: resourcePreviewSchema,
        },
      )
    },
    onSuccess: (result) => {
      setPreview(result)
      setError('')
    },
    onError: (mutationError) => {
      setPreview(null)
      setError(mutationError instanceof Error ? mutationError.message : describeApiError(mutationError))
    },
  })

  const applyMutation = useMutation({
    mutationFn: () => {
      const spec = parseSpec(specText)
      const targetName = resourceName.trim()
      if (!targetName) throw new Error('请输入资源名称')
      return apiRequest(
        kubeClusterAPI(
          clusterId,
          `resources/${type}/${encodeURIComponent(namespace)}/${encodeURIComponent(targetName)}`,
        ),
        {
          method: 'PUT',
          body: { association, spec, resource_version: resourceVersion, adopt },
          schema: resourceDetailSchema,
        },
      )
    },
    onSuccess: (saved) => {
      queryClient.setQueryData(
        queryKeys.kubeResource(clusterId, type, association, namespace, saved.name),
        saved,
      )
      notify({ title: editing ? '资源已更新' : '资源已创建', variant: 'success' })
      void queryClient.invalidateQueries({
        queryKey: queryKeys.kubeResources(clusterId, type, association),
      })
      onSaved()
    },
    onError: (mutationError) => {
      const message = describeApiError(mutationError)
      setError(message)
      notify({ title: '资源保存失败', description: message, variant: 'error' })
    },
  })

  const readOnly = !canWrite

  return (
    <Modal
      open
      onOpenChange={(open) => {
        if (!open && !applyMutation.isPending) onClose()
      }}
      title={editing ? `编辑 ${name}` : `新建 ${meta?.label ?? type}`}
      description={`${allowedKeys.length ? `允许字段：${allowedKeys.join(', ')}。` : ''}${requiredKeys.length ? `必填：${requiredKeys.join(', ')}。` : ''}`}
      size="xl"
      footer={
        <>
          <Button variant="ghost" disabled={applyMutation.isPending} onClick={onClose}>
            关闭
          </Button>
          <Button
            variant="secondary"
            loading={previewMutation.isPending}
            disabled={readOnly || !canWrite}
            onClick={() => previewMutation.mutate()}
          >
            校验 spec
          </Button>
          <Button
            variant="primary"
            loading={applyMutation.isPending}
            disabled={readOnly || !canWrite || !preview?.valid}
            onClick={() => applyMutation.mutate()}
          >
            {editing ? '保存' : '应用'}
          </Button>
        </>
      }
    >
      <div className="space-y-4">
        {editing && !managed ? (
          <InlineAlert
            tone="warning"
            title={detail?.external_manager ? '该资源由 Helm/GitOps 管理' : '这是集群中的外部资源'}
          >
            {detail?.external_manager
              ? '检测到 Helm/GitOps 管理标记，Hub 将拒绝接管。'
              : '直接修改会接管该资源。确认接管后 Hub 会管理其 spec；被接管资源不能从 Hub 删除。'}
          </InlineAlert>
        ) : null}
        {!canWrite ? (
          <InlineAlert tone="info" title="只读">
            当前没有写入权限，只能查看。
          </InlineAlert>
        ) : null}
        {error ? (
          <InlineAlert tone="danger" title="操作失败">
            {error}
          </InlineAlert>
        ) : null}
        {preview ? (
          <InlineAlert tone={preview.valid ? 'success' : 'danger'} title={preview.valid ? `校验通过 · ${preview.action}` : '校验未通过'}>
            {preview.valid ? '可点击应用写入集群。' : preview.error}
          </InlineAlert>
        ) : null}
        <Field label="名称" htmlFor="kube-resource-name" required hint="Kubernetes metadata.name，创建后不可修改。">
          <input
            id="kube-resource-name"
            className="field-input h-9 px-3 font-mono text-xs"
            value={resourceName}
            disabled={editing}
            onChange={(event) => {
              setResourceName(event.target.value)
              setPreview(null)
              setError('')
            }}
          />
        </Field>
        <Field
          label="spec (JSON)"
          htmlFor="kube-resource-spec"
          required
          hint={meta?.specHint ?? '仅允许当前类型声明的 spec 字段；不会发送任意 Kubernetes 资源 YAML。'}
        >
          <Textarea
            id="kube-resource-spec"
            className="min-h-72 font-mono text-xs leading-5"
            value={specText}
            disabled={readOnly || !canWrite}
            onChange={(event) => {
              setSpecText(event.target.value)
              setPreview(null)
              setError('')
            }}
            spellCheck={false}
          />
        </Field>
        {editing && !managed && !detail?.external_manager ? (
          <Checkbox
            label="确认接管该资源"
            description="接管后 Hub 会修改资源上的所有权标签；不适用于 Helm/Argo/Flux 管理的资源。"
            checked={adopt}
            disabled={!canWrite}
            onChange={(event) => {
              setAdopt(event.target.checked)
              setPreview(null)
            }}
          />
        ) : null}
        {preview?.valid ? (
          <details className="rounded-lg border border-line bg-surface-muted/40 px-3 py-2 text-xs">
            <summary className="cursor-pointer font-medium text-ink">查看将写入的内容</summary>
            <pre
              tabIndex={0}
              role="region"
              aria-label="将写入的资源预览"
              className="scroll-elegant mt-2 max-h-64 overflow-auto whitespace-pre-wrap break-all font-mono text-[11px] text-muted"
            >
              {JSON.stringify(preview.spec, null, 2)}
            </pre>
          </details>
        ) : null}
      </div>
    </Modal>
  )
}

function parseSpec(text: string): Record<string, unknown> {
  let value: unknown
  try {
    value = JSON.parse(text)
  } catch {
    throw new Error('spec 不是合法 JSON')
  }
  if (!value || typeof value !== 'object' || Array.isArray(value)) {
    throw new Error('spec 必须是 JSON 对象')
  }
  return value as Record<string, unknown>
}
