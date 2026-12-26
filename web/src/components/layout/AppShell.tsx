import { Outlet, useLocation } from 'react-router-dom'
import type { Me } from '../../lib/schemas'
import { SidebarNav } from './SidebarNav'
import { Topbar } from './Topbar'

export function AppShell({ me }: { me: Me }) {
  const location = useLocation()
  return (
    <div className="flex h-svh overflow-hidden bg-canvas">
      <a
        href="#main-content"
        className="sr-only focus:not-sr-only focus:fixed focus:left-4 focus:top-4 focus:z-[100] focus:rounded-lg focus:bg-accent focus:px-4 focus:py-2 focus:text-sm focus:font-medium focus:text-accent-fg focus:shadow-lg"
      >
        跳到主要内容
      </a>
      <aside className="fixed inset-y-0 left-0 z-30 hidden w-64 border-r border-line bg-surface lg:flex lg:flex-col">
        <SidebarNav me={me} />
      </aside>
      <div className="flex min-h-0 min-w-0 flex-1 flex-col lg:pl-64">
        <Topbar me={me} pathname={location.pathname} />
        <main id="main-content" tabIndex={-1} className="flex min-h-0 flex-1 flex-col outline-none">
          <Outlet />
        </main>
      </div>
    </div>
  )
}
