import { useState } from 'react'
import { Link, useNavigate, useParams } from 'react-router-dom'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import {
  ArrowLeft,
  Check,
  ExternalLink,
  FileJson,
  Link2,
  Pencil,
  RefreshCw,
  Server,
  Sparkles,
  Trash2,
  X,
} from 'lucide-react'
import { apiRequest, describeApiError, toApiError } from '../lib/api'
import { queryKeys } from '../lib/query-keys'
import { agentDetailSchema, agentSchema, type AgentDetail } from '../lib/schemas'
import { formatDateTime } from '../lib/format'
import { agentSourceBadge, agentStatus, authTypeLabel, toolSource } from '../lib/labels'
import { kubeAssociationPath } from '../lib/kube'
import { useCurrentUser } from '../hooks/use-me'
import { AgentAccessPanel } from '../components/agents/AgentAccessPanel'
import { A2ACLIPanel } from '../components/agents/A2ACLIPanel'
import { AgentDialog } from '../components/agents/AgentDialog'
import { McpServersPanel } from '../components/agents/McpServersPanel'
import { KagentPanel } from '../components/kagent/KagentPanel'
import { Badge, StatusBadge } from '../components/ui/Badge'
import { Button } from '../components/ui/Button'
import { ConfirmDialog } from '../components/ui/Dialog'
import { CopyableValue } from '../components/ui/Copy'
import { ErrorState, InlineAlert, Skeleton } from '../components/ui/Feedback'
import { KeyValue, PageScroll, SectionHeader, TableWrap } from '../components/ui/Surface'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '../components/ui/Tabs'
import { useToast } from '../components/ui/Toast'

function CapabilityRow({ label, enabled }: { label: string; enabled: boolean }) {
  return (
    <div className="flex items-center justify-between gap-2 py-1.5">
      <span className="text-xs text-muted">{label}</span>
      {enabled ? (
        <Badge variant="success">
          <Check aria-hidden className="h-3 w-3" />
          支持
        </Badge>
      ) : (
        <Badge variant="neutral">
          <X aria-hidden className="h-3 w-3" />
          不支持
        </Badge>
      )}
    </div>
  )
}

