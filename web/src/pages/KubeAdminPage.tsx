import { NavLink, Outlet } from 'react-router-dom'
import { AdminGate } from '../components/layout/AuthStates'
import { PageHeader, PageScroll } from '../components/ui/Surface'
import { cn } from '../lib/utils'

const TABS = [
  { to: '/kube', label: '总览与关联', end: true },
  { to: '/kube/config', label: '配置与密钥' },
  { to: '/kube/mcp', label: 'MCP 部署' },
]

export default function KubeAdminPage() {
  return (
    <AdminGate>
      <PageScroll>
        <PageHeader
          title="Kube Admin"
          description="发现并关联集群内的 Kagent 与 Agentgateway，管理配置、密钥和 MCP 服务。写操作仅限允许的命名空间。"
        />
        <nav aria-label="Kube Admin 分区" className="mt-4 flex flex-wrap gap-1 border-b border-line pb-2">
          {TABS.map((tab) => (
            <NavLink
              key={tab.to}
              to={tab.to}
              end={tab.end}
              className={({ isActive }) =>
                cn(
                  'rounded-lg px-3 py-1.5 text-sm font-medium transition-colors',
                  isActive ? 'bg-accent-soft text-accent' : 'text-muted hover:bg-surface-muted hover:text-ink',
                )
              }
            >
              {tab.label}
            </NavLink>
          ))}
        </nav>
        <div className="mt-4">
          <Outlet />
        </div>
      </PageScroll>
    </AdminGate>
  )
}
