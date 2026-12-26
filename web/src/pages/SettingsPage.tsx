import { useState } from 'react'
import { Link, useNavigate } from 'react-router-dom'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import {
  Activity,
  ExternalLink,
  KeyRound,
  LogOut,
  Moon,
  Monitor,
  Save,
  Server,
  Settings as SettingsIcon,
  ShieldCheck,
  Sun,
  Terminal,
} from 'lucide-react'
import { apiRequest, describeApiError, toApiError } from '../lib/api'
import { absoluteURL, defaultGrafanaBaseURL, normalizeBaseURL, setGrafanaBaseURL } from '../lib/local-config'
import { queryKeys } from '../lib/query-keys'
import { healthSchema } from '../lib/schemas'
import { roleLabel } from '../lib/labels'
import { initials } from '../lib/user'
import { useMeQuery } from '../hooks/use-me'
import { useTheme, type ThemeMode } from '../components/theme/ThemeProvider'
import { Badge, StatusBadge } from '../components/ui/Badge'
import { Button } from '../components/ui/Button'
import { CopyableValue } from '../components/ui/Copy'
import { ErrorState, InlineAlert } from '../components/ui/Feedback'
import { Input } from '../components/ui/Field'
import { Card, KeyValue, PageHeader, PageScroll, SectionHeader } from '../components/ui/Surface'
import { useToast } from '../components/ui/Toast'

const THEME_OPTIONS: { value: ThemeMode; label: string; icon: typeof Sun }[] = [
  { value: 'light', label: '浅色', icon: Sun },
  { value: 'dark', label: '深色', icon: Moon },
  { value: 'system', label: '跟随系统', icon: Monitor },
]

function HealthRow({
  label,
  state,
  detail,
  onRetry,
}: {
  label: string
  state: 'pending' | 'ok' | 'error'
  detail: string
  onRetry: () => void
}) {
  const view =
    state === 'pending'
      ? { label: '检查中', variant: 'neutral' as const }
      : state === 'ok'
        ? { label: '正常', variant: 'success' as const }
        : { label: '异常', variant: 'danger' as const }
  return (
    <div className="flex items-center justify-between gap-3 py-2">
      <div className="min-w-0">
        <p className="text-xs font-medium text-ink">{label}</p>
        <p className="mt-0.5 truncate text-xs text-subtle" title={detail}>
          {detail}
        </p>
      </div>
      <div className="flex shrink-0 items-center gap-2">
        <StatusBadge label={view.label} variant={view.variant} />
        <Button variant="ghost" size="icon-sm" aria-label={`重新检查 ${label}`} onClick={onRetry}>
          <Activity aria-hidden className="h-3.5 w-3.5" />
        </Button>
      </div>
    </div>
  )
}

