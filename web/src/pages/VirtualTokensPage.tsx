import { useMemo, useState } from 'react'
import { Link } from 'react-router-dom'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Pencil, Plus, RotateCcw, ShieldCheck, Trash2, Webhook } from 'lucide-react'
import { apiRequest, describeApiError, toApiError } from '../lib/api'
import { queryKeys } from '../lib/query-keys'
import {
  agentListSchema,
  virtualTokenListSchema,
  type Agent,
  type CreatedVirtualToken,
  type VirtualToken,
} from '../lib/schemas'
import { formatDateTime, formatRelativeTime } from '../lib/format'
import { AdminGate } from '../components/layout/AuthStates'
import { VirtualTokenDialog } from '../components/virtual-tokens/VirtualTokenDialog'
import { VirtualTokenRevealDialog } from '../components/virtual-tokens/VirtualTokenRevealDialog'
import { StatusBadge, type BadgeProps } from '../components/ui/Badge'
import { Button } from '../components/ui/Button'
import { ConfirmDialog } from '../components/ui/Dialog'
import { EmptyState, ErrorState, Skeleton } from '../components/ui/Feedback'
import { PageHeader, PageScroll, SectionHeader, TableWrap } from '../components/ui/Surface'
import { useToast } from '../components/ui/Toast'
import { Tooltip } from '../components/ui/Tooltip'

function tokenState(token: VirtualToken): {
  label: string
  variant: NonNullable<BadgeProps['variant']>
} {
  if (token.revoked_at) return { label: '已撤销', variant: 'neutral' }
  return { label: '有效', variant: 'success' }
}

export default function VirtualTokensPage() {
  return (
    <AdminGate>
      <VirtualTokensContent />
    </AdminGate>
  )
}

