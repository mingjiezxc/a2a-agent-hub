import { useState } from 'react'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { apiRequest, describeApiError } from '../../lib/api'
import { invalidateKagentData, syncSummary } from '../../lib/kagent'
import { zodFieldErrors, type FieldErrors } from '../../lib/forms'
import {
  kagentSourceFormSchema,
  kagentSourceResponseSchema,
  type AgentSource,
  type KagentConfig,
  type KagentSourceForm,
} from '../../lib/schemas'
import { Button } from '../ui/Button'
import { Field, Input, Select } from '../ui/Field'
import { Modal } from '../ui/Dialog'
import { InlineAlert } from '../ui/Feedback'
import { SwitchField } from '../ui/Switch'
import { useToast } from '../ui/Toast'

interface KagentSourceDialogProps {
  open: boolean
  source?: AgentSource
  config?: KagentConfig
  onOpenChange: (open: boolean) => void
}

/**
 * Source editor. Keyed by the parent so switching between "new" and an existing
 * source re-initializes the form instead of carrying stale state over.
 */
export function KagentSourceDialog({ open, source, config, onOpenChange }: KagentSourceDialogProps) {
  if (!open) return null
  return (
    <KagentSourceForm
      key={source?.id ?? 'new'}
      source={source}
      config={config}
      onOpenChange={onOpenChange}
    />
  )
}

