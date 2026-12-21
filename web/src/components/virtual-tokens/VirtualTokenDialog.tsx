import { useRef, useState } from 'react'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { Pencil, Plus, Save } from 'lucide-react'
import { apiRequest, describeApiError } from '../../lib/api'
import { zodFieldErrors, type FieldErrors } from '../../lib/forms'
import { queryKeys } from '../../lib/query-keys'
import {
  createdVirtualTokenSchema,
  virtualTokenFormSchema,
  virtualTokenSchema,
  type Agent,
  type CreatedVirtualToken,
  type VirtualToken,
} from '../../lib/schemas'
import { Button } from '../ui/Button'
import { Checkbox, Field, Input } from '../ui/Field'
import { Modal } from '../ui/Dialog'
import { InlineAlert } from '../ui/Feedback'
import { useToast } from '../ui/Toast'

interface FormState {
  name: string
  agentIds: string[]
}

interface VirtualTokenDialogProps {
  open: boolean
  onOpenChange: (open: boolean) => void
  token: VirtualToken | null
  agents: Agent[]
  onCreated: (token: CreatedVirtualToken) => void
}

/** Mounted only while open, so create and edit forms start from the current token. */
export function VirtualTokenDialog(props: VirtualTokenDialogProps) {
  if (!props.open) return null
  return <VirtualTokenDialogForm {...props} />
}

type MutationResult =
  | { kind: 'created' }
  | { kind: 'updated'; token: VirtualToken }

