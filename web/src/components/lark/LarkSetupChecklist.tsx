import { useState, type ReactNode } from 'react'
import {
  Copy,
  ExternalLink,
  Link2,
  Loader2,
  Play,
  Power,
  RefreshCw,
  Send,
  ShieldCheck,
} from 'lucide-react'
import type { LarkApp } from '../../lib/schemas'
import {
  LARK_DEFAULT_EVENTS,
  LARK_DEFAULT_SCOPES,
  larkStatus,
  modeLabel,
} from '../../lib/labels'
import { absoluteURL } from '../../lib/local-config'
import { copyText } from '../../lib/clipboard'
import { Badge, StatusBadge } from '../ui/Badge'
import { Button } from '../ui/Button'
import { CopyableValue } from '../ui/Copy'
import { InlineAlert } from '../ui/Feedback'
import { Tooltip } from '../ui/Tooltip'
import { useToast } from '../ui/Toast'
import { LarkTestMessageDialog } from './LarkTestMessageDialog'

export type LarkAction = 'test' | 'enable' | 'disable' | 'restart'

function StepNumber({ children }: { children: ReactNode }) {
  return (
    <span
      aria-hidden
      className="flex h-6 w-6 shrink-0 items-center justify-center rounded-full bg-accent-soft text-xs font-semibold text-accent"
    >
      {children}
    </span>
  )
}

/** Bound agent ids, tolerating older payloads that only carry a default agent. */
function boundAgentIDs(app: LarkApp): string[] {
  if (app.agent_ids.length) return app.agent_ids
  return app.default_agent_id ? [app.default_agent_id] : []
}

