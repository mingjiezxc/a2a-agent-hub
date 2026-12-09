import { useState } from 'react'
import { Navigate, useNavigate, useSearchParams } from 'react-router-dom'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { ArrowRight, Bot, KeyRound, MessagesSquare, ShieldCheck, Sparkles } from 'lucide-react'
import { apiRequest, describeApiError, toApiError } from '../lib/api'
import { queryKeys } from '../lib/query-keys'
import { authConfigSchema } from '../lib/schemas'
import { useMeQuery } from '../hooks/use-me'
import { buttonClasses } from '../components/ui/Button'
import { InlineAlert, Spinner } from '../components/ui/Feedback'
import { useToast } from '../components/ui/Toast'
import { Brand } from '../components/layout/SidebarNav'

function safeDecode(value: string): string {
  try {
    return decodeURIComponent(value)
  } catch {
    return value
  }
}

function safeReturnTo(value: string | null): string {
  if (!value) return '/'
  if (!value.startsWith('/') || value.startsWith('//')) return '/'
  return value
}

const FEATURES = [
  {
    icon: MessagesSquare,
    title: '流式对话',
    description: '直连 A2A Agent，实时展示推理状态、工具调用与 Token 用量。',
  },
  {
    icon: Bot,
    title: 'Agent 目录',
    description: '解析 Agent Card，管理技能、接口与上游 MCP Server。',
  },
  {
    icon: KeyRound,
    title: 'MCP 访问令牌',
    description: '为任意 MCP 客户端签发细粒度、可撤销的个人令牌。',
  },
  {
    icon: ShieldCheck,
    title: '审计与可观测',
    description: '登录、密钥与工具调用全量留痕，用量按 Agent 与用户聚合并接入 Grafana。',
  },
]

