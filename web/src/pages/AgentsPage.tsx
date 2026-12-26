import { useMemo, useState } from 'react'
import { Link } from 'react-router-dom'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import {
  Bot,
  ExternalLink,
  Link2,
  Pencil,
  Plus,
  RefreshCw,
  RotateCcw,
  Search,
  Trash2,
} from 'lucide-react'
import { apiRequest, describeApiError, toApiError } from '../lib/api'
import { queryKeys } from '../lib/query-keys'
import { agentListSchema, agentSchema, type Agent } from '../lib/schemas'
import { formatRelativeTime } from '../lib/format'
import { agentSourceBadge, agentStatus, authTypeLabel } from '../lib/labels'
import { useCurrentUser } from '../hooks/use-me'
import { AgentDialog } from '../components/agents/AgentDialog'
import { Badge, StatusBadge } from '../components/ui/Badge'
import { Button } from '../components/ui/Button'
import { ConfirmDialog } from '../components/ui/Dialog'
import { EmptyState, ErrorState, InlineAlert, Skeleton } from '../components/ui/Feedback'
import { Input, Select } from '../components/ui/Field'
import { PageHeader, PageScroll, TableWrap } from '../components/ui/Surface'
import { useToast } from '../components/ui/Toast'
import { Tooltip } from '../components/ui/Tooltip'

const STATUS_OPTIONS = [
  { value: 'all', label: '全部状态' },
  { value: 'online', label: '在线' },
  { value: 'offline', label: '离线' },
  { value: 'error', label: '异常' },
  { value: 'unknown', label: '未知' },
]