function VirtualTokenDialogForm({
  open,
  onOpenChange,
  token,
  agents,
  onCreated,
}: VirtualTokenDialogProps) {
  const queryClient = useQueryClient()
  const { notify } = useToast()
  const editing = token !== null
  const [form, setForm] = useState<FormState>(() => ({
    name: token?.name ?? '',
    agentIds: token?.agent_ids ?? [],
  }))
  const [errors, setErrors] = useState<FieldErrors>({})
  const [serverError, setServerError] = useState('')
  // The create result carries the one-time secret. Keep it out of the
  // mutation cache; the reveal state is the only copy that survives the call.
  const createdRef = useRef<CreatedVirtualToken | null>(null)

  const mutation = useMutation<MutationResult, Error, Record<string, unknown>>({
    mutationFn: async (body) => {
      if (token) {
        const updated = await apiRequest<VirtualToken>(
          `/api/virtual-tokens/${encodeURIComponent(token.id)}`,
          { method: 'PATCH', body, schema: virtualTokenSchema },
        )
        return { kind: 'updated', token: updated }
      }
      const created = await apiRequest<CreatedVirtualToken>('/api/virtual-tokens', {
        method: 'POST',
        body,
        schema: createdVirtualTokenSchema,
      })
      createdRef.current = created
      return { kind: 'created' }
    },
    onSuccess: (result) => {
      const created = createdRef.current
      createdRef.current = null
      void queryClient.invalidateQueries({ queryKey: queryKeys.virtualTokens })
      onOpenChange(false)
      if (result.kind === 'created') {
        if (created) onCreated(created)
        notify({
          title: '虚拟令牌已创建',
          description: '请立即复制并安全保存令牌。',
          variant: 'success',
        })
      } else {
        notify({ title: '虚拟令牌已更新', variant: 'success' })
      }
    },
    onError: (error) => {
      setServerError(describeApiError(error, '保存虚拟令牌失败'))
    },
  })

  function update<K extends keyof FormState>(key: K, value: FormState[K]) {
    setForm((current) => ({ ...current, [key]: value }))
    setErrors((current) => ({ ...current, [key]: '' }))
  }

  function toggleAgent(agentId: string, checked: boolean) {
    update(
      'agentIds',
      checked ? [...form.agentIds, agentId] : form.agentIds.filter((value) => value !== agentId),
    )
  }

  function handleSubmit() {
    const parsed = virtualTokenFormSchema.safeParse({
      name: form.name,
      agentIds: form.agentIds,
    })
    if (!parsed.success) {
      setErrors(zodFieldErrors(parsed.error))
      return
    }
    setErrors({})
    setServerError('')
    mutation.mutate({
      name: parsed.data.name,
      agent_ids: parsed.data.agentIds,
    })
  }

  const unopenedAgents = agents.filter(
    (agent) => form.agentIds.includes(agent.id) && !agent.a2a_cli_enabled,
  )

  return (
    <Modal
      open={open}
      onOpenChange={onOpenChange}
      title={editing ? '编辑虚拟令牌' : '创建虚拟令牌'}
      description={
        editing
          ? '修改名称或授权 Agent。已签发的令牌密钥保持不变。'
          : '创建后完整令牌只显示一次。虚拟令牌不属于任何管理员个人，供 Ops / Webhook 调用 A2A 接口。'
      }
      size="lg"
      preventClose={mutation.isPending}
      footer={
        <>
          <Button variant="ghost" onClick={() => onOpenChange(false)} disabled={mutation.isPending}>
            取消
          </Button>
          <Button variant="primary" onClick={handleSubmit} loading={mutation.isPending}>
            {editing ? (
              <Save aria-hidden className="h-4 w-4" />
            ) : (
              <Plus aria-hidden className="h-4 w-4" />
            )}
            {editing ? '保存修改' : '创建虚拟令牌'}
          </Button>
        </>
      }
    >
      <div className="space-y-5">
        {serverError ? <InlineAlert tone="danger">{serverError}</InlineAlert> : null}

        <Field label="名称" htmlFor="virtual-token-name" required error={errors.name}>
          <Input
            id="virtual-token-name"
            value={form.name}
            maxLength={100}
            onChange={(event) => update('name', event.target.value)}
            placeholder="例如 Ops Webhook"
            aria-invalid={Boolean(errors.name)}
            aria-describedby={errors.name ? 'virtual-token-name-error' : undefined}
            autoFocus
          />
        </Field>

        <fieldset aria-describedby={errors.agentIds ? 'virtual-token-agent-error' : undefined}>
          <legend className="text-xs font-medium text-ink">
            授权 Agent <span className="text-danger">*</span>
          </legend>
          <p className="mt-0.5 text-xs leading-5 text-subtle">
            虚拟令牌只能调用这里勾选的 Agent。实际调用还要求 Agent 已开启 A2A CLI。
          </p>
          {agents.length === 0 ? (
            <p className="mt-2 rounded-lg border border-line px-3 py-2 text-xs text-subtle">
              还没有 Agent，请先创建 Agent 并开启 A2A CLI。
            </p>
          ) : (
            <div className="scroll-elegant mt-2 max-h-60 space-y-1 overflow-y-auto rounded-lg border border-line p-2">
              {agents.map((agent) => (
                <Checkbox
                  key={agent.id}
                  label={agent.name || agent.id}
                  description={
                    <span>
                      <code className="font-mono">{agent.id}</code> ·{' '}
                      {agent.a2a_cli_enabled
                        ? 'A2A CLI 已开启'
                        : 'A2A CLI 未开启，保存后需先开启才能调用'}
                    </span>
                  }
                  checked={form.agentIds.includes(agent.id)}
                  onChange={(event) => toggleAgent(agent.id, event.target.checked)}
                />
              ))}
            </div>
          )}
          {errors.agentIds ? (
            <p id="virtual-token-agent-error" role="alert" className="mt-1 text-xs text-danger">
              {errors.agentIds}
            </p>
          ) : null}
        </fieldset>

        {unopenedAgents.length > 0 ? (
          <InlineAlert tone="warning" title="部分 Agent 尚未开启 A2A CLI">
            已授权但暂时不可调用：
            {unopenedAgents.map((agent) => agent.name || agent.id).join('、')}。请到对应 Agent
            的 A2A CLI 面板开启后再使用。
          </InlineAlert>
        ) : null}

        <p className="flex items-start gap-1.5 text-xs leading-5 text-subtle">
          <Pencil aria-hidden className="mt-0.5 h-3.5 w-3.5 shrink-0" />
          令牌只能访问 A2A 入站接口，不具备 MCP 工具或控制台管理权限。
        </p>
      </div>
    </Modal>
  )
}
