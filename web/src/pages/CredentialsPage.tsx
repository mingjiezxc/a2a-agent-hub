import { useMemo, useState } from 'react'
import { Link } from 'react-router-dom'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { KeyRound, Plus, RotateCcw, ShieldCheck, Trash2 } from 'lucide-react'
import { apiRequest, describeApiError, toApiError } from '../lib/api'
import { queryKeys } from '../lib/query-keys'
import {
  agentListSchema,
  credentialListSchema,
  type Agent,
  type CreatedCredential,
  type Credential,
} from '../lib/schemas'
import { formatDateTime, formatRelativeTime } from '../lib/format'
import { CREDENTIAL_SCOPE_OPTIONS } from '../lib/labels'
import { absoluteURL } from '../lib/local-config'
import { CredentialDialog } from '../components/credentials/CredentialDialog'
import { TokenRevealDialog } from '../components/credentials/TokenRevealDialog'
import { Badge, StatusBadge, type BadgeProps } from '../components/ui/Badge'
import { Button } from '../components/ui/Button'
import { CopyableValue } from '../components/ui/Copy'
import { ConfirmDialog } from '../components/ui/Dialog'
import { EmptyState, ErrorState, Skeleton } from '../components/ui/Feedback'
import { PageHeader, PageScroll, SectionHeader, TableWrap } from '../components/ui/Surface'
import { useToast } from '../components/ui/Toast'
import { Tooltip } from '../components/ui/Tooltip'

function credentialState(credential: Credential): {
  label: string
  variant: NonNullable<BadgeProps['variant']>
} {
  if (credential.revoked_at) return { label: '已撤销', variant: 'neutral' }
  if (credential.expires_at && new Date(credential.expires_at).getTime() < Date.now()) {
    return { label: '已过期', variant: 'warning' }
  }
  return { label: '有效', variant: 'success' }
}