export default function AgentDetailPage() {
  const { agentId = '' } = useParams()
  const navigate = useNavigate()
  const queryClient = useQueryClient()
  const { notify } = useToast()
  const { isAdmin } = useCurrentUser()

  const [editOpen, setEditOpen] = useState(false)
  const [deleteOpen, setDeleteOpen] = useState(false)

  const agentQuery = useQuery({
    queryKey: queryKeys.agent(agentId),
    queryFn: ({ signal }) =>
      apiRequest(`/api/agents/${encodeURIComponent(agentId)}`, {
        schema: agentDetailSchema,
        signal,
      }),
    enabled: Boolean(agentId),
    retry: false,
  })

  const refreshMutation = useMutation({
    mutationFn: () =>
      apiRequest(`/api/agents/${encodeURIComponent(agentId)}/refresh`, {
        method: 'POST',
        schema: agentSchema,
      }),
    onSuccess: (agent) => {
      void queryClient.invalidateQueries({ queryKey: queryKeys.agent(agentId) })
      void queryClient.invalidateQueries({ queryKey: queryKeys.agents })
      notify({
        title: 'Agent Card 已刷新',
        description:
          agent.status === 'error'
            ? agent.status_detail || '解析失败'
            : `当前状态：${agentStatus(agent.status).label}`,
        variant: agent.status === 'error' ? 'error' : 'success',
      })
    },
    onError: (error) => {
      notify({ title: '刷新失败', description: describeApiError(error), variant: 'error' })
    },
  })

  const deleteMutation = useMutation({
    mutationFn: () =>
      apiRequest<null>(`/api/agents/${encodeURIComponent(agentId)}`, {
        method: 'DELETE',
        query: { cascade: true },
      }),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: queryKeys.agents })
      notify({ title: 'Agent 已删除', variant: 'success' })
      navigate('/agents', { replace: true })
    },
    onError: (error) => {
      notify({ title: '删除失败', description: describeApiError(error), variant: 'error' })
    },
  })

  if (!agentId) {
    return (
      <PageScroll>
        <ErrorState title="Agent 不存在" message="缺少 Agent ID。" />
      </PageScroll>
    )
  }

  if (agentQuery.isPending) {
    return (
      <PageScroll>
        <div className="space-y-4">
          <Skeleton className="h-5 w-24" />
          <div className="flex items-center gap-4">
            <Skeleton className="h-12 w-12 rounded-xl" />
            <div className="space-y-2">
              <Skeleton className="h-5 w-56" />
              <Skeleton className="h-3 w-80" />
            </div>
          </div>
          <div className="grid gap-4 lg:grid-cols-3">
            <Skeleton className="h-64 lg:col-span-2" />
            <Skeleton className="h-64" />
          </div>
        </div>
      </PageScroll>
    )
  }

  if (agentQuery.isError) {
    const error = toApiError(agentQuery.error)
    return (
      <PageScroll>
        <div className="mx-auto max-w-xl space-y-3">
          <ErrorState
            title={error.isNotFound ? 'Agent 不存在' : '无法加载 Agent'}
            message={error.message}
            traceId={error.traceId}
            onRetry={error.isNotFound ? undefined : () => void agentQuery.refetch()}
          />
          <Link
            to="/agents"
            className="mx-auto flex w-fit items-center gap-1 text-xs text-accent hover:text-accent-strong"
          >
            <ArrowLeft aria-hidden className="h-3.5 w-3.5" />
            返回 Agents
          </Link>
        </div>
      </PageScroll>
    )
  }

  const agent: AgentDetail = agentQuery.data
  const statusInfo = agentStatus(agent.status)
  const sourceBadge = agent.source ? agentSourceBadge(agent.source) : null
  const capabilities = agent.capabilities

  return (
    <PageScroll>
      <Link
        to="/agents"
        className="mb-3 inline-flex items-center gap-1 text-xs text-muted hover:text-ink"
      >
        <ArrowLeft aria-hidden className="h-3.5 w-3.5" />
        返回 Agents
      </Link>

      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="flex min-w-0 items-start gap-3">
          <span
            aria-hidden
            className="flex h-11 w-11 shrink-0 items-center justify-center rounded-xl bg-accent-soft text-accent"
          >
            <Sparkles className="h-5 w-5" />
          </span>
          <div className="min-w-0">
            <div className="flex flex-wrap items-center gap-2">
              <h1 className="text-xl font-semibold tracking-tight text-ink">
                {agent.name || '未命名 Agent'}
              </h1>
              <StatusBadge label={statusInfo.label} variant={statusInfo.variant} />
              {agent.mcp_server_count > 0 ? (
                <Badge variant="outline">
                  <Server aria-hidden className="h-3 w-3" />
                  {agent.mcp_server_count} MCP
                </Badge>
              ) : null}
            </div>
            <p className="mt-1 max-w-2xl text-sm leading-6 text-muted">
              {agent.description || '该 Agent 未提供描述。'}
            </p>
            <a
              href={agent.url}
              target="_blank"
              rel="noreferrer noopener"
              className="mt-1 inline-flex max-w-xl items-center gap-1 truncate font-mono text-xs text-accent hover:text-accent-strong"
            >
              <span className="truncate">{agent.url}</span>
              <ExternalLink aria-hidden className="h-3 w-3 shrink-0" />
            </a>
          </div>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          {isAdmin ? (
            <>
              <Button
                variant="secondary"
                size="sm"
                onClick={() => refreshMutation.mutate()}
                loading={refreshMutation.isPending}
              >
                <RefreshCw aria-hidden className="h-3.5 w-3.5" />
                刷新卡片
              </Button>
              <Button variant="secondary" size="sm" onClick={() => setEditOpen(true)}>
                <Pencil aria-hidden className="h-3.5 w-3.5" />
                编辑
              </Button>
              <Button
                variant="ghost"
                size="sm"
                className="text-danger hover:bg-danger-soft hover:text-danger"
                onClick={() => setDeleteOpen(true)}
              >
                <Trash2 aria-hidden className="h-3.5 w-3.5" />
                删除
              </Button>
            </>
          ) : null}
        </div>
      </div>

      {agent.status === 'error' && agent.status_detail ? (
        <InlineAlert tone="danger" title="Agent Card 解析失败" className="mt-4">
          {agent.status_detail}
        </InlineAlert>
      ) : null}

      <Tabs defaultValue="overview" className="mt-5">
        <TabsList>
          <TabsTrigger value="overview">概览</TabsTrigger>
          {isAdmin ? (
            <TabsTrigger value="mcp">
              MCP Servers
              {agent.mcp_server_count ? ` · ${agent.mcp_server_count}` : ''}
            </TabsTrigger>
          ) : null}
          {isAdmin && agent.source ? <TabsTrigger value="kagent">Kagent</TabsTrigger> : null}
          {isAdmin ? <TabsTrigger value="access">访问控制</TabsTrigger> : null}
          {isAdmin ? <TabsTrigger value="a2a-cli">A2A CLI</TabsTrigger> : null}
        </TabsList>

        <TabsContent value="overview" className="mt-4">
          <div className="grid gap-4 lg:grid-cols-3">
            <div className="space-y-4 lg:col-span-2">
              <section className="surface-card p-4">
                <SectionHeader title="技能" description="来自 Agent Card 的 skills 声明。" icon={Sparkles} />
                {agent.skills.length === 0 ? (
                  <p className="mt-3 text-xs text-subtle">Agent Card 未声明技能。</p>
                ) : (
                  <ul className="mt-3 grid gap-2 sm:grid-cols-2">
                    {agent.skills.map((skill) => (
                      <li key={skill.id || skill.name} className="rounded-lg border border-line bg-surface-muted/40 p-3">
                        <p className="text-sm font-medium text-ink">{skill.name || skill.id || '未命名技能'}</p>
                        {skill.id ? (
                          <p className="mt-0.5 font-mono text-xs text-subtle">{skill.id}</p>
                        ) : null}
                        {skill.description ? (
                          <p className="mt-1 text-xs leading-5 text-muted">{skill.description}</p>
                        ) : null}
                        {skill.tags.length ? (
                          <div className="mt-2 flex flex-wrap gap-1">
                            {skill.tags.map((tag) => (
                              <Badge key={tag} variant="outline">
                                {tag}
                              </Badge>
                            ))}
                          </div>
                        ) : null}
                      </li>
                    ))}
                  </ul>
                )}
              </section>

              <section className="surface-card p-4">
                <SectionHeader
                  title="接口"
                  description="Agent 对外暴露的传输接口（interfaces）。"
                />
                {agent.interfaces.length === 0 ? (
                  <p className="mt-3 text-xs text-subtle">Agent Card 未声明接口。</p>
                ) : (
                  <TableWrap label="Agent 接口列表" className="mt-3">
                    <table className="table-shell">
                      <thead>
                        <tr>
                          <th scope="col">URL</th>
                          <th scope="col">传输</th>
                          <th scope="col">协议版本</th>
                        </tr>
                      </thead>
                      <tbody>
                        {agent.interfaces.map((entry, index) => (
                          <tr key={`${entry.url}-${index}`}>
                            <td className="max-w-80">
                              <span className="block truncate font-mono text-xs text-muted" title={entry.url}>
                                {entry.url || '—'}
                              </span>
                            </td>
                            <td>
                              <Badge variant="outline">{entry.transport || '—'}</Badge>
                            </td>
                            <td className="text-xs text-muted">{entry.protocolVersion || '—'}</td>
                          </tr>
                        ))}
                      </tbody>
                    </table>
                  </TableWrap>
                )}
              </section>

              {agent.card !== undefined && agent.card !== null ? (
                <details className="surface-card group p-4">
                  <summary className="flex cursor-pointer list-none items-center gap-2 text-sm font-semibold text-ink [&::-webkit-details-marker]:hidden">
                    <FileJson aria-hidden className="h-4 w-4 text-accent" />
                    原始 Agent Card
                    <span className="ml-auto text-xs font-normal text-subtle group-open:hidden">展开</span>
                    <span className="ml-auto hidden text-xs font-normal text-subtle group-open:inline">收起</span>
                  </summary>
                  <pre
                    tabIndex={0}
                    role="region"
                    aria-label="Agent Card JSON"
                    className="scroll-elegant mt-3 max-h-96 overflow-auto rounded-lg border border-line bg-surface-muted p-3 font-mono text-xs leading-5 text-muted"
                  >
                    {JSON.stringify(agent.card, null, 2)}
                  </pre>
                </details>
              ) : null}
            </div>

            <div className="space-y-4">
              <section className="surface-card p-4">
                <SectionHeader title="能力" description="Agent Card capabilities。" />
                <div className="mt-2 divide-y divide-line">
                  <CapabilityRow label="流式输出" enabled={capabilities.streaming} />
                  <CapabilityRow label="推送通知" enabled={capabilities.pushNotifications} />
                  <CapabilityRow label="扩展 Agent Card" enabled={capabilities.extendedAgentCard} />
                </div>
              </section>

              <section className="surface-card space-y-3 p-4">
                <SectionHeader title="信息" />
                <KeyValue label="Agent ID">
                  <code className="font-mono text-xs text-muted">{agent.id}</code>
                </KeyValue>
                <KeyValue label="认证方式">
                  {authTypeLabel(agent.auth_type, agent.auth_header_name)}
                  {agent.has_auth ? (
                    <Badge variant="success" className="ml-1.5">
                      凭据已配置
                    </Badge>
                  ) : null}
                </KeyValue>
                <KeyValue label="协议 / 传输">
                  {[agent.protocol_version, agent.transport].filter(Boolean).join(' · ') || '—'}
                </KeyValue>
                <KeyValue label="Agent Card URL">
                  {agent.card_url ? (
                    <a
                      href={agent.card_url}
                      target="_blank"
                      rel="noreferrer noopener"
                      className="inline-flex max-w-full items-center gap-1 break-all text-xs text-accent hover:text-accent-strong"
                    >
                      {agent.card_url}
                      <ExternalLink aria-hidden className="h-3 w-3 shrink-0" />
                    </a>
                  ) : (
                    '—'
                  )}
                </KeyValue>
                <KeyValue label="工具来源">
                  <span className="text-xs text-muted">
                    {agent.mcp_server_count > 0
                      ? `${agent.mcp_server_count} 个 MCP Server · ${toolSource('mcp')}`
                      : '未关联 MCP Server'}
                  </span>
                </KeyValue>
                {agent.source ? (
                  <KeyValue label="来源">
                    <div className="flex flex-wrap items-center gap-1.5">
                      {isAdmin ? (
                        <Link
                          to={
                            agent.source.id
                              ? kubeAssociationPath(
                                  agent.source.kind || 'kagent',
                                  agent.source.id,
                                  agent.source.cluster_id,
                                )
                              : '/kube'
                          }
                          className="inline-flex items-center gap-1 text-xs text-accent hover:text-accent-strong"
                        >
                          <Link2 aria-hidden className="h-3 w-3" />
                          {agent.source.name || 'Kagent 关联'}
                        </Link>
                      ) : (
                        <span className="inline-flex items-center gap-1 text-xs text-muted">
                          <Link2 aria-hidden className="h-3 w-3" />
                          {agent.source.name || 'Kagent 关联'}
                        </span>
                      )}
                      <span className="break-all font-mono text-xs text-subtle">{agent.source.ref}</span>
                      {sourceBadge ? <Badge variant={sourceBadge.variant}>{sourceBadge.label}</Badge> : null}
                    </div>
                  </KeyValue>
                ) : null}
                <div className="grid grid-cols-2 gap-3 border-t border-line pt-3">
                  <KeyValue label="创建时间">
                    <span className="text-xs">{formatDateTime(agent.created_at)}</span>
                  </KeyValue>
                  <KeyValue label="更新时间">
                    <span className="text-xs">{formatDateTime(agent.updated_at)}</span>
                  </KeyValue>
                  <KeyValue label="最近检查">
                    <span className="text-xs">{formatDateTime(agent.last_checked_at)}</span>
                  </KeyValue>
                  <KeyValue label="状态详情">
                    <span className="text-xs">{agent.status_detail || '—'}</span>
                  </KeyValue>
                </div>
                {agent.card_url ? (
                  <CopyableValue value={agent.card_url} label="复制 Card URL" />
                ) : null}
              </section>
            </div>
          </div>
        </TabsContent>

        {isAdmin ? (
          <TabsContent value="mcp" className="mt-4">
            <McpServersPanel agentId={agentId} />
          </TabsContent>
        ) : null}

        {isAdmin && agent.source ? (
          <TabsContent value="kagent" className="mt-4">
            {agent.kagent ? (
              <KagentPanel meta={agent.kagent} />
            ) : (
              <div className="surface-card p-6">
                <p className="text-sm font-medium text-ink">尚未同步到 kagent 元数据</p>
                <p className="mt-1 text-xs leading-5 text-muted">
                  在「Kube Admin」的 Kagent 关联页点击“刷新同步”，或等待后台同步完成后刷新本页。
                </p>
              </div>
            )}
          </TabsContent>
        ) : null}

        {isAdmin ? (
          <TabsContent value="access" className="mt-4">
            <AgentAccessPanel agentId={agentId} />
          </TabsContent>
        ) : null}

        {isAdmin ? (
          <TabsContent value="a2a-cli" className="mt-4">
            <A2ACLIPanel key={agentId} agentId={agentId} agentStatus={agent.status} />
          </TabsContent>
        ) : null}
      </Tabs>

      <AgentDialog open={editOpen} onOpenChange={setEditOpen} agent={agent} />

      <ConfirmDialog
        open={deleteOpen}
        onOpenChange={setDeleteOpen}
        title="删除 Agent"
        description={`确定删除「${agent.name}」吗？关联的 MCP Server、该 Agent 的历史会话与消息都会被级联删除，且无法恢复。`}
        confirmLabel="删除 Agent"
        destructive
        loading={deleteMutation.isPending}
        onConfirm={() => deleteMutation.mutate()}
      />
    </PageScroll>
  )
}
