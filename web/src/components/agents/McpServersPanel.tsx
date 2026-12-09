import { useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Plus, RefreshCw, Server, Trash2 } from 'lucide-react'
import { apiRequest, describeApiError, toApiError } from '../../lib/api'
import { zodFieldErrors, type FieldErrors } from '../../lib/forms'
import { queryKeys } from '../../lib/query-keys'
import {
  httpUrlSchema,
  mcpServerListSchema,
  mcpServerSchema,
  type MCPServer,
} from '../../lib/schemas'
import { formatRelativeTime } from '../../lib/format'
import { z } from 'zod'
import { useCurrentUser } from '../../hooks/use-me'
import { Badge } from '../ui/Badge'
import { Button } from '../ui/Button'
import { ConfirmDialog, Modal } from '../ui/Dialog'
import { EmptyState, ErrorState, InlineAlert, Skeleton } from '../ui/Feedback'
import { Field, Input } from '../ui/Field'
import { CopyableValue } from '../ui/Copy'
import { SectionHeader } from '../ui/Surface'
import { useToast } from '../ui/Toast'
import { Tooltip } from '../ui/Tooltip'

const mcpFormSchema = z.object({
  name: z.string().trim().min(1, '请输入名称').max(60, '名称最多 60 个字符'),
  url: httpUrlSchema,
  headerName: z.string().trim(),
  headerValue: z.string(),
})

type McpForm = z.infer<typeof mcpFormSchema>

const EMPTY_FORM: McpForm = { name: '', url: '', headerName: 'Authorization', headerValue: '' }