export default function SettingsPage() {
  const meQuery = useMeQuery()
  const me = meQuery.data
  const navigate = useNavigate()
  const queryClient = useQueryClient()
  const { notify } = useToast()
  const { mode, setMode } = useTheme()
  const [grafana, setGrafana] = useState(() => {
    try {
      return window.localStorage.getItem('a2a.grafana_base_url') ?? ''
    } catch {
      return ''
    }
  })

  const healthQuery = useQuery({
    queryKey: queryKeys.health,
    queryFn: ({ signal }) => apiRequest('/healthz', { schema: healthSchema, signal }),
    retry: false,
    refetchInterval: 30_000,
  })

  const readyQuery = useQuery({
    queryKey: queryKeys.ready,
    queryFn: ({ signal }) => apiRequest('/readyz', { schema: healthSchema, signal }),
    retry: false,
    refetchInterval: 30_000,
  })

  const logout = useMutation({
    mutationFn: () => apiRequest<null>('/api/auth/logout', { method: 'POST' }),
    onSuccess: () => {
      queryClient.clear()
      navigate('/login', { replace: true })
    },
    onError: (error) => {
      notify({ title: '退出登录失败', description: describeApiError(error), variant: 'error' })
    },
  })

  if (meQuery.isError) {
    return (
      <PageScroll>
        <ErrorState
          title="无法加载设置"
          message={toApiError(meQuery.error).message}
          onRetry={() => void meQuery.refetch()}
        />
      </PageScroll>
    )
  }

  const user = me?.user
  const mcpEndpoint = absoluteURL('/mcp')
  const a2aCardTemplate = `${absoluteURL('/a2a/agents')}/<agent-id>/.well-known/agent-card.json`
  const envGrafana = defaultGrafanaBaseURL()
  const healthDetail = healthQuery.isError ? toApiError(healthQuery.error).message : healthQuery.data?.status === 'ok' ? 'GET /healthz · 正常' : 'GET /healthz'
  const readyDetail = readyQuery.isError ? toApiError(readyQuery.error).message : readyQuery.data?.status === 'ok' ? 'GET /readyz · 数据库可用' : 'GET /readyz'

  function saveGrafana() {
    const trimmed = grafana.trim()
    if (trimmed && !normalizeBaseURL(trimmed)) {
      notify({ title: '地址无效', description: '请输入 http(s) 开头的 Grafana 地址。', variant: 'error' })
      return
    }
    setGrafanaBaseURL(trimmed)
    setGrafana(normalizeBaseURL(trimmed))
    notify({ title: 'Grafana 地址已保存', variant: 'success' })
  }

  function clearGrafana() {
    setGrafanaBaseURL('')
    setGrafana('')
    notify({ title: '已清除本地 Grafana 配置', variant: 'success' })
  }

  return (
    <PageScroll>
      <PageHeader
        title="设置"
        description="账号信息、运行状态、MCP 与 A2A CLI 接入，以及本地可观测性偏好。"
        actions={
          <Button
            variant="secondary"
            onClick={() => {
              void meQuery.refetch()
              void healthQuery.refetch()
              void readyQuery.refetch()
            }}
            loading={meQuery.isFetching && !meQuery.isPending}
          >
            <Activity aria-hidden className="h-4 w-4" />
            刷新状态
          </Button>
        }
      />

      <div className="mt-4 grid gap-4 lg:grid-cols-2">
        <Card className="p-4">
          <SectionHeader title="账号" description="通过飞书 OAuth 或开发登录创建的 Hub 身份。" />
          <div className="mt-3 flex items-center gap-3">
            <span className="flex h-10 w-10 items-center justify-center rounded-full bg-accent-soft text-sm font-semibold text-accent">
              {initials(user?.name || 'U')}
            </span>
            <div className="min-w-0">
              <p className="truncate text-sm font-semibold text-ink">{user?.name || '未命名用户'}</p>
              <p className="mt-0.5 text-xs text-subtle">
                {roleLabel(user?.role ?? 'member')}
                {user?.email ? ` · ${user.email}` : ''}
              </p>
            </div>
            <Badge variant={user?.role === 'admin' ? 'accent' : 'outline'} className="ml-auto">
              {user?.role === 'admin' ? '管理员' : '成员'}
            </Badge>
          </div>
          <dl className="mt-4 space-y-2 border-t border-line pt-3">
            <KeyValue label="用户 ID">
              <code className="font-mono text-xs text-muted">{user?.id || '—'}</code>
            </KeyValue>
            <KeyValue label="飞书 Union ID">
              <code className="font-mono text-xs text-muted">{user?.union_id || '—'}</code>
            </KeyValue>
            <KeyValue label="飞书 User ID">
              <code className="font-mono text-xs text-muted">{user?.user_id || '—'}</code>
            </KeyValue>
          </dl>
          <div className="mt-4 flex gap-2">
            <Button variant="secondary" size="sm" onClick={() => logout.mutate()} loading={logout.isPending}>
              <LogOut aria-hidden className="h-3.5 w-3.5" />
              退出登录
            </Button>
            <Link
              to="/credentials"
              className="inline-flex h-8 items-center gap-1.5 rounded-lg px-3 text-xs text-muted hover:bg-surface-muted hover:text-ink"
            >
              <KeyRound aria-hidden className="h-3.5 w-3.5" />
              管理访问令牌
            </Link>
          </div>
        </Card>

        <Card className="p-4">
          <SectionHeader title="版本与健康" description="构建版本、功能开关与服务健康状态。" icon={Server} />
          <div className="mt-3 flex flex-wrap items-center gap-2">
            <Badge variant="accent">v{me?.version || 'dev'}</Badge>
            <Badge variant={me?.features.dev_login ? 'warning' : 'neutral'}>
              开发登录 {me?.features.dev_login ? '已开启' : '关闭'}
            </Badge>
            <Badge variant={me?.features.oauth_enabled ? 'success' : 'neutral'}>
              飞书 OAuth {me?.features.oauth_enabled ? '已开启' : '关闭'}
            </Badge>
          </div>
          <div className="mt-3 divide-y divide-line border-t border-line">
            <HealthRow
              label="存活检查"
              state={healthQuery.isPending ? 'pending' : healthQuery.isError ? 'error' : 'ok'}
              detail={healthDetail}
              onRetry={() => void healthQuery.refetch()}
            />
            <HealthRow
              label="就绪检查"
              state={readyQuery.isPending ? 'pending' : readyQuery.isError ? 'error' : 'ok'}
              detail={readyDetail}
              onRetry={() => void readyQuery.refetch()}
            />
          </div>
          <p className="mt-2 text-xs leading-5 text-subtle">
            健康检查为公开端点；就绪检查失败通常表示数据库不可用。状态每 30 秒自动刷新。
          </p>
        </Card>

        <Card className="p-4">
          <SectionHeader
            title="MCP 接入"
            description="把 Hub 作为 Streamable HTTP MCP Server 接入任意客户端。"
            icon={KeyRound}
          />
          <div className="mt-3 space-y-3">
            <div>
              <p className="text-xs text-subtle">MCP Endpoint</p>
              <div className="mt-1">
                <CopyableValue value={mcpEndpoint} label="复制 MCP 端点" size="md" />
              </div>
            </div>
            <div>
              <p className="text-xs text-subtle">认证 Header</p>
              <pre
                tabIndex={0}
                role="region"
                aria-label="MCP 认证 Header 示例"
                className="token-value mt-1 overflow-x-auto px-3 py-2 text-xs"
              >
{`Authorization: Bearer ahub_<prefix>_<secret>`}
              </pre>
            </div>
            <p className="text-xs leading-5 text-muted">
              在「访问令牌」中创建带 <code className="font-mono">mcp:tools</code> 权限的令牌。核心工具包括
              list_agents、get_agent_card、send_message、get_task 与 cancel_task。
            </p>
          </div>
        </Card>

        <Card className="p-4">
          <SectionHeader
            title="A2A CLI 接入"
            description="把已开放的 Agent 作为 A2A 服务端接入官方 a2a CLI。"
            icon={Terminal}
          />
          <div className="mt-3 space-y-3">
            <div>
              <p className="text-xs text-subtle">Agent Card URL 模板（按当前控制台地址）</p>
              <div className="mt-1">
                <CopyableValue
                  value={a2aCardTemplate}
                  label="复制 Agent Card URL 模板"
                  size="md"
                />
              </div>
            </div>
            <div>
              <p className="text-xs text-subtle">认证 Header</p>
              <pre
                tabIndex={0}
                role="region"
                aria-label="A2A CLI 认证 Header 示例"
                className="token-value mt-1 overflow-x-auto px-3 py-2 text-xs"
              >
{`Authorization: Bearer ahub_<prefix>_<secret>`}
              </pre>
            </div>
            <p className="text-xs leading-5 text-muted">
              默认开启，可在「Agents → 详情 → A2A CLI」为单个 Agent
              关闭。令牌需包含{' '}
              <code className="font-mono">agents:read</code>、<code className="font-mono">chat:write</code>、
              <code className="font-mono">tasks:read</code>，并继续受 Agent ACL 与令牌的 Agent 范围限制。
            </p>
            <p className="text-xs leading-5 text-subtle">
              实际地址由服务端 <code className="font-mono">PUBLIC_BASE_URL</code> 生成；请以 Agent 的 A2A CLI
              标签页显示的 Card URL 为准。
            </p>
            <Link
              to="/agents"
              className="inline-flex items-center gap-1 text-xs text-accent hover:text-accent-strong"
            >
              选择要开放的 Agent
            </Link>
          </div>
        </Card>

        <Card className="p-4">
          <SectionHeader
            title="Grafana 与 Trace"
            description="用于在可观测页面把 Trace ID 跳转到 Grafana。"
            icon={Activity}
          />
          <div className="mt-3 space-y-3">
            <div>
              <label htmlFor="grafana-base" className="mb-1 block text-xs font-medium text-ink">
                Grafana 地址
              </label>
              <div className="flex flex-wrap gap-2">
                <Input
                  id="grafana-base"
                  value={grafana}
                  onChange={(event) => setGrafana(event.target.value)}
                  placeholder="https://grafana.example.com"
                  className="min-w-56 flex-1"
                />
                <Button variant="primary" size="md" onClick={saveGrafana}>
                  <Save aria-hidden className="h-4 w-4" />
                  保存
                </Button>
                <Button variant="ghost" size="md" onClick={clearGrafana}>
                  清除
                </Button>
              </div>
              <p className="mt-1 text-xs leading-5 text-subtle">
                仅保存在当前浏览器 localStorage，不会上传服务端。
                {envGrafana ? ` 构建时默认值：${envGrafana}` : ''}
              </p>
            </div>
            {normalizeBaseURL(grafana) ? (
              <a
                href={`${normalizeBaseURL(grafana)}/explore`}
                target="_blank"
                rel="noreferrer noopener"
                className="inline-flex items-center gap-1 text-xs text-accent hover:text-accent-strong"
              >
                <ExternalLink aria-hidden className="h-3 w-3" />
                打开 Grafana Explore
              </a>
            ) : (
              <InlineAlert tone="info">
                服务端未暴露 Grafana 基础地址；可在此手动配置，或由部署方在构建时设置{' '}
                <code className="font-mono">VITE_GRAFANA_BASE_URL</code>。
              </InlineAlert>
            )}
          </div>
        </Card>

        <Card className="p-4">
          <SectionHeader
            title="外观"
            description="主题偏好保存在浏览器，本地即时生效。"
            icon={SettingsIcon}
          />
          <div className="mt-3 grid grid-cols-3 gap-2" role="group" aria-label="主题模式">
            {THEME_OPTIONS.map((option) => {
              const Icon = option.icon
              const active = mode === option.value
              return (
                <button
                  key={option.value}
                  type="button"
                  aria-pressed={active}
                  onClick={() => setMode(option.value)}
                  className={
                    active
                      ? 'flex flex-col items-center gap-1.5 rounded-lg border border-accent bg-accent-soft px-2 py-3 text-xs font-medium text-accent focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent'
                      : 'flex flex-col items-center gap-1.5 rounded-lg border border-line bg-surface px-2 py-3 text-xs text-muted hover:border-line-strong hover:text-ink focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent'
                  }
                >
                  <Icon aria-hidden className="h-4 w-4" />
                  {option.label}
                </button>
              )
            })}
          </div>
          <p className="mt-2 text-xs text-subtle">系统模式会跟随操作系统外观变化。</p>
        </Card>

        <Card className="p-4">
          <SectionHeader title="快捷入口" description="常用管理页面。" icon={ShieldCheck} />
          <ul className="mt-3 space-y-1">
            {[
              { to: '/agents', label: 'Agents 目录' },
              { to: '/credentials', label: '访问令牌' },
              { to: '/observability', label: '可观测与用量' },
              ...(user?.role === 'admin'
                ? [
                    { to: '/lark', label: '飞书应用' },
                    { to: '/audit', label: '审计日志' },
                  ]
                : []),
            ].map((entry) => (
              <li key={entry.to}>
                <Link
                  to={entry.to}
                  className="flex items-center justify-between rounded-lg px-2.5 py-2 text-sm text-ink hover:bg-surface-muted focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent"
                >
                  {entry.label}
                  <ExternalLink aria-hidden className="h-3.5 w-3.5 text-subtle" />
                </Link>
              </li>
            ))}
          </ul>
        </Card>
      </div>

      <p className="mt-4 text-xs leading-5 text-subtle">
        A2A Agent Hub {me?.version ? `v${me.version}` : ''} · 会话使用 HttpOnly Cookie，变更请求带
        CSRF Token。退出登录会撤销当前会话。
      </p>
    </PageScroll>
  )
}
