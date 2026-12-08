import { useState } from 'react'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { KeyRound, Save } from 'lucide-react'
import { apiRequest, describeApiError } from '../../lib/api'
import { zodFieldErrors, type FieldErrors } from '../../lib/forms'
import { queryKeys } from '../../lib/query-keys'
import {
  credentialFormSchema,
  createdCredentialSchema,
  type Agent,
  type CreatedCredential,
} from '../../lib/schemas'
import { CREDENTIAL_SCOPE_OPTIONS } from '../../lib/labels'
import { Button } from '../ui/Button'
import { Checkbox, Field, Input } from '../ui/Field'
import { Modal } from '../ui/Dialog'
import { InlineAlert } from '../ui/Feedback'
import { SwitchField } from '../ui/Switch'
import { useToast } from '../ui/Toast'

const EXPIRY_PRESETS = [
  { value: '30', label: '30 天' },
  { value: '90', label: '90 天' },
  { value: '365', label: '1 年' },
  { value: '', label: '永不过期' },
]

interface FormState {
  name: string
  scopes: string[]
  allAgents: boolean
  agentIds: string[]
  expiresInDays: string
}

const EMPTY_FORM: FormState = {
  name: '',
  scopes: ['agents:read', 'chat:write', 'tasks:read', 'mcp:tools'],
  allAgents: true,
  agentIds: [],
  expiresInDays: '90',
}

interface CredentialDialogProps {
  open: boolean
  onOpenChange: (open: boolean) => void
  agents: Agent[]
  onCreated: (credential: CreatedCredential) => void
}

/** Mounted only while open, so the one-time creation form starts fresh. */
export function CredentialDialog(props: CredentialDialogProps) {
  if (!props.open) return null
  return <CredentialDialogForm {...props} />
}

