import { useMemo, useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Save, Search, ShieldCheck, X } from 'lucide-react'
import { apiRequest, describeApiError, toApiError } from '../../lib/api'
import { queryKeys } from '../../lib/query-keys'
import {
  agentAccessSchema,
  type AgentAccess,
  type GroupBrief,
  type UserSummary,
} from '../../lib/schemas'
import { useUsersQuery } from '../../hooks/use-users'
import { cn } from '../../lib/utils'
import { GroupListSection } from './GroupListSection'
import { Badge } from '../ui/Badge'
import { Button } from '../ui/Button'
import { Input } from '../ui/Field'
import { ErrorState, InlineAlert, Skeleton } from '../ui/Feedback'
import { SectionHeader } from '../ui/Surface'
import { useToast } from '../ui/Toast'

type AccessMode = AgentAccess['mode']

const MODE_OPTIONS: ReadonlyArray<{
  value: AccessMode
  label: string
  description: string
}> = [
  {
    value: 'open',
    label: '开放',
    description: '所有成员都可以使用该 Agent，黑名单中的用户除外。',
  },
  {
    value: 'restricted',
    label: '受限',
    description: '只有白名单中的用户可以使用该 Agent。',
  },
]

/** Name-first identity; open_id is never used as a label. */
function displayName(user: UserSummary): string {
  return user.name || user.email || user.union_id || user.lark_user_id || user.id
}

/** Secondary line for a user row: email or a Lark identity, never open_id. */
function identityHint(user: UserSummary): string {
  return user.email || user.union_id || user.lark_user_id || user.id
}

interface UserListSectionProps {
  title: string
  description: string
  listLabel: '白名单' | '黑名单'
  emptyHint: string
  users: UserSummary[]
  selectedIds: string[]
  otherIds: string[]
  onAdd: (user: UserSummary) => void
  onRemove: (id: string) => void
}

function UserListSection({
  title,
  description,
  listLabel,
  emptyHint,
  users,
  selectedIds,
  otherIds,
  onAdd,
  onRemove,
}: UserListSectionProps) {
  const [search, setSearch] = useState('')
  const usersQuery = useUsersQuery(search)
  const sameIds = useMemo(() => new Set(selectedIds), [selectedIds])
  const candidates = useMemo(
    () => (usersQuery.data ?? []).filter((user) => !sameIds.has(user.id)).slice(0, 8),
    [usersQuery.data, sameIds],
  )
  const keyword = search.trim()

  return (
    <section className="surface-card space-y-3 p-4">
      <SectionHeader title={title} description={description} />

      {users.length ? (
        <ul aria-label={`${listLabel}用户`} className="flex flex-wrap gap-1.5">
          {users.map((user) => (
            <li key={user.id}>
              <span className="inline-flex items-center gap-1 rounded-full border border-line bg-surface-muted/60 px-2 py-0.5 text-xs text-ink">
                <span>{displayName(user)}</span>
                {user.role === 'admin' ? <Badge variant="accent">管理员</Badge> : null}
                <button
                  type="button"
                  aria-label={`移出${listLabel} ${displayName(user)}`}
                  onClick={() => onRemove(user.id)}
                  className="inline-flex h-4 w-4 items-center justify-center rounded-full text-subtle transition-colors hover:bg-surface hover:text-ink focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent"
                >
                  <X aria-hidden className="h-3 w-3" />
                </button>
              </span>
            </li>
          ))}
        </ul>
      ) : (
        <p className="text-xs text-subtle">{emptyHint}</p>
      )}

      <div className="space-y-1.5">
        <div className="relative">
          <Search
            aria-hidden
            className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-subtle"
          />
          <Input
            aria-label={`搜索用户加入${listLabel}`}
            value={search}
            onChange={(event) => setSearch(event.target.value)}
            placeholder="姓名 / 邮箱 / Union ID"
            className="pl-8"
          />
        </div>

        {keyword && usersQuery.isFetching ? (
          <p className="text-xs text-subtle">搜索中…</p>
        ) : null}

        {keyword && usersQuery.isError ? (
          <p className="text-xs text-danger">{toApiError(usersQuery.error).message}</p>
        ) : null}

        {keyword && usersQuery.data && !usersQuery.isFetching ? (
          candidates.length ? (
            <ul className="space-y-1">
              {candidates.map((user) => (
                <li
                  key={user.id}
                  className="flex items-center justify-between gap-2 rounded-md border border-line px-2.5 py-1.5"
                >
                  <span className="min-w-0">
                    <span className="block truncate text-xs text-ink">{displayName(user)}</span>
                    <span className="block truncate text-[11px] text-subtle">
                      {identityHint(user)}
                    </span>
                  </span>
                  <span className="flex shrink-0 items-center gap-1.5">
                    {otherIds.includes(user.id) ? (
                      <Badge variant="outline">
                        {listLabel === '白名单' ? '黑名单中' : '白名单中'}
                      </Badge>
                    ) : null}
                    <Button
                      size="sm"
                      variant="secondary"
                      aria-label={`添加 ${displayName(user)} 到${listLabel}`}
                      onClick={() => onAdd(user)}
                    >
                      添加
                    </Button>
                  </span>
                </li>
              ))}
            </ul>
          ) : (
            <p className="text-xs text-subtle">没有匹配的用户</p>
          )
        ) : null}
      </div>
    </section>
  )
}