function KagentSourceForm({
  source,
  config,
  onOpenChange,
}: {
  source?: AgentSource
  config?: KagentConfig
  onOpenChange: (open: boolean) => void
}) {
  const editing = Boolean(source)
  const queryClient = useQueryClient()
  const { notify } = useToast()

  const [name, setName] = useState(source?.name ?? 'kagent 集群')
  const [namespace, setNamespace] = useState(
    source?.namespace ?? config?.default_namespace ?? 'kagent',
  )
  const [controllerURL, setControllerURL] = useState(
    source?.controller_url ?? config?.default_controller_url ?? '',
  )
  const [interval, setIntervalValue] = useState(String(source?.sync_interval ?? 300))
  const [defaultAccessMode, setDefaultAccessMode] = useState<'open' | 'restricted'>(
    source?.default_access_mode ?? 'restricted',
  )
  const [enabled, setEnabled] = useState(source?.enabled ?? true)
  const [sync, setSync] = useState(!editing)
  const [error, setError] = useState('')
  const [errors, setErrors] = useState<FieldErrors>({})

  const saveMutation = useMutation({
    mutationFn: (form: KagentSourceForm) => {
      const body = {
        ...form,
        enabled,
        sync,
      }
      return apiRequest(
        editing && source
          ? `/api/kagent/sources/${encodeURIComponent(source.id)}`
          : '/api/kagent/sources',
        { method: editing ? 'PATCH' : 'POST', body, schema: kagentSourceResponseSchema },
      )
    },
    onSuccess: (data) => {
      invalidateKagentData(queryClient, data.source.id)
      const failed = data.source.status === 'error' || (data.sync?.errors.length ?? 0) > 0
      const warned = (data.sync?.warnings.length ?? 0) > 0
      notify({
        title: editing ? 'Kagent 关联已保存' : 'Kagent 关联已创建',
        description: failed ? data.source.status_detail || syncSummary(data.sync) : syncSummary(data.sync),
        variant: failed ? 'error' : warned ? 'default' : 'success',
      })
      onOpenChange(false)
    },
    onError: (err) => {
      setError(describeApiError(err))
    },
  })

  const configuredController = (config?.default_controller_url ?? '').trim().replace(/\/+$/, '')
  const previewBase = controllerURL.trim().replace(/\/+$/, '') || configuredController
  const previewURL = previewBase
    ? `${previewBase}/agents/${namespace || 'kagent'}/<agent>`
    : 'http://kagent-controller.kagent.svc.cluster.local:8083/agents/kagent/<agent>'

  return (
    <Modal
      open
      onOpenChange={onOpenChange}
      title={editing ? '编辑 Kagent 关联' : '添加 Kagent 关联'}
      description="保存后按 kagent 的 Agent 目录自动注册/接管 Agent；同步只读取 kube API，不写入 kagent。"
      size="lg"
      footer={
        <>
          <Button variant="ghost" onClick={() => onOpenChange(false)}>
            取消
          </Button>
          <Button
            variant="primary"
            loading={saveMutation.isPending}
            onClick={() => {
              setError('')
              const parsed = kagentSourceFormSchema.safeParse({
                name,
                namespace,
                controller_url: controllerURL,
                sync_interval: interval,
                default_access_mode: defaultAccessMode,
              })
              if (!parsed.success) {
                setErrors(zodFieldErrors(parsed.error))
                return
              }
              setErrors({})
              saveMutation.mutate(parsed.data)
            }}
          >
            {editing ? '保存' : '创建并同步'}
          </Button>
        </>
      }
    >
      <div className="space-y-4">
        {config && !config.in_cluster ? (
          <InlineAlert tone="warning" title="当前实例不在 Kubernetes 集群内">
            该功能需要集群内 ServiceAccount 才能发现 kagent；请部署在集群内再配置。
          </InlineAlert>
        ) : null}
        {error ? (
          <InlineAlert tone="danger" title="保存失败">
            {error}
          </InlineAlert>
        ) : null}
        <Field label="关联名称" htmlFor="kagent-name" required hint="控制台展示用，不能与已有名称重复。" error={errors.name}>
          <Input
            id="kagent-name"
            value={name}
            onChange={(event) => setName(event.target.value)}
            placeholder="kagent 集群"
          />
        </Field>
        <div className="grid gap-4 sm:grid-cols-2">
          <Field label="命名空间" htmlFor="kagent-namespace" required hint="kagent 资源所在 namespace。" error={errors.namespace}>
            <Input
              id="kagent-namespace"
              value={namespace}
              onChange={(event) => setNamespace(event.target.value)}
              placeholder="kagent"
            />
          </Field>
          <Field
            label="同步间隔（秒）"
            htmlFor="kagent-interval"
            hint="60–86400；后台按此间隔自动同步。"
            error={errors.sync_interval}
          >
            <Input
              id="kagent-interval"
              type="number"
              min={60}
              max={86400}
              value={interval}
              onChange={(event) => setIntervalValue(event.target.value)}
            />
          </Field>
        </div>
        <Field
          label="Controller 地址"
          htmlFor="kagent-controller"
          required
          hint={`Agent 的 A2A 地址按此拼接：${previewURL}`}
          error={errors.controller_url}
        >
          <Input
            id="kagent-controller"
            value={controllerURL}
            onChange={(event) => setControllerURL(event.target.value)}
            placeholder={config?.default_controller_url || 'http://kagent-controller.kagent.svc.cluster.local:8083'}
            className="font-mono"
          />
        </Field>
        <SwitchField
          id="kagent-enabled"
          label="启用后台同步"
          description="关闭后仍可手动同步。"
          checked={enabled}
          onCheckedChange={setEnabled}
        />
        <Field
          label="新 Agent 默认权限"
          htmlFor="kagent-access"
          hint="只影响之后由该关联新建的 Agent；已存在的 Agent 保留原有访问控制。"
        >
          <Select
            id="kagent-access"
            value={defaultAccessMode}
            onChange={(event) => setDefaultAccessMode(event.target.value as 'open' | 'restricted')}
            options={[
              { value: 'restricted', label: '受限（仅授权用户/组）' },
              { value: 'open', label: '开放（所有用户）' },
            ]}
          />
        </Field>
        <SwitchField
          id="kagent-sync-now"
          label="保存后立即同步"
          description="首次创建建议开启，可立即看到发现结果。"
          checked={sync}
          onCheckedChange={setSync}
        />
      </div>
    </Modal>
  )
}
