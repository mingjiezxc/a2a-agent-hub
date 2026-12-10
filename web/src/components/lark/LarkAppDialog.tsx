import { useMemo, useState } from 'react'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { Save, Search, X } from 'lucide-react'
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

const BRAND_OPTIONS = [
  { value: 'feishu', label: '飞书（Feishu）' },
  { value: 'lark', label: 'Lark（国际版）' },
]

const EMPTY_FORM: LarkAppFormValues = {
  name: '',
  appId: '',
  appSecret: '',
  mode: 'ws',
  brand: 'feishu',
  verificationToken: '',
  encryptKey: '',
  useForLogin: false,
  agentIds: [],
  defaultAgentId: '',
}

interface LarkAppDialogProps {
  open: boolean
  onOpenChange: (open: boolean) => void
  app?: LarkApp | null
  agents: Agent[]
}

function boundAgentIds(app: LarkApp): string[] {
  if (app.agent_ids.length) return [...app.agent_ids]
  // Older responses only carry the single default agent.
  return app.default_agent_id ? [app.default_agent_id] : []
}

function initialForm(app: LarkApp | null | undefined): LarkAppFormValues {
  if (!app) return EMPTY_FORM
  const agentIds = boundAgentIds(app)
  return {
    name: app.name,
    appId: app.app_id,
    appSecret: '',
    mode: app.mode === 'webhook' ? 'webhook' : 'ws',
    brand: app.brand === 'lark' ? 'lark' : 'feishu',
    verificationToken: '',
    encryptKey: '',
    useForLogin: app.use_for_login,
    agentIds,
    defaultAgentId: agentIds.includes(app.default_agent_id)
      ? app.default_agent_id
      : (agentIds[0] ?? ''),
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
  const [agentSearch, setAgentSearch] = useState('')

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

  function toggleAgent(id: string) {
    setForm((current) => {
      const selected = current.agentIds.includes(id)
      const agentIds = selected
        ? current.agentIds.filter((value) => value !== id)
        : [...current.agentIds, id]
      const defaultAgentId = agentIds.includes(current.defaultAgentId)
        ? current.defaultAgentId
        : (agentIds[0] ?? '')
      return { ...current, agentIds, defaultAgentId }
    })
    setErrors((current) => ({ ...current, agentIds: '' }))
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
    if (isEdit && app && values.appId.trim() !== app.app_id && !values.appSecret.trim()) {
      setErrors({ appSecret: '修改 App ID 时需同时填写新的 App Secret' })
      return
    }

    setErrors({})
    setServerError('')
    // Editing always echoes app_id; the server accepts it and only requires a
    // new secret when the value actually changes.
    const body: Record<string, unknown> = {
      name: values.name.trim(),
      app_id: values.appId.trim(),
      mode: values.mode,
      brand: values.brand,
      use_for_login: values.useForLogin,
      agent_ids: values.agentIds,
    }
    if (values.defaultAgentId) body.default_agent_id = values.defaultAgentId
    if (values.appSecret.trim()) body.app_secret = values.appSecret.trim()
    if (values.mode === 'webhook') {
      if (values.verificationToken.trim()) body.verification_token = values.verificationToken.trim()
      if (values.encryptKey.trim()) body.encrypt_key = values.encryptKey.trim()
    }
    mutation.mutate(body)
  }

  const selectedChips = useMemo(
    () =>
      form.agentIds.map((id) => {
        const known = agents.find((agent) => agent.id === id)
        const brief = app?.agents.find((agent) => agent.id === id)
        return { id, name: known?.name || brief?.name || id }
      }),
    [form.agentIds, agents, app],
  )

  const candidates = useMemo(() => {
    const keyword = agentSearch.trim().toLowerCase()
    return agents.filter((agent) => {
      if (form.agentIds.includes(agent.id)) return false
      if (!keyword) return true
      return agent.name.toLowerCase().includes(keyword) || agent.id.toLowerCase().includes(keyword)
    })
  }, [agents, agentSearch, form.agentIds])

  const defaultAgentOptions = selectedChips.map((chip) => ({
    value: chip.id,
    label: chip.name,
  }))

  return (
    <Modal
      open={open}
      onOpenChange={onOpenChange}
      title={isEdit ? '编辑飞书应用' : '添加飞书应用'}
      description="App Secret 等凭据会加密保存；编辑时留空表示保留现有值。机器人只响应已绑定的 Agent。"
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
          hint={
            isEdit
              ? '留空保留现有 Secret；如果修改了 App ID，必须同时填写新的 App Secret。'
              : '在飞书开放平台 → 凭证与基础信息中获取。'
          }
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
          <Field label="品牌" htmlFor="lark-brand" error={errors.brand}>
            <Select
              id="lark-brand"
              value={form.brand}
              onChange={(event) => update('brand', event.target.value as 'feishu' | 'lark')}
              options={BRAND_OPTIONS}
            />
          </Field>
        </div>

        <div className="space-y-3 rounded-lg border border-line bg-surface-muted/40 p-3">
          <Field
            label="绑定 Agent"
            htmlFor="lark-agent-search"
            error={errors.agentIds}
            hint="机器人只响应已绑定的 Agent；一个应用可以绑定多个 Agent，在飞书中用 /agents 列出、/agent 切换。"
          >
            <div className="space-y-2">
              {selectedChips.length ? (
                <ul aria-label="已绑定 Agent" className="flex flex-wrap gap-1.5">
                  {selectedChips.map((chip) => (
                    <li key={chip.id}>
                      <span className="inline-flex items-center gap-1 rounded-full border border-line bg-surface px-2 py-0.5 text-xs text-ink">
                        <span>{chip.name}</span>
                        {chip.id === form.defaultAgentId ? (
                          <span className="text-accent">默认</span>
                        ) : null}
                        <button
                          type="button"
                          aria-label={`移除 ${chip.name}`}
                          onClick={() => toggleAgent(chip.id)}
                          className="inline-flex h-4 w-4 items-center justify-center rounded-full text-subtle transition-colors hover:bg-surface-muted hover:text-ink focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent"
                        >
                          <X aria-hidden className="h-3 w-3" />
                        </button>
                      </span>
                    </li>
                  ))}
                </ul>
              ) : (
                <p className="text-xs font-medium text-warning">
                  未绑定 Agent 时机器人不会启动
                </p>
              )}

              <div className="overflow-hidden rounded-lg border border-line bg-surface">
                <div className="relative border-b border-line">
                  <Search
                    aria-hidden
                    className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-subtle"
                  />
                  <Input
                    id="lark-agent-search"
                    aria-label="搜索 Agent"
                    value={agentSearch}
                    onChange={(event) => setAgentSearch(event.target.value)}
                    placeholder="搜索 Agent 名称"
                    className="h-8 border-0 pl-8 text-xs focus-visible:ring-0"
                  />
                </div>
                {agents.length === 0 ? (
                  <p className="px-3 py-2 text-xs text-subtle">
                    还没有可注册的 Agent，请先在 Agents 页面添加。
                  </p>
                ) : candidates.length === 0 ? (
                  <p className="px-3 py-2 text-xs text-subtle">
                    {agentSearch.trim() ? '没有匹配的 Agent' : '已绑定全部 Agent'}
                  </p>
                ) : (
                  <ul className="scroll-elegant max-h-40 overflow-y-auto py-1">
                    {candidates.map((agent) => (
                      <li key={agent.id}>
                        <label className="flex cursor-pointer items-center gap-2 px-3 py-1.5 text-xs text-muted transition-colors hover:bg-surface-muted hover:text-ink">
                          <input
                            type="checkbox"
                            className="h-3.5 w-3.5 shrink-0 cursor-pointer rounded border-line-strong accent-accent"
                            checked={false}
                            onChange={() => toggleAgent(agent.id)}
                          />
                          <span className="min-w-0 truncate">{agent.name || agent.id}</span>
                        </label>
                      </li>
                    ))}
                  </ul>
                )}
              </div>
            </div>
          </Field>

          <Field
            label="默认 Agent"
            htmlFor="lark-default-agent"
            error={errors.defaultAgentId}
            hint="只能从已绑定的 Agent 中选择；留空时使用第一个。"
          >
            <Select
              id="lark-default-agent"
              value={form.defaultAgentId}
              onChange={(event) => update('defaultAgentId', event.target.value)}
              options={defaultAgentOptions}
              placeholder={selectedChips.length ? '使用第一个（默认）' : '先绑定 Agent'}
              disabled={selectedChips.length === 0}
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
          保存后，请在应用卡片中展开「配置清单」完成权限、重定向 URL、事件订阅与发布，然后发送测试消息、测试并启用。
        </InlineAlert>
      </div>
    </Modal>
  )
}
