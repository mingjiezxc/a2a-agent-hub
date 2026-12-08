import { useState } from 'react'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { Save } from 'lucide-react'
import { apiRequest, describeApiError } from '../../lib/api'
import { zodFieldErrors, type FieldErrors } from '../../lib/forms'
import { queryKeys } from '../../lib/query-keys'
import {
  larkAppFormSchema,
  larkAppSchema,
  type Agent,
  type LarkApp,
  type LarkAppFormValues,
} from '../../lib/schemas'
import { Button } from '../ui/Button'
import { Modal } from '../ui/Dialog'
import { Field, Input, Select } from '../ui/Field'
import { InlineAlert } from '../ui/Feedback'
import { SwitchField } from '../ui/Switch'
import { useToast } from '../ui/Toast'

const MODE_OPTIONS = [
  { value: 'ws', label: '长连接（WS，推荐）' },
  { value: 'webhook', label: 'Webhook 回调' },
]

const EMPTY_FORM: LarkAppFormValues = {
  name: '',
  appId: '',
  appSecret: '',
  mode: 'ws',
  verificationToken: '',
  encryptKey: '',
  useForLogin: false,
  defaultAgentId: '',
}

interface LarkAppDialogProps {
  open: boolean
  onOpenChange: (open: boolean) => void
  app?: LarkApp | null
  agents: Agent[]
}

function initialForm(app: LarkApp | null | undefined): LarkAppFormValues {
  if (!app) return EMPTY_FORM
  return {
    name: app.name,
    appId: app.app_id,
    appSecret: '',
    mode: app.mode === 'webhook' ? 'webhook' : 'ws',
    verificationToken: '',
    encryptKey: '',
    useForLogin: app.use_for_login,
    defaultAgentId: app.default_agent_id,
  }
}

/** Mounted only while open so form state starts from the app being edited. */
export function LarkAppDialog(props: LarkAppDialogProps) {
  if (!props.open) return null
  return <LarkAppDialogForm key={props.app?.id ?? 'create'} {...props} />
}

