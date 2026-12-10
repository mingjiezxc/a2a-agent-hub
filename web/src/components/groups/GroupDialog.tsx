import { useMemo, useState } from 'react'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { Search, X } from 'lucide-react'
import { apiRequest, describeApiError, toApiError } from '../../lib/api'
import { queryKeys } from '../../lib/query-keys'
import { groupSchema, type GroupSummary, type UserSummary } from '../../lib/schemas'
import { displayName, identityHint } from '../../lib/user'
import { useGroupQuery } from '../../hooks/use-groups'
import { useUsersQuery } from '../../hooks/use-users'
import { Button } from '../ui/Button'
import { Field, Input, Textarea } from '../ui/Field'
import { ErrorState, Skeleton } from '../ui/Feedback'
import { Modal } from '../ui/Dialog'
import { SwitchField } from '../ui/Switch'
import { useToast } from '../ui/Toast'

interface GroupDialogProps {
  open: boolean
  /** Present when editing an existing group; absent when creating one. */
  groupId?: string
  onOpenChange: (open: boolean) => void
}

/**
 * Group editor. The form is remounted (via the parent's `key`) whenever the
 * dialog opens for a different group, so its state can be initialized from the
 * loaded detail without a reset effect.
 */
export function GroupDialog({ open, groupId, onOpenChange }: GroupDialogProps) {
  const editing = Boolean(groupId)
  const detailQuery = useGroupQuery(groupId ?? '', open && editing)

  if (!open) return null

  if (editing && detailQuery.isPending) {
    return (
      <Modal
        open
        onOpenChange={onOpenChange}
        title="编辑用户组"
        size="lg"
        footer={
          <Button variant="ghost" onClick={() => onOpenChange(false)}>
            取消
          </Button>
        }
      >
        <div className="space-y-3" role="status" aria-label="用户组加载中">
          <Skeleton className="h-9 w-full" />
          <Skeleton className="h-20 w-full" />
          <Skeleton className="h-12 w-full" />
        </div>
      </Modal>
    )
  }

  if (editing && detailQuery.isError) {
    const error = toApiError(detailQuery.error)
    return (
      <Modal
        open
        onOpenChange={onOpenChange}
        title="编辑用户组"
        size="lg"
        footer={
          <Button variant="ghost" onClick={() => onOpenChange(false)}>
            关闭
          </Button>
        }
      >
        <ErrorState
          title="无法加载用户组"
          message={error.message}
          traceId={error.traceId}
          onRetry={() => void detailQuery.refetch()}
        />
      </Modal>
    )
  }

  return (
    <GroupForm
      key={groupId ?? 'new'}
      groupId={groupId}
      initial={detailQuery.data}
      onOpenChange={onOpenChange}
    />
  )
}

interface GroupFormProps {
  groupId?: string
  initial?: GroupSummary
  onOpenChange: (open: boolean) => void
}