export default function CredentialsPage() {
  const queryClient = useQueryClient()
  const { notify } = useToast()
  const [dialogOpen, setDialogOpen] = useState(false)
  const [revealed, setRevealed] = useState<CreatedCredential | null>(null)
  const [revokeTarget, setRevokeTarget] = useState<Credential | null>(null)

  const credentialsQuery = useQuery({
    queryKey: queryKeys.credentials,
    queryFn: ({ signal }) =>
      apiRequest('/api/credentials', { schema: credentialListSchema, signal }),
  })

  const agentsQuery = useQuery({
    queryKey: queryKeys.agents,
    queryFn: ({ signal }) => apiRequest('/api/agents', { schema: agentListSchema, signal }),
  })

  const revokeMutation = useMutation({
    mutationFn: (credential: Credential) =>
      apiRequest<null>(`/api/credentials/${encodeURIComponent(credential.id)}`, {
        method: 'DELETE',
      }),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: queryKeys.credentials })
      setRevokeTarget(null)
      notify({ title: '访问令牌已撤销', variant: 'success' })
    },
    onError: (error) => {
      notify({ title: '撤销失败', description: describeApiError(error), variant: 'error' })
    },
  })

  const agents = useMemo(() => agentsQuery.data ?? [], [agentsQuery.data])
  const credentials = credentialsQuery.data ?? []
  const agentsById = useMemo(() => {
    const map = new Map<string, Agent>()
    for (const agent of agents) map.set(agent.id, agent)
    return map
  }, [agents])

  const mcpEndpoint = absoluteURL('/mcp')
  const activeCount = credentials.filter((credential) => !credential.revoked_at).length

  function agentScopeLabel(credential: Credential): string {
    if (credential.agent_ids.length === 0) return '全部 Agent'
    const names = credential.agent_ids.map(
      (id) => agentsById.get(id)?.name || id,
    )
    if (names.length <= 2) return names.join('、')
    return `${names.slice(0, 2).join('、')} 等 ${names.length} 个`
  }

  return (
    <PageScroll>
      <PageHeader
        title="访问令牌"
        description="签发个人访问令牌（PAT），让任意 MCP 客户端通过 Hub 调用 Agent 与上游 MCP 工具。"
        actions={
          <>
            <Button
              variant="secondary"
              onClick={() => void credentialsQuery.refetch()}
              loading={credentialsQuery.isFetching && !credentialsQuery.isPending}
            >
              <RotateCcw aria-hidden className="h-4 w-4" />
              刷新
            </Button>
            <Button variant="primary" onClick={() => setDialogOpen(true)}>
              <Plus aria-hidden className="h-4 w-4" />
              创建令牌
            </Button>
          </>
        }
      />

      <section className="surface-card mt-4 p-4">
        <SectionHeader
          title="MCP 接入"
          description="将以下端点和令牌配置到 Claude、Cursor 或其他 MCP 客户端。"
          icon={KeyRound}
        />
        <div className="mt-3 grid gap-4 md:grid-cols-2">
          <div>
            <p className="text-xs text-subtle">MCP Endpoint（Streamable HTTP）</p>
            <div className="mt-1">
              <CopyableValue value={mcpEndpoint} label="复制 MCP 端点" size="md" />
            </div>
            <p className="mt-3 text-xs text-subtle">认证 Header</p>
            <pre
              tabIndex={0}
              role="region"
              aria-label="认证 Header 示例"
              className="token-value mt-1 overflow-x-auto px-3 py-2 text-xs"
            >
{`Authorization: Bearer ahub_<prefix>_<secret>`}
            </pre>
          </div>
          <div className="rounded-lg border border-line bg-surface-muted/40 p-3">
            <p className="flex items-center gap-1.5 text-xs font-medium text-ink">
              <ShieldCheck aria-hidden className="h-3.5 w-3.5 text-success" />
              使用建议
            </p>
            <ul className="mt-1.5 list-disc space-y-1 pl-4 text-xs leading-5 text-muted">
              <li>为每个客户端单独签发令牌，便于按需撤销。</li>
              <li>只勾选需要的能力；调用上游 MCP 工具需包含 mcp:tools。</li>
              <li>当前共 {activeCount} 个未撤销令牌。令牌丢失后无法找回，请撤销后重建。</li>
            </ul>
            <p className="mt-2 text-xs text-subtle">
              更多 Agent 配置见 <Link to="/agents" className="text-accent hover:text-accent-strong">Agents</Link>。
            </p>
          </div>
        </div>
      </section>

      <div className="mt-4">
        {credentialsQuery.isPending ? (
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
        ) : credentialsQuery.isError ? (
          <ErrorState
            title="无法加载访问令牌"
            message={toApiError(credentialsQuery.error).message}
            traceId={toApiError(credentialsQuery.error).traceId}
            onRetry={() => void credentialsQuery.refetch()}
          />
        ) : credentials.length === 0 ? (
          <div className="surface-card">
            <EmptyState
              icon={KeyRound}
              title="还没有访问令牌"
              description="创建一个令牌，把 Hub 暴露的 MCP 端点接入你的 AI 客户端。"
              action={
                <Button variant="primary" onClick={() => setDialogOpen(true)}>
                  <Plus aria-hidden className="h-4 w-4" />
                  创建第一个令牌
                </Button>
              }
            />
          </div>
        ) : (
          <TableWrap label="访问令牌列表">
            <table className="table-shell">
              <thead>
                <tr>
                  <th scope="col">名称</th>
                  <th scope="col" className="hidden sm:table-cell">前缀</th>
                  <th scope="col" className="hidden lg:table-cell">权限</th>
                  <th scope="col" className="hidden xl:table-cell">Agent 范围</th>
                  <th scope="col" className="hidden md:table-cell">创建</th>
                  <th scope="col">状态</th>
                  <th scope="col" className="hidden lg:table-cell">最近使用</th>
                  <th scope="col" className="text-right">操作</th>
                </tr>
              </thead>
              <tbody>
                {credentials.map((credential) => {
                  const state = credentialState(credential)
                  return (
                    <tr key={credential.id}>
                      <td>
                        <p className="font-medium text-ink">{credential.name || '未命名令牌'}</p>
                        <p className="mt-0.5 text-xs text-subtle">{formatDateTime(credential.created_at)}</p>
                      </td>
                      <td className="hidden sm:table-cell">
                        <code className="font-mono text-xs text-muted">{credential.prefix}…</code>
                      </td>
                      <td className="hidden lg:table-cell">
                        <div className="flex max-w-64 flex-wrap gap-1">
                          {credential.scopes.map((scope) => (
                            <Badge key={scope} variant="outline" className="font-mono">
                              {scope}
                            </Badge>
                          ))}
                        </div>
                      </td>
                      <td className="hidden max-w-48 xl:table-cell">
                        <span className="text-xs text-muted">{agentScopeLabel(credential)}</span>
                      </td>
                      <td className="hidden whitespace-nowrap text-xs text-muted md:table-cell">
                        {formatRelativeTime(credential.created_at)}
                      </td>
                      <td>
                        <StatusBadge label={state.label} variant={state.variant} />
                        <p className="mt-1 text-xs text-subtle">
                          {credential.expires_at
                            ? `至 ${formatDateTime(credential.expires_at)}`
                            : '永不过期'}
                        </p>
                      </td>
                      <td className="hidden lg:table-cell">
                        <span className="text-xs text-muted">
                          {credential.last_used_at ? formatRelativeTime(credential.last_used_at) : '从未使用'}
                        </span>
                      </td>
                      <td>
                        <div className="flex justify-end">
                          {credential.revoked_at ? null : (
                            <Tooltip label="撤销令牌">
                              <Button
                                variant="ghost"
                                size="icon-sm"
                                aria-label={`撤销令牌 ${credential.name}`}
                                className="hover:bg-danger-soft hover:text-danger"
                                onClick={() => setRevokeTarget(credential)}
                              >
                                <Trash2 aria-hidden className="h-3.5 w-3.5" />
                              </Button>
                            </Tooltip>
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
        令牌权限：{CREDENTIAL_SCOPE_OPTIONS.map((scope) => scope.value).join('、')}。撤销操作立即生效。
      </p>

      <CredentialDialog
        open={dialogOpen}
        onOpenChange={setDialogOpen}
        agents={agents}
        onCreated={(credential) => setRevealed(credential)}
      />

      <TokenRevealDialog credential={revealed} onClose={() => setRevealed(null)} />

      <ConfirmDialog
        open={Boolean(revokeTarget)}
        onOpenChange={(open) => {
          if (!open) setRevokeTarget(null)
        }}
        title="撤销访问令牌"
        description={`确定撤销「${revokeTarget?.name ?? ''}」吗？使用该令牌的 MCP 客户端会立即失去访问权限，且无法恢复。`}
        confirmLabel="撤销令牌"
        destructive
        loading={revokeMutation.isPending}
        onConfirm={() => {
          if (revokeTarget) revokeMutation.mutate(revokeTarget)
        }}
      />
    </PageScroll>
  )
}