export function McpServersPanel({ agentId }: { agentId: string }) {
  const { isAdmin } = useCurrentUser()
  const queryClient = useQueryClient()
  const { notify } = useToast()
  const [dialogOpen, setDialogOpen] = useState(false)
  const [deleteTarget, setDeleteTarget] = useState<MCPServer | null>(null)
  const [form, setForm] = useState<McpForm>(EMPTY_FORM)
  const [errors, setErrors] = useState<FieldErrors>({})
  const [serverError, setServerError] = useState('')

  const serversQuery = useQuery({
    queryKey: queryKeys.mcpServers(agentId),
    enabled: isAdmin,
    queryFn: ({ signal }) =>
      apiRequest(`/api/agents/${encodeURIComponent(agentId)}/mcp-servers`, {
        schema: mcpServerListSchema,
        signal,
      }),
  })

  const createMutation = useMutation({
    mutationFn: (body: {
      name: string
      url: string
      headers: Record<string, string>
    }) =>
      apiRequest(`/api/agents/${encodeURIComponent(agentId)}/mcp-servers`, {
        method: 'POST',
        body,
        schema: mcpServerSchema,
      }),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: queryKeys.mcpServers(agentId) })
      void queryClient.invalidateQueries({ queryKey: queryKeys.agent(agentId) })
      void queryClient.invalidateQueries({ queryKey: queryKeys.agents })
      setDialogOpen(false)
      notify({ title: 'MCP Server 已添加', variant: 'success' })
    },
    onError: (error) => {
      setServerError(describeApiError(error, '添加 MCP Server 失败'))
    },
  })

  const deleteMutation = useMutation({
    mutationFn: (server: MCPServer) =>
      apiRequest<null>(`/api/mcp-servers/${encodeURIComponent(server.id)}`, {
        method: 'DELETE',
      }),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: queryKeys.mcpServers(agentId) })
      void queryClient.invalidateQueries({ queryKey: queryKeys.agent(agentId) })
      void queryClient.invalidateQueries({ queryKey: queryKeys.agents })
      setDeleteTarget(null)
      notify({ title: 'MCP Server 已删除', variant: 'success' })
    },
    onError: (error) => {
      notify({ title: '删除失败', description: describeApiError(error), variant: 'error' })
    },
  })

  const refreshMutation = useMutation({
    mutationFn: (server: MCPServer) =>
      apiRequest(`/api/mcp-servers/${encodeURIComponent(server.id)}/refresh`, {
        method: 'POST',
        schema: mcpServerSchema,
      }),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: queryKeys.mcpServers(agentId) })
      void queryClient.invalidateQueries({ queryKey: queryKeys.agent(agentId) })
      notify({ title: '工具缓存已刷新', variant: 'success' })
    },
    onError: (error) => {
      notify({ title: '刷新工具失败', description: describeApiError(error), variant: 'error' })
    },
  })

  function openCreateDialog() {
    setForm(EMPTY_FORM)
    setErrors({})
    setServerError('')
    setDialogOpen(true)
  }

  function update<K extends keyof McpForm>(key: K, value: McpForm[K]) {
    setForm((current) => ({ ...current, [key]: value }))
    setErrors((current) => ({ ...current, [key]: '' }))
  }

  function handleSubmit() {
    const parsed = mcpFormSchema.safeParse(form)
    if (!parsed.success) {
      setErrors(zodFieldErrors(parsed.error))
      return
    }
    const values = parsed.data
    const headers: Record<string, string> = {}
    if (values.headerName.trim() && values.headerValue.trim()) {
      headers[values.headerName.trim()] = values.headerValue.trim()
    }
    setServerError('')
    createMutation.mutate({
      name: values.name.trim(),
      url: values.url.trim(),
      headers,
    })
  }

  const servers = serversQuery.data ?? []

  if (!isAdmin) {
    return (
      <div className="surface-card">
        <EmptyState
          icon={Server}
          title="需要管理员权限"
          description="MCP Server 的查看与配置仅对管理员开放。"
        />
      </div>
    )
  }

  return (
    <div className="space-y-4">
      <SectionHeader
        title="MCP Servers"
        description="关联到该 Agent 的上游 MCP Server。工具会以 mcp__<agent>__<server>__<tool> 暴露给 MCP 客户端。"
        icon={Server}
        actions={
          isAdmin ? (
            <Button variant="secondary" size="sm" onClick={openCreateDialog}>
              <Plus aria-hidden className="h-3.5 w-3.5" />
              添加 MCP Server
            </Button>
          ) : undefined
        }
      />

      {serversQuery.isPending ? (
        <div className="grid gap-3 md:grid-cols-2">
          {Array.from({ length: 2 }, (_, index) => (
            <div key={index} className="surface-card space-y-3 p-4">
              <Skeleton className="h-4 w-1/3" />
              <Skeleton className="h-3 w-2/3" />
              <Skeleton className="h-12 w-full" />
            </div>
          ))}
        </div>
      ) : serversQuery.isError ? (
        <ErrorState
          title="无法加载 MCP Server"
          message={toApiError(serversQuery.error).message}
          onRetry={() => void serversQuery.refetch()}
          compact
        />
      ) : servers.length === 0 ? (
        <div className="surface-card">
          <EmptyState
            icon={Server}
            title="没有关联的 MCP Server"
            description="添加一个 Streamable HTTP MCP Server，并刷新工具缓存后即可通过 Hub 代理调用。"
            action={
              isAdmin ? (
                <Button variant="secondary" size="sm" onClick={openCreateDialog}>
                  <Plus aria-hidden className="h-3.5 w-3.5" />
                  添加 MCP Server
                </Button>
              ) : undefined
            }
          />
        </div>
      ) : (
        <div className="grid gap-3 md:grid-cols-2">
          {servers.map((server) => (
            <div key={server.id} className="surface-card p-4">
              <div className="flex items-start justify-between gap-2">
                <div className="min-w-0">
                  <div className="flex flex-wrap items-center gap-1.5">
                    <p className="truncate text-sm font-semibold text-ink">{server.name}</p>
                    <Badge variant={server.enabled ? 'success' : 'neutral'}>
                      {server.enabled ? '已启用' : '已停用'}
                    </Badge>
                  </div>
                  <p className="mt-1 text-xs text-subtle">
                    工具缓存：{server.tools.length} 个 · 更新于{' '}
                    {formatRelativeTime(server.tools_refreshed_at)}
                  </p>
                </div>
                {isAdmin ? (
                  <div className="flex shrink-0 items-center gap-0.5">
                    <Tooltip label="刷新工具缓存">
                      <Button
                        variant="ghost"
                        size="icon-sm"
                        aria-label={`刷新 ${server.name} 的工具缓存`}
                        onClick={() => refreshMutation.mutate(server)}
                        disabled={
                          refreshMutation.isPending && refreshMutation.variables?.id === server.id
                        }
                      >
                        <RefreshCw
                          aria-hidden
                          className={`h-3.5 w-3.5 ${
                            refreshMutation.isPending &&
                            refreshMutation.variables?.id === server.id
                              ? 'animate-spin'
                              : ''
                          }`}
                        />
                      </Button>
                    </Tooltip>
                    <Tooltip label="删除">
                      <Button
                        variant="ghost"
                        size="icon-sm"
                        aria-label={`删除 ${server.name}`}
                        className="hover:bg-danger-soft hover:text-danger"
                        onClick={() => setDeleteTarget(server)}
                      >
                        <Trash2 aria-hidden className="h-3.5 w-3.5" />
                      </Button>
                    </Tooltip>
                  </div>
                ) : null}
              </div>

              <div className="mt-2">
                <CopyableValue value={server.url} />
              </div>

              {server.tools.length ? (
                <div className="mt-3 flex flex-wrap gap-1.5">
                  {server.tools.slice(0, 10).map((tool) => (
                    <Badge key={tool.name} variant="outline" title={tool.description}>
                      {tool.name}
                    </Badge>
                  ))}
                  {server.tools.length > 10 ? (
                    <Badge variant="neutral">+{server.tools.length - 10}</Badge>
                  ) : null}
                </div>
              ) : (
                <p className="mt-3 text-xs text-subtle">尚未缓存工具，可点击刷新。</p>
              )}
            </div>
          ))}
        </div>
      )}

      <Modal
        open={dialogOpen}
        onOpenChange={setDialogOpen}
        title="添加 MCP Server"
        description="填写 Streamable HTTP MCP Server 地址。认证 Header 会加密保存，不会回显。"
        footer={
          <>
            <Button variant="ghost" onClick={() => setDialogOpen(false)} disabled={createMutation.isPending}>
              取消
            </Button>
            <Button variant="primary" onClick={handleSubmit} loading={createMutation.isPending}>
              添加
            </Button>
          </>
        }
      >
        <div className="space-y-4">
          {serverError ? <InlineAlert tone="danger">{serverError}</InlineAlert> : null}
          <Field label="名称" htmlFor="mcp-name" required error={errors.name}>
            <Input
              id="mcp-name"
              value={form.name}
              onChange={(event) => update('name', event.target.value)}
              placeholder="search"
              aria-invalid={Boolean(errors.name)}
            />
          </Field>
          <Field
            label="MCP Server URL"
            htmlFor="mcp-url"
            required
            error={errors.url}
            hint="例如 https://mcp.example.com/mcp"
          >
            <Input
              id="mcp-url"
              value={form.url}
              onChange={(event) => update('url', event.target.value)}
              placeholder="https://mcp.example.com/mcp"
              aria-invalid={Boolean(errors.url)}
            />
          </Field>
          <div className="grid gap-4 sm:grid-cols-2">
            <Field label="认证 Header（可选）" htmlFor="mcp-header-name" error={errors.headerName}>
              <Input
                id="mcp-header-name"
                value={form.headerName}
                onChange={(event) => update('headerName', event.target.value)}
                placeholder="Authorization"
              />
            </Field>
            <Field label="Header 值" htmlFor="mcp-header-value" error={errors.headerValue}>
              <Input
                id="mcp-header-value"
                type="password"
                value={form.headerValue}
                onChange={(event) => update('headerValue', event.target.value)}
                placeholder="Bearer …"
                autoComplete="new-password"
              />
            </Field>
          </div>
        </div>
      </Modal>

      <ConfirmDialog
        open={Boolean(deleteTarget)}
        onOpenChange={(open) => {
          if (!open) setDeleteTarget(null)
        }}
        title="删除 MCP Server"
        description={`确定删除「${deleteTarget?.name ?? ''}」吗？通过 Hub 代理的相关工具将立即不可用。`}
        confirmLabel="删除"
        destructive
        loading={deleteMutation.isPending}
        onConfirm={() => {
          if (deleteTarget) deleteMutation.mutate(deleteTarget)
        }}
      />
    </div>
  )
}
