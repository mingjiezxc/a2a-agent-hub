import { NavLink, useLocation } from 'react-router-dom'
import {
  Activity,
  Bot,
  Boxes,
  KeyRound,
  MessageSquare,
  MessagesSquare,
  ScrollText,
  Settings,
  UserCog,
  Users,
  Webhook,
  type LucideIcon,
} from 'lucide-react'
import { cn } from '../../lib/utils'
import { roleLabel } from '../../lib/labels'
import type { Me } from '../../lib/schemas'

interface NavItem {
  to: string
  label: string
  icon: LucideIcon
  end?: boolean
  adminOnly?: boolean
}

interface NavGroup {
  title: string
  items: NavItem[]
}

const NAV_GROUPS: NavGroup[] = [
  {
    title: '工作区',
    items: [
      { to: '/', label: '对话', icon: MessageSquare, end: true },
      { to: '/agents', label: 'Agents', icon: Bot },
      { to: '/kube', label: 'Kube Admin', icon: Boxes, adminOnly: true },
      { to: '/lark', label: '飞书应用', icon: MessagesSquare, adminOnly: true },
    ],
  },
  {
    title: '安全与洞察',
    items: [
      { to: '/credentials', label: '访问令牌', icon: KeyRound },
      { to: '/virtual-tokens', label: '虚拟令牌', icon: Webhook, adminOnly: true },
      { to: '/groups', label: '用户组', icon: Users, adminOnly: true },
      { to: '/users', label: '用户', icon: UserCog, adminOnly: true },
      { to: '/audit', label: '审计日志', icon: ScrollText, adminOnly: true },
      { to: '/observability', label: '可观测', icon: Activity },
    ],
  },
  {
    title: '系统',
    items: [{ to: '/settings', label: '设置', icon: Settings }],
  },
]

export function Brand() {
  return (
    <div className="flex items-center gap-2.5 px-1">
      <span className="flex h-8 w-8 items-center justify-center rounded-lg bg-accent text-accent-fg shadow-sm">
        <Bot aria-hidden className="h-4 w-4" />
      </span>
      <span className="min-w-0">
        <span className="block text-sm font-semibold leading-5 tracking-tight text-ink">
          A2A Agent Hub
        </span>
        <span className="block text-xs leading-4 text-subtle">Agent 控制台</span>
      </span>
    </div>
  )
}

export function SidebarNav({
  me,
  onNavigate,
}: {
  me: Me | undefined
  onNavigate?: () => void
}) {
  const isAdmin = me?.user.role === 'admin'
  const location = useLocation()
  const onKubeRoute = location.pathname === '/kube' || location.pathname.startsWith('/kube/')
  return (
    <div className="flex h-full flex-col">
      <div className="flex h-14 shrink-0 items-center border-b border-line px-4">
        <Brand />
      </div>

      <nav aria-label="主导航" className="scroll-elegant flex-1 space-y-5 overflow-y-auto px-3 py-4">
        {NAV_GROUPS.map((group) => {
          const items = group.items.filter((item) => !item.adminOnly || isAdmin)
          if (!items.length) return null
          return (
            <div key={group.title}>
              <p className="px-2.5 pb-1.5 text-xs font-medium uppercase tracking-wide text-subtle">
                {group.title}
              </p>
              <ul className="space-y-0.5">
                {items.map((item) => (
                  <li key={item.to}>
                    <NavLink
                      to={
                        item.to === '/kube' && onKubeRoute
                          ? { pathname: '/kube', search: location.search }
                          : item.to
                      }
                      end={item.end}
                      onClick={onNavigate}
                      className={({ isActive }) =>
                        cn(
                          'flex items-center gap-2.5 rounded-lg px-2.5 py-2 text-sm font-medium transition-colors',
                          'focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent',
                          isActive
                            ? 'nav-accent'
                            : 'text-muted hover:bg-surface-muted hover:text-ink',
                        )
                      }
                    >
                      {({ isActive }) => (
                        <>
                          <item.icon
                            aria-hidden
                            className={cn('h-4 w-4 shrink-0', isActive && 'text-accent')}
                          />
                          <span className="truncate">{item.label}</span>
                        </>
                      )}
                    </NavLink>
                  </li>
                ))}
              </ul>
            </div>
          )
        })}
      </nav>

      <div className="shrink-0 border-t border-line p-3">
        <div className="rounded-lg bg-surface-muted/70 px-3 py-2.5">
          <p className="truncate text-xs font-medium text-ink">{me?.user.name || '未登录用户'}</p>
          <p className="mt-0.5 text-xs text-subtle">
            {roleLabel(me?.user.role ?? 'member')}
            {me?.version ? ` · v${me.version}` : ''}
          </p>
        </div>
      </div>
    </div>
  )
}
