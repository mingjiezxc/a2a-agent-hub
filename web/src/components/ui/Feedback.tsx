import type { ReactNode } from 'react'
import type { LucideIcon } from 'lucide-react'
import { AlertTriangle, CircleAlert, CircleCheck, Info, Loader2, RotateCcw } from 'lucide-react'
import { cn } from '../../lib/utils'
import { Button } from './Button'
import { CopyButton } from './Copy'

export function Spinner({ className, label = '加载中' }: { className?: string; label?: string }) {
  return (
    <span role="status" aria-label={label} className={cn('inline-flex', className)}>
      <Loader2 aria-hidden className="h-4 w-4 animate-spin" />
    </span>
  )
}

export function Skeleton({ className }: { className?: string }) {
  return <div aria-hidden className={cn('skeleton h-4 w-full', className)} />
}

export function SkeletonList({ rows = 3 }: { rows?: number }) {
  return (
    <div className="space-y-3" role="status" aria-label="内容加载中">
      {Array.from({ length: rows }, (_, index) => (
        <div key={index} className="surface-card space-y-3 p-4">
          <Skeleton className="h-4 w-1/3" />
          <Skeleton className="h-3 w-full" />
          <Skeleton className="h-3 w-4/5" />
        </div>
      ))}
    </div>
  )
}

export function EmptyState({
  icon: Icon,
  title,
  description,
  action,
  className,
}: {
  icon?: LucideIcon
  title: string
  description?: string
  action?: ReactNode
  className?: string
}) {
  return (
    <div
      className={cn(
        'flex flex-col items-center justify-center px-6 py-12 text-center',
        className,
      )}
    >
      {Icon ? (
        <span className="mb-3 flex h-11 w-11 items-center justify-center rounded-full bg-accent-soft text-accent">
          <Icon aria-hidden className="h-5 w-5" />
        </span>
      ) : null}
      <h3 className="text-sm font-semibold text-ink">{title}</h3>
      {description ? (
        <p className="mt-1.5 max-w-md text-xs leading-5 text-muted">{description}</p>
      ) : null}
      {action ? <div className="mt-4">{action}</div> : null}
    </div>
  )
}

export function ErrorState({
  title = '加载失败',
  message,
  traceId,
  onRetry,
  retryLabel = '重试',
  compact = false,
  className,
}: {
  title?: string
  message: string
  traceId?: string
  onRetry?: () => void
  retryLabel?: string
  compact?: boolean
  className?: string
}) {
  return (
    <div
      role="alert"
      className={cn(
        'surface-card flex flex-col items-center justify-center px-6 text-center',
        compact ? 'py-6' : 'py-12',
        className,
      )}
    >
      <span className="mb-3 flex h-10 w-10 items-center justify-center rounded-full bg-danger-soft text-danger">
        <CircleAlert aria-hidden className="h-5 w-5" />
      </span>
      <h3 className="text-sm font-semibold text-ink">{title}</h3>
      <p className="mt-1.5 max-w-lg text-xs leading-5 text-muted">{message}</p>
      {traceId ? (
        <div className="mt-2 flex items-center gap-1 text-xs text-subtle">
          <span>Trace</span>
          <code className="font-mono">{traceId}</code>
          <CopyButton value={traceId} label="复制 Trace ID" size="icon-sm" />
        </div>
      ) : null}
      {onRetry ? (
        <Button variant="secondary" size="sm" className="mt-4" onClick={onRetry}>
          <RotateCcw aria-hidden className="h-3.5 w-3.5" />
          {retryLabel}
        </Button>
      ) : null}
    </div>
  )
}

export type AlertTone = 'info' | 'success' | 'warning' | 'danger'

const alertClasses: Record<AlertTone, string> = {
  info: 'border-accent/30 bg-accent-soft text-accent',
  success: 'border-success/30 bg-success-soft text-success',
  warning: 'border-warning/30 bg-warning-soft text-warning',
  danger: 'border-danger/30 bg-danger-soft text-danger',
}

const alertIcons = {
  info: Info,
  success: CircleCheck,
  warning: AlertTriangle,
  danger: CircleAlert,
} as const

export function InlineAlert({
  tone = 'info',
  title,
  children,
  className,
  action,
}: {
  tone?: AlertTone
  title?: string
  children: ReactNode
  className?: string
  action?: ReactNode
}) {
  const Icon = alertIcons[tone]
  return (
    <div
      role={tone === 'danger' ? 'alert' : 'status'}
      className={cn('flex items-start gap-2.5 rounded-lg border px-3.5 py-3', alertClasses[tone], className)}
    >
      <Icon aria-hidden className="mt-0.5 h-4 w-4 shrink-0" />
      <div className="min-w-0 flex-1 text-xs leading-5">
        {title ? <p className="font-semibold">{title}</p> : null}
        <div className={cn(title && 'mt-0.5')}>{children}</div>
      </div>
      {action ? <div className="shrink-0">{action}</div> : null}
    </div>
  )
}

export function PageLoading({ label = '正在加载工作区…' }: { label?: string }) {
  return (
    <div className="flex min-h-svh items-center justify-center bg-canvas">
      <div className="flex flex-col items-center gap-3 text-muted">
        <Loader2 aria-hidden className="h-5 w-5 animate-spin text-accent" />
        <p className="text-xs" role="status">
          {label}
        </p>
      </div>
    </div>
  )
}
