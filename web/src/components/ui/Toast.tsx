import {
  createContext,
  useCallback,
  useContext,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from 'react'
import * as ToastPrimitive from '@radix-ui/react-toast'
import { CircleAlert, CircleCheck, Info, X } from 'lucide-react'
import { cn } from '../../lib/utils'

export type ToastVariant = 'default' | 'success' | 'error'

export interface ToastInput {
  title: string
  description?: string
  variant?: ToastVariant
}

interface ToastItem extends ToastInput {
  id: number
}

interface ToastContextValue {
  notify: (toast: ToastInput) => void
}

const ToastContext = createContext<ToastContextValue>({ notify: () => undefined })

// eslint-disable-next-line react-refresh/only-export-components
export function useToast(): ToastContextValue {
  return useContext(ToastContext)
}

const variantIcon = {
  default: Info,
  success: CircleCheck,
  error: CircleAlert,
} as const

const variantIconClass = {
  default: 'text-accent',
  success: 'text-success',
  error: 'text-danger',
} as const

export function ToastProvider({ children }: { children: ReactNode }) {
  const [items, setItems] = useState<ToastItem[]>([])
  const counter = useRef(0)

  const notify = useCallback((toast: ToastInput) => {
    counter.current += 1
    const id = counter.current
    setItems((current) => [...current.slice(-3), { ...toast, id }])
  }, [])

  const remove = useCallback((id: number) => {
    setItems((current) => current.filter((item) => item.id !== id))
  }, [])

  const value = useMemo(() => ({ notify }), [notify])

  return (
    <ToastContext.Provider value={value}>
      <ToastPrimitive.Provider duration={4500} swipeDirection="right">
        {children}
        {items.map((item) => {
          const variant = item.variant ?? 'default'
          const Icon = variantIcon[variant]
          return (
            <ToastPrimitive.Root
              key={item.id}
              open
              onOpenChange={(open) => {
                if (!open) remove(item.id)
              }}
              className={cn(
                'surface-raised pointer-events-auto flex w-full items-start gap-3 border-l-4 px-4 py-3',
                variant === 'error' ? 'border-l-danger' : 'border-l-accent',
              )}
            >
              <Icon aria-hidden className={cn('mt-0.5 h-4 w-4 shrink-0', variantIconClass[variant])} />
              <div className="min-w-0 flex-1">
                <ToastPrimitive.Title className="text-sm font-medium text-ink">
                  {item.title}
                </ToastPrimitive.Title>
                {item.description ? (
                  <ToastPrimitive.Description className="mt-1 text-xs leading-5 text-muted">
                    {item.description}
                  </ToastPrimitive.Description>
                ) : null}
              </div>
              <ToastPrimitive.Close
                aria-label="关闭提示"
                className="rounded-md p-0.5 text-subtle transition-colors hover:bg-surface-muted hover:text-ink focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent"
              >
                <X aria-hidden className="h-3.5 w-3.5" />
              </ToastPrimitive.Close>
            </ToastPrimitive.Root>
          )
        })}
        <ToastPrimitive.Viewport className="toast-viewport pointer-events-none fixed bottom-0 right-0 flex w-full max-w-sm flex-col gap-2 p-4" />
      </ToastPrimitive.Provider>
    </ToastContext.Provider>
  )
}
