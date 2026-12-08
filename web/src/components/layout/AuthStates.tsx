import type { ReactNode } from 'react'
import { Link, Navigate, useLocation } from 'react-router-dom'
import { ShieldX } from 'lucide-react'
import { toApiError } from '../../lib/api'
import { useCurrentUser, useMeQuery } from '../../hooks/use-me'
import { AppShell } from './AppShell'
import { EmptyState, ErrorState, PageLoading } from '../ui/Feedback'
import { PageScroll } from '../ui/Surface'

/** Wraps the authenticated shell: resolves `/api/me` and redirects to login. */
export function ProtectedLayout() {
  const meQuery = useMeQuery()
  const location = useLocation()

  if (meQuery.isPending) {
    return <PageLoading />
  }

  if (meQuery.isError) {
    const error = toApiError(meQuery.error)
    if (error.isUnauthorized) {
      const returnTo = `${location.pathname}${location.search}`
      return <Navigate to={`/login?return_to=${encodeURIComponent(returnTo)}`} replace />
    }
    return (
      <div className="flex min-h-svh items-center justify-center bg-canvas p-6">
        <ErrorState
          title="无法载入当前账号"
          message={error.message}
          traceId={error.traceId}
          onRetry={() => void meQuery.refetch()}
          className="w-full max-w-lg"
        />
      </div>
    )
  }

  return <AppShell me={meQuery.data} />
}

export function ForbiddenState({ message }: { message?: string }) {
  return (
    <PageScroll>
      <div className="surface-card mx-auto max-w-xl">
        <EmptyState
          icon={ShieldX}
          title="需要管理员权限"
          description={
            message ??
            '当前账号是普通成员，只能访问对话、自己的令牌和用量。请联系管理员提升权限。'
          }
          action={
            <Link
              to="/"
              className="inline-flex h-9 items-center rounded-lg bg-accent px-3.5 text-sm font-medium text-accent-fg hover:bg-accent-strong focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent focus-visible:ring-offset-2 focus-visible:ring-offset-canvas"
            >
              回到对话
            </Link>
          }
        />
      </div>
    </PageScroll>
  )
}

export function AdminGate({ children }: { children: ReactNode }) {
  const { user } = useCurrentUser()
  if (user?.role !== 'admin') return <ForbiddenState />
  return <>{children}</>
}
