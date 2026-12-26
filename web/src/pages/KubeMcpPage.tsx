import { useState, type ReactNode } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link } from 'react-router-dom'
import { Plus, RefreshCw, Trash2 } from 'lucide-react'
import { apiRequest, describeApiError } from '../lib/api'
import { queryKeys } from '../lib/query-keys'
import {
  kubeClusterAPI,
  mcpDetailSchema,
  mcpListSchema,
  mcpManifestListSchema,
  mcpStatusVariant,
  mcpTemplateListSchema,
  type MCPDetail,
  type MCPEnv,
  type MCPFileMount,
  type MCPInput,
  type MCPSummary,
} from '../lib/kube'
import { Badge } from '../components/ui/Badge'
import { Button, buttonClasses } from '../components/ui/Button'
import { ConfirmDialog, Modal } from '../components/ui/Dialog'
import { Field, Input, Select } from '../components/ui/Field'
import { EmptyState, ErrorState, InlineAlert, Skeleton } from '../components/ui/Feedback'
import { TableWrap } from '../components/ui/Surface'
import { useToast } from '../components/ui/Toast'
import { useKubeClusterPage } from '../components/kube/KubeClusterContext'
import {
  MCPReferenceKeyCombobox,
  MCPReferenceNameCombobox,
  MCPSecretNamesInput,
} from '../components/kube/McpReferencePicker'
import {
  useMCPReferenceCatalog,
  type MCPReferenceCatalog,
  type MCPReferenceKind,
} from '../components/kube/useMcpReferenceCatalog'

