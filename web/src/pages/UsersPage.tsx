import { useState } from 'react'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { ShieldCheck, UserCheck, UserCog, UserX } from 'lucide-react'
import { apiRequest, describeApiError, toApiError } from '../lib/api'
import { queryKeys } from '../lib/query-keys'
import { userSummarySchema, type UserSummary } from '../lib/schemas'
import { formatDateTime } from '../lib/format'
import { displayName, identityHint } from '../lib/user'
import { useCurrentUser } from '../hooks/use-me'
import { useUserDirectoryQuery, useUsersQuery } from '../hooks/use-users'
import { AdminGate } from '../components/layout/AuthStates'
import { Badge } from '../components/ui/Badge'
import { Button } from '../components/ui/Button'
import { ConfirmDialog } from '../components/ui/Dialog'
import { EmptyState, ErrorState, Skeleton } from '../components/ui/Feedback'
import { Input } from '../components/ui/Field'
import { PageHeader, PageScroll, TableWrap } from '../components/ui/Surface'
import { useToast } from '../components/ui/Toast'

type UserPatch = { role?: 'admin' | 'member'; status?: 'active' | 'disabled' }

export default function UsersPage() {
  return (
    <AdminGate>
      <UsersContent />
    </AdminGate>
  )
}

function UsersContent() {
  const queryClient = useQueryClient()
  const { notify } = useToast()
  const { user: currentUser } = useCurrentUser()
  const [search, setSearch] = useState('')
  const keyword = search.trim()
  // The unfiltered directory is capped at 500 users (oldest first), so a keyword
  // search is the way to reach anyone beyond the cap.
  const directoryQuery = useUserDirectoryQuery()
  const searchQuery = useUsersQuery(keyword, 500)
  const usersQuery = keyword ? searchQuery : directoryQuery
  const [disableTarget, setDisableTarget] = useState<UserSummary | null>(null)

  const updateMutation = useMutation({
    mutationFn: ({ user, patch }: { user: UserSummary; patch: UserPatch }) =>
      apiRequest(`/api/users/${encodeURIComponent(user.id)}`, {
        method: 'PATCH',
        body: patch,
        schema: userSummarySchema,
      }),
    onSuccess: (_saved, variables) => {
      void queryClient.invalidateQueries({ queryKey: ['users'] })
      // A role change can alter what the current admin sees next.
      void queryClient.invalidateQueries({ queryKey: queryKeys.me })
      notify({
        title: variables.patch.role ? '用户角色已更新' : '用户状态已更新',
        variant: 'success',
      })
      setDisableTarget(null)
    },
    onError: (error) => {
      notify({ title: '更新用户失败', description: describeApiError(error), variant: 'error' })
      setDisableTarget(null)
    },
  })

  const users = (keyword ? searchQuery.data : directoryQuery.data) ?? []
  const truncated = !keyword && users.length >= 500

  return (
    <PageScroll>
      <PageHeader
        title="用户"
        eyebrow="安全与洞察"
        description="飞书 OAuth 与机器人首次接触的用户会自动出现在这里。管理员可以调整角色或禁用账号；不能修改自己，也不能移除最后一名启用状态的管理员。"
      />

      <div className="mt-4 flex flex-wrap items-center gap-2">
        <div className="relative w-full sm:w-72">
          <Input
            aria-label="搜索用户"
            value={search}
            onChange={(event) => setSearch(event.target.value)}
            placeholder="姓名 / 邮箱 / Union ID"
          />
        </div>
        {truncated ? (
          <p className="text-xs text-subtle">仅显示最早的 500 位用户，请用搜索定位其他账号。</p>
        ) : null}
      </div>

      <div className="mt-3">
        {usersQuery.isPending ? (
          <div className="surface-card space-y-3 p-4" role="status" aria-label="用户加载中">
            {[0, 1, 2].map((row) => (
              <div key={row} className="flex items-center gap-3">
                <Skeleton className="h-4 w-1/4" />
                <Skeleton className="h-4 w-1/3" />
                <Skeleton className="h-6 w-16" />
              </div>
            ))}
          </div>
        ) : usersQuery.isError ? (
          <ErrorState
            title="无法加载用户"
            message={toApiError(usersQuery.error).message}
            traceId={toApiError(usersQuery.error).traceId}
            onRetry={() => void usersQuery.refetch()}
          />
        ) : users.length === 0 ? (
          <div className="surface-card">
            <EmptyState
              icon={UserCog}
              title="还没有用户"
              description="用户会在第一次飞书登录或给机器人发消息时自动创建。"
            />
          </div>
        ) : (
          <TableWrap label="用户列表">
            <table className="table-shell">
              <thead>
                <tr>
                  <th scope="col">用户</th>
                  <th scope="col" className="hidden sm:table-cell">身份</th>
                  <th scope="col">角色</th>
                  <th scope="col">状态</th>
                  <th scope="col" className="hidden lg:table-cell">最近登录</th>
                  <th scope="col" className="text-right">操作</th>
                </tr>
              </thead>
              <tbody>
                {users.map((user) => {
                  const isSelf = currentUser?.id === user.id
                  const isAdminRole = user.role === 'admin'
                  const isActive = user.status === 'active'
                  return (
                    <tr key={user.id}>
                      <td>
                        <span className="flex flex-wrap items-center gap-1.5">
                          <span className="font-medium text-ink">{displayName(user)}</span>
                          {isSelf ? <Badge variant="outline">本人</Badge> : null}
                        </span>
                      </td>
                      <td className="hidden max-w-xs truncate text-subtle sm:table-cell">
                        {identityHint(user)}
                      </td>
                      <td>
                        <Badge variant={isAdminRole ? 'accent' : 'neutral'}>
                          {isAdminRole ? '管理员' : '成员'}
                        </Badge>
                      </td>
                      <td>
                        <Badge variant={isActive ? 'success' : 'warning'}>
                          {isActive ? '启用' : '已禁用'}
                        </Badge>
                      </td>
                      <td className="hidden text-subtle lg:table-cell">
                        {formatDateTime(user.last_login_at)}
                      </td>
                      <td>
                        <div className="flex items-center justify-end gap-1.5">
                          <Button
                            size="sm"
                            variant="secondary"
                            aria-label={`${isAdminRole ? '设为成员' : '设为管理员'} ${displayName(user)}`}
                            disabled={isSelf || updateMutation.isPending}
                            onClick={() =>
                              updateMutation.mutate({
                                user,
                                patch: { role: isAdminRole ? 'member' : 'admin' },
                              })
                            }
                          >
                            {isAdminRole ? (
                              <UserCheck aria-hidden className="h-3.5 w-3.5" />
                            ) : (
                              <ShieldCheck aria-hidden className="h-3.5 w-3.5" />
                            )}
                            {isAdminRole ? '设为成员' : '设为管理员'}
                          </Button>
                          {isActive ? (
                            <Button
                              size="sm"
                              variant="ghost"
                              className="text-danger hover:bg-danger-soft hover:text-danger"
                              aria-label={`禁用用户 ${displayName(user)}`}
                              disabled={isSelf || updateMutation.isPending}
                              onClick={() => setDisableTarget(user)}
                            >
                              <UserX aria-hidden className="h-3.5 w-3.5" />
                              禁用
                            </Button>
                          ) : (
                            <Button
                              size="sm"
                              variant="secondary"
                              aria-label={`启用用户 ${displayName(user)}`}
                              disabled={isSelf || updateMutation.isPending}
                              onClick={() =>
                                updateMutation.mutate({ user, patch: { status: 'active' } })
                              }
                            >
                              <UserCheck aria-hidden className="h-3.5 w-3.5" />
                              启用
                            </Button>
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

      <ConfirmDialog
        open={Boolean(disableTarget)}
        onOpenChange={(open) => {
          if (!open) setDisableTarget(null)
        }}
        title="禁用用户"
        description={
          disableTarget
            ? `禁用 ${displayName(disableTarget)} 后，其现有会话会立即失效，且无法再登录控制台、飞书机器人与 MCP。`
            : ''
        }
        confirmLabel="禁用"
        destructive
        loading={updateMutation.isPending}
        onConfirm={() => {
          if (disableTarget) updateMutation.mutate({ user: disableTarget, patch: { status: 'disabled' } })
        }}
      />
    </PageScroll>
  )
}