function AgentAccessForm({ agentId, initial }: { agentId: string; initial: AgentAccess }) {
  const queryClient = useQueryClient()
  const { notify } = useToast()
  const [mode, setMode] = useState<AccessMode>(initial.mode)
  const [allow, setAllow] = useState<UserSummary[]>(initial.allow)
  const [deny, setDeny] = useState<UserSummary[]>(initial.deny)
  const [allowGroups, setAllowGroups] = useState<GroupBrief[]>(initial.allow_groups)
  const [denyGroups, setDenyGroups] = useState<GroupBrief[]>(initial.deny_groups)

  const saveMutation = useMutation({
    mutationFn: () =>
      apiRequest(`/api/agents/${encodeURIComponent(agentId)}/access`, {
        method: 'PUT',
        body: {
          mode,
          allow_user_ids: allow.map((user) => user.id),
          deny_user_ids: deny.map((user) => user.id),
          allow_group_ids: allowGroups.map((group) => group.id),
          deny_group_ids: denyGroups.map((group) => group.id),
        },
        schema: agentAccessSchema,
      }),
    onSuccess: (saved) => {
      queryClient.setQueryData(queryKeys.agentAccess(agentId), saved)
      void queryClient.invalidateQueries({ queryKey: queryKeys.agent(agentId) })
      void queryClient.invalidateQueries({ queryKey: queryKeys.agents })
      setMode(saved.mode)
      setAllow(saved.allow)
      setDeny(saved.deny)
      setAllowGroups(saved.allow_groups)
      setDenyGroups(saved.deny_groups)
      notify({ title: '访问控制已保存', description: 'Web、飞书与 MCP 入口立即生效。' })
    },
    onError: (error) => {
      notify({
        title: '保存访问控制失败',
        description: describeApiError(error),
        variant: 'error',
      })
    },
  })

  function addGroup(target: 'allow' | 'deny', group: GroupBrief) {
    if (target === 'allow') {
      setAllowGroups((current) =>
        current.some((item) => item.id === group.id) ? current : [...current, group],
      )
      setDenyGroups((current) => current.filter((item) => item.id !== group.id))
    } else {
      setDenyGroups((current) =>
        current.some((item) => item.id === group.id) ? current : [...current, group],
      )
      setAllowGroups((current) => current.filter((item) => item.id !== group.id))
    }
  }

  function addUser(target: 'allow' | 'deny', user: UserSummary) {
    if (target === 'allow') {
      setAllow((current) => (current.some((item) => item.id === user.id) ? current : [...current, user]))
      setDeny((current) => current.filter((item) => item.id !== user.id))
    } else {
      setDeny((current) => (current.some((item) => item.id === user.id) ? current : [...current, user]))
      setAllow((current) => current.filter((item) => item.id !== user.id))
    }
  }

  return (
    <div className="space-y-4">
      <InlineAlert tone="info" title="访问规则">
        <ul className="list-disc space-y-0.5 pl-4">
          <li>管理员始终放行，不受白名单和黑名单限制。</li>
          <li>黑名单优先：加入黑名单会覆盖白名单，个人条目与组条目同理。</li>
          <li>组与个人条目取并集；任一处的黑名单都会拒绝。</li>
          <li>受限模式下白名单为空时，除管理员外无人可用。</li>
        </ul>
      </InlineAlert>

      <section className="surface-card space-y-3 p-4">
        <SectionHeader
          title="访问模式"
          description="控制普通成员能否在 Web 对话、飞书机器人与 MCP 网关中使用该 Agent。"
        />
        <fieldset>
          <legend className="sr-only">访问模式</legend>
          <div className="grid gap-2 sm:grid-cols-2">
            {MODE_OPTIONS.map((option) => (
              <label
                key={option.value}
                className={cn(
                  'flex cursor-pointer items-start gap-2.5 rounded-lg border px-3 py-2.5 transition-colors',
                  mode === option.value
                    ? 'border-accent bg-accent-soft/50'
                    : 'border-line hover:bg-surface-muted/60',
                )}
              >
                <input
                  type="radio"
                  name="agent-access-mode"
                  value={option.value}
                  checked={mode === option.value}
                  onChange={() => setMode(option.value)}
                  className="mt-0.5 h-4 w-4 shrink-0 cursor-pointer accent-accent"
                />
                <span className="min-w-0">
                  <span className="block text-sm font-medium text-ink">{option.label}</span>
                  <span className="mt-0.5 block text-xs leading-5 text-muted">
                    {option.description}
                  </span>
                </span>
              </label>
            ))}
          </div>
        </fieldset>
      </section>

      <GroupListSection
        title="组白名单"
        description="组内成员在受限模式下可以使用该 Agent；组与个人白名单取并集。"
        listLabel="白名单"
        emptyHint="白名单组为空：只有个人白名单和管理员可用。"
        groups={allowGroups}
        selectedIds={allowGroups.map((group) => group.id)}
        otherIds={denyGroups.map((group) => group.id)}
        onAdd={(group) => addGroup('allow', group)}
        onRemove={(id) => setAllowGroups((current) => current.filter((group) => group.id !== id))}
      />

      <GroupListSection
        title="组黑名单"
        description="组内成员始终不能使用该 Agent，优先级高于白名单、个人条目与开放模式。"
        listLabel="黑名单"
        emptyHint="黑名单组为空：没有额外的组限制。"
        groups={denyGroups}
        selectedIds={denyGroups.map((group) => group.id)}
        otherIds={allowGroups.map((group) => group.id)}
        onAdd={(group) => addGroup('deny', group)}
        onRemove={(id) => setDenyGroups((current) => current.filter((group) => group.id !== id))}
      />

      <UserListSection
        title="白名单"
        description="受限模式下只有白名单用户可以使用；白名单为空时除管理员外无人可用。"
        listLabel="白名单"
        emptyHint="白名单为空：除管理员外无人可用。"
        users={allow}
        selectedIds={allow.map((user) => user.id)}
        otherIds={deny.map((user) => user.id)}
        onAdd={(user) => addUser('allow', user)}
        onRemove={(id) => setAllow((current) => current.filter((user) => user.id !== id))}
      />

      <UserListSection
        title="黑名单"
        description="黑名单用户始终不能使用该 Agent，优先级高于白名单与开放模式。"
        listLabel="黑名单"
        emptyHint="黑名单为空：没有额外限制。"
        users={deny}
        selectedIds={deny.map((user) => user.id)}
        otherIds={allow.map((user) => user.id)}
        onAdd={(user) => addUser('deny', user)}
        onRemove={(id) => setDeny((current) => current.filter((user) => user.id !== id))}
      />

      <div className="flex flex-wrap items-center justify-end gap-3">
        <p className="mr-auto inline-flex items-center gap-1.5 text-xs text-subtle">
          <ShieldCheck aria-hidden className="h-3.5 w-3.5" />
          保存后立即对 Web、飞书与 MCP 生效；历史会话仍可查看。
        </p>
        <Button
          variant="primary"
          onClick={() => saveMutation.mutate()}
          loading={saveMutation.isPending}
        >
          <Save aria-hidden className="h-4 w-4" />
          保存访问控制
        </Button>
      </div>
    </div>
  )
}

export function AgentAccessPanel({ agentId }: { agentId: string }) {
  const accessQuery = useQuery({
    queryKey: queryKeys.agentAccess(agentId),
    queryFn: ({ signal }) =>
      apiRequest(`/api/agents/${encodeURIComponent(agentId)}/access`, {
        schema: agentAccessSchema,
        signal,
      }),
    retry: false,
  })

  if (accessQuery.isPending) {
    return (
      <div className="surface-card space-y-3 p-4" role="status" aria-label="访问控制加载中">
        <Skeleton className="h-4 w-1/4" />
        <Skeleton className="h-16 w-full" />
        <Skeleton className="h-16 w-full" />
      </div>
    )
  }

  if (accessQuery.isError) {
    const error = toApiError(accessQuery.error)
    return (
      <ErrorState
        title="无法加载访问控制"
        message={error.message}
        traceId={error.traceId}
        onRetry={() => void accessQuery.refetch()}
      />
    )
  }

  return <AgentAccessForm key={agentId} agentId={agentId} initial={accessQuery.data} />
}
