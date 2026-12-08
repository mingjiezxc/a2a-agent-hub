import { useState } from 'react'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { Save } from 'lucide-react'
import { apiRequest, describeApiError } from '../../lib/api'
import { zodFieldErrors, type FieldErrors } from '../../lib/forms'
import { queryKeys } from '../../lib/query-keys'
import {
  agentFormSchema,
  agentSchema,
  type Agent,
  type AgentFormValues,
} from '../../lib/schemas'
import { Button } from '../ui/Button'
import { Modal } from '../ui/Dialog'
import { Field, Input, Select, Textarea } from '../ui/Field'
import { InlineAlert } from '../ui/Feedback'
import { useToast } from '../ui/Toast'

const AUTH_OPTIONS = [
  { value: 'none', label: '无认证' },
  { value: 'bearer', label: 'Bearer Token' },
  { value: 'header', label: '自定义 Header' },
]

const EMPTY_FORM: AgentFormValues = {
  name: '',
  description: '',
  url: '',
  authType: 'none',
  headerName: '',
  token: '',
}

interface AgentDialogProps {
  open: boolean
  onOpenChange: (open: boolean) => void
  agent?: Agent | null
}

function initialForm(agent: Agent | null | undefined): AgentFormValues {
  if (!agent) return EMPTY_FORM
  return {
    name: agent.name,
    description: agent.description,
    url: agent.url,
    authType:
      agent.auth_type === 'bearer' || agent.auth_type === 'header' ? agent.auth_type : 'none',
    headerName: agent.auth_header_name,
    token: '',
  }
}

/**
 * The form is mounted only while the dialog is open, so state naturally resets
 * on every open (no set-state-in-effect synchronization).
 */
export function AgentDialog(props: AgentDialogProps) {
  if (!props.open) return null
  return <AgentDialogForm key={props.agent?.id ?? 'create'} {...props} />
}

