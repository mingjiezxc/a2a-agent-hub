import type { ReactNode } from 'react'
import { cn } from '../../lib/utils'
import type { BadgeVariant } from '../../lib/labels'

const variantClasses: Record<BadgeVariant, string> = {
  neutral: 'border-transparent bg-surface-muted text-muted',
  accent: 'border-transparent bg-accent-soft text-accent',
  success: 'border-transparent bg-success-soft text-success',
  warning: 'border-transparent bg-warning-soft text-warning',
  danger: 'border-transparent bg-danger-soft text-danger',
  outline: 'border-line-strong bg-transparent text-muted',
}

export interface BadgeProps {
  variant?: BadgeVariant
  dot?: boolean
  className?: string
  children: ReactNode
  title?: string
}

export function Badge({ variant = 'neutral', dot = false, className, children, title }: BadgeProps) {
  return (
    <span
      title={title}
      className={cn(
        'inline-flex items-center gap-1.5 whitespace-nowrap rounded-full px-2 py-0.5 text-xs font-medium leading-5',
        variantClasses[variant],
        className,
      )}
    >
      {dot ? <span aria-hidden className="h-1.5 w-1.5 rounded-full bg-current" /> : null}
      {children}
    </span>
  )
}

export function StatusBadge({
  label,
  variant,
  dot = true,
  className,
}: {
  label: string
  variant: BadgeVariant
  dot?: boolean
  className?: string
}) {
  return (
    <Badge variant={variant} dot={dot} className={className}>
      {label}
    </Badge>
  )
}
