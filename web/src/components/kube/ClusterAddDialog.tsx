import { useState, type ChangeEvent, type ReactNode } from 'react'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { KeyRound } from 'lucide-react'
import { apiRequest, describeApiError } from '../../lib/api'
import { queryKeys } from '../../lib/query-keys'
import {
  kubeClusterListSchema,
  kubeconfigAuthKindLabel,
  kubeconfigPreviewSchema,
  kubeTestResultSchema,
  parseNamespaceInput,
  validateClusterNameInput,
  type KubeconfigContext,
  type KubeTestResult,
} from '../../lib/kube'
import {
  buildTokenTestCandidate,
  readFileText,
  type TokenTestCandidate,
} from '../../lib/kube-forms'
import { Badge } from '../ui/Badge'
import { Button } from '../ui/Button'
import { Modal } from '../ui/Dialog'
import { Field, Input, Textarea } from '../ui/Field'
import { InlineAlert } from '../ui/Feedback'
import { useToast } from '../ui/Toast'
import { cn } from '../../lib/utils'

type AddMode = 'kubeconfig' | 'token'

const MODES: { value: AddMode; label: string }[] = [
  { value: 'kubeconfig', label: 'config.yaml' },
  { value: 'token', label: 'API + Token' },
]

type FormErrors = Record<string, string>

interface TokenCreateBody {
  name: string
  auth_type: 'api_token'
  api_server: string
  token: string
  ca_pem?: string
  discovery_namespaces: string[]
  write_namespaces: string[]
}

interface ImportContextItem {
  context: string
  name: string
}

interface ImportBody {
  kubeconfig: string
  contexts: ImportContextItem[]
  discovery_namespaces: string[]
  write_namespaces: string[]
}

export function ClusterAddDialog({ onClose }: { onClose: () => void }) {
  const [mode, setMode] = useState<AddMode>('kubeconfig')
  return (
    <Modal
      open
      onOpenChange={(open) => {
        if (!open) onClose()
      }}
      title="添加集群"
      description="连接外部 Kubernetes 集群。凭据只发送到 Hub 服务端保存，不会回显，也不会写入浏览器存储。"
      size="xl"
    >
      <div className="space-y-4">
        <div
          role="tablist"
          aria-label="添加方式"
          className="inline-flex items-center gap-1 rounded-lg border border-line bg-surface-muted p-1"
        >
          {MODES.map((item) => (
            <button
              key={item.value}
              id={`cluster-add-tab-${item.value}`}
              type="button"
              role="tab"
              aria-selected={mode === item.value}
              aria-controls={`cluster-add-panel-${item.value}`}
              onClick={() => setMode(item.value)}
              className={cn(
                'inline-flex items-center gap-1.5 rounded-md px-3 py-1.5 text-xs font-medium transition-colors',
                'focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent',
                mode === item.value ? 'bg-surface text-ink shadow-sm' : 'text-muted hover:text-ink',
              )}
            >
              {item.label}
            </button>
          ))}
        </div>
        <div
          role="tabpanel"
          id="cluster-add-panel-kubeconfig"
          aria-labelledby="cluster-add-tab-kubeconfig"
          hidden={mode !== 'kubeconfig'}
        >
          <KubeconfigAddForm onClose={onClose} />
        </div>
        <div
          role="tabpanel"
          id="cluster-add-panel-token"
          aria-labelledby="cluster-add-tab-token"
          hidden={mode !== 'token'}
        >
          <TokenAddForm onClose={onClose} />
        </div>
      </div>
    </Modal>
  )
}

function StickyActions({ children }: { children: ReactNode }) {
  return (
    <div className="sticky bottom-0 -mx-6 -mb-5 mt-5 flex flex-wrap items-center justify-end gap-2 border-t border-line bg-surface/95 px-6 py-3 backdrop-blur">
      {children}
    </div>
  )
}