export default function AgentsPage() {
  const { isAdmin } = useCurrentUser()
  const queryClient = useQueryClient()
  const { notify } = useToast()

  const [search, setSearch] = useState('')
  const [status, setStatus] = useState('all')
  const [dialogOpen, setDialogOpen] = useState(false)
  const [editing, setEditing] = useState<Agent | null>(null)
  const [deleteTarget, setDeleteTarget] = useState<Agent | null>(null)

  const agentsQuery = useQuery({
    queryKey: queryKeys.agents,
    queryFn: ({ signal }) => apiRequest('/api/agents', { schema: agentListSchema, signal }),
  })

  const refreshMutation = useMutation({
    mutationFn: (agent: Agent) =>
      apiRequest(`/api/agents/${encodeURIComponent(agent.id)}/refresh`, {
        method: 'POST',
        schema: agentSchema,
      }),
    onSuccess: (agent) => {
      void queryClient.invalidateQueries({ queryKey: queryKeys.agents })
      void queryClient.invalidateQueries({ queryKey: queryKeys.agent(agent.id) })
      notify({
        title: 'Agent Card 已刷新',
        description:
          agent.status === 'error'
            ? agent.status_detail || '解析失败，请检查 URL 与认证配置'
            : `当前状态：${agentStatus(agent.status).label}`,
        variant: agent.status === 'error' ? 'error' : 'success',
      })
    },
    onError: (error) => {
      notify({ title: '刷新失败', description: describeApiError(error), variant: 'error' })
    },
  })

  const deleteMutation = useMutation({
    mutationFn: (agent: Agent) =>
      apiRequest<null>(`/api/agents/${encodeURIComponent(agent.id)}`, {
        method: 'DELETE',
        query: { cascade: true },
      }),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: queryKeys.agents })
      setDeleteTarget(null)
      notify({ title: 'Agent 已删除', variant: 'success' })
    },
    onError: (error) => {
      notify({ title: '删除失败', description: describeApiError(error), variant: 'error' })
    },
  })

  const agents = useMemo(() => agentsQuery.data ?? [], [agentsQuery.data])

  const filtered = useMemo(() => {
    const keyword = search.trim().toLowerCase()
    return agents.filter((agent) => {
      if (status !== 'all' && agent.status !== status) return false
      if (!keyword) return true
      return `${agent.name} ${agent.url} ${agent.description}`.toLowerCase().includes(keyword)
    })
  }, [agents, search, status])

  return (
    <PageScroll>
      <PageHeader
        title="Agents"
        description="通过 URL 注册 A2A Agent，解析 Agent Card 并管理关联的 MCP Server。"
        actions={
          <>
            <Button
              variant="secondary"
              onClick={() => void agentsQuery.refetch()}
              loading={agentsQuery.isFetching && !agentsQuery.isPending}
            >
              <RotateCcw aria-hidden className="h-4 w-4" />
              刷新列表
            </Button>
            {isAdmin ? (
              <Button
                variant="primary"
                onClick={() => {
                  setEditing(null)
                  setDialogOpen(true)
                }}
              >
                <Plus aria-hidden className="h-4 w-4" />
                添加 Agent
              </Button>
            ) : null}
          </>
        }
      />

      <div className="mt-5 flex flex-wrap items-center gap-2">
        <div className="relative min-w-56 flex-1 sm:max-w-xs">
          <Search
            aria-hidden
            className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-subtle"
          />
          <Input
            type="search"
            value={search}
            onChange={(event) => setSearch(event.target.value)}
            placeholder="搜索名称、描述或 URL"
            aria-label="搜索 Agent"
            className="pl-8"
          />
        </div>
        <Select
          aria-label="按状态筛选"
          value={status}
          onChange={(event) => setStatus(event.target.value)}
          options={STATUS_OPTIONS}
          className="w-36"
        />
        <p className="text-xs text-subtle">
          共 {agents.length} 个 Agent
          {filtered.length !== agents.length ? `，筛选出 ${filtered.length} 个` : ''}
        </p>
      </div>

      <div className="mt-4">
        {agentsQuery.isPending ? (
          <div className="surface-card divide-y divide-line">
            {Array.from({ length: 4 }, (_, index) => (
              <div key={index} className="flex items-center gap-3 p-4">
                <Skeleton className="h-9 w-9 rounded-lg" />
                <div className="flex-1 space-y-2">
                  <Skeleton className="h-3.5 w-1/3" />
                  <Skeleton className="h-3 w-2/3" />
                </div>
                <Skeleton className="h-6 w-16" />
              </div>
            ))}
          </div>
        ) : agentsQuery.isError ? (
          <ErrorState
            title="无法加载 Agents"
            message={toApiError(agentsQuery.error).message}
            traceId={toApiError(agentsQuery.error).traceId}
            onRetry={() => void agentsQuery.refetch()}
          />
        ) : agents.length === 0 ? (
          <div className="surface-card">
            <EmptyState
              icon={Bot}
              title="还没有注册 Agent"
              description={
                isAdmin
                  ? '添加一个 A2A Agent URL，Hub 会解析 Agent Card、技能与接口。'
                  : '管理员尚未注册 Agent。添加后即可在这里查看并发起对话。'
              }
              action={
                isAdmin ? (
                  <Button
                    variant="primary"
                    onClick={() => {
                      setEditing(null)
                      setDialogOpen(true)
                    }}
                  >
                    <Plus aria-hidden className="h-4 w-4" />
                    添加第一个 Agent
                  </Button>
                ) : undefined
              }
            />
          </div>
        ) : filtered.length === 0 ? (
          <div className="surface-card">
            <EmptyState
              icon={Search}
              title="没有匹配的 Agent"
              description="尝试调整搜索关键词或状态筛选。"
            />
          </div>
        ) : (
          <TableWrap label="Agent 列表">
            <table className="table-shell">
              <thead>
                <tr>
                  <th scope="col">Agent</th>
                  <th scope="col" className="hidden md:table-cell">URL</th>
                  <th scope="col">状态</th>
                  <th scope="col" className="hidden lg:table-cell">认证</th>
                  <th scope="col" className="hidden lg:table-cell">技能</th>
                  <th scope="col" className="hidden xl:table-cell">MCP</th>
                  <th scope="col" className="hidden sm:table-cell">更新</th>
                  <th scope="col" className="text-right">操作</th>
                </tr>
              </thead>
              <tbody>
                {filtered.map((agent) => {
                  const statusInfo = agentStatus(agent.status)
                  const sourceBadge = agent.source ? agentSourceBadge(agent.source) : null
                  const refreshing =
                    refreshMutation.isPending && refreshMutation.variables?.id === agent.id
                  return (
                    <tr key={agent.id}>
                      <td>
                        <div className="flex min-w-0 items-center gap-2.5">
                          <span
                            aria-hidden
                            className="hidden h-8 w-8 shrink-0 items-center justify-center rounded-lg bg-accent-soft text-accent sm:flex"
                          >
                            <Bot className="h-4 w-4" />
                          </span>
                          <div className="min-w-0">
                            <Link
                              to={`/agents/${encodeURIComponent(agent.id)}`}
                              className="block max-w-40 truncate font-medium text-ink hover:text-accent focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent sm:max-w-52"
                            >
                              {agent.name || '未命名 Agent'}
                            </Link>
                            <p className="max-w-40 truncate text-xs text-muted sm:max-w-52">
                              {agent.description || agent.status_detail || '—'}
                            </p>
                            {agent.source ? (
                              <Badge
                                variant={sourceBadge?.variant === 'warning' ? 'warning' : 'outline'}
                                className="mt-1"
                                title={agent.source.ref ? `来源：${agent.source.ref}` : undefined}
                              >
                                <Link2 aria-hidden className="h-3 w-3" />
                                {agent.source.name || 'kagent'}
                                {sourceBadge?.label === '源端已不存在' ? ` · ${sourceBadge.label}` : ''}
                              </Badge>
                            ) : null}
                          </div>
                        </div>
                      </td>
                      <td className="hidden max-w-44 md:table-cell">
                        <a
                          href={agent.url}
                          target="_blank"
                          rel="noreferrer noopener"
                          className="inline-flex max-w-44 items-center gap-1 truncate font-mono text-xs text-muted hover:text-accent"
                          title={agent.url}
                        >
                          <span className="truncate">{agent.url}</span>
                          <ExternalLink aria-hidden className="h-3 w-3 shrink-0" />
                        </a>
                      </td>
                      <td>
                        <div className="flex flex-wrap items-center gap-1.5">
                          <StatusBadge label={statusInfo.label} variant={statusInfo.variant} />
                          {agent.access_mode === 'restricted' ? (
                            <Badge variant="warning" title="仅白名单用户可用">
                              受限
                            </Badge>
                          ) : null}
                        </div>
                        {agent.status === 'error' && agent.status_detail ? (
                          <p className="mt-1 hidden max-w-40 truncate text-xs text-danger sm:block" title={agent.status_detail}>
                            {agent.status_detail}
                          </p>
                        ) : null}
                      </td>
                      <td className="hidden whitespace-nowrap lg:table-cell">
                        <span className="text-xs text-muted">
                          {authTypeLabel(agent.auth_type, agent.auth_header_name)}
                        </span>
                        {agent.has_auth ? (
                          <span
                            title="凭据已配置"
                            className="ml-1.5 inline-block h-1.5 w-1.5 rounded-full bg-success align-middle"
                          >
                            <span className="sr-only">凭据已配置</span>
                          </span>
                        ) : null}
                      </td>
                      <td className="hidden lg:table-cell">
                        <span className="text-xs text-muted">{agent.skills.length}</span>
                      </td>
                      <td className="hidden xl:table-cell">
                        <span className="text-xs text-muted">{agent.mcp_server_count}</span>
                      </td>
                      <td className="hidden whitespace-nowrap text-xs text-muted sm:table-cell">
                        {formatRelativeTime(agent.updated_at)}
                      </td>
                      <td>
                        <div className="flex items-center justify-end gap-0.5">
                          {isAdmin ? (
                            <>
                              <Tooltip label={refreshing ? '正在刷新' : '刷新 Agent Card'}>
                                <Button
                                  variant="ghost"
                                  size="icon-sm"
                                  aria-label={`刷新 ${agent.name} 的 Agent Card`}
                                  className="hidden sm:inline-flex"
                                  onClick={() => refreshMutation.mutate(agent)}
                                  disabled={refreshing}
                                >
                                  <RefreshCw
                                    aria-hidden
                                    className={`h-3.5 w-3.5 ${refreshing ? 'animate-spin' : ''}`}
                                  />
                                </Button>
                              </Tooltip>
                              <Tooltip label="编辑">
                                <Button
                                  variant="ghost"
                                  size="icon-sm"
                                  aria-label={`编辑 ${agent.name}`}
                                  onClick={() => {
                                    setEditing(agent)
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
                                  aria-label={`删除 ${agent.name}`}
                                  className="hover:bg-danger-soft hover:text-danger"
                                  onClick={() => setDeleteTarget(agent)}
                                >
                                  <Trash2 aria-hidden className="h-3.5 w-3.5" />
                                </Button>
                              </Tooltip>
                            </>
                          ) : (
                            <Link
                              to={`/agents/${encodeURIComponent(agent.id)}`}
                              className="text-xs font-medium text-accent hover:text-accent-strong"
                            >
                              查看
                            </Link>
                          )}
                        </div>
                      </td>
                    </tr>
                  )
                })}
              </tbody>
            </table>
          </TableWrap>
        )}
      </div>

      {!isAdmin && agentsQuery.data ? (
        <InlineAlert tone="info" className="mt-4">
          普通成员可以浏览 Agent 目录与卡片；添加、编辑、刷新和删除需要管理员权限。
        </InlineAlert>
      ) : null}

      <AgentDialog open={dialogOpen} onOpenChange={setDialogOpen} agent={editing} />

      <ConfirmDialog
        open={Boolean(deleteTarget)}
        onOpenChange={(open) => {
          if (!open) setDeleteTarget(null)
        }}
        title="删除 Agent"
        description={`确定删除「${deleteTarget?.name ?? ''}」吗？该 Agent、关联的 MCP Server 及其历史会话/消息都会被级联删除，且无法恢复。`}
        confirmLabel="删除 Agent"
        destructive
        loading={deleteMutation.isPending}
        onConfirm={() => {
          if (deleteTarget) deleteMutation.mutate(deleteTarget)
        }}
      />
    </PageScroll>
  )
}