export default function LoginPage() {
  const [params] = useSearchParams()
  const navigate = useNavigate()
  const queryClient = useQueryClient()
  const { notify } = useToast()
  const [devHidden, setDevHidden] = useState(false)
  const meQuery = useMeQuery()
  const authConfigQuery = useQuery({
    queryKey: queryKeys.authConfig,
    queryFn: ({ signal }) =>
      apiRequest('/api/auth/config', {
        schema: authConfigSchema,
        signal,
        redirectOn401: false,
      }),
    retry: false,
    staleTime: 300_000,
  })

  const returnTo = safeReturnTo(params.get('return_to'))
  const expired = params.get('expired') === '1'
  const forceDev = params.get('dev') === '1'
  const queryError = params.get('error')

  const devLogin = useMutation({
    mutationFn: () =>
      apiRequest<unknown>('/api/auth/dev-login', {
        method: 'POST',
        body: { name: 'dev' },
        redirectOn401: false,
      }),
    onSuccess: () => {
      queryClient.removeQueries({ queryKey: queryKeys.me })
      navigate(returnTo, { replace: true })
    },
    onError: (error) => {
      const apiError = toApiError(error)
      if (apiError.status === 404 || apiError.status === 403 || apiError.status === 400) {
        setDevHidden(true)
      }
      notify({
        title: '开发登录不可用',
        description: describeApiError(error, '服务端可能未开启 AUTH_DEV_LOGIN'),
        variant: 'error',
      })
    },
  })

  if (meQuery.isSuccess) {
    return <Navigate to={returnTo} replace />
  }

  const devLoginEnabled = forceDev || authConfigQuery.data?.dev_login === true
  const showDevLogin = devLoginEnabled && !devHidden
  const larkHref = `/api/auth/lark/start?return_to=${encodeURIComponent(returnTo)}`

  return (
    <div className="grid min-h-svh bg-canvas lg:grid-cols-[minmax(0,1fr)_30rem]">
      <aside className="auth-aurora relative hidden flex-col justify-between overflow-hidden p-10 lg:flex xl:p-14">
        <div className="relative z-10">
          <Brand />
        </div>
        <div className="relative z-10 max-w-xl">
          <p className="mb-4 inline-flex items-center gap-1.5 rounded-full border border-line bg-surface/70 px-3 py-1 text-xs font-medium text-accent">
            <Sparkles aria-hidden className="h-3.5 w-3.5" />
            自托管的 A2A 控制平面
          </p>
          <h1 className="text-3xl font-semibold leading-tight tracking-tight text-ink xl:text-4xl">
            连接、对话并观测你的
            <br />
            A2A Agent 网络
          </h1>
          <p className="mt-4 max-w-lg text-sm leading-6 text-muted">
            一个控制台管理 Agent 目录、飞书机器人、个人 MCP 令牌与完整用量审计。流式对话可直接看到 Agent
            的工具链与 Token 消耗。
          </p>
          <ul className="mt-8 grid gap-4 sm:grid-cols-2">
            {FEATURES.map((feature) => (
              <li key={feature.title} className="rounded-xl border border-line bg-surface/70 p-4 backdrop-blur-sm">
                <feature.icon aria-hidden className="h-4 w-4 text-accent" />
                <p className="mt-2 text-sm font-medium text-ink">{feature.title}</p>
                <p className="mt-1 text-xs leading-5 text-muted">{feature.description}</p>
              </li>
            ))}
          </ul>
        </div>
        <p className="relative z-10 text-xs text-subtle">
          A2A Agent Hub · 所有对话与用量均归本部署所有
        </p>
      </aside>

      <main className="flex items-center justify-center px-4 py-10 sm:px-8">
        <div className="w-full max-w-sm">
          <div className="mb-8 lg:hidden">
            <Brand />
          </div>

          <div className="surface-card p-6">
            <div className="mb-6">
              <h2 className="text-lg font-semibold tracking-tight text-ink">登录控制台</h2>
              <p className="mt-1 text-xs leading-5 text-muted">
                使用飞书账号登录。登录行为会写入审计日志，仅用于安全追溯。
              </p>
            </div>

            {expired ? (
              <InlineAlert tone="warning" className="mb-4">
                登录状态已过期，请重新登录。
              </InlineAlert>
            ) : null}
            {queryError ? (
              <InlineAlert tone="danger" className="mb-4">
                {safeDecode(queryError)}
              </InlineAlert>
            ) : null}
            {meQuery.isError && !toApiError(meQuery.error).isUnauthorized ? (
              <InlineAlert tone="danger" title="无法确认登录状态" className="mb-4">
                {describeApiError(meQuery.error)}
              </InlineAlert>
            ) : null}

            <a href={larkHref} className={buttonClasses('primary', 'lg') + ' w-full'}>
              <MessagesSquare aria-hidden className="h-4 w-4" />
              使用飞书登录
              <ArrowRight aria-hidden className="ml-auto h-4 w-4" />
            </a>

            <div className="my-4 flex items-center gap-3">
              <span className="h-px flex-1 bg-line" />
              <span className="text-xs text-subtle">或</span>
              <span className="h-px flex-1 bg-line" />
            </div>

            {showDevLogin ? (
              <button
                type="button"
                className={buttonClasses('secondary', 'md') + ' w-full'}
                onClick={() => devLogin.mutate()}
                disabled={devLogin.isPending}
              >
                {devLogin.isPending ? <Spinner label="正在登录" /> : null}
                开发登录（本地）
              </button>
            ) : null}

            {devLoginEnabled ? (
              <p className="mt-4 text-center text-xs leading-5 text-subtle">
                开发登录仅在服务端设置 <code className="font-mono">AUTH_DEV_LOGIN=1</code>{' '}
                时可用，生产环境请保持关闭。
              </p>
            ) : (
              <p className="mt-4 text-center text-xs leading-5 text-subtle">
                本部署未启用开发登录，请使用飞书账号登录。
              </p>
            )}
          </div>

          <p className="mt-6 text-center text-xs leading-5 text-subtle">
            登录即表示你同意本部署的访问策略。会话使用 HttpOnly Cookie 保存。
          </p>
        </div>
      </main>
    </div>
  )
}