function KubeconfigAddForm({ onClose }: { onClose: () => void }) {
  const queryClient = useQueryClient()
  const { notify } = useToast()
  const [yamlText, setYamlText] = useState('')
  const [fileName, setFileName] = useState('')
  const [preview, setPreview] = useState<{ raw: string; contexts: KubeconfigContext[] } | null>(null)
  const [selection, setSelection] = useState<Record<string, { selected: boolean; name: string }>>({})
  const [discoveryText, setDiscoveryText] = useState('')
  const [writeText, setWriteText] = useState('')
  const [fieldErrors, setFieldErrors] = useState<FormErrors>({})
  const [error, setError] = useState('')

  const activePreview = preview && preview.raw === yamlText ? preview : null
  const selectedContexts = activePreview
    ? activePreview.contexts.filter((context) => selection[context.name]?.selected)
    : []

  const previewMutation = useMutation({
    mutationFn: (raw: string) =>
      apiRequest('/api/kube/kubeconfig/preview', {
        method: 'POST',
        body: { kubeconfig: raw },
        schema: kubeconfigPreviewSchema,
      }),
    onSuccess: (result, raw) => {
      setPreview({ raw, contexts: result.contexts })
      const hasCurrent = result.contexts.some((context) => context.is_current)
      const next: Record<string, { selected: boolean; name: string }> = {}
      for (const context of result.contexts) {
        next[context.name] = {
          selected: context.is_current || (!hasCurrent && result.contexts.length === 1),
          name: context.name,
        }
      }
      setSelection(next)
      setFieldErrors({})
      setError('')
    },
    onError: (mutationError) => {
      setPreview(null)
      setSelection({})
      setError(describeApiError(mutationError))
    },
  })

  const importMutation = useMutation({
    mutationFn: (body: ImportBody) =>
      apiRequest('/api/kube/clusters/import-kubeconfig', {
        method: 'POST',
        body,
        schema: kubeClusterListSchema,
      }),
    onSuccess: (created) => {
      // Drop kubeconfig material before leaving the dialog.
      setYamlText('')
      setPreview(null)
      setSelection({})
      setFileName('')
      void queryClient.invalidateQueries({ queryKey: queryKeys.kubeClusters })
      notify({
        title: `已导入 ${created.length} 个集群`,
        description: created.map((cluster) => cluster.name).join('、') || undefined,
        variant: 'success',
      })
      onClose()
    },
    onError: (mutationError) => setError(describeApiError(mutationError)),
  })

  const resetPreview = () => {
    setPreview(null)
    setSelection({})
    setFieldErrors({})
  }

  const handleYamlChange = (value: string) => {
    setYamlText(value)
    setFileName('')
    resetPreview()
    setError('')
  }

  const handleFileChange = async (event: ChangeEvent<HTMLInputElement>) => {
    const file = event.target.files?.[0]
    if (!file) return
    setError('')
    try {
      const text = await readFileText(file)
      setYamlText(text)
      setFileName(file.name)
      resetPreview()
    } catch {
      setError('读取文件失败，请重试或直接粘贴 YAML')
    }
  }

  const parseContexts = () => {
    setError('')
    setFieldErrors({})
    const raw = yamlText
    if (!raw.trim()) {
      setError('请粘贴或上传 config.yaml')
      return
    }
    previewMutation.mutate(raw)
  }

  const updateSelection = (
    name: string,
    patch: Partial<{ selected: boolean; name: string }>,
  ) => {
    setSelection((current) => ({
      ...current,
      [name]: {
        selected: current[name]?.selected ?? false,
        name: current[name]?.name ?? name,
        ...patch,
      },
    }))
    setError('')
  }

  const submitImport = () => {
    setError('')
    const errors: FormErrors = {}
    if (!activePreview) {
      setError('请先解析 config.yaml 并选择 context')
      return
    }
    if (selectedContexts.length === 0) {
      errors.contexts = '请至少选择一个 context'
    }
    const contexts: ImportContextItem[] = []
    const seenNames = new Set<string>()
    for (const context of selectedContexts) {
      const rawName = selection[context.name]?.name ?? ''
      const nameResult = validateClusterNameInput(rawName || context.name)
      if (nameResult.error) {
        errors[`name:${context.name}`] = nameResult.error
        continue
      }
      if (seenNames.has(nameResult.value)) {
        errors[`name:${context.name}`] = `集群名称重复: ${nameResult.value}`
        continue
      }
      seenNames.add(nameResult.value)
      contexts.push({ context: context.name, name: nameResult.value })
    }
    const discovery = parseNamespaceInput(discoveryText)
    if (discovery.error) errors.discovery = discovery.error
    const write = parseNamespaceInput(writeText)
    if (write.error) errors.write = write.error
    setFieldErrors(errors)
    if (Object.keys(errors).length > 0) return
    importMutation.mutate({
      kubeconfig: yamlText,
      contexts,
      discovery_namespaces: discovery.namespaces,
      write_namespaces: write.namespaces,
    })
  }

  const pending = previewMutation.isPending || importMutation.isPending

  return (
    <div className="space-y-4">
      <InlineAlert tone="info">
        粘贴或上传 config.yaml（标准 kubeconfig YAML）。解析后选择一个或多个 context；导入时 Hub 会逐个测试连接，任一 context
        失败则不会创建任何集群。
      </InlineAlert>
      {error ? (
        <InlineAlert tone="danger" title="操作失败">
          {error}
        </InlineAlert>
      ) : null}
      <Field
        label="config.yaml 内容"
        htmlFor="kube-add-kubeconfig"
        hint="只发送到 Hub 服务端解析与保存；提交后清空，不写入浏览器存储。"
      >
        <Textarea
          id="kube-add-kubeconfig"
          className="min-h-44 font-mono text-xs leading-5"
          value={yamlText}
          spellCheck={false}
          placeholder={'apiVersion: v1\nkind: Config\nclusters:\n- name: ...\ncontexts:\n- name: ...\ncurrent-context: ...'}
          onChange={(event) => handleYamlChange(event.target.value)}
        />
      </Field>
      <div className="space-y-1.5">
        <label htmlFor="kube-add-kubeconfig-file" className="block text-xs font-medium text-ink">
          上传 config.yaml 文件
        </label>
        <input
          id="kube-add-kubeconfig-file"
          type="file"
          accept=".yaml,.yml,.conf,.kubeconfig,text/yaml,application/yaml"
          className="block w-full max-w-md cursor-pointer text-xs text-muted file:mr-3 file:rounded-lg file:border-0 file:bg-surface-muted file:px-3 file:py-1.5 file:text-xs file:font-medium file:text-ink"
          onChange={(event) => void handleFileChange(event)}
        />
        {fileName ? (
          <p className="text-xs text-muted">已读取文件：{fileName}</p>
        ) : (
          <p className="text-xs text-subtle">选择 .yaml / .yml / .kubeconfig 文件，内容会填入上方文本框。</p>
        )}
      </div>

      {activePreview ? (
        <section className="space-y-2">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <p className="text-xs font-semibold text-ink">
              选择要导入的 context（已选 {selectedContexts.length}/{activePreview.contexts.length}）
            </p>
            {fieldErrors.contexts ? (
              <p role="alert" className="text-xs text-danger">
                {fieldErrors.contexts}
              </p>
            ) : null}
          </div>
          {activePreview.contexts.length === 0 ? (
            <p className="text-xs text-muted">config.yaml 中没有可用 context。</p>
          ) : null}
          {activePreview.contexts.map((context, index) => {
            const state = selection[context.name] ?? { selected: false, name: context.name }
            const checkboxId = `kube-import-context-${index}`
            const nameId = `kube-import-name-${index}`
            return (
              <div key={context.name} className="rounded-lg border border-line p-3">
                <div className="flex items-start gap-2.5">
                  <input
                    id={checkboxId}
                    type="checkbox"
                    aria-label={`选择上下文 ${context.name}`}
                    className="mt-1 h-4 w-4 shrink-0 cursor-pointer rounded border-line-strong accent-accent focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent"
                    checked={state.selected}
                    onChange={(event) =>
                      updateSelection(context.name, { selected: event.target.checked })
                    }
                  />
                  <label htmlFor={checkboxId} className="min-w-0 flex-1 cursor-pointer">
                    <span className="flex flex-wrap items-center gap-1.5">
                      <span className="font-mono text-xs font-semibold text-ink">{context.name}</span>
                      {context.is_current ? <Badge variant="accent">当前上下文</Badge> : null}
                      <Badge variant="outline">{kubeconfigAuthKindLabel(context.auth_kind)}</Badge>
                      <Badge variant={context.has_ca ? 'outline' : 'warning'}>
                        {context.has_ca ? '含 CA' : '无 CA'}
                      </Badge>
                    </span>
                    <span className="mt-1 block break-all text-xs text-muted">
                      cluster {context.cluster || '—'} · user {context.user || '—'}
                    </span>
                    <span className="mt-0.5 block break-all font-mono text-[11px] text-subtle">
                      {context.api_server || '—'}
                    </span>
                  </label>
                </div>
                {state.selected ? (
                  <div className="mt-3 pl-6">
                    <Field
                      label={`集群名称（${context.name}）`}
                      htmlFor={nameId}
                      error={fieldErrors[`name:${context.name}`]}
                      hint="导入前可修改；留空则使用 context 名称。"
                    >
                      <Input
                        id={nameId}
                        value={state.name}
                        onChange={(event) =>
                          updateSelection(context.name, { name: event.target.value })
                        }
                      />
                    </Field>
                  </div>
                ) : null}
              </div>
            )
          })}
        </section>
      ) : (
        <p className="text-xs text-muted">解析后这里会列出 config.yaml 中的所有 context。</p>
      )}

      <div className="grid gap-4 sm:grid-cols-2">
        <Field
          label="共用发现命名空间（可选）"
          htmlFor="kube-add-kubeconfig-discovery"
          error={fieldErrors.discovery}
          hint="所选 context 共用；逗号或空格分隔。留空表示使用凭据可见的所有命名空间。"
        >
          <Input
            id="kube-add-kubeconfig-discovery"
            value={discoveryText}
            placeholder="kagent, agentgateway"
            onChange={(event) => {
              setDiscoveryText(event.target.value)
              setFieldErrors((current) => ({ ...current, discovery: '' }))
            }}
          />
        </Field>
        <Field
          label="共用写入命名空间（可选）"
          htmlFor="kube-add-kubeconfig-write"
          error={fieldErrors.write}
          hint="留空表示只读（不开放写入）；导入后可在「编辑」中修改。"
        >
          <Input
            id="kube-add-kubeconfig-write"
            value={writeText}
            placeholder="team-a, team-b"
            onChange={(event) => {
              setWriteText(event.target.value)
              setFieldErrors((current) => ({ ...current, write: '' }))
            }}
          />
        </Field>
      </div>

      <StickyActions>
        <Button variant="ghost" onClick={onClose} disabled={pending}>
          取消
        </Button>
        <Button
          variant="secondary"
          loading={previewMutation.isPending}
          disabled={importMutation.isPending}
          onClick={parseContexts}
        >
          解析上下文
        </Button>
        <Button
          variant="primary"
          loading={importMutation.isPending}
          disabled={previewMutation.isPending || !activePreview || selectedContexts.length === 0}
          onClick={submitImport}
        >
          {selectedContexts.length > 0 ? `导入 ${selectedContexts.length} 个集群` : '导入集群'}
        </Button>
      </StickyActions>
    </div>
  )
}