export default function KubeMcpPage() {
  const queryClient = useQueryClient()
  const { notify } = useToast()
  const { clusterId, overview } = useKubeClusterPage()
  const [editor, setEditor] = useState<{ open: boolean; namespace: string; name: string }>({
    open: false,
    namespace: '',
    name: '',
  })
  const [deleteTarget, setDeleteTarget] = useState<MCPSummary | null>(null)

  const listQuery = useQuery({
    queryKey: queryKeys.kubeMcpList(clusterId),
    queryFn: ({ signal }) =>
      apiRequest(kubeClusterAPI(clusterId, 'mcp-services'), { schema: mcpListSchema, signal }),
    enabled: overview.available && overview.can_write,
  })
  const remove = useMutation({
    mutationFn: (item: MCPSummary) =>
      apiRequest<null>(
        kubeClusterAPI(
          clusterId,
          `mcp-services/${encodeURIComponent(item.namespace)}/${encodeURIComponent(item.name)}`,
        ),
        { method: 'DELETE' },
      ),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: queryKeys.kubeMcpList(clusterId) })
      setDeleteTarget(null)
      notify({ title: 'MCP 部署已删除', variant: 'success' })
    },
    onError: (error) => notify({ title: '删除失败', description: describeApiError(error), variant: 'error' }),
  })

  if (!overview.available) {
    return (
      <p className="surface-card p-4 text-xs text-muted">
        集群当前不可用，无法部署 MCP 服务。请先在「集群」页检查凭据与网络并测试连接。
      </p>
    )
  }
  if (!overview.can_write || overview.write_namespaces.length === 0) {
    return (
      <InlineAlert
        tone="info"
        title="没有可部署的命名空间"
        action={
          <Link
            to={{ pathname: '/kube/clusters', search: `?cluster=${encodeURIComponent(clusterId)}` }}
            className={buttonClasses('secondary', 'sm')}
          >
            编辑集群
          </Link>
        }
      >
        当前集群未配置写入命名空间（write_namespaces 为空），因此为只读模式。请在「集群」页为该集群添加写入命名空间，并在集群侧授予
        Deployment/Service 写权限后，再部署 MCP 服务。
      </InlineAlert>
    )
  }

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h2 className="text-sm font-semibold text-ink">MCP 服务部署</h2>
          <p className="mt-1 text-xs text-muted">
            部署 Deployment + ClusterIP Service，自动带 agentgateway MCP appProtocol；不会自动修改 Agent 或 vMCP。
          </p>
        </div>
        <div className="flex gap-2">
          <Button size="sm" variant="ghost" onClick={() => void listQuery.refetch()}>
            <RefreshCw aria-hidden className="h-3.5 w-3.5" />
            刷新
          </Button>
          <Button
            size="sm"
            variant="primary"
            onClick={() => setEditor({ open: true, namespace: overview.write_namespaces[0] ?? '', name: '' })}
          >
            <Plus aria-hidden className="h-3.5 w-3.5" />
            部署 MCP 服务
          </Button>
        </div>
      </div>

      {listQuery.isPending ? (
        <Skeleton className="h-24 w-full" />
      ) : listQuery.isError ? (
        <ErrorState compact title="无法加载 MCP 部署" message={describeApiError(listQuery.error)} onRetry={() => void listQuery.refetch()} />
      ) : (listQuery.data ?? []).length === 0 ? (
        <div className="surface-card">
          <EmptyState
            title="还没有 Hub 管理的 MCP 部署"
            description="从向导选择命名空间和镜像，先预览 Deployment/Service，再写入集群。"
          />
        </div>
      ) : (
        <TableWrap label="MCP 部署列表">
          <table className="table-shell">
            <thead>
              <tr>
                <th scope="col">服务</th>
                <th scope="col">镜像</th>
                <th scope="col">状态</th>
                <th scope="col">入口</th>
                <th scope="col" className="text-right">操作</th>
              </tr>
            </thead>
            <tbody>
              {(listQuery.data ?? []).map((item) => (
                <tr key={`${item.namespace}/${item.name}`}>
                  <td>
                    <p className="font-medium text-ink">{item.name}</p>
                    <p className="font-mono text-xs text-muted">ns/{item.namespace}</p>
                  </td>
                  <td>
                    <p className="max-w-64 truncate font-mono text-xs text-muted" title={item.image}>{item.image}</p>
                    <p className="text-xs text-subtle">{item.path || '—'}</p>
                  </td>
                  <td>
                    <Badge variant={mcpStatusVariant(item.status)}>
                      {item.status}
                    </Badge>
                    <p className="mt-1 text-xs text-muted">
                      {item.ready_replicas}/{item.desired_replicas} ready
                    </p>
                    {item.status_detail ? <p className="mt-1 max-w-52 truncate text-xs text-muted" title={item.status_detail}>{item.status_detail}</p> : null}
                  </td>
                  <td>
                    <p className="max-w-64 break-all font-mono text-[11px] text-muted">{item.service_url}</p>
                  </td>
                  <td>
                    <div className="flex justify-end gap-1">
                      <Button
                        size="sm"
                        variant="ghost"
                        onClick={() => setEditor({ open: true, namespace: item.namespace, name: item.name })}
                      >
                        编辑
                      </Button>
                      <Button
                        size="icon-sm"
                        variant="ghost"
                        aria-label="删除 MCP 部署"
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

      {editor.open ? (
        <MCPEditor
          key={`${clusterId}/${editor.namespace}/${editor.name || 'new'}`}
          clusterId={clusterId}
          namespaces={overview.write_namespaces}
          namespace={editor.namespace}
          name={editor.name}
          onClose={() => setEditor({ open: false, namespace: '', name: '' })}
          onSaved={() => {
            setEditor({ open: false, namespace: '', name: '' })
            void queryClient.invalidateQueries({ queryKey: queryKeys.kubeMcpList(clusterId) })
          }}
        />
      ) : null}
      <ConfirmDialog
        open={Boolean(deleteTarget)}
        onOpenChange={(open) => {
          if (!open) setDeleteTarget(null)
        }}
        title="删除 MCP 部署？"
        description={`将删除 ${deleteTarget?.namespace ?? ''}/${deleteTarget?.name ?? ''} 的 Deployment 与 Service；不会删除其引用的 ConfigMap/Secret。`}
        confirmLabel="删除部署"
        destructive
        loading={remove.isPending}
        onConfirm={() => {
          if (deleteTarget) remove.mutate(deleteTarget)
        }}
      />
    </div>
  )
}

function emptyInput(namespace: string): MCPInput {
  return {
    namespace,
    name: '',
    template: '',
    image: '',
    protocol: '',
    port: 0,
    path: '',
    replicas: 1,
    env: [],
    file_mounts: [],
    image_pull_secrets: [],
    cpu_request: '',
    cpu_limit: '',
    memory_request: '',
    memory_limit: '',
    resource_version: '',
  }
}

interface MCPEditorProps {
  clusterId: string
  namespaces: string[]
  namespace: string
  name: string
  onClose: () => void
  onSaved: () => void
}

function MCPEditor(props: MCPEditorProps) {
  const editing = Boolean(props.name)
  const detailQuery = useQuery({
    queryKey: queryKeys.kubeMcp(props.clusterId, props.namespace, props.name),
    queryFn: ({ signal }) =>
      apiRequest(
        kubeClusterAPI(
          props.clusterId,
          `mcp-services/${encodeURIComponent(props.namespace)}/${encodeURIComponent(props.name)}`,
        ),
        { schema: mcpDetailSchema, signal },
      ),
    enabled: editing,
    retry: false,
    refetchOnMount: 'always',
  })
  if (editing && detailQuery.isPending) {
    return (
      <Modal open onOpenChange={props.onClose} title="加载 MCP 部署…" size="xl">
        <Skeleton className="h-64 w-full" />
      </Modal>
    )
  }
  if (editing && detailQuery.isError) {
    return (
      <Modal open onOpenChange={props.onClose} title="无法加载 MCP 部署" size="xl">
        <ErrorState compact title="加载失败" message={describeApiError(detailQuery.error)} />
      </Modal>
    )
  }
  return (
    <MCPEditorForm
      key={detailQuery.data?.resource_version ?? 'new'}
      {...props}
      detail={detailQuery.data}
    />
  )
}

function MCPEditorForm({
  clusterId,
  namespaces,
  namespace,
  name,
  onClose,
  onSaved,
  detail,
}: MCPEditorProps & { detail?: MCPDetail }) {
  const editing = Boolean(name)
  const queryClient = useQueryClient()
  const { notify } = useToast()
  const [input, setInput] = useState<MCPInput>(() => detail?.spec ?? emptyInput(namespace))
  const [preview, setPreview] = useState<unknown[] | null>(null)
  const [error, setError] = useState('')
  const references = useMCPReferenceCatalog(clusterId, input.namespace)

  const templatesQuery = useQuery({
    queryKey: queryKeys.kubeMcpTemplates,
    queryFn: ({ signal }) => apiRequest('/api/kube/mcp-templates', { schema: mcpTemplateListSchema, signal }),
  })
  const update = (patch: Partial<MCPInput>) => {
    setInput((current) => ({ ...current, ...patch }))
    setPreview(null)
    setError('')
  }
  const templates = templatesQuery.data ?? []
  const selectedTemplate =
    templates.find((item) => item.id === input.template) ?? templates[0]
  const payload = (): MCPInput => ({
    ...input,
    template: input.template || selectedTemplate?.id || '',
    protocol: input.protocol || selectedTemplate?.protocol || '',
    port: input.port || selectedTemplate?.port || 0,
    path: input.path || selectedTemplate?.path || '',
  })

  const previewMutation = useMutation({
    mutationFn: () =>
      apiRequest(kubeClusterAPI(clusterId, 'mcp-services/preview'), {
        method: 'POST',
        body: payload(),
        schema: mcpManifestListSchema,
      }),
    onSuccess: (manifests) => {
      setPreview(manifests)
      setError('')
    },
    onError: (mutationError) => {
      setPreview(null)
      setError(describeApiError(mutationError))
    },
  })

  const saveMutation = useMutation({
    mutationFn: () => {
      if (!editing) {
        return apiRequest(kubeClusterAPI(clusterId, 'mcp-services'), {
          method: 'POST',
          body: payload(),
          schema: mcpDetailSchema,
        })
      }
      return apiRequest(
        kubeClusterAPI(
          clusterId,
          `mcp-services/${encodeURIComponent(namespace)}/${encodeURIComponent(name)}`,
        ),
        {
          method: 'PUT',
          body: payload(),
          schema: mcpDetailSchema,
        },
      )
    },
    onSuccess: (saved) => {
      queryClient.setQueryData(queryKeys.kubeMcp(clusterId, saved.namespace, saved.name), saved)
      notify({ title: editing ? 'MCP 部署已更新' : 'MCP 部署已创建', variant: 'success' })
      onSaved()
    },
    onError: (mutationError) => {
      const message = describeApiError(mutationError)
      setError(message)
      notify({ title: 'MCP 保存失败', description: message, variant: 'error' })
    },
  })

  return (
    <Modal
      open
      onOpenChange={(open) => {
        if (!open && !saveMutation.isPending) onClose()
      }}
      title={editing ? `编辑 MCP 部署 ${namespace}/${name}` : '部署 MCP 服务'}
      description="所有字段在预览时先做服务端 dry-run；Secret 只通过 secretKeyRef 引用，不接受明文密钥。"
      size="xl"
      footer={
        <>
          {preview ? (
            <span role="status" className="mr-auto">
              <Badge variant="success">预览通过</Badge>
            </span>
          ) : null}
          <Button variant="ghost" disabled={saveMutation.isPending} onClick={onClose}>取消</Button>
          <Button variant="secondary" loading={previewMutation.isPending} onClick={() => previewMutation.mutate()}>
            预览资源
          </Button>
          <Button
            variant="primary"
            loading={saveMutation.isPending}
            disabled={!preview}
            onClick={() => saveMutation.mutate()}
          >
            {editing ? '保存部署' : '部署'}
          </Button>
        </>
      }
    >
      <div className="space-y-5">
        {error ? <InlineAlert tone="danger" title="操作失败">{error}</InlineAlert> : null}
        <div className="grid gap-4 sm:grid-cols-2">
          <Field label="命名空间" htmlFor="mcp-namespace" required>
            <Select
              id="mcp-namespace"
              value={input.namespace}
              disabled={editing}
              onChange={(event) => update({ namespace: event.target.value })}
              options={namespaces.map((ns) => ({ value: ns, label: `ns/${ns}` }))}
            />
          </Field>
          <Field label="名称" htmlFor="mcp-name" required hint="Deployment 和 Service 同名，小写 DNS 标签。">
            <Input
              id="mcp-name"
              value={input.name}
              disabled={editing}
              onChange={(event) => update({ name: event.target.value })}
            />
          </Field>
          <Field label="模板" htmlFor="mcp-template" hint="模板只提供默认协议、端口和路径。">
            <Select
              id="mcp-template"
              value={input.template || selectedTemplate?.id || ''}
              onChange={(event) => {
                const tpl = templates.find((item) => item.id === event.target.value)
                update(tpl ? {
                  template: tpl.id,
                  protocol: tpl.protocol,
                  port: tpl.port,
                  path: tpl.path,
                } : { template: event.target.value })
              }}
              options={templates.map((tpl) => ({ value: tpl.id, label: tpl.name }))}
            />
          </Field>
          <Field label="镜像" htmlFor="mcp-image" required hint="建议固定 digest 或版本；不接受容器内 privileged 配置。">
            <Input
              id="mcp-image"
              className="font-mono text-xs"
              value={input.image}
              onChange={(event) => update({ image: event.target.value })}
              placeholder="registry.example.com/mcp-server:1.0.0"
            />
          </Field>
          <Field label="协议" htmlFor="mcp-protocol">
            <Select
              id="mcp-protocol"
              value={input.protocol || selectedTemplate?.protocol || ''}
              onChange={(event) => update({ protocol: event.target.value })}
              options={[
                { value: 'STREAMABLE_HTTP', label: 'STREAMABLE_HTTP' },
                { value: 'SSE', label: 'SSE' },
              ]}
            />
          </Field>
          <div className="grid grid-cols-2 gap-3">
            <Field label="端口" htmlFor="mcp-port">
              <Input
                id="mcp-port"
                type="number"
                value={input.port || selectedTemplate?.port || ''}
                onChange={(event) => update({ port: Number(event.target.value) || 0 })}
              />
            </Field>
            <Field label="路径" htmlFor="mcp-path">
              <Input
                id="mcp-path"
                value={input.path || selectedTemplate?.path || ''}
                onChange={(event) => update({ path: event.target.value })}
              />
            </Field>
          </div>
          <Field label="副本数" htmlFor="mcp-replicas">
            <Input
              id="mcp-replicas"
              type="number"
              min={1}
              max={10}
              value={input.replicas}
              onChange={(event) => update({ replicas: Number(event.target.value) || 1 })}
            />
          </Field>
          <Field
            label="imagePullSecrets"
            htmlFor="mcp-pull-secrets"
            hint="候选来自当前命名空间的 Secret；可选择或输入名称后添加。只引用，不读取值。"
          >
            <MCPSecretNamesInput
              id="mcp-pull-secrets"
              ariaLabel="imagePullSecrets"
              placeholder="输入或选择 Secret 名称"
              value={input.image_pull_secrets}
              onChange={(image_pull_secrets) => update({ image_pull_secrets })}
              catalog={references}
            />
          </Field>
        </div>
        <div className="grid gap-3 sm:grid-cols-4">
          {(
            [
              ['cpu_request', 'CPU request'],
              ['cpu_limit', 'CPU limit'],
              ['memory_request', 'Memory request'],
              ['memory_limit', 'Memory limit'],
            ] as const
          ).map(([key, label]) => (
            <Field key={key} label={label} htmlFor={`mcp-${key}`}>
              <Input
                id={`mcp-${key}`}
                value={input[key]}
                placeholder="使用服务端默认值"
                onChange={(event) => update({ [key]: event.target.value })}
              />
            </Field>
          ))}
        </div>

        <p className="text-xs text-muted">
          引用字段会给出当前命名空间中的 ConfigMap/Secret 候选，也可以直接输入尚未列出的名称和 key。需要新的资源？可先到{' '}
          <Link
            to={{
              pathname: '/kube/config',
              search: `?cluster=${encodeURIComponent(clusterId)}`,
            }}
            target="_blank"
            className="font-medium text-accent hover:text-accent-strong"
          >
            配置与密钥
          </Link>{' '}
          创建；Secret 只显示名称和 key，值不会回显。
        </p>

        <ResourceList
          title="环境变量"
          addLabel="添加环境变量"
          onAdd={() =>
            update({
              env: [
                ...input.env,
                { kind: 'literal', name: '', value: '', config_map_name: '', config_map_key: '', secret_name: '', secret_key: '' },
              ],
            })
          }
        >
          {input.env.map((entry, index) => (
            <EnvRow
              key={index}
              index={index}
              entry={entry}
              clusterId={clusterId}
              namespace={input.namespace}
              catalog={references}
              onChange={(next) => update({ env: input.env.map((item, i) => (i === index ? next : item)) })}
              onRemove={() => update({ env: input.env.filter((_, i) => i !== index) })}
            />
          ))}
        </ResourceList>

        <ResourceList
          title="只读文件挂载"
          addLabel="添加只读文件挂载"
          onAdd={() => update({ file_mounts: [...input.file_mounts, { kind: 'configmap', name: '', key: '', mount_path: '' }] })}
        >
          {input.file_mounts.map((mount, index) => (
            <MountRow
              key={index}
              index={index}
              mount={mount}
              clusterId={clusterId}
              namespace={input.namespace}
              catalog={references}
              onChange={(next) => update({ file_mounts: input.file_mounts.map((item, i) => (i === index ? next : item)) })}
              onRemove={() => update({ file_mounts: input.file_mounts.filter((_, i) => i !== index) })}
            />
          ))}
        </ResourceList>

        {preview ? (
          <details className="rounded-lg border border-line bg-surface-muted/40 px-3 py-2">
            <summary className="cursor-pointer text-xs font-semibold text-ink">预览资源（服务端 dry-run 通过）</summary>
            <pre
              tabIndex={0}
              role="region"
              aria-label="MCP 部署预览"
              className="scroll-elegant mt-2 max-h-72 overflow-auto whitespace-pre-wrap break-all font-mono text-[11px] text-muted"
            >
              {JSON.stringify(preview, null, 2)}
            </pre>
          </details>
        ) : null}
      </div>
    </Modal>
  )
}

function ResourceList({
  title,
  addLabel,
  onAdd,
  children,
}: {
  title: string
  addLabel: string
  onAdd: () => void
  children: ReactNode
}) {
  return (
    <div className="space-y-2 rounded-lg border border-line p-3">
      <div className="flex items-center justify-between">
        <p className="text-xs font-semibold text-ink">{title}</p>
        <Button size="sm" variant="ghost" aria-label={addLabel} onClick={onAdd}>
          <Plus aria-hidden className="h-3.5 w-3.5" />
          添加
        </Button>
      </div>
      {children}
    </div>
  )
}

function envKind(entry: MCPEnv): 'literal' | 'configmap' | 'secret' {
  if (entry.secret_name || entry.secret_key) return 'secret'
  if (entry.config_map_name || entry.config_map_key) return 'configmap'
  return 'literal'
}

function EnvRow({
  index,
  entry,
  clusterId,
  namespace,
  catalog,
  onChange,
  onRemove,
}: {
  index: number
  entry: MCPEnv
  clusterId: string
  namespace: string
  catalog: MCPReferenceCatalog
  onChange: (next: MCPEnv) => void
  onRemove: () => void
}) {
  const kind = (entry.kind || envKind(entry)) as 'literal' | 'configmap' | 'secret'
  return (
    <div className="grid items-start gap-2 rounded-lg border border-line p-2 sm:grid-cols-[minmax(0,150px)_minmax(0,130px)_minmax(0,1fr)_auto]">
      <Input
        aria-label={`环境变量名 ${index + 1}`}
        placeholder="ENV_NAME"
        value={entry.name}
        onChange={(event) => onChange({ ...entry, name: event.target.value })}
      />
      <Select
        aria-label={`环境变量来源 ${index + 1}`}
        value={kind}
        onChange={(event) => {
          const nextKind = event.target.value as 'literal' | 'configmap' | 'secret'
          onChange({
            ...entry,
            kind: nextKind,
            value: '',
            config_map_name: '',
            config_map_key: '',
            secret_name: '',
            secret_key: '',
          })
        }}
        options={[
          { value: 'literal', label: '字面量' },
          { value: 'configmap', label: 'ConfigMap' },
          { value: 'secret', label: 'Secret' },
        ]}
      />
      {kind === 'literal' ? (
        <Input
          aria-label={`环境变量值 ${index + 1}`}
          placeholder="非敏感字面量"
          value={entry.value}
          onChange={(event) => onChange({ ...entry, value: event.target.value })}
        />
      ) : kind === 'configmap' ? (
        <div className="grid grid-cols-2 gap-2">
          <MCPReferenceNameCombobox
            ariaLabel={`ConfigMap 名称 ${index + 1}`}
            kind="configmap"
            placeholder="ConfigMap"
            value={entry.config_map_name}
            onChange={(config_map_name) =>
              onChange({
                ...entry,
                kind: 'configmap',
                config_map_name,
                config_map_key:
                  config_map_name === entry.config_map_name ? entry.config_map_key : '',
              })
            }
            catalog={catalog}
          />
          <MCPReferenceKeyCombobox
            ariaLabel={`ConfigMap key ${index + 1}`}
            clusterId={clusterId}
            namespace={namespace}
            kind="configmap"
            name={entry.config_map_name}
            placeholder="key"
            value={entry.config_map_key}
            onChange={(config_map_key) => onChange({ ...entry, config_map_key })}
          />
        </div>
      ) : (
        <div className="grid grid-cols-2 gap-2">
          <MCPReferenceNameCombobox
            ariaLabel={`Secret 名称 ${index + 1}`}
            kind="secret"
            placeholder="Secret"
            value={entry.secret_name}
            onChange={(secret_name) =>
              onChange({
                ...entry,
                kind: 'secret',
                secret_name,
                secret_key: secret_name === entry.secret_name ? entry.secret_key : '',
              })
            }
            catalog={catalog}
          />
          <MCPReferenceKeyCombobox
            ariaLabel={`Secret key ${index + 1}`}
            clusterId={clusterId}
            namespace={namespace}
            kind="secret"
            name={entry.secret_name}
            placeholder="key"
            value={entry.secret_key}
            onChange={(secret_key) => onChange({ ...entry, secret_key })}
          />
        </div>
      )}
      <Button size="icon-sm" variant="ghost" aria-label={`移除环境变量 ${index + 1}`} onClick={onRemove}>
        <Trash2 aria-hidden className="h-3.5 w-3.5" />
      </Button>
    </div>
  )
}

function MountRow({
  index,
  mount,
  clusterId,
  namespace,
  catalog,
  onChange,
  onRemove,
}: {
  index: number
  mount: MCPFileMount
  clusterId: string
  namespace: string
  catalog: MCPReferenceCatalog
  onChange: (next: MCPFileMount) => void
  onRemove: () => void
}) {
  const kind: MCPReferenceKind = mount.kind === 'secret' ? 'secret' : 'configmap'
  const kindLabel = kind === 'secret' ? 'Secret' : 'ConfigMap'
  return (
    <div className="grid items-start gap-2 rounded-lg border border-line p-2 sm:grid-cols-[120px_minmax(0,1fr)_minmax(0,1fr)_minmax(0,1fr)_auto]">
      <Select
        aria-label={`挂载类型 ${index + 1}`}
        value={mount.kind}
        onChange={(event) => {
          if (event.target.value === mount.kind) return
          onChange({ ...mount, kind: event.target.value, key: '' })
        }}
        options={[
          { value: 'configmap', label: 'ConfigMap' },
          { value: 'secret', label: 'Secret' },
        ]}
      />
      <MCPReferenceNameCombobox
        ariaLabel={`${kindLabel} 名称 ${index + 1}`}
        kind={kind}
        placeholder="名称"
        value={mount.name}
        onChange={(name) =>
          onChange({ ...mount, name, key: name === mount.name ? mount.key : '' })
        }
        catalog={catalog}
      />
      <MCPReferenceKeyCombobox
        ariaLabel={`${kindLabel} key ${index + 1}`}
        clusterId={clusterId}
        namespace={namespace}
        kind={kind}
        name={mount.name}
        placeholder="key"
        value={mount.key}
        onChange={(key) => onChange({ ...mount, key })}
      />
      <Input
        aria-label={`挂载路径 ${index + 1}`}
        placeholder="/etc/mcp/config.json"
        value={mount.mount_path}
        onChange={(event) => onChange({ ...mount, mount_path: event.target.value })}
      />
      <Button size="icon-sm" variant="ghost" aria-label={`移除挂载 ${index + 1}`} onClick={onRemove}>
        <Trash2 aria-hidden className="h-3.5 w-3.5" />
      </Button>
    </div>
  )
}