export function LarkSetupChecklist({
  app,
  onAction,
  pendingAction,
}: {
  app: LarkApp
  onAction: (action: LarkAction) => void
  pendingAction: LarkAction | null
}) {
  const { notify } = useToast()
  const [testOpen, setTestOpen] = useState(false)
  const scopes = app.required_scopes.length ? app.required_scopes : LARK_DEFAULT_SCOPES
  const events = app.event_keys.length ? app.event_keys : LARK_DEFAULT_EVENTS
  const redirectURL = app.redirect_url || absoluteURL('/api/auth/lark/callback')
  // The server knows the deployment base URL; never rebuild it from the browser.
  const webhookURL = app.webhook_url
  const status = larkStatus(app.status)
  const boundIDs = boundAgentIDs(app)
  const isBound = boundIDs.length > 0
  const boundAgents = app.agents.length
    ? app.agents
    : boundIDs.map((id) => ({ id, name: id, missing: false }))

  async function copyScopes() {
    const ok = await copyText(scopes.join('\n'))
    notify({
      title: ok ? '权限列表已复制' : '复制失败',
      description: ok ? '逐项粘贴到飞书开放平台的权限搜索框。' : '请手动选择复制。',
      variant: ok ? 'success' : 'error',
    })
  }

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center gap-2 text-xs text-muted">
        <StatusBadge label={status.label} variant={status.variant} />
        <Badge variant="outline">{modeLabel(app.mode)}</Badge>
        <Badge variant={app.enabled ? 'success' : 'neutral'}>
          {app.enabled ? '已启用' : '已停用'}
        </Badge>
        {app.use_for_login ? <Badge variant="accent">用于登录</Badge> : null}
        {app.bot_name ? <span>机器人：{app.bot_name}</span> : null}
      </div>

      {app.status_detail ? (
        <InlineAlert tone={app.status === 'error' ? 'danger' : 'info'}>
          {app.status_detail}
        </InlineAlert>
      ) : null}

      {!isBound ? (
        <InlineAlert tone="warning" title="未绑定 Agent">
          未绑定 Agent 时机器人不会启动
        </InlineAlert>
      ) : (
        <div className="flex flex-wrap items-center gap-1.5 text-xs text-muted">
          <span>已绑定 Agent：</span>
          {boundAgents.map((agent) => (
            <Badge
              key={agent.id}
              variant={agent.id === app.default_agent_id ? 'accent' : 'outline'}
            >
              <span>{agent.name || agent.id}</span>
              {agent.id === app.default_agent_id ? <span>默认</span> : null}
              {agent.missing ? <span className="text-danger">已删除</span> : null}
            </Badge>
          ))}
        </div>
      )}

      <ol className="space-y-4">
        <li className="flex gap-3">
          <StepNumber>1</StepNumber>
          <div className="min-w-0 flex-1">
            <p className="text-sm font-medium text-ink">开通应用权限</p>
            <p className="mt-0.5 text-xs leading-5 text-muted">
              在飞书开放平台 → 开发配置 → 权限管理中逐项添加，并发布新版本。
            </p>
            <div className="mt-2 flex flex-wrap gap-1.5">
              {scopes.map((scope) => (
                <Badge key={scope} variant="outline" className="font-mono">
                  {scope}
                </Badge>
              ))}
            </div>
            <div className="mt-2 flex flex-wrap gap-2">
              <Button size="sm" variant="secondary" onClick={() => void copyScopes()}>
                <Copy aria-hidden className="h-3.5 w-3.5" />
                复制全部权限
              </Button>
            </div>
          </div>
        </li>

        <li className="flex gap-3">
          <StepNumber>2</StepNumber>
          <div className="min-w-0 flex-1">
            <p className="text-sm font-medium text-ink">配置重定向 URL</p>
            <p className="mt-0.5 text-xs leading-5 text-muted">
              开放平台 → 安全设置 → 重定向 URL。需与下面地址完全一致。
            </p>
            <div className="mt-2">
              <CopyableValue value={redirectURL} label="复制重定向 URL" size="md" />
            </div>
          </div>
        </li>

        <li className="flex gap-3">
          <StepNumber>3</StepNumber>
          <div className="min-w-0 flex-1">
            <p className="text-sm font-medium text-ink">订阅事件</p>
            <p className="mt-0.5 text-xs leading-5 text-muted">
              {app.mode === 'webhook'
                ? '事件与回调 → 请求地址模式，填入下方 URL，并配置 Verification Token / Encrypt Key。'
                : '事件与回调 → 使用长连接接收事件，订阅下方事件。Hub 会维护 WS 连接。'}
            </p>
            <div className="mt-2 flex flex-wrap gap-1.5">
              {events.map((event) => (
                <Badge key={event} variant="outline" className="font-mono">
                  {event}
                </Badge>
              ))}
            </div>
            {app.mode === 'webhook' ? (
              <div className="mt-2">
                {webhookURL ? (
                  <CopyableValue value={webhookURL} label="复制事件回调 URL" />
                ) : (
                  <p className="text-xs text-subtle">
                    保存应用后由服务端返回事件回调地址。
                  </p>
                )}
              </div>
            ) : null}
          </div>
        </li>

        <li className="flex gap-3">
          <StepNumber>4</StepNumber>
          <div className="min-w-0 flex-1">
            <p className="text-sm font-medium text-ink">测试并发布启用</p>
            <p className="mt-0.5 text-xs leading-5 text-muted">
              先测试凭证与机器人信息，再发送一条测试消息确认权限；未绑定 Agent 时不能启用。
            </p>
            <div className="mt-2 flex flex-wrap gap-2">
              <Button
                size="sm"
                variant="secondary"
                onClick={() => onAction('test')}
                disabled={pendingAction !== null}
              >
                {pendingAction === 'test' ? (
                  <Loader2 aria-hidden className="h-3.5 w-3.5 animate-spin" />
                ) : (
                  <Play aria-hidden className="h-3.5 w-3.5" />
                )}
                测试连接
              </Button>
              <Button
                size="sm"
                variant="secondary"
                onClick={() => setTestOpen(true)}
                disabled={pendingAction !== null}
              >
                <Send aria-hidden className="h-3.5 w-3.5" />
                发送测试消息
              </Button>
              {app.enabled ? (
                <Button
                  size="sm"
                  variant="secondary"
                  onClick={() => onAction('disable')}
                  disabled={pendingAction !== null}
                >
                  {pendingAction === 'disable' ? (
                    <Loader2 aria-hidden className="h-3.5 w-3.5 animate-spin" />
                  ) : (
                    <Power aria-hidden className="h-3.5 w-3.5" />
                  )}
                  停用
                </Button>
              ) : (
                <Tooltip
                  label={
                    isBound ? '启用应用并建立连接' : '请先在「编辑」中绑定至少一个 Agent'
                  }
                >
                  <span className="inline-flex">
                    <Button
                      size="sm"
                      variant="primary"
                      onClick={() => onAction('enable')}
                      disabled={pendingAction !== null || !isBound}
                    >
                      {pendingAction === 'enable' ? (
                        <Loader2 aria-hidden className="h-3.5 w-3.5 animate-spin" />
                      ) : (
                        <Power aria-hidden className="h-3.5 w-3.5" />
                      )}
                      启用
                    </Button>
                  </span>
                </Tooltip>
              )}
              <Button
                size="sm"
                variant="ghost"
                onClick={() => onAction('restart')}
                disabled={pendingAction !== null}
              >
                {pendingAction === 'restart' ? (
                  <Loader2 aria-hidden className="h-3.5 w-3.5 animate-spin" />
                ) : (
                  <RefreshCw aria-hidden className="h-3.5 w-3.5" />
                )}
                重启连接
              </Button>
            </div>
          </div>
        </li>
      </ol>

      <div className="flex flex-wrap items-center gap-2 rounded-lg border border-line bg-surface-muted/40 px-3 py-2 text-xs text-muted">
        <ShieldCheck aria-hidden className="h-3.5 w-3.5 text-success" />
        不要把同一应用的长连接同时接到 lark-cli 与 Hub；飞书只向一个消费者投递事件。
      </div>

      <div className="flex flex-wrap gap-4 text-xs text-subtle">
        <a
          href="https://open.feishu.cn/app"
          target="_blank"
          rel="noreferrer noopener"
          className="inline-flex items-center gap-1 text-accent hover:text-accent-strong"
        >
          <ExternalLink aria-hidden className="h-3 w-3" />
          飞书开放平台
        </a>
        <span className="inline-flex items-center gap-1">
          <Link2 aria-hidden className="h-3 w-3" />
          App ID：<code className="font-mono">{app.app_id}</code>
        </span>
      </div>

      <LarkTestMessageDialog
        open={testOpen}
        onOpenChange={setTestOpen}
        appId={app.id}
        appName={app.name}
      />
    </div>
  )
}