function GroupForm({ groupId, initial, onOpenChange }: GroupFormProps) {
  const queryClient = useQueryClient()
  const { notify } = useToast()
  const editing = Boolean(groupId)

  const [name, setName] = useState(initial?.name ?? '')
  const [description, setDescription] = useState(initial?.description ?? '')
  const [isDefault, setIsDefault] = useState(initial?.is_default ?? false)
  const [members, setMembers] = useState<UserSummary[]>(initial?.members ?? [])
  const [membersDirty, setMembersDirty] = useState(false)
  const [search, setSearch] = useState('')

  const usersQuery = useUsersQuery(search)
  const candidates = useMemo(() => {
    const selected = new Set(members.map((member) => member.id))
    return (usersQuery.data ?? []).filter((user) => !selected.has(user.id)).slice(0, 8)
  }, [usersQuery.data, members])
  const keyword = search.trim()

  const saveMutation = useMutation({
    mutationFn: () => {
      // A partial edit must not rewrite the whole member set: a default group can
      // hold more than the 500-id request cap, and renaming it should not fail
      // (or silently re-record who added each member).
      const body: Record<string, unknown> = {
        name: name.trim(),
        description: description.trim(),
        is_default: isDefault,
      }
      if (!editing || membersDirty) {
        body.member_ids = members.map((member) => member.id)
      }
      return editing
        ? apiRequest(`/api/groups/${encodeURIComponent(groupId ?? '')}`, {
            method: 'PATCH',
            body,
            schema: groupSchema,
          })
        : apiRequest('/api/groups', { method: 'POST', body, schema: groupSchema })
    },
    onSuccess: (saved) => {
      void queryClient.invalidateQueries({ queryKey: queryKeys.groups })
      queryClient.setQueryData(queryKeys.group(saved.id), saved)
      // Group membership drives agent ACLs, so the agent views go stale too.
      void queryClient.invalidateQueries({ queryKey: queryKeys.agents })
      notify({ title: editing ? '用户组已更新' : '用户组已创建', variant: 'success' })
      onOpenChange(false)
    },
    onError: (error) => {
      notify({ title: '保存用户组失败', description: describeApiError(error), variant: 'error' })
    },
  })

  function addMember(user: UserSummary) {
    setMembers((current) =>
      current.some((item) => item.id === user.id) ? current : [...current, user],
    )
    setMembersDirty(true)
    setSearch('')
  }

  function removeMember(id: string) {
    setMembers((current) => current.filter((item) => item.id !== id))
    setMembersDirty(true)
  }

  return (
    <Modal
      open
      onOpenChange={onOpenChange}
      title={editing ? '编辑用户组' : '新建用户组'}
      description="用户组用于 Agent 黑白名单；标记为默认的组会在新用户首次登录时自动加入。"
      size="lg"
      footer={
        <>
          <Button variant="ghost" onClick={() => onOpenChange(false)}>
            取消
          </Button>
          <Button
            variant="primary"
            onClick={() => saveMutation.mutate()}
            loading={saveMutation.isPending}
            disabled={!name.trim()}
          >
            保存
          </Button>
        </>
      }
    >
      <div className="space-y-4">
        <Field
          label="名称"
          htmlFor="group-name"
          required
          hint="最多 64 个字符；同名（忽略大小写）会被拒绝。"
        >
          <Input
            id="group-name"
            value={name}
            maxLength={64}
            onChange={(event) => setName(event.target.value)}
            placeholder="例如：研发组"
          />
        </Field>

        <Field label="描述" htmlFor="group-description" hint="最多 200 个字符，可留空。">
          <Textarea
            id="group-description"
            value={description}
            maxLength={200}
            onChange={(event) => setDescription(event.target.value)}
          />
        </Field>

        <SwitchField
          id="group-default"
          label="新用户默认加入"
          description="飞书 OAuth 与机器人首次见到的用户会自动加入该组；已存在的用户不会被回填。"
          checked={isDefault}
          onCheckedChange={setIsDefault}
        />

        <section className="space-y-2">
          <div>
            <p className="text-sm font-medium text-ink">成员</p>
            <p className="mt-0.5 text-xs text-subtle">最多 500 人；保存后立即对 Agent 授权生效。</p>
          </div>

          {members.length ? (
            <ul aria-label="组成员" className="flex flex-wrap gap-1.5">
              {members.map((member) => (
                <li key={member.id}>
                  <span className="inline-flex items-center gap-1 rounded-full border border-line bg-surface-muted/60 px-2 py-0.5 text-xs text-ink">
                    <span>{displayName(member)}</span>
                    <button
                      type="button"
                      aria-label={`移除成员 ${displayName(member)}`}
                      onClick={() => removeMember(member.id)}
                      className="inline-flex h-4 w-4 items-center justify-center rounded-full text-subtle transition-colors hover:bg-surface hover:text-ink focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent"
                    >
                      <X aria-hidden className="h-3 w-3" />
                    </button>
                  </span>
                </li>
              ))}
            </ul>
          ) : (
            <p className="text-xs text-subtle">还没有成员。</p>
          )}

          <div className="relative">
            <Search
              aria-hidden
              className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-subtle"
            />
            <Input
              aria-label="搜索成员"
              value={search}
              onChange={(event) => setSearch(event.target.value)}
              placeholder="姓名 / 邮箱 / Union ID"
              className="pl-8"
            />
          </div>

          {keyword && usersQuery.isFetching ? (
            <p className="text-xs text-subtle">搜索中…</p>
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
                    <Button
                      size="sm"
                      variant="secondary"
                      aria-label={`添加 ${displayName(user)}`}
                      onClick={() => addMember(user)}
                    >
                      添加
                    </Button>
                  </li>
                ))}
              </ul>
            ) : (
              <p className="text-xs text-subtle">没有匹配的用户</p>
            )
          ) : null}
        </section>
      </div>
    </Modal>
  )
}
