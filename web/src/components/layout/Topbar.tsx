import { useState } from 'react'
import { useNavigate } from 'react-router-dom'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import * as DialogPrimitive from '@radix-ui/react-dialog'
import { ChevronDown, LogOut, Menu, Moon, Settings, Sun, X } from 'lucide-react'
import { apiRequest, describeApiError } from '../../lib/api'
import { roleLabel } from '../../lib/labels'
import { initials } from '../../lib/user'
import { queryKeys } from '../../lib/query-keys'
import type { Me } from '../../lib/schemas'
import { useTheme } from '../theme/ThemeProvider'
import { Button } from '../ui/Button'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from '../ui/DropdownMenu'
import { useToast } from '../ui/Toast'
import { Tooltip } from '../ui/Tooltip'
import { SidebarNav } from './SidebarNav'

function sectionTitle(pathname: string): string {
  if (pathname === '/') return '对话'
  if (pathname.startsWith('/agents/')) return 'Agent 详情'
  if (pathname === '/agents') return 'Agents'
  if (pathname === '/kube' || pathname.startsWith('/kube/')) return 'Kube Admin'
  if (pathname === '/lark') return '飞书应用'
  if (pathname === '/credentials') return '访问令牌'
  if (pathname === '/groups') return '用户组'
  if (pathname === '/users') return '用户'
  if (pathname === '/audit') return '审计日志'
  if (pathname === '/observability') return '可观测'
  if (pathname === '/settings') return '设置'
  return '控制台'
}

function Avatar({ name, url }: { name: string; url: string }) {
  const [failed, setFailed] = useState(false)
  if (url && !failed) {
    return (
      <img
        src={url}
        alt=""
        referrerPolicy="no-referrer"
        onError={() => setFailed(true)}
        className="h-7 w-7 shrink-0 rounded-full border border-line object-cover"
      />
    )
  }
  return (
    <span
      aria-hidden
      className="flex h-7 w-7 shrink-0 items-center justify-center rounded-full bg-accent-soft text-xs font-semibold text-accent"
    >
      {initials(name)}
    </span>
  )
}

function MobileNav({
  open,
  onOpenChange,
  me,
}: {
  open: boolean
  onOpenChange: (open: boolean) => void
  me: Me
}) {
  return (
    <DialogPrimitive.Root open={open} onOpenChange={onOpenChange}>
      <DialogPrimitive.Portal>
        <DialogPrimitive.Overlay className="dialog-overlay fixed inset-0 z-50 lg:hidden" />
        <DialogPrimitive.Content className="drawer-content fixed inset-y-0 left-0 z-50 flex w-72 max-w-xs flex-col border-r border-line bg-surface lg:hidden">
          <DialogPrimitive.Title className="sr-only">导航菜单</DialogPrimitive.Title>
          <DialogPrimitive.Description className="sr-only">
            访问对话、Agents、飞书应用、访问令牌、审计与可观测页面
          </DialogPrimitive.Description>
          <SidebarNav me={me} onNavigate={() => onOpenChange(false)} />
          <DialogPrimitive.Close asChild>
            <Button
              size="icon-sm"
              variant="ghost"
              aria-label="关闭导航菜单"
              className="absolute right-2 top-2"
            >
              <X aria-hidden className="h-4 w-4" />
            </Button>
          </DialogPrimitive.Close>
        </DialogPrimitive.Content>
      </DialogPrimitive.Portal>
    </DialogPrimitive.Root>
  )
}

export function Topbar({ me, pathname }: { me: Me; pathname: string }) {
  const [mobileNavOpen, setMobileNavOpen] = useState(false)
  const navigate = useNavigate()
  const queryClient = useQueryClient()
  const { notify } = useToast()
  const { resolved, setMode } = useTheme()

  const logout = useMutation({
    mutationFn: () => apiRequest<null>('/api/auth/logout', { method: 'POST' }),
    onSuccess: () => {
      queryClient.removeQueries({ queryKey: queryKeys.me })
      queryClient.clear()
      navigate('/login', { replace: true })
    },
    onError: (error) => {
      notify({
        title: '退出登录失败',
        description: describeApiError(error),
        variant: 'error',
      })
    },
  })

  return (
    <>
      <header className="flex h-14 shrink-0 items-center justify-between gap-3 border-b border-line bg-surface px-3 sm:px-5">
        <div className="flex min-w-0 items-center gap-2">
          <Button
            variant="ghost"
            size="icon-sm"
            className="lg:hidden"
            aria-label="打开导航菜单"
            onClick={() => setMobileNavOpen(true)}
          >
            <Menu aria-hidden className="h-4 w-4" />
          </Button>
          <div className="min-w-0">
            <p className="truncate text-sm font-semibold text-ink">{sectionTitle(pathname)}</p>
            <p className="hidden truncate text-xs text-subtle sm:block">A2A Agent Hub 控制台</p>
          </div>
        </div>

        <div className="flex shrink-0 items-center gap-1">
          <Tooltip label={resolved === 'dark' ? '切换为浅色' : '切换为深色'}>
            <Button
              variant="ghost"
              size="icon-sm"
              aria-label={resolved === 'dark' ? '切换为浅色主题' : '切换为深色主题'}
              onClick={() => setMode(resolved === 'dark' ? 'light' : 'dark')}
            >
              {resolved === 'dark' ? (
                <Sun aria-hidden className="h-4 w-4" />
              ) : (
                <Moon aria-hidden className="h-4 w-4" />
              )}
            </Button>
          </Tooltip>

          <DropdownMenu>
            <DropdownMenuTrigger asChild>
              <button
                type="button"
                className="flex items-center gap-2 rounded-lg px-1.5 py-1 text-left transition-colors hover:bg-surface-muted focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent"
                aria-label="用户菜单"
              >
                <Avatar name={me.user.name} url={me.user.avatar_url} />
                <span className="hidden min-w-0 sm:block">
                  <span className="block max-w-32 truncate text-xs font-medium text-ink">
                    {me.user.name || '未命名用户'}
                  </span>
                  <span className="block text-xs text-subtle">{roleLabel(me.user.role)}</span>
                </span>
                <ChevronDown aria-hidden className="hidden h-3.5 w-3.5 text-subtle sm:block" />
              </button>
            </DropdownMenuTrigger>
            <DropdownMenuContent>
              <DropdownMenuLabel>
                <span className="block truncate text-xs font-medium text-ink">
                  {me.user.name || '未命名用户'}
                </span>
                <span className="mt-0.5 block truncate text-xs text-subtle">
                  {me.user.email || me.user.open_id || '飞书账号'}
                </span>
              </DropdownMenuLabel>
              <DropdownMenuSeparator />
              <DropdownMenuItem asChild>
                <button type="button" className="w-full" onClick={() => navigate('/settings')}>
                  <Settings aria-hidden className="h-3.5 w-3.5" />
                  设置
                </button>
              </DropdownMenuItem>
              <DropdownMenuSeparator />
              <DropdownMenuItem
                className="text-danger data-[highlighted]:bg-danger-soft"
                onSelect={() => logout.mutate()}
                disabled={logout.isPending}
              >
                <LogOut aria-hidden className="h-3.5 w-3.5" />
                {logout.isPending ? '正在退出…' : '退出登录'}
              </DropdownMenuItem>
            </DropdownMenuContent>
          </DropdownMenu>
        </div>
      </header>
      <MobileNav open={mobileNavOpen} onOpenChange={setMobileNavOpen} me={me} />
    </>
  )
}
