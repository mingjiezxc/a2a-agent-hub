import { useState } from 'react'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { Pencil, Plus, Trash2, Users } from 'lucide-react'
import { apiRequest, describeApiError, toApiError } from '../lib/api'
import { queryKeys } from '../lib/query-keys'
import { groupSchema, type GroupSummary } from '../lib/schemas'
import { formatDateTime } from '../lib/format'
import { useGroupsQuery } from '../hooks/use-groups'
import { AdminGate } from '../components/layout/AuthStates'
import { GroupDialog } from '../components/groups/GroupDialog'
import { Badge } from '../components/ui/Badge'
import { Button } from '../components/ui/Button'
import { ConfirmDialog } from '../components/ui/Dialog'
import { EmptyState, ErrorState, Skeleton } from '../components/ui/Feedback'
import { PageHeader, PageScroll, TableWrap } from '../components/ui/Surface'
import { Switch } from '../components/ui/Switch'
import { useToast } from '../components/ui/Toast'

export default function GroupsPage() {
  return (
    <AdminGate>
      <GroupsContent />
    </AdminGate>
  )
}

function GroupsContent() {
  const queryClient = useQueryClient()
  const { notify } = useToast()
  const groupsQuery = useGroupsQuery()
  const [dialog, setDialog] = useState<{ open: boolean; groupId?: string }>({ open: false })
  const [deleteTarget, setDeleteTarget] = useState<GroupSummary | null>(null)

  const toggleMutation = useMutation({
    mutationFn: ({ group, isDefault }: { group: GroupSummary; isDefault: boolean }) =>
      apiRequest(`/api/groups/${encodeURIComponent(group.id)}`, {
        method: 'PATCH',
        body: { is_default: isDefault },
        schema: groupSchema,
      }),
    onSuccess: (_saved, variables) => {
      void queryClient.invalidateQueries({ queryKey: queryKeys.groups })
      // Membership changes the effective ACL of every agent referencing the group.
      void queryClient.invalidateQueries({ queryKey: queryKeys.agents })
      notify({
        title: variables.isDefault ? '已设为默认用户组' : '已取消默认用户组',
        variant: 'success',
      })
    },
    onError: (error) => {
      notify({ title: '修改默认组失败', description: describeApiError(error), variant: 'error' })
    },
  })

  const deleteMutation = useMutation({
    mutationFn: (group: GroupSummary) =>
      apiRequest<null>(`/api/groups/${encodeURIComponent(group.id)}`, { method: 'DELETE' }),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: queryKeys.groups })
      void queryClient.invalidateQueries({ queryKey: queryKeys.agents })
      notify({ title: '用户组已删除', variant: 'success' })
      setDeleteTarget(null)
    },
    onError: (error) => {
      notify({ title: '删除用户组失败', description: describeApiError(error), variant: 'error' })
    },
  })

  const groups = groupsQuery.data ?? []

  return (
    <PageScroll>
      <PageHeader
        title="用户组"
        eyebrow="安全与洞察"
        description="用户组用于 Agent 黑白名单。标记为「默认」的组会在飞书新用户首次登录时自动加入，从而直接获得该组所在的 Agent 授权。"
        actions={
          <Button variant="primary" onClick={() => setDialog({ open: true })}>
            <Plus aria-hidden className="h-4 w-4" />
            新建用户组
          </Button>
        }
      />

      <div className="mt-4">
        {groupsQuery.isPending ? (
          <div className="surface-card space-y-3 p-4" role="status" aria-label="用户组加载中">
            {[0, 1, 2].map((row) => (
              <div key={row} className="flex items-center gap-3">
                <Skeleton className="h-4 w-1/4" />
                <Skeleton className="h-4 w-1/3" />
                <Skeleton className="h-6 w-16" />
              </div>
            ))}
          </div>
        ) : groupsQuery.isError ? (
          <ErrorState
            title="无法加载用户组"
            message={toApiError(groupsQuery.error).message}
            traceId={toApiError(groupsQuery.error).traceId}
            onRetry={() => void groupsQuery.refetch()}
          />
        ) : groups.length === 0 ? (
          <div className="surface-card">
            <EmptyState
              icon={Users}
              title="还没有用户组"
              description="创建一个用户组，把它加入 Agent 的白名单，并在组里维护成员；标记为默认后，飞书新用户会自动加入。"
              action={
                <Button variant="primary" onClick={() => setDialog({ open: true })}>
                  <Plus aria-hidden className="h-4 w-4" />
                  新建用户组
                </Button>
              }
            />
          </div>
        ) : (
          <TableWrap label="用户组列表">
            <table className="table-shell">
              <thead>
                <tr>
                  <th scope="col">名称</th>
                  <th scope="col" className="hidden sm:table-cell">
                    描述
                  </th>
                  <th scope="col">成员</th>
                  <th scope="col" className="hidden sm:table-cell">
                    引用 Agent
                  </th>
                  <th scope="col" className="hidden lg:table-cell">
                    更新时间
                  </th>
                  <th scope="col" className="text-right">
                    操作
                  </th>
                </tr>
              </thead>
              <tbody>
                {groups.map((group) => (
                  <tr key={group.id}>
                    <td>
                      <span className="flex flex-wrap items-center gap-1.5">
                        <span className="font-medium text-ink">{group.name}</span>
                        {group.is_default ? <Badge variant="accent">默认</Badge> : null}
                      </span>
                    </td>
                    <td className="hidden max-w-xs truncate text-muted sm:table-cell">
                      {group.description || '—'}
                    </td>
                    <td className="text-muted">{group.member_count}</td>
                    <td className="hidden text-muted sm:table-cell">{group.agent_count}</td>
                    <td className="hidden text-subtle lg:table-cell">
                      {formatDateTime(group.updated_at)}
                    </td>
                    <td>
                      <div className="flex items-center justify-end gap-1.5">
                        <Switch
                          aria-label={`新用户默认加入 ${group.name}`}
                          checked={group.is_default}
                          disabled={toggleMutation.isPending}
                          onCheckedChange={(checked) =>
                            toggleMutation.mutate({ group, isDefault: checked })
                          }
                        />
                        <Button
                          size="icon-sm"
                          variant="ghost"
                          aria-label={`编辑用户组 ${group.name}`}
                          onClick={() => setDialog({ open: true, groupId: group.id })}
                        >
                          <Pencil aria-hidden className="h-3.5 w-3.5" />
                        </Button>
                        <Button
                          size="icon-sm"
                          variant="ghost"
                          className="text-danger hover:bg-danger-soft hover:text-danger"
                          aria-label={`删除用户组 ${group.name}`}
                          onClick={() => setDeleteTarget(group)}
                        >
                          <Trash2 aria-hidden className="h-3.5 w-3.5" />
                        </Button>
                      </div>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </TableWrap>
        )}
      </div>

      <GroupDialog
        open={dialog.open}
        groupId={dialog.groupId}
        onOpenChange={(open) => setDialog(open ? { ...dialog, open: true } : { open: false })}
      />

      <ConfirmDialog
        open={Boolean(deleteTarget)}
        onOpenChange={(open) => {
          if (!open) setDeleteTarget(null)
        }}
        title="删除用户组"
        description={
          deleteTarget
            ? `删除后该组会立即从 ${deleteTarget.agent_count} 个 Agent 的黑白名单中移除，且不可恢复。`
            : ''
        }
        confirmLabel="删除"
        destructive
        loading={deleteMutation.isPending}
        onConfirm={() => {
          if (deleteTarget) deleteMutation.mutate(deleteTarget)
        }}
      />
    </PageScroll>
  )
}