function TokenAddForm({ onClose }: { onClose: () => void }) {
  const queryClient = useQueryClient()
  const { notify } = useToast()
  const [name, setName] = useState('')
  const [apiServer, setApiServer] = useState('')
  const [token, setToken] = useState('')
  const [caPem, setCaPem] = useState('')
  const [discoveryText, setDiscoveryText] = useState('')
  const [writeText, setWriteText] = useState('')
  const [fieldErrors, setFieldErrors] = useState<FormErrors>({})
  const [error, setError] = useState('')
  const [testState, setTestState] = useState<{ key: string; result: KubeTestResult } | null>(null)

  const candidateKey = JSON.stringify({
    apiServer: apiServer.trim(),
    token: token.trim(),
    caPem: caPem.trim(),
  })
  const currentTest = testState && testState.key === candidateKey ? testState.result : null

  const testMutation = useMutation({
    mutationFn: (input: { key: string; body: TokenTestCandidate }) =>
      apiRequest('/api/kube/clusters/test', {
        method: 'POST',
        body: input.body,
        schema: kubeTestResultSchema,
      }),
    onSuccess: (result, input) => {
      setTestState({ key: input.key, result })
      setError('')
    },
    onError: (mutationError) => {
      setTestState(null)
      setError(describeApiError(mutationError))
    },
  })

  const createMutation = useMutation({
    mutationFn: (body: TokenCreateBody) =>
      apiRequest('/api/kube/clusters', { method: 'POST', body }),
    onSuccess: () => {
      // Clear write-only credentials before leaving the dialog.
      setToken('')
      setCaPem('')
      setTestState(null)
      void queryClient.invalidateQueries({ queryKey: queryKeys.kubeClusters })
      notify({ title: '集群已添加', description: '连接已验证并保存；凭据不会回显。', variant: 'success' })
      onClose()
    },
    onError: (mutationError) => setError(describeApiError(mutationError)),
  })

  const clearFieldError = (field: string) => {
    setFieldErrors((current) => (current[field] ? { ...current, [field]: '' } : current))
    setError('')
  }

  const runTest = () => {
    setError('')
    const candidate = buildTokenTestCandidate({ apiServer, token, caPem })
    setFieldErrors({ ...candidate.errors })
    if (!candidate.body) return
    testMutation.mutate({ key: candidateKey, body: candidate.body })
  }

  const submitCreate = () => {
    setError('')
    const candidate = buildTokenTestCandidate({ apiServer, token, caPem })
    const errors: FormErrors = { ...candidate.errors }
    const nameResult = validateClusterNameInput(name)
    if (nameResult.error) errors.name = nameResult.error
    const discovery = parseNamespaceInput(discoveryText)
    if (discovery.error) errors.discovery = discovery.error
    const write = parseNamespaceInput(writeText)
    if (write.error) errors.write = write.error
    setFieldErrors(errors)
    if (Object.keys(errors).length > 0 || !candidate.body) return
    const body: TokenCreateBody = {
      name: nameResult.value,
      auth_type: 'api_token',
      api_server: candidate.body.api_server,
      token: candidate.body.token,
      ...(candidate.body.ca_pem ? { ca_pem: candidate.body.ca_pem } : {}),
      discovery_namespaces: discovery.namespaces,
      write_namespaces: write.namespaces,
    }
    createMutation.mutate(body)
  }

  const pending = testMutation.isPending || createMutation.isPending

  return (
    <div className="space-y-4">
      <InlineAlert tone="info">
        <span className="flex items-center gap-1.5 font-medium">
          <KeyRound aria-hidden className="h-3.5 w-3.5" />
          使用 API Server + Bearer Token 连接外部集群
        </span>
        <p className="mt-1">
          Token 输入为密码框，只写不读；提交成功后清空，不会回显，也不会写入浏览器存储。创建时 Hub 会再次测试连接，失败不会保存。
        </p>
      </InlineAlert>
      {error ? (
        <InlineAlert tone="danger" title="操作失败">
          {error}
        </InlineAlert>
      ) : null}
      <div className="grid gap-4 sm:grid-cols-2">
        <Field label="集群名称" htmlFor="kube-add-token-name" required error={fieldErrors.name}>
          <Input
            id="kube-add-token-name"
            value={name}
            placeholder="例如：生产集群"
            onChange={(event) => {
              setName(event.target.value)
              clearFieldError('name')
            }}
          />
        </Field>
        <Field
          label="API Server"
          htmlFor="kube-add-token-api-server"
          required
          error={fieldErrors.apiServer}
          hint="必须是 https 根地址，例如 https://10.0.0.1:6443。"
        >
          <Input
            id="kube-add-token-api-server"
            className="font-mono text-xs"
            value={apiServer}
            placeholder="https://api.example.com:6443"
            onChange={(event) => {
              setApiServer(event.target.value)
              clearFieldError('apiServer')
            }}
          />
        </Field>
      </div>
      <Field
        label="API Token"
        htmlFor="kube-add-token-token"
        required
        error={fieldErrors.token}
        hint="ServiceAccount Bearer Token；只写不读，测试或创建后不会回显。"
      >
        <Input
          id="kube-add-token-token"
          type="password"
          autoComplete="new-password"
          spellCheck={false}
          value={token}
          placeholder="粘贴 Token"
          onChange={(event) => {
            setToken(event.target.value)
            clearFieldError('token')
          }}
        />
      </Field>
      <Field
        label="CA 证书 PEM（可选）"
        htmlFor="kube-add-token-ca"
        error={fieldErrors.caPem}
        hint="使用自签 CA 时填写；留空表示使用系统根证书。"
      >
        <Textarea
          id="kube-add-token-ca"
          className="min-h-24 font-mono text-xs leading-5"
          value={caPem}
          spellCheck={false}
          placeholder="-----BEGIN CERTIFICATE-----&#10;...&#10;-----END CERTIFICATE-----"
          onChange={(event) => {
            setCaPem(event.target.value)
            clearFieldError('caPem')
          }}
        />
      </Field>
      {currentTest ? (
        <InlineAlert
          tone={currentTest.status === 'ok' ? 'success' : 'danger'}
          title={currentTest.status === 'ok' ? '连接测试通过' : '连接测试失败'}
        >
          {currentTest.detail ||
            (currentTest.status === 'ok'
              ? 'API Server 可达，凭据有效。'
              : '无法连接 API Server，请检查地址、Token 与 CA。')}
        </InlineAlert>
      ) : null}
      <div className="grid gap-4 sm:grid-cols-2">
        <Field
          label="发现命名空间（可选）"
          htmlFor="kube-add-token-discovery"
          error={fieldErrors.discovery}
          hint="逗号或空格分隔。留空表示使用凭据可见的所有命名空间。"
        >
          <Input
            id="kube-add-token-discovery"
            value={discoveryText}
            placeholder="kagent, agentgateway"
            onChange={(event) => {
              setDiscoveryText(event.target.value)
              clearFieldError('discovery')
            }}
          />
        </Field>
        <Field
          label="写入命名空间（可选）"
          htmlFor="kube-add-token-write"
          error={fieldErrors.write}
          hint="留空表示只读（不开放写入）；添加后可在「编辑」中修改。"
        >
          <Input
            id="kube-add-token-write"
            value={writeText}
            placeholder="team-a, team-b"
            onChange={(event) => {
              setWriteText(event.target.value)
              clearFieldError('write')
            }}
          />
        </Field>
      </div>
      <StickyActions>
        <Button variant="ghost" onClick={onClose} disabled={pending}>
          取消
        </Button>
        <Button
          variant="secondary"
          loading={testMutation.isPending}
          disabled={createMutation.isPending}
          onClick={runTest}
        >
          测试连接
        </Button>
        <Button
          variant="primary"
          loading={createMutation.isPending}
          disabled={testMutation.isPending}
          onClick={submitCreate}
        >
          创建集群
        </Button>
      </StickyActions>
    </div>
  )
}
