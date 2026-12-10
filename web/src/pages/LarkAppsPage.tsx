import { useMemo, useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import {
  ChevronDown,
  Loader2,
  MessagesSquare,
  Pencil,
  Play,
  Plus,
  RotateCcw,
  Trash2,
} from 'lucide-react'
import { apiRequest, describeApiError, toApiError } from '../lib/api'
import { queryKeys } from '../lib/query-keys'
import {
  agentListSchema,
  larkAppListSchema,
  type Agent,
  type LarkApp,
} from '../lib/schemas'
import { formatRelativeTime } from '../lib/format'
import { larkStatus, modeLabel } from '../lib/labels'
import { AdminGate } from '../components/layout/AuthStates'
import { LarkAppDialog } from '../components/lark/LarkAppDialog'
import {
  LarkSetupChecklist,
  type LarkAction,
} from '../components/lark/LarkSetupChecklist'
import { Badge, StatusBadge } from '../components/ui/Badge'
import { Button } from '../components/ui/Button'
import { CopyableValue } from '../components/ui/Copy'
import { ConfirmDialog } from '../components/ui/Dialog'
import { EmptyState, ErrorState, InlineAlert, Skeleton } from '../components/ui/Feedback'
import { PageHeader, PageScroll } from '../components/ui/Surface'
import { useToast } from '../components/ui/Toast'
import { Tooltip } from '../components/ui/Tooltip'

const ACTION_LABEL: Record<LarkAction, string> = {
  test: '测试连接',
  enable: '启用应用',
  disable: '停用应用',
  restart: '重启连接',
}

function LarkAppsContent() {
  const queryClient = useQueryClient()
  const { notify } = useToast()
  const [dialogOpen, setDialogOpen] = useState(false)
  const [editing, setEditing] = useState<LarkApp | null>(null)
  const [deleteTarget, setDeleteTarget] = useState<LarkApp | null>(null)

  const appsQuery = useQuery({
    queryKey: queryKeys.larkApps,
    queryFn: ({ signal }) =>
      apiRequest('/api/lark/apps', { schema: larkAppListSchema, signal }),
    refetchInterval: (query) => {
      const apps = query.state.data
      if (!apps) return false
      return apps.some((app) => app.enabled) ? 20_000 : false
    },
  })

  const agentsQuery = useQuery({
    queryKey: queryKeys.agents,
    queryFn: ({ signal }) => apiRequest('/api/agents', { schema: agentListSchema, signal }),
  })

  const agents = useMemo(() => agentsQuery.data ?? [], [agentsQuery.data])

  const actionMutation = useMutation({
    mutationFn: ({ id, action }: { id: string; action: LarkAction }) =>
      apiRequest<unknown>(`/api/lark/apps/${encodeURIComponent(id)}/${action}`, {
        method: 'POST',
      }),
    onSuccess: (_data, variables) => {
      void queryClient.invalidateQueries({ queryKey: queryKeys.larkApps })
      notify({
        title: `${ACTION_LABEL[variables.action]}已提交`,
        description: '应用状态会在数秒内刷新。',
        variant: 'success',
      })
    },
    onError: (error, variables) => {
      notify({
        title: `${ACTION_LABEL[variables.action]}失败`,
        description: describeApiError(error),
        variant: 'error',
      })
    },
  })

  const deleteMutation = useMutation({
    mutationFn: (app: LarkApp) =>
      apiRequest<null>(`/api/lark/apps/${encodeURIComponent(app.id)}`, { method: 'DELETE' }),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: queryKeys.larkApps })
      setDeleteTarget(null)
      notify({ title: '飞书应用已删除', variant: 'success' })
    },
    onError: (error) => {
      notify({ title: '删除失败', description: describeApiError(error), variant: 'error' })
    },
  })

  const apps = appsQuery.data ?? []

  const agentsById = useMemo(() => {
    const map = new Map<string, Agent>()
    for (const agent of agents) map.set(agent.id, agent)
    return map
  }, [agents])

  function pendingActionFor(appId: string): LarkAction | null {
    if (!actionMutation.isPending) return null
    return actionMutation.variables?.id === appId ? actionMutation.variables.action : null
  }

  return (
    <PageScroll>
      <PageHeader
        title="飞书应用"
        description="注册飞书机器人应用，将消息流式回复到卡片，并作为控制台登录入口。"
        actions={
          <>
            <Button
              variant="secondary"
              onClick={() => void appsQuery.refetch()}
              loading={appsQuery.isFetching && !appsQuery.isPending}
            >
              <RotateCcw aria-hidden className="h-4 w-4" />
              刷新
            </Button>
            <Button
              variant="primary"
              onClick={() => {
                setEditing(null)
                setDialogOpen(true)
              }}
            >
              <Plus aria-hidden className="h-4 w-4" />
              添加应用
            </Button>
          </>
        }
      />

      <InlineAlert tone="info" className="mt-4">
        飞书应用仅管理员可见。每个部署只能有一个「用于登录」的应用；切换登录应用后需要重新验证 OAuth
        流程。
      </InlineAlert>

      <div className="mt-4">
        {appsQuery.isPending ? (
          <div className="grid gap-4 lg:grid-cols-2">
            {Array.from({ length: 2 }, (_, index) => (
              <div key={index} className="surface-card space-y-3 p-4">
                <Skeleton className="h-5 w-1/3" />
                <Skeleton className="h-3 w-2/3" />
                <Skeleton className="h-20 w-full" />
              </div>
            ))}
          </div>
        ) : appsQuery.isError ? (
          <ErrorState
            title="无法加载飞书应用"
            message={toApiError(appsQuery.error).message}
            traceId={toApiError(appsQuery.error).traceId}
            onRetry={() => void appsQuery.refetch()}
          />
        ) : apps.length === 0 ? (
          <div className="surface-card">
            <EmptyState
              icon={MessagesSquare}
              title="还没有飞书应用"
              description="添加飞书自建应用后，机器人可接收消息并流式回复卡片；也可以复用为控制台登录应用。"
              action={
                <Button
                  variant="primary"
                  onClick={() => {
                    setEditing(null)
                    setDialogOpen(true)
                  }}
                >
                  <Plus aria-hidden className="h-4 w-4" />
                  添加飞书应用
                </Button>
              }
            />
          </div>
        ) : (
          <div className="grid gap-4 lg:grid-cols-2">
            {apps.map((app) => {
              const status = larkStatus(app.status)
              const pendingAction = pendingActionFor(app.id)
              const boundIDs = app.agent_ids.length
                ? app.agent_ids
                : app.default_agent_id
                  ? [app.default_agent_id]
                  : []
              const defaultBoundID =
                app.default_agent_id && boundIDs.includes(app.default_agent_id)
                  ? app.default_agent_id
                  : (boundIDs[0] ?? '')
              const boundAgents = boundIDs.map((id) => {
                const brief = app.agents.find((agent) => agent.id === id)
                const known = agentsById.get(id)?.name
                const legacyName = id === app.default_agent_id ? app.default_agent_name : ''
                return {
                  id,
                  name: known || brief?.name || legacyName || id,
                  missing: Boolean(brief?.missing),
                }
              })
              return (
                <article key={app.id} className="surface-card flex flex-col p-4">
                  <div className="flex items-start justify-between gap-3">
                    <div className="min-w-0">
                      <div className="flex flex-wrap items-center gap-2">
                        <h2 className="truncate text-sm font-semibold text-ink">{app.name}</h2>
                        <StatusBadge label={status.label} variant={status.variant} />
                        {app.use_for_login ? <Badge variant="accent">用于登录</Badge> : null}
                      </div>
                      <div className="mt-1 flex flex-wrap items-center gap-2 text-xs text-subtle">
                        <CopyableValue value={app.app_id} />
                        <Badge variant="outline">{modeLabel(app.mode)}</Badge>
                        <Badge variant={app.enabled ? 'success' : 'neutral'}>
                          {app.enabled ? '已启用' : '已停用'}
                        </Badge>
                      </div>
                    </div>
                    <div className="flex shrink-0 items-center gap-0.5">
                      <Tooltip label={pendingAction === 'test' ? '测试中…' : '测试连接'}>
                        <Button
                          variant="ghost"
                          size="icon-sm"
                          aria-label={`测试 ${app.name}`}
                          onClick={() => actionMutation.mutate({ id: app.id, action: 'test' })}
                          disabled={actionMutation.isPending}
                        >
                          {pendingAction === 'test' ? (
                            <Loader2 aria-hidden className="h-3.5 w-3.5 animate-spin" />
                          ) : (
                            <Play aria-hidden className="h-3.5 w-3.5" />
                          )}
                        </Button>
                      </Tooltip>
                      <Tooltip label="编辑">
                        <Button
                          variant="ghost"
                          size="icon-sm"
                          aria-label={`编辑 ${app.name}`}
                          onClick={() => {
                            setEditing(app)
                            setDialogOpen(true)
                          }}
                        >
                          <Pencil aria-hidden className="h-3.5 w-3.5" />
                        </Button>
                      </Tooltip>
                      <Tooltip label="删除">
                        <Button
                          variant="ghost"
                          size="icon-sm"
                          aria-label={`删除 ${app.name}`}
                          className="hover:bg-danger-soft hover:text-danger"
                          onClick={() => setDeleteTarget(app)}
                        >
                          <Trash2 aria-hidden className="h-3.5 w-3.5" />
                        </Button>
                      </Tooltip>
                    </div>
                  </div>

                  <dl className="mt-3 grid grid-cols-2 gap-x-4 gap-y-2 border-t border-line pt-3 text-xs">
                    <div className="col-span-2">
                      <dt className="text-subtle">绑定 Agent</dt>
                      <dd className="mt-1">
                        {boundAgents.length ? (
                          <span className="flex flex-wrap gap-1.5">
                            {boundAgents.map((agent) => (
                              <Badge
                                key={agent.id}
                                variant={agent.id === defaultBoundID ? 'accent' : 'outline'}
                              >
                                <span>{agent.name}</span>
                                {agent.id === defaultBoundID ? <span>默认</span> : null}
                                {agent.missing ? (
                                  <span className="text-danger">已删除</span>
                                ) : null}
                              </Badge>
                            ))}
                          </span>
                        ) : (
                          <span className="font-medium text-warning">未绑定</span>
                        )}
                      </dd>
                    </div>
                    <div>
                      <dt className="text-subtle">机器人</dt>
                      <dd className="mt-0.5 truncate text-ink">{app.bot_name || '未获取'}</dd>
                    </div>
                    <div>
                      <dt className="text-subtle">更新时间</dt>
                      <dd className="mt-0.5 text-ink">{formatRelativeTime(app.updated_at)}</dd>
                    </div>
                    <div>
                      <dt className="text-subtle">登录用途</dt>
                      <dd className="mt-0.5 text-ink">{app.use_for_login ? '是' : '否'}</dd>
                    </div>
                  </dl>

                  {boundAgents.length === 0 ? (
                    <InlineAlert tone="warning" className="mt-3">
                      未绑定 Agent 时机器人不会启动
                    </InlineAlert>
                  ) : null}

                  {app.status === 'error' && app.status_detail ? (
                    <InlineAlert tone="danger" className="mt-3">
                      {app.status_detail}
                    </InlineAlert>
                  ) : null}

                  <details className="group mt-3 border-t border-line pt-3">
                    <summary className="flex cursor-pointer list-none items-center gap-1.5 text-xs font-medium text-muted transition-colors hover:text-ink [&::-webkit-details-marker]:hidden">
                      <ChevronDown
                        aria-hidden
                        className="h-3.5 w-3.5 transition-transform group-open:rotate-180"
                      />
                      配置清单与连接操作
                    </summary>
                    <div className="mt-3">
                      <LarkSetupChecklist
                        app={app}
                        pendingAction={pendingAction}
                        onAction={(action) => actionMutation.mutate({ id: app.id, action })}
                      />
                    </div>
                  </details>
                </article>
              )
            })}
          </div>
        )}
      </div>

      <LarkAppDialog
        open={dialogOpen}
        onOpenChange={setDialogOpen}
        app={editing}
        agents={agents}
      />

      <ConfirmDialog
        open={Boolean(deleteTarget)}
        onOpenChange={(open) => {
          if (!open) setDeleteTarget(null)
        }}
        title="删除飞书应用"
        description={`确定删除「${deleteTarget?.name ?? ''}」吗？长连接会立即断开，使用该应用登录的入口也会失效。`}
        confirmLabel="删除应用"
        destructive
        loading={deleteMutation.isPending}
        onConfirm={() => {
          if (deleteTarget) deleteMutation.mutate(deleteTarget)
        }}
      />
    </PageScroll>
  )
}

export default function LarkAppsPage() {
  return (
    <AdminGate>
      <LarkAppsContent />
    </AdminGate>
  )
}
