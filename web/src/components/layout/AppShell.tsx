import { Outlet, useLocation } from 'react-router-dom'
import type { Me } from '../../lib/schemas'
import { SidebarNav } from './SidebarNav'
import { Topbar } from './Topbar'

export function AppShell({ me }: { me: Me }) {
  const location = useLocation()
  return (
    <div className="flex h-svh overflow-hidden bg-canvas">
      <aside className="fixed inset-y-0 left-0 z-30 hidden w-64 border-r border-line bg-surface lg:flex lg:flex-col">
        <SidebarNav me={me} />
      </aside>
      <div className="flex min-h-0 min-w-0 flex-1 flex-col lg:pl-64">
        <Topbar me={me} pathname={location.pathname} />
        <main className="flex min-h-0 flex-1 flex-col">
          <Outlet />
        </main>
      </div>
    </div>
  )
}
