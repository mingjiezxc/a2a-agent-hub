import { Link } from 'react-router-dom'
import { Compass } from 'lucide-react'
import { buttonClasses } from '../components/ui/Button'

export default function NotFoundPage() {
  return (
    <div className="flex min-h-svh items-center justify-center bg-canvas p-6">
      <div className="surface-card w-full max-w-md px-6 py-10 text-center">
        <span className="mx-auto mb-4 flex h-12 w-12 items-center justify-center rounded-full bg-accent-soft text-accent">
          <Compass aria-hidden className="h-6 w-6" />
        </span>
        <p className="text-xs font-medium uppercase tracking-wide text-subtle">404</p>
        <h1 className="mt-1 text-lg font-semibold text-ink">页面不存在</h1>
        <p className="mt-2 text-sm leading-6 text-muted">
          你要访问的地址不存在或已被移动。可以回到对话页继续使用控制台。
        </p>
        <Link to="/" className={buttonClasses('primary', 'md') + ' mt-6'}>
          回到对话
        </Link>
      </div>
    </div>
  )
}