function LarkAppDialogForm({ open, onOpenChange, app, agents }: LarkAppDialogProps) {
  const isEdit = Boolean(app)
  const queryClient = useQueryClient()
  const { notify } = useToast()
  const [form, setForm] = useState<LarkAppFormValues>(() => initialForm(app))
  const [errors, setErrors] = useState<FieldErrors>({})
  const [serverError, setServerError] = useState('')

  const mutation = useMutation({
    mutationFn: (body: Record<string, unknown>) =>
      apiRequest(
        isEdit ? `/api/lark/apps/${encodeURIComponent(app?.id ?? '')}` : '/api/lark/apps',
        {
          method: isEdit ? 'PATCH' : 'POST',
          body,
          schema: larkAppSchema,
        },
      ),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: queryKeys.larkApps })
      notify({ title: isEdit ? '飞书应用已更新' : '飞书应用已创建', variant: 'success' })
      onOpenChange(false)
    },
    onError: (error) => {
      setServerError(describeApiError(error, '保存飞书应用失败'))
    },
  })

  function update<K extends keyof LarkAppFormValues>(key: K, value: LarkAppFormValues[K]) {
    setForm((current) => ({ ...current, [key]: value }))
    setErrors((current) => ({ ...current, [key]: '' }))
  }

  function handleSubmit() {
    const parsed = larkAppFormSchema.safeParse(form)
    if (!parsed.success) {
      setErrors(zodFieldErrors(parsed.error))
      return
    }
    const values = parsed.data
    if (!isEdit && !values.appSecret.trim()) {
      setErrors({ appSecret: '首次添加需要填写 App Secret' })
      return
    }
    if (values.mode === 'webhook' && isEdit && !values.verificationToken.trim()) {
      // Existing token is kept when omitted; nothing to validate here.
    }

    setErrors({})
    setServerError('')
    const body: Record<string, unknown> = {
      name: values.name.trim(),
      app_id: values.appId.trim(),
      mode: values.mode,
      use_for_login: values.useForLogin,
    }
    if (values.defaultAgentId) body.default_agent_id = values.defaultAgentId
    else if (isEdit) body.default_agent_id = ''
    if (values.appSecret.trim()) body.app_secret = values.appSecret.trim()
    if (values.mode === 'webhook') {
      if (values.verificationToken.trim()) body.verification_token = values.verificationToken.trim()
      if (values.encryptKey.trim()) body.encrypt_key = values.encryptKey.trim()
    }
    mutation.mutate(body)
  }

  const agentOptions = agents.map((agent) => ({ value: agent.id, label: agent.name }))

  return (
    <Modal
      open={open}
      onOpenChange={onOpenChange}
      title={isEdit ? '编辑飞书应用' : '添加飞书应用'}
      description="App Secret 等凭据会加密保存；编辑时留空表示保留现有值。"
      size="lg"
      footer={
        <>
          <Button variant="ghost" onClick={() => onOpenChange(false)} disabled={mutation.isPending}>
            取消
          </Button>
          <Button variant="primary" onClick={handleSubmit} loading={mutation.isPending}>
            <Save aria-hidden className="h-4 w-4" />
            {isEdit ? '保存修改' : '添加应用'}
          </Button>
        </>
      }
    >
      <div className="space-y-4">
        {serverError ? <InlineAlert tone="danger">{serverError}</InlineAlert> : null}

        <div className="grid gap-4 sm:grid-cols-2">
          <Field label="应用名称" htmlFor="lark-name" required error={errors.name}>
            <Input
              id="lark-name"
              value={form.name}
              onChange={(event) => update('name', event.target.value)}
              placeholder="A2A Bot"
              aria-invalid={Boolean(errors.name)}
            />
          </Field>
          <Field label="App ID" htmlFor="lark-app-id" required error={errors.appId}>
            <Input
              id="lark-app-id"
              value={form.appId}
              onChange={(event) => update('appId', event.target.value)}
              placeholder="cli_..."
              aria-invalid={Boolean(errors.appId)}
            />
          </Field>
        </div>

        <Field
          label="App Secret"
          htmlFor="lark-app-secret"
          required={!isEdit}
          error={errors.appSecret}
          hint={isEdit ? '留空保留现有 Secret。' : '在飞书开放平台 → 凭证与基础信息中获取。'}
        >
          <Input
            id="lark-app-secret"
            type="password"
            value={form.appSecret}
            onChange={(event) => update('appSecret', event.target.value)}
            placeholder={isEdit ? '••••••（留空保留）' : '粘贴 App Secret'}
            autoComplete="new-password"
            aria-invalid={Boolean(errors.appSecret)}
          />
        </Field>

        <div className="grid gap-4 sm:grid-cols-2">
          <Field label="事件接收模式" htmlFor="lark-mode" error={errors.mode}>
            <Select
              id="lark-mode"
              value={form.mode}
              onChange={(event) => update('mode', event.target.value as 'ws' | 'webhook')}
              options={MODE_OPTIONS}
            />
          </Field>
          <Field label="默认 Agent" htmlFor="lark-default-agent" error={errors.defaultAgentId}>
            <Select
              id="lark-default-agent"
              value={form.defaultAgentId}
              onChange={(event) => update('defaultAgentId', event.target.value)}
              options={agentOptions}
              placeholder="不绑定"
            />
          </Field>
        </div>

        {form.mode === 'webhook' ? (
          <div className="grid gap-4 rounded-lg border border-line bg-surface-muted/40 p-3 sm:grid-cols-2">
            <Field
              label="Verification Token"
              htmlFor="lark-verification"
              error={errors.verificationToken}
              hint={isEdit ? '留空保留现有值。' : 'Webhook 模式建议填写。'}
            >
              <Input
                id="lark-verification"
                type="password"
                value={form.verificationToken}
                onChange={(event) => update('verificationToken', event.target.value)}
                autoComplete="new-password"
              />
            </Field>
            <Field
              label="Encrypt Key"
              htmlFor="lark-encrypt-key"
              error={errors.encryptKey}
              hint="如开启事件加密，请填写 Encrypt Key。"
            >
              <Input
                id="lark-encrypt-key"
                type="password"
                value={form.encryptKey}
                onChange={(event) => update('encryptKey', event.target.value)}
                autoComplete="new-password"
              />
            </Field>
          </div>
        ) : null}

        <SwitchField
          id="lark-use-for-login"
          label="用于飞书登录"
          description="该应用将作为控制台登录入口。每个部署只能有一个登录应用。"
          checked={form.useForLogin}
          onCheckedChange={(checked) => update('useForLogin', checked)}
        />

        <InlineAlert tone="info">
          保存后，请在应用卡片中展开「配置清单」完成权限、重定向 URL、事件订阅与发布，然后测试并启用。
        </InlineAlert>
      </div>
    </Modal>
  )
}
