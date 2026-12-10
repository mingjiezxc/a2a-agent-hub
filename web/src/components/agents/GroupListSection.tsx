import { useMemo, useState } from 'react'
import { Search, X } from 'lucide-react'
import type { GroupBrief } from '../../lib/schemas'
import { useGroupsQuery } from '../../hooks/use-groups'
import { Button } from '../ui/Button'
import { Input } from '../ui/Field'
import { SectionHeader } from '../ui/Surface'

interface GroupListSectionProps {
  title: string
  description: string
  listLabel: '白名单' | '黑名单'
  emptyHint: string
  groups: GroupBrief[]
  selectedIds: string[]
  otherIds: string[]
  onAdd: (group: GroupBrief) => void
  onRemove: (id: string) => void
}

/** Group picker for one ACL list; groups carry their member count. */
export function GroupListSection({
  title,
  description,
  listLabel,
  emptyHint,
  groups,
  selectedIds,
  otherIds,
  onAdd,
  onRemove,
}: GroupListSectionProps) {
  const [search, setSearch] = useState('')
  const directory = useGroupsQuery()
  const sameIds = useMemo(() => new Set(selectedIds), [selectedIds])
  const keyword = search.trim().toLowerCase()
  const candidates = useMemo(
    () =>
      (directory.data ?? [])
        .filter((group) => !sameIds.has(group.id))
        .filter((group) => (keyword ? group.name.toLowerCase().includes(keyword) : true))
        .slice(0, 8),
    [directory.data, sameIds, keyword],
  )

  return (
    <section className="surface-card space-y-3 p-4">
      <SectionHeader title={title} description={description} />

      {groups.length ? (
        <ul aria-label={`${listLabel}用户组`} className="flex flex-wrap gap-1.5">
          {groups.map((group) => (
            <li key={group.id}>
              <span className="inline-flex items-center gap-1 rounded-full border border-line bg-surface-muted/60 px-2 py-0.5 text-xs text-ink">
                <span>{group.name}</span>
                <span className="text-subtle">· {group.member_count} 人</span>
                <button
                  type="button"
                  aria-label={`移出组${listLabel} ${group.name}`}
                  onClick={() => onRemove(group.id)}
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
            aria-label={`搜索用户组加入${listLabel}`}
            value={search}
            onChange={(event) => setSearch(event.target.value)}
            placeholder="搜索用户组"
            className="pl-8"
          />
        </div>

        {directory.isError ? (
          <p className="text-xs text-danger">无法加载用户组</p>
        ) : null}

        {candidates.length ? (
          <ul className="space-y-1">
            {candidates.map((group) => (
              <li
                key={group.id}
                className="flex items-center justify-between gap-2 rounded-md border border-line px-2.5 py-1.5"
              >
                <span className="min-w-0">
                  <span className="block truncate text-xs text-ink">{group.name}</span>
                  <span className="block truncate text-[11px] text-subtle">
                    {group.member_count} 名成员
                  </span>
                </span>
                <span className="flex shrink-0 items-center gap-1.5">
                  {otherIds.includes(group.id) ? (
                    <span className="rounded-full border border-line px-2 py-0.5 text-[11px] text-subtle">
                      {listLabel === '白名单' ? '黑名单中' : '白名单中'}
                    </span>
                  ) : null}
                  <Button
                    size="sm"
                    variant="secondary"
                    aria-label={`添加 ${group.name} 到组${listLabel}`}
                    onClick={() => onAdd(group)}
                  >
                    添加
                  </Button>
                </span>
              </li>
            ))}
          </ul>
        ) : directory.isPending ? (
          <p className="text-xs text-subtle">用户组加载中…</p>
        ) : directory.isError ? null : (directory.data ?? []).length === 0 ? (
          <p className="text-xs text-subtle">还没有用户组，先在「用户组」页面创建一个。</p>
        ) : keyword ? (
          <p className="text-xs text-subtle">没有匹配的用户组</p>
        ) : null}
      </div>
    </section>
  )
}