function AgentDialogForm({ open, onOpenChange, agent }: AgentDialogProps) {
  const isEdit = Boolean(agent)
  const queryClient = useQueryClient()
  const { notify } = useToast()
  const [form, setForm] = useState<AgentFormValues>(() => initialForm(agent))
  const [errors, setErrors] = useState<FieldErrors>({})
  const [serverError, setServerError] = useState('')

  const mutation = useMutation({
    mutationFn: (body: Record<string, unknown>) =>
      apiRequest(isEdit ? `/api/agents/${encodeURIComponent(agent?.id ?? '')}` : '/api/agents', {
        method: isEdit ? 'PATCH' : 'POST',
        body,
        schema: agentSchema,
      }),
    onSuccess: (saved) => {
      void queryClient.invalidateQueries({ queryKey: queryKeys.agents })
      void queryClient.invalidateQueries({ queryKey: queryKeys.agent(saved.id) })
      notify({
        title: isEdit ? 'Agent 已更新' : 'Agent 已添加',
        description:
          saved.status === 'error'
            ? `卡片解析失败：${saved.status_detail || '请检查 URL 与认证配置'}`
            : saved.status === 'online'
              ? 'Agent Card 已成功解析。'
              : undefined,
        variant: saved.status === 'error' ? 'error' : 'success',
      })
      onOpenChange(false)
    },
    onError: (error) => {
      setServerError(describeApiError(error, '保存 Agent 失败'))
    },
  })

  function update<K extends keyof AgentFormValues>(key: K, value: AgentFormValues[K]) {
    setForm((current) => ({ ...current, [key]: value }))
    setErrors((current) => ({ ...current, [key]: '' }))
  }

  function handleSubmit() {
    const parsed = agentFormSchema.safeParse(form)
    if (!parsed.success) {
      setErrors(zodFieldErrors(parsed.error))
      return
    }
    const values = parsed.data
    if (!isEdit && values.authType !== 'none' && !values.token.trim()) {
      setErrors({ token: '首次添加使用认证的 Agent 时必须填写 Token' })
      return
    }
    if (values.authType === 'header' && !values.headerName.trim()) {
      setErrors({ headerName: '请填写 Header 名称' })
      return
    }

    setErrors({})
    setServerError('')
    const auth: Record<string, string> = { type: values.authType }
    if (values.authType === 'header') auth.header_name = values.headerName.trim()
    if (values.token.trim()) auth.token = values.token.trim()

    const body: Record<string, unknown> = {
      url: values.url.trim(),
      auth,
    }
    const name = values.name.trim()
    if (name) body.name = name
    if (values.description.trim()) body.description = values.description.trim()
    else if (isEdit) body.description = ''

    mutation.mutate(body)
  }

  return (
    <Modal
      open={open}
      onOpenChange={onOpenChange}
      title={isEdit ? '编辑 Agent' : '添加 Agent'}
      description={
        isEdit
          ? '修改后 Hub 会重新解析 Agent Card；Token 留空表示保留现有凭据。'
          : 'Hub 会立即解析 Agent Card（最长 15 秒）。即使解析失败也会先保存，可稍后刷新。'
      }
      size="lg"
      footer={
        <>
          <Button variant="ghost" onClick={() => onOpenChange(false)} disabled={mutation.isPending}>
            取消
          </Button>
          <Button variant="primary" onClick={handleSubmit} loading={mutation.isPending}>
            <Save aria-hidden className="h-4 w-4" />
            {isEdit ? '保存修改' : '添加 Agent'}
          </Button>
        </>
      }
    >
      <div className="space-y-4">
        {serverError ? <InlineAlert tone="danger">{serverError}</InlineAlert> : null}

        <Field
          label="Agent URL"
          htmlFor="agent-url"
          required
          error={errors.url}
          hint="填写 A2A Agent 的基础 URL；Hub 会请求 .well-known/agent-card.json。"
        >
          <Input
            id="agent-url"
            value={form.url}
            onChange={(event) => update('url', event.target.value)}
            placeholder="https://agent.example.com"
            autoComplete="url"
            aria-invalid={Boolean(errors.url)}
            aria-describedby={errors.url ? 'agent-url-error' : undefined}
          />
        </Field>

        <div className="grid gap-4 sm:grid-cols-2">
          <Field
            label="名称"
            htmlFor="agent-name"
            error={errors.name}
            hint="留空使用 Agent Card 中的名称。"
          >
            <Input
              id="agent-name"
              value={form.name}
              onChange={(event) => update('name', event.target.value)}
              placeholder="Research Agent"
              aria-invalid={Boolean(errors.name)}
            />
          </Field>
          <Field label="认证方式" htmlFor="agent-auth-type" error={errors.authType}>
            <Select
              id="agent-auth-type"
              value={form.authType}
              onChange={(event) =>
                update('authType', event.target.value as AgentFormValues['authType'])
              }
              options={AUTH_OPTIONS}
            />
          </Field>
        </div>

        <Field label="描述" htmlFor="agent-description" error={errors.description}>
          <Textarea
            id="agent-description"
            value={form.description}
            onChange={(event) => update('description', event.target.value)}
            placeholder="简述这个 Agent 的用途与擅长的任务"
            rows={2}
            aria-invalid={Boolean(errors.description)}
          />
        </Field>

        {form.authType !== 'none' ? (
          <div className="grid gap-4 rounded-lg border border-line bg-surface-muted/40 p-3 sm:grid-cols-2">
            {form.authType === 'header' ? (
              <Field
                label="Header 名称"
                htmlFor="agent-header-name"
                required
                error={errors.headerName}
                hint="例如 X-API-Key。"
              >
                <Input
                  id="agent-header-name"
                  value={form.headerName}
                  onChange={(event) => update('headerName', event.target.value)}
                  placeholder="X-API-Key"
                  aria-invalid={Boolean(errors.headerName)}
                />
              </Field>
            ) : null}
            <Field
              label={form.authType === 'bearer' ? 'Bearer Token' : 'Header 值'}
              htmlFor="agent-token"
              required={!isEdit}
              error={errors.token}
              hint={
                isEdit && agent?.has_auth
                  ? '已配置凭据；留空表示保留现有 Token。'
                  : '凭据加密存储，不会在界面回显。'
              }
            >
              <Input
                id="agent-token"
                type="password"
                value={form.token}
                onChange={(event) => update('token', event.target.value)}
                placeholder={isEdit && agent?.has_auth ? '••••••（留空保留）' : '粘贴访问凭据'}
                autoComplete="new-password"
                aria-invalid={Boolean(errors.token)}
              />
            </Field>
          </div>
        ) : null}
      </div>
    </Modal>
  )
}
