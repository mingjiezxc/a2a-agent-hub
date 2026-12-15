import { useState, type ChangeEvent, type ReactNode } from 'react'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { KeyRound } from 'lucide-react'
import { apiRequest, describeApiError } from '../../lib/api'
import { queryKeys } from '../../lib/query-keys'
import {
  kubeAuthTypeLabel,
  kubeconfigAuthKindLabel,
  kubeconfigPreviewSchema,
  kubeTestResultSchema,
  parseNamespaceInput,
  validateClusterNameInput,
  type KubeCluster,
  type KubeconfigContext,
  type KubeTestResult,
} from '../../lib/kube'
import {
  buildKubeconfigTestCandidate,
  buildTokenTestCandidate,
  readFileText,
  trimTrailingSlash,
  validateCAPEMInput,
  validateTokenInput,
  type KubeconfigTestCandidate,
  type TokenTestCandidate,
} from '../../lib/kube-forms'
import { Badge } from '../ui/Badge'
import { Button } from '../ui/Button'
import { Modal } from '../ui/Dialog'
import { Field, Input, Textarea } from '../ui/Field'
import { InlineAlert } from '../ui/Feedback'
import { useToast } from '../ui/Toast'

type FormErrors = Record<string, string>

interface UpdateBody {
  name: string
  discovery_namespaces: string[]
  write_namespaces: string[]
  token?: string
  ca_pem?: string
  kubeconfig?: string
  context?: string
}

function StickyActions({ children }: { children: ReactNode }) {
  return (
    <div className="sticky bottom-0 -mx-6 -mb-5 mt-5 flex flex-wrap items-center justify-end gap-2 border-t border-line bg-surface/95 px-6 py-3 backdrop-blur">
      {children}
    </div>
  )
}