function VirtualTokensContent() {
  const queryClient = useQueryClient()
  const { notify } = useToast()
  const [dialogOpen, setDialogOpen] = useState(false)
  const [editing, setEditing] = useState<VirtualToken | null>(null)
  const [revealed, setRevealed] = useState<CreatedVirtualToken | null>(null)
  const [revokeTarget, setRevokeTarget] = useState<VirtualToken | null>(null)

  const tokensQuery = useQuery({
    queryKey: queryKeys.virtualTokens,
    queryFn: ({ signal }) =>
      apiRequest('/api/virtual-tokens', { schema: virtualTokenListSchema, signal }),
  })
  const agentsQuery = useQuery({
    queryKey: queryKeys.agents,
    queryFn: ({ signal }) => apiRequest('/api/agents', { schema: agentListSchema, signal }),
  })

  const revokeMutation = useMutation({
    mutationFn: (token: VirtualToken) =>
      apiRequest<null>(`/api/virtual-tokens/${encodeURIComponent(token.id)}`, {
        method: 'DELETE',
      }),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: queryKeys.virtualTokens })
      setRevokeTarget(null)
      notify({ title: '虚拟令牌已撤销', variant: 'success' })
    },
    onError: (error) => {
      notify({ title: '撤销失败', description: describeApiError(error), variant: 'error' })
    },
  })

  const agents = useMemo(() => agentsQuery.data ?? [], [agentsQuery.data])
  const tokens = tokensQuery.data ?? []
  const agentsById = useMemo(() => {
    const map = new Map<string, Agent>()
    for (const agent of agents) map.set(agent.id, agent)
    return map
  }, [agents])
  const activeCount = tokens.filter((token) => !token.revoked_at).length

  function tokenAgentsLabel(token: VirtualToken): string {
    if (token.agent_ids.length === 0) return '未授权任何 Agent'
    const names = token.agent_ids.map((id) => agentsById.get(id)?.name || id)
    if (names.length <= 2) return names.join('、')
    return `${names.slice(0, 2).join('、')} 等 ${names.length} 个`
  }

  function openCreate() {
    setEditing(null)
    setDialogOpen(true)
  }

  function openEdit(token: VirtualToken) {
    setEditing(token)
    setDialogOpen(true)
  }

  function handleDialogOpenChange(open: boolean) {
    setDialogOpen(open)
    if (!open) setEditing(null)
  }

  const loading = tokensQuery.isPending || agentsQuery.isPending
  const loadError = tokensQuery.isError || agentsQuery.isError
  const errorObject = tokensQuery.error ?? agentsQuery.error

  return (
    <PageScroll>
      <PageHeader
        title="虚拟令牌"
        description="创建不属于任何个人管理员的本地认证令牌，为 Ops Webhook 按 Agent 授权调用 A2A 接口。"
        actions={
          <>
            <Button
              variant="secondary"
              onClick={() => {
                void tokensQuery.refetch()
                void agentsQuery.refetch()
              }}
              loading={(tokensQuery.isFetching || agentsQuery.isFetching) && !loading}
            >
              <RotateCcw aria-hidden className="h-4 w-4" />
              刷新
            </Button>
            <Button variant="primary" onClick={openCreate}>
              <Plus aria-hidden className="h-4 w-4" />
              创建虚拟令牌
            </Button>
          </>
        }
      />

      <section className="surface-card mt-4 p-4">
        <SectionHeader
          title="Ops / Webhook 接入"
          description="虚拟令牌复用现有 A2A 入站端点，不需要人工 ACL 或用户组授权。"
          icon={Webhook}
        />
        <div className="mt-3 grid gap-4 md:grid-cols-2">
          <div>
            <p className="text-xs text-subtle">认证 Header</p>
            <pre
              tabIndex={0}
              role="region"
              aria-label="认证 Header 示例"
              className="token-value mt-1 overflow-x-auto px-3 py-2 text-xs"
            >
{`Authorization: Bearer ahubvt_<prefix>_<secret>`}
            </pre>
            <p className="mt-3 text-xs text-subtle">A2A 端点（以已授权 Agent 为准）</p>
            <pre
              tabIndex={0}
              role="region"
              aria-label="A2A 端点示例"
              className="token-value mt-1 overflow-x-auto px-3 py-2 text-xs leading-5"
            >
{`GET  /a2a/agents/<agent-id>/.well-known/agent-card.json
POST /a2a/agents/<agent-id>/rpc`}
            </pre>
          </div>
          <div className="rounded-lg border border-line bg-surface-muted/40 p-3">
            <p className="flex items-center gap-1.5 text-xs font-medium text-ink">
              <ShieldCheck aria-hidden className="h-3.5 w-3.5 text-success" />
              权限边界
            </p>
            <ul className="mt-1.5 list-disc space-y-1 pl-4 text-xs leading-5 text-muted">
              <li>只可调用显式授权的 Agent，且该 Agent 必须开启 A2A CLI。</li>
              <li>不继承创建者或任何用户、用户组的 ACL，也不能访问控制台 API 或 MCP。</li>
              <li>当前共 {activeCount} 个有效令牌；授权修改与撤销对后续请求立即生效。</li>
            </ul>
            <p className="mt-2 text-xs text-subtle">
              A2A 开关在{' '}
              <Link to="/agents" className="text-accent hover:text-accent-strong">
                Agents
              </Link>{' '}
              的 Agent 详情页管理。
            </p>
          </div>
        </div>
      </section>

      <div className="mt-4">
        {loading ? (
          <div className="surface-card divide-y divide-line">
            {Array.from({ length: 3 }, (_, index) => (
              <div key={index} className="flex items-center gap-3 p-4">
                <Skeleton className="h-8 w-8 rounded-lg" />
                <div className="flex-1 space-y-2">
                  <Skeleton className="h-3.5 w-1/4" />
                  <Skeleton className="h-3 w-1/2" />
                </div>
                <Skeleton className="h-6 w-16" />
              </div>
            ))}
          </div>
        ) : loadError ? (
          <ErrorState
            title="无法加载虚拟令牌"
            message={toApiError(errorObject).message}
            traceId={toApiError(errorObject).traceId}
            onRetry={() => {
              void tokensQuery.refetch()
              void agentsQuery.refetch()
            }}
          />
        ) : tokens.length === 0 ? (
          <div className="surface-card">
            <EmptyState
              icon={Webhook}
              title="还没有虚拟令牌"
              description="创建一个虚拟令牌并授权 Agent，供 Ops Webhook 安全调用 A2A 接口。"
              action={
                <Button variant="primary" onClick={openCreate}>
                  <Plus aria-hidden className="h-4 w-4" />
                  创建第一个虚拟令牌
                </Button>
              }
            />
          </div>
        ) : (
          <TableWrap label="虚拟令牌列表">
            <table className="table-shell">
              <caption className="sr-only">虚拟令牌列表</caption>
              <thead>
                <tr>
                  <th scope="col">名称</th>
                  <th scope="col" className="hidden sm:table-cell">
                    前缀
                  </th>
                  <th scope="col" className="hidden md:table-cell">
                    授权 Agent
                  </th>
                  <th scope="col">状态</th>
                  <th scope="col" className="hidden lg:table-cell">
                    最近使用
                  </th>
                  <th scope="col" className="text-right">
                    操作
                  </th>
                </tr>
              </thead>
              <tbody>
                {tokens.map((token) => {
                  const state = tokenState(token)
                  return (
                    <tr key={token.id}>
                      <td>
                        <p className="font-medium text-ink">{token.name || '未命名令牌'}</p>
                        <p className="mt-0.5 text-xs text-subtle">{formatDateTime(token.created_at)}</p>
                      </td>
                      <td className="hidden sm:table-cell">
                        <code className="font-mono text-xs text-muted">{token.prefix}…</code>
                      </td>
                      <td className="hidden max-w-56 md:table-cell">
                        <span className="text-xs text-muted" title={tokenAgentsLabel(token)}>
                          {tokenAgentsLabel(token)}
                        </span>
                      </td>
                      <td>
                        <StatusBadge label={state.label} variant={state.variant} />
                        {token.revoked_at ? (
                          <p className="mt-1 whitespace-nowrap text-xs text-subtle">
                            {formatDateTime(token.revoked_at)}
                          </p>
                        ) : null}
                      </td>
                      <td className="hidden lg:table-cell">
                        <span className="text-xs text-muted">
                          {token.last_used_at
                            ? formatRelativeTime(token.last_used_at)
                            : '从未使用'}
                        </span>
                      </td>
                      <td>
                        <div className="flex justify-end gap-1">
                          {token.revoked_at ? null : (
                            <>
                              <Tooltip label="编辑名称与授权">
                                <Button
                                  variant="ghost"
                                  size="icon-sm"
                                  aria-label={`编辑虚拟令牌 ${token.name}`}
                                  onClick={() => openEdit(token)}
                                >
                                  <Pencil aria-hidden className="h-3.5 w-3.5" />
                                </Button>
                              </Tooltip>
                              <Tooltip label="撤销令牌">
                                <Button
                                  variant="ghost"
                                  size="icon-sm"
                                  aria-label={`撤销虚拟令牌 ${token.name}`}
                                  className="hover:bg-danger-soft hover:text-danger"
                                  onClick={() => setRevokeTarget(token)}
                                >
                                  <Trash2 aria-hidden className="h-3.5 w-3.5" />
                                </Button>
                              </Tooltip>
                            </>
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

      <p className="mt-3 text-xs leading-5 text-subtle">
        虚拟令牌固定拥有 A2A 所需的 agents:read、chat:write、tasks:read 能力，仅作用于上方授权的
        Agent。撤销后新请求立即失败，历史会话与任务记录保留。
      </p>

      <VirtualTokenDialog
        open={dialogOpen}
        onOpenChange={handleDialogOpenChange}
        token={editing}
        agents={agents}
        onCreated={(created) => setRevealed(created)}
      />

      <VirtualTokenRevealDialog
        credential={revealed}
        agents={agents}
        onClose={() => setRevealed(null)}
      />

      <ConfirmDialog
        open={Boolean(revokeTarget)}
        onOpenChange={(open) => {
          if (!open) setRevokeTarget(null)
        }}
        title="撤销虚拟令牌"
        description={`确定撤销「${revokeTarget?.name ?? ''}」吗？使用该令牌的 Ops Webhook 请求会立即失败，且无法恢复。已签发的会话与任务记录会保留。`}
        confirmLabel="撤销虚拟令牌"
        destructive
        loading={revokeMutation.isPending}
        onConfirm={() => {
          if (revokeTarget) revokeMutation.mutate(revokeTarget)
        }}
      />
    </PageScroll>
  )
}
