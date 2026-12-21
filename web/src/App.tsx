import { Component, lazy, Suspense, useEffect, type ReactNode } from 'react'
import { Navigate, Route, Routes, useLocation, useNavigate } from 'react-router-dom'
import { RotateCcw } from 'lucide-react'
import { UNAUTHORIZED_EVENT } from './lib/api'
import { ThemeProvider } from './components/theme/ThemeProvider'
import { ToastProvider } from './components/ui/Toast'
import { TooltipProvider } from './components/ui/Tooltip'
import { Button } from './components/ui/Button'
import { ProtectedLayout } from './components/layout/AuthStates'
import { PageLoading } from './components/ui/Feedback'
import LoginPage from './pages/LoginPage'
import NotFoundPage from './pages/NotFoundPage'

// Route-level code splitting keeps the login shell light; the chat page pulls
// in the markdown renderer only when it is actually visited.
const ChatPage = lazy(() => import('./pages/ChatPage'))
const AgentsPage = lazy(() => import('./pages/AgentsPage'))
const AgentDetailPage = lazy(() => import('./pages/AgentDetailPage'))
const KubeAdminPage = lazy(() => import('./pages/KubeAdminPage'))
const KubeClustersPage = lazy(() => import('./pages/KubeClustersPage'))
const KubeOverviewPage = lazy(() => import('./pages/KubeOverviewPage'))
const KubeAssociationPage = lazy(() => import('./pages/KubeAssociationPage'))
const KubeConfigPage = lazy(() => import('./pages/KubeConfigPage'))
const KubeMcpPage = lazy(() => import('./pages/KubeMcpPage'))
const LarkAppsPage = lazy(() => import('./pages/LarkAppsPage'))
const CredentialsPage = lazy(() => import('./pages/CredentialsPage'))
const VirtualTokensPage = lazy(() => import('./pages/VirtualTokensPage'))
const GroupsPage = lazy(() => import('./pages/GroupsPage'))
const UsersPage = lazy(() => import('./pages/UsersPage'))
const AuditPage = lazy(() => import('./pages/AuditPage'))
const ObservabilityPage = lazy(() => import('./pages/ObservabilityPage'))
const SettingsPage = lazy(() => import('./pages/SettingsPage'))

class AppErrorBoundary extends Component<{ children: ReactNode }, { error: Error | null }> {
  state = { error: null as Error | null }

  static getDerivedStateFromError(error: Error) {
    return { error }
  }

  componentDidCatch(error: Error) {
    console.error('console crashed', error)
  }

  render() {
    if (this.state.error) {
      return (
        <div className="flex min-h-svh items-center justify-center bg-canvas p-6">
          <div className="surface-card w-full max-w-md px-6 py-8 text-center">
            <h1 className="text-base font-semibold text-ink">页面渲染失败</h1>
            <p className="mt-2 text-sm leading-6 text-muted">
              控制台遇到未处理的错误。刷新页面后重试；如果问题持续，请联系管理员。
            </p>
            <Button
              variant="primary"
              className="mt-5"
              onClick={() => window.location.reload()}
            >
              <RotateCcw aria-hidden className="h-4 w-4" />
              刷新页面
            </Button>
          </div>
        </div>
      )
    }
    return this.props.children
  }
}

function UnauthorizedListener() {
  const navigate = useNavigate()
  const location = useLocation()

  useEffect(() => {
    const handler = () => {
      if (location.pathname === '/login') return
      const returnTo = `${location.pathname}${location.search}`
      navigate(`/login?expired=1&return_to=${encodeURIComponent(returnTo)}`, { replace: true })
    }
    window.addEventListener(UNAUTHORIZED_EVENT, handler)
    return () => window.removeEventListener(UNAUTHORIZED_EVENT, handler)
  }, [location.pathname, location.search, navigate])

  return null
}

export default function App() {
  return (
    <ThemeProvider>
      <ToastProvider>
        <TooltipProvider delayDuration={350}>
          <AppErrorBoundary>
            <UnauthorizedListener />
            <Suspense fallback={<PageLoading label="正在载入控制台…" />}>
              <Routes>
              <Route path="/login" element={<LoginPage />} />
              <Route element={<ProtectedLayout />}>
                <Route index element={<ChatPage />} />
                <Route path="agents" element={<AgentsPage />} />
                <Route path="agents/:agentId" element={<AgentDetailPage />} />
                <Route path="kube" element={<KubeAdminPage />}>
                  <Route index element={<KubeOverviewPage />} />
                  <Route path="clusters" element={<KubeClustersPage />} />
                  <Route path="config" element={<KubeConfigPage />} />
                  <Route path="mcp" element={<KubeMcpPage />} />
                  <Route path="associations/:kind/:id" element={<KubeAssociationPage />} />
                </Route>
                <Route path="kagent" element={<Navigate to="/kube" replace />} />
                <Route path="lark" element={<LarkAppsPage />} />
                <Route path="credentials" element={<CredentialsPage />} />
                <Route path="virtual-tokens" element={<VirtualTokensPage />} />
                <Route path="groups" element={<GroupsPage />} />
                <Route path="users" element={<UsersPage />} />
                <Route path="audit" element={<AuditPage />} />
                <Route path="observability" element={<ObservabilityPage />} />
                <Route path="settings" element={<SettingsPage />} />
              </Route>
                <Route path="*" element={<NotFoundPage />} />
              </Routes>
            </Suspense>
          </AppErrorBoundary>
        </TooltipProvider>
      </ToastProvider>
    </ThemeProvider>
  )
}