export function ClusterEditDialog({
  cluster,
  onClose,
}: {
  cluster: KubeCluster
  onClose: () => void
}) {
  const queryClient = useQueryClient()
  const { notify } = useToast()
  const isToken = cluster.auth_type === 'api_token'
  const isKubeconfig = cluster.auth_type === 'kubeconfig'
  const isBuiltIn = cluster.built_in || cluster.auth_type === 'in_cluster'

  const [name, setName] = useState(cluster.name)
  const [discoveryText, setDiscoveryText] = useState(cluster.discovery_namespaces.join(', '))
  const [writeText, setWriteText] = useState(cluster.write_namespaces.join(', '))
  const [tokenInput, setTokenInput] = useState('')
  const [caInput, setCaInput] = useState('')
  const [kubeconfigText, setKubeconfigText] = useState('')
  const [fileName, setFileName] = useState('')
  const [preview, setPreview] = useState<{ raw: string; contexts: KubeconfigContext[] } | null>(null)
  const [selectedContext, setSelectedContext] = useState('')
  const [fieldErrors, setFieldErrors] = useState<FormErrors>({})
  const [error, setError] = useState('')
  const [testState, setTestState] = useState<{ key: string; result: KubeTestResult } | null>(null)

  const tokenProvided = tokenInput.trim() !== ''
  const caProvided = caInput.trim() !== ''
  const rotatingToken = isToken && (tokenProvided || caProvided)
  const caNeedsToken = isToken && caProvided && !tokenProvided
  const activePreview = preview && preview.raw === kubeconfigText ? preview : null
  const previewContexts = activePreview?.contexts ?? []
  const selectedContextInfo =
    previewContexts.find((context) => context.name === selectedContext) ?? null
  const rotatingKubeconfig = isKubeconfig && kubeconfigText.trim() !== ''
  const apiServerMismatch =
    rotatingKubeconfig &&
    Boolean(selectedContextInfo) &&
    Boolean(cluster.api_server) &&
    trimTrailingSlash(selectedContextInfo?.api_server ?? '') !== trimTrailingSlash(cluster.api_server)
  const credentialRotation = rotatingToken || rotatingKubeconfig
  const currentTestKey = isToken
    ? `token:${JSON.stringify({ token: tokenInput.trim(), caPem: caInput.trim() })}`
    : isKubeconfig
      ? `kubeconfig:${JSON.stringify({ kubeconfig: kubeconfigText, context: selectedContext })}`
      : ''
  const currentTest = testState && testState.key === currentTestKey ? testState.result : null
  const rotationRequired = !isBuiltIn && !cluster.credential_configured
  const credentialVerified = credentialRotation ? currentTest?.status === 'ok' : !rotationRequired

  const testMutation = useMutation({
    mutationFn: (input: { key: string; body: TokenTestCandidate | KubeconfigTestCandidate }) =>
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

  const previewMutation = useMutation({
    mutationFn: (raw: string) =>
      apiRequest('/api/kube/kubeconfig/preview', {
        method: 'POST',
        body: { kubeconfig: raw },
        schema: kubeconfigPreviewSchema,
      }),
    onSuccess: (result, raw) => {
      setPreview({ raw, contexts: result.contexts })
      const normalizedCurrent = trimTrailingSlash(cluster.api_server)
      const matching = result.contexts.filter(
        (context) => !normalizedCurrent || trimTrailingSlash(context.api_server) === normalizedCurrent,
      )
      const preferred =
        matching.find((context) => context.is_current) ??
        matching[0] ??
        result.contexts.find((context) => context.is_current) ??
        result.contexts[0]
      setSelectedContext(preferred?.name ?? '')
      setFieldErrors((current) => ({ ...current, kubeconfig: '' }))
      setError('')
    },
    onError: (mutationError) => {
      setPreview(null)
      setSelectedContext('')
      setError(describeApiError(mutationError))
    },
  })

  const saveMutation = useMutation({
    mutationFn: (body: UpdateBody) =>
      apiRequest(`/api/kube/clusters/${encodeURIComponent(cluster.id)}`, { method: 'PATCH', body }),
    onSuccess: () => {
      // Clear write-only credentials before leaving the dialog.
      setTokenInput('')
      setCaInput('')
      setKubeconfigText('')
      setPreview(null)
      setSelectedContext('')
      setTestState(null)
      void queryClient.invalidateQueries({ queryKey: queryKeys.kubeClusters })
      void queryClient.invalidateQueries({ queryKey: queryKeys.kubeCluster(cluster.id) })
      notify({ title: '集群已更新', description: '连接设置已保存；凭据不会回显。', variant: 'success' })
      onClose()
    },
    onError: (mutationError) => setError(describeApiError(mutationError)),
  })

  const clearFieldError = (field: string) => {
    setFieldErrors((current) => (current[field] ? { ...current, [field]: '' } : current))
    setError('')
  }

  const handleKubeconfigChange = (value: string) => {
    setKubeconfigText(value)
    setFileName('')
    setPreview(null)
    setSelectedContext('')
    clearFieldError('kubeconfig')
  }

  const handleFileChange = async (event: ChangeEvent<HTMLInputElement>) => {
    const file = event.target.files?.[0]
    if (!file) return
    setError('')
    try {
      const text = await readFileText(file)
      setKubeconfigText(text)
      setFileName(file.name)
      setPreview(null)
      setSelectedContext('')
      clearFieldError('kubeconfig')
    } catch {
      setError('读取文件失败，请重试或直接粘贴 YAML')
    }
  }

  const parseNewKubeconfig = () => {
    setError('')
    if (!kubeconfigText.trim()) {
      setFieldErrors((current) => ({ ...current, kubeconfig: '请粘贴或上传新的 config.yaml' }))
      return
    }
    previewMutation.mutate(kubeconfigText)
  }

  const runCredentialTest = () => {
    setError('')
    if (!credentialRotation) {
      setError('请先填写新凭据（新 Token、CA 或新的 config.yaml）再测试。')
      return
    }
    if (isToken) {
      if (caNeedsToken) {
        setFieldErrors({ token: '更新 CA 时需同时填写新 Token，以便保存前测试新凭据' })
        return
      }
      const candidate = buildTokenTestCandidate({
        clusterId: cluster.id,
        apiServer: cluster.api_server,
        token: tokenInput,
        caPem: caInput,
      })
      setFieldErrors({ ...candidate.errors })
      if (!candidate.body) return
      testMutation.mutate({ key: currentTestKey, body: candidate.body })
      return
    }
    if (isKubeconfig) {
      if (!activePreview) {
        setFieldErrors({ kubeconfig: '请先解析新的 config.yaml 并选择 context' })
        return
      }
      if (!selectedContextInfo) {
        setFieldErrors({ kubeconfig: '请选择新 config.yaml 中的 context' })
        return
      }
      if (apiServerMismatch) {
        setFieldErrors({ kubeconfig: '新的 config.yaml 指向了不同的 API Server；请新建集群连接' })
        return
      }
      const candidate = buildKubeconfigTestCandidate(kubeconfigText, selectedContext)
      if (!candidate.body) {
        setFieldErrors({ kubeconfig: candidate.error })
        return
      }
      setFieldErrors({})
      testMutation.mutate({ key: currentTestKey, body: candidate.body })
    }
  }

  const submitSave = () => {
    setError('')
    const errors: FormErrors = {}
    const nameResult = validateClusterNameInput(name)
    if (nameResult.error) errors.name = nameResult.error
    const discovery = parseNamespaceInput(discoveryText)
    if (discovery.error) errors.discovery = discovery.error
    const write = parseNamespaceInput(writeText)
    if (write.error) errors.write = write.error
    if (rotatingToken) {
      if (caNeedsToken) {
        errors.token = '更新 CA 时需同时填写新 Token，以便保存前测试新凭据'
      } else {
        const tokenError = validateTokenInput(tokenInput)
        if (tokenError) errors.token = tokenError
        const caError = validateCAPEMInput(caInput)
        if (caError) errors.caPem = caError
      }
    }
    if (rotatingKubeconfig) {
      if (!activePreview) errors.kubeconfig = '请先解析新的 config.yaml 并选择 context'
      else if (!selectedContextInfo) errors.kubeconfig = '请选择新 config.yaml 中的 context'
      else if (apiServerMismatch) errors.kubeconfig = '新的 config.yaml 指向了不同的 API Server；请新建集群连接'
    }
    setFieldErrors(errors)
    if (Object.keys(errors).length > 0) return
    if (credentialRotation && currentTest?.status !== 'ok') {
      setError('轮换凭据前请先点击「测试新凭据」并确认测试通过。')
      return
    }
    const body: UpdateBody = {
      name: nameResult.value,
      discovery_namespaces: discovery.namespaces,
      write_namespaces: write.namespaces,
    }
    if (rotatingToken) {
      if (tokenProvided) body.token = tokenInput.trim()
      if (caProvided) body.ca_pem = caInput.trim()
    }
    if (rotatingKubeconfig) {
      body.kubeconfig = kubeconfigText
      body.context = selectedContext
    }
    saveMutation.mutate(body)
  }

  const pending = testMutation.isPending || previewMutation.isPending || saveMutation.isPending
  const testDisabled = !credentialRotation || caNeedsToken || pending
  const saveDisabled = !credentialVerified || pending

  return (
    <Modal
      open
      onOpenChange={(open) => {
        if (!open && !saveMutation.isPending) onClose()
      }}
      title={`编辑集群 ${cluster.name}`}
      description="修改名称、命名空间与凭据。凭据不会回显；轮换凭据前需要先测试新凭据。"
      size="xl"
    >
      <div className="space-y-4">
        {error ? (
          <InlineAlert tone="danger" title="操作失败">
            {error}
          </InlineAlert>
        ) : null}
        {!isBuiltIn && !cluster.credential_configured ? (
          <InlineAlert tone="warning" title="尚未配置凭据">
            该连接当前没有可用凭据；请填写并测试新凭据后保存。
          </InlineAlert>
        ) : null}
        <div className="grid gap-4 sm:grid-cols-2">
          <Field label="集群名称" htmlFor="kube-edit-name" required error={fieldErrors.name}>
            <Input
              id="kube-edit-name"
              value={name}
              onChange={(event) => {
                setName(event.target.value)
                clearFieldError('name')
              }}
            />
          </Field>
          <div className="space-y-1.5">
            <p className="text-xs font-medium text-ink">认证方式</p>
            <div className="flex flex-wrap items-center gap-1.5 pt-1">
              <Badge variant={isBuiltIn ? 'accent' : 'outline'}>
                {kubeAuthTypeLabel(cluster.auth_type)}
              </Badge>
              {isBuiltIn ? (
                <span className="text-xs text-muted">Hub Pod 的 ServiceAccount（不涉及手动凭据）</span>
              ) : (
                <span className="break-all font-mono text-xs text-muted">
                  {cluster.api_server || '—'}
                </span>
              )}
            </div>
            <p className="text-xs text-subtle">
              认证方式与 API Server 创建后不可修改；如需更换 API Server 请新建集群连接。
            </p>
          </div>
        </div>

        {isBuiltIn ? (
          <InlineAlert tone="info" title="内置集群连接">
            使用 Hub Pod 的 ServiceAccount 与集群内 RBAC；这里只能编辑名称与命名空间，不保存凭据。
          </InlineAlert>
        ) : null}

        <div className="grid gap-4 sm:grid-cols-2">
          <Field
            label="发现命名空间（可选）"
            htmlFor="kube-edit-discovery"
            error={fieldErrors.discovery}
            hint="逗号或空格分隔；留空表示使用凭据可见的所有命名空间。"
          >
            <Input
              id="kube-edit-discovery"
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
            htmlFor="kube-edit-write"
            error={fieldErrors.write}
            hint="留空表示只读（不开放写入）；只有列出的命名空间允许写入 ConfigMap/Secret、资源与 MCP。"
          >
            <Input
              id="kube-edit-write"
              value={writeText}
              placeholder="team-a, team-b"
              onChange={(event) => {
                setWriteText(event.target.value)
                clearFieldError('write')
              }}
            />
          </Field>
        </div>

        {isToken ? (
          <section className="space-y-3 rounded-lg border border-line p-3">
            <div>
              <h3 className="flex items-center gap-1.5 text-xs font-semibold text-ink">
                <KeyRound aria-hidden className="h-3.5 w-3.5 text-accent" />
                轮换 API Token 凭据（可选）
              </h3>
              <p className="mt-1 text-xs leading-5 text-muted">
                留空表示保留现有 Token 与 CA。填写新 Token 后必须点击「测试新凭据」并通过测试才能保存；测试会复用该集群已保存的
                CA，无需重新填写；凭据不会回显。
              </p>
            </div>
            {caNeedsToken ? (
              <InlineAlert tone="warning">
                更新 CA 时请同时填写新 Token，以便在保存前测试新凭据。
              </InlineAlert>
            ) : null}
            <div className="grid gap-4 sm:grid-cols-2">
              <Field
                label="新 API Token"
                htmlFor="kube-edit-token"
                error={fieldErrors.token}
                hint="只写不读；留空表示不修改 Token。"
              >
                <Input
                  id="kube-edit-token"
                  type="password"
                  autoComplete="new-password"
                  spellCheck={false}
                  value={tokenInput}
                  placeholder="粘贴新的 Token"
                  onChange={(event) => {
                    setTokenInput(event.target.value)
                    clearFieldError('token')
                  }}
                />
              </Field>
              <Field
                label="新 CA 证书 PEM（可选）"
                htmlFor="kube-edit-ca"
                error={fieldErrors.caPem}
                hint="仅更换 Token 时可留空（测试会复用已保存的 CA）；填写则用新 CA 测试并保存。"
              >
                <Textarea
                  id="kube-edit-ca"
                  className="min-h-24 font-mono text-xs leading-5"
                  value={caInput}
                  spellCheck={false}
                  placeholder="-----BEGIN CERTIFICATE-----"
                  onChange={(event) => {
                    setCaInput(event.target.value)
                    clearFieldError('caPem')
                  }}
                />
              </Field>
            </div>
          </section>
        ) : null}

        {isKubeconfig ? (
          <section className="space-y-3 rounded-lg border border-line p-3">
            <div>
              <h3 className="flex items-center gap-1.5 text-xs font-semibold text-ink">
                <KeyRound aria-hidden className="h-3.5 w-3.5 text-accent" />
                轮换 config.yaml 凭据（可选）
              </h3>
              <p className="mt-1 text-xs leading-5 text-muted">
                留空表示保留现有 kubeconfig 凭据。粘贴或上传新的 config.yaml，解析并选择 context；新凭据必须测试通过后才能保存，且
                API Server 必须与当前集群一致（{cluster.api_server || '—'}）。
              </p>
            </div>
            <Field
              label="新的 config.yaml 内容"
              htmlFor="kube-edit-kubeconfig"
              error={fieldErrors.kubeconfig}
            >
              <Textarea
                id="kube-edit-kubeconfig"
                className="min-h-36 font-mono text-xs leading-5"
                value={kubeconfigText}
                spellCheck={false}
                placeholder={'apiVersion: v1\nkind: Config\n...'}
                onChange={(event) => handleKubeconfigChange(event.target.value)}
              />
            </Field>
            <div className="space-y-1.5">
              <label htmlFor="kube-edit-kubeconfig-file" className="block text-xs font-medium text-ink">
                上传新的 config.yaml 文件
              </label>
              <div className="flex flex-wrap items-center gap-2">
                <input
                  id="kube-edit-kubeconfig-file"
                  type="file"
                  accept=".yaml,.yml,.conf,.kubeconfig,text/yaml,application/yaml"
                  className="block w-full max-w-md cursor-pointer text-xs text-muted file:mr-3 file:rounded-lg file:border-0 file:bg-surface-muted file:px-3 file:py-1.5 file:text-xs file:font-medium file:text-ink"
                  onChange={(event) => void handleFileChange(event)}
                />
                <Button
                  size="sm"
                  variant="secondary"
                  loading={previewMutation.isPending}
                  disabled={pending || !kubeconfigText.trim()}
                  onClick={parseNewKubeconfig}
                >
                  解析上下文
                </Button>
              </div>
              {fileName ? <p className="text-xs text-muted">已读取文件：{fileName}</p> : null}
            </div>
            {activePreview ? (
              <div className="space-y-2">
                {activePreview.contexts.length === 0 ? (
                  <p className="text-xs text-muted">新的 config.yaml 中没有可用 context。</p>
                ) : (
                  <p className="text-xs font-semibold text-ink">选择要使用的 context</p>
                )}
                {activePreview.contexts.map((context, index) => {
                  const radioId = `kube-edit-context-${index}`
                  return (
                    <div key={context.name} className="rounded-lg border border-line p-3">
                      <div className="flex items-start gap-2.5">
                        <input
                          id={radioId}
                          type="radio"
                          name="kube-edit-context"
                          aria-label={`选择上下文 ${context.name}`}
                          className="mt-1 h-4 w-4 shrink-0 cursor-pointer accent-accent"
                          checked={selectedContext === context.name}
                          onChange={() => {
                            setSelectedContext(context.name)
                            clearFieldError('kubeconfig')
                          }}
                        />
                        <label htmlFor={radioId} className="min-w-0 flex-1 cursor-pointer">
                          <span className="flex flex-wrap items-center gap-1.5">
                            <span className="font-mono text-xs font-semibold text-ink">
                              {context.name}
                            </span>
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
                    </div>
                  )
                })}
                {apiServerMismatch && selectedContextInfo ? (
                  <InlineAlert tone="danger" title="API Server 不一致">
                    新 config.yaml 的 context「{selectedContextInfo.name}」指向{' '}
                    {selectedContextInfo.api_server}，当前集群是 {cluster.api_server}。请新建集群连接，而不是修改现有连接。
                  </InlineAlert>
                ) : null}
              </div>
            ) : (
              <p className="text-xs text-muted">解析后这里会列出新的 config.yaml 中的 context。</p>
            )}
          </section>
        ) : null}

        {currentTest ? (
          <InlineAlert
            tone={currentTest.status === 'ok' ? 'success' : 'danger'}
            title={currentTest.status === 'ok' ? '新凭据测试通过' : '新凭据测试失败'}
          >
            {currentTest.detail ||
              (currentTest.status === 'ok'
                ? '新凭据可以连接该集群，可以保存。'
                : '新凭据无法连接该集群，请修正后重新测试。')}
          </InlineAlert>
        ) : null}

        {credentialRotation && !credentialVerified && !currentTest ? (
          <p className="text-xs text-muted">轮换凭据需先点击「测试新凭据」并通过，保存按钮才会启用。</p>
        ) : null}

        <StickyActions>
          <Button variant="ghost" onClick={onClose} disabled={pending}>
            取消
          </Button>
          {!isBuiltIn ? (
            <Button
              variant="secondary"
              loading={testMutation.isPending}
              disabled={testDisabled}
              title={
                !credentialRotation
                  ? '请先填写新 Token、CA 或新的 config.yaml'
                  : caNeedsToken
                    ? '更新 CA 时需同时填写新 Token'
                    : undefined
              }
              onClick={runCredentialTest}
            >
              测试新凭据
            </Button>
          ) : null}
          <Button
            variant="primary"
            loading={saveMutation.isPending}
            disabled={saveDisabled}
            title={!credentialVerified ? '轮换凭据需先测试通过' : undefined}
            onClick={submitSave}
          >
            保存
          </Button>
        </StickyActions>
      </div>
    </Modal>
  )
}