function CredentialDialogForm({ open, onOpenChange, agents, onCreated }: CredentialDialogProps) {
  const queryClient = useQueryClient()
  const { notify } = useToast()
  const [form, setForm] = useState<FormState>(EMPTY_FORM)
  const [errors, setErrors] = useState<FieldErrors>({})
  const [serverError, setServerError] = useState('')

  const mutation = useMutation({
    mutationFn: (body: Record<string, unknown>) =>
      apiRequest('/api/credentials', {
        method: 'POST',
        body,
        schema: createdCredentialSchema,
      }),
    onSuccess: (created) => {
      void queryClient.invalidateQueries({ queryKey: queryKeys.credentials })
      onOpenChange(false)
      onCreated(created)
      notify({ title: '访问令牌已创建', description: '请立即复制并安全保存令牌。', variant: 'success' })
    },
    onError: (error) => {
      setServerError(describeApiError(error, '创建访问令牌失败'))
    },
  })

  function update<K extends keyof FormState>(key: K, value: FormState[K]) {
    setForm((current) => ({ ...current, [key]: value }))
    setErrors((current) => ({ ...current, [key]: '' }))
  }

  function toggleScope(scope: string, checked: boolean) {
    update(
      'scopes',
      checked ? [...form.scopes, scope] : form.scopes.filter((value) => value !== scope),
    )
  }

  function toggleAgent(agentId: string, checked: boolean) {
    update(
      'agentIds',
      checked ? [...form.agentIds, agentId] : form.agentIds.filter((value) => value !== agentId),
    )
  }

  function handleSubmit() {
    const agentIds = form.allAgents ? [] : form.agentIds
    const parsed = credentialFormSchema.safeParse({
      name: form.name,
      scopes: form.scopes,
      agentIds,
      expiresInDays: form.expiresInDays,
    })
    if (!parsed.success) {
      setErrors(zodFieldErrors(parsed.error))
      return
    }
    if (!form.allAgents && agentIds.length === 0) {
      setErrors({ agentIds: '请选择至少一个 Agent，或允许全部 Agent' })
      return
    }
    setErrors({})
    setServerError('')
    const values = parsed.data
    const body: Record<string, unknown> = {
      name: values.name.trim(),
      scopes: values.scopes,
      agent_ids: values.agentIds,
    }
    if (values.expiresInDays) body.expires_in_days = Number(values.expiresInDays)
    mutation.mutate(body)
  }

  return (
    <Modal
      open={open}
      onOpenChange={onOpenChange}
      title="创建访问令牌"
      description="令牌用于连接 MCP 客户端。创建后只会显示一次完整令牌，请立即保存。"
      size="lg"
      footer={
        <>
          <Button variant="ghost" onClick={() => onOpenChange(false)} disabled={mutation.isPending}>
            取消
          </Button>
          <Button variant="primary" onClick={handleSubmit} loading={mutation.isPending}>
            <Save aria-hidden className="h-4 w-4" />
            创建令牌
          </Button>
        </>
      }
    >
      <div className="space-y-5">
        {serverError ? <InlineAlert tone="danger">{serverError}</InlineAlert> : null}

        <Field label="名称" htmlFor="credential-name" required error={errors.name}>
          <Input
            id="credential-name"
            value={form.name}
            onChange={(event) => update('name', event.target.value)}
            placeholder="例如 Claude MCP"
            aria-invalid={Boolean(errors.name)}
          />
        </Field>

        <fieldset>
          <legend className="text-xs font-medium text-ink">
            权限范围 <span className="text-danger">*</span>
          </legend>
          <p className="mt-0.5 text-xs text-subtle">
            按最小权限原则选择。调用上游 MCP 工具时必须包含 <code className="font-mono">mcp:tools</code>。
          </p>
          <div className="mt-2 space-y-1 rounded-lg border border-line p-2">
            {CREDENTIAL_SCOPE_OPTIONS.map((scope) => (
              <Checkbox
                key={scope.value}
                label={<span className="font-mono text-xs">{scope.label}</span>}
                description={scope.description}
                checked={form.scopes.includes(scope.value)}
                onChange={(event) => toggleScope(scope.value, event.target.checked)}
              />
            ))}
          </div>
          {errors.scopes ? (
            <p role="alert" className="mt-1 text-xs text-danger">
              {errors.scopes}
            </p>
          ) : null}
        </fieldset>

        <SwitchField
          id="credential-all-agents"
          label="允许全部 Agent"
          description="关闭后可指定该令牌只能访问哪些 Agent。"
          checked={form.allAgents}
          onCheckedChange={(checked) => update('allAgents', checked)}
        />

        {!form.allAgents ? (
          <fieldset>
            <legend className="text-xs font-medium text-ink">Agent 允许列表</legend>
            {agents.length === 0 ? (
              <p className="mt-1 text-xs text-subtle">还没有 Agent，令牌将无法访问任何 Agent。</p>
            ) : (
              <div className="scroll-elegant mt-2 max-h-44 space-y-1 overflow-y-auto rounded-lg border border-line p-2">
                {agents.map((agent) => (
                  <Checkbox
                    key={agent.id}
                    label={agent.name || agent.id}
                    description={agent.url}
                    checked={form.agentIds.includes(agent.id)}
                    onChange={(event) => toggleAgent(agent.id, event.target.checked)}
                  />
                ))}
              </div>
            )}
            {errors.agentIds ? (
              <p role="alert" className="mt-1 text-xs text-danger">
                {errors.agentIds}
              </p>
            ) : null}
          </fieldset>
        ) : null}

        <fieldset>
          <legend className="text-xs font-medium text-ink">有效期</legend>
          <div className="mt-2 flex flex-wrap gap-1.5">
            {EXPIRY_PRESETS.map((preset) => (
              <button
                key={preset.label}
                type="button"
                onClick={() => update('expiresInDays', preset.value)}
                aria-pressed={form.expiresInDays === preset.value}
                className={
                  form.expiresInDays === preset.value
                    ? 'rounded-md border border-accent bg-accent-soft px-2.5 py-1 text-xs font-medium text-accent focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent'
                    : 'rounded-md border border-line bg-surface px-2.5 py-1 text-xs text-muted hover:border-line-strong hover:text-ink focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent'
                }
              >
                {preset.label}
              </button>
            ))}
          </div>
          <div className="mt-2 flex items-center gap-2">
            <Input
              id="credential-expiry"
              inputMode="numeric"
              value={form.expiresInDays}
              onChange={(event) => update('expiresInDays', event.target.value)}
              placeholder="留空表示永不过期"
              aria-label="有效天数"
              className="max-w-40"
              aria-invalid={Boolean(errors.expiresInDays)}
            />
            <span className="text-xs text-subtle">天后过期</span>
          </div>
          {errors.expiresInDays ? (
            <p role="alert" className="mt-1 text-xs text-danger">
              {errors.expiresInDays}
            </p>
          ) : null}
        </fieldset>

        <InlineAlert tone="warning" title="令牌仅显示一次">
          创建成功后，完整令牌只会出现一次。Hub 仅保存哈希，无法再次查看或找回。
        </InlineAlert>

        <p className="flex items-center gap-1 text-xs text-subtle">
          <KeyRound aria-hidden className="h-3.5 w-3.5" />
          令牌可通过 <code className="font-mono">DELETE /api/credentials/&#123;id&#125;</code>{' '}
          随时撤销。
        </p>
      </div>
    </Modal>
  )
}
