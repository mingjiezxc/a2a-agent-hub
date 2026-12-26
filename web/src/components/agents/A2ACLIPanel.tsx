import { Link } from 'react-router-dom'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { KeyRound, Terminal } from 'lucide-react'
import { apiRequest, describeApiError, toApiError } from '../../lib/api'
import { queryKeys } from '../../lib/query-keys'
import { a2aCliConfigSchema } from '../../lib/schemas'
import { Badge } from '../ui/Badge'
import { CopyableValue, CopyButton } from '../ui/Copy'
import { ErrorState, InlineAlert, Skeleton } from '../ui/Feedback'
import { SectionHeader } from '../ui/Surface'
import { SwitchField } from '../ui/Switch'
import { useToast } from '../ui/Toast'

function CommandBlock({ label, value }: { label: string; value: string }) {
  return (
    <div>
      <div className="mb-1 flex items-center justify-between gap-2">
        <p className="text-xs font-medium text-ink">{label}</p>
        <CopyButton value={value} label={`复制${label}命令`} size="sm" />
      </div>
      <pre
        tabIndex={0}
        role="region"
        aria-label={`${label}命令`}
        className="token-value overflow-x-auto px-3 py-2 text-xs"
      >
        {value}
      </pre>
    </div>
  )
}

export function A2ACLIPanel({
  agentId,
  agentStatus,
}: {
  agentId: string
  agentStatus: string
}) {
  const queryClient = useQueryClient()
  const { notify } = useToast()

  const configQuery = useQuery({
    queryKey: queryKeys.a2aCli(agentId),
    queryFn: ({ signal }) =>
      apiRequest(`/api/agents/${encodeURIComponent(agentId)}/a2a-cli`, {
        schema: a2aCliConfigSchema,
        signal,
      }),
    retry: false,
  })

  const toggleMutation = useMutation({
    mutationFn: (enabled: boolean) =>
      apiRequest(`/api/agents/${encodeURIComponent(agentId)}/a2a-cli`, {
        method: 'PUT',
        body: { enabled },
        schema: a2aCliConfigSchema,
      }),
    onSuccess: (config) => {
      queryClient.setQueryData(queryKeys.a2aCli(agentId), config)
      notify({
        title: config.enabled ? '已开启 A2A CLI 接入' : '已关闭 A2A CLI 接入',
        description: config.enabled ? '使用下方 Card URL 和访问令牌即可调用。' : undefined,
        variant: 'success',
      })
    },
    onError: (error) => {
      notify({ title: '更新 A2A CLI 接入失败', description: describeApiError(error), variant: 'error' })
    },
  })

  if (configQuery.isPending) {
    return (
      <div className="surface-card space-y-3 p-4" role="status" aria-label="A2A CLI 配置加载中">
        <Skeleton className="h-5 w-1/4" />
        <Skeleton className="h-3 w-2/3" />
        <Skeleton className="h-10 w-full" />
      </div>
    )
  }

  if (configQuery.isError) {
    const error = toApiError(configQuery.error)
    return (
      <ErrorState
        title="无法加载 A2A CLI 配置"
        message={error.message}
        traceId={error.traceId}
        onRetry={() => void configQuery.refetch()}
      />
    )
  }

  const config = configQuery.data
  const cardURL = config.card_url
  const commands = [
    {
      label: '查看 Agent Card',
      value: `a2a card get -a "${cardURL}" --auth "Bearer $A2A_TOKEN"`,
    },
    {
      label: '发送消息',
      value: `a2a send -a "${cardURL}" --auth "Bearer $A2A_TOKEN" "你好"`,
    },
    {
      label: '列出任务',
      value: `a2a task list -a "${cardURL}" --auth "Bearer $A2A_TOKEN"`,
    },
  ]

  return (
    <div className="space-y-4">
      <section className="surface-card p-4">
        <SectionHeader
          title="A2A CLI 接入"
          description="让官方 a2a 命令行客户端以 A2A 协议操作此 Agent。"
          icon={Terminal}
        />
        <div className="mt-3">
          <SwitchField
            id="a2a-cli-enabled"
            label="允许通过 a2a CLI 访问"
            description="默认开启。开启后仍需有效的访问令牌（个人访问令牌或虚拟令牌）和此 Agent 的访问权限。"
            checked={config.enabled}
            disabled={toggleMutation.isPending}
            onCheckedChange={(checked) => toggleMutation.mutate(checked)}
          />
        </div>
        {config.enabled && agentStatus === 'error' ? (
          <InlineAlert tone="warning" className="mt-3">
            Agent 当前卡片解析异常，CLI 可以连接，但发送消息可能失败。
          </InlineAlert>
        ) : null}
        {!config.enabled ? (
          <p className="mt-3 text-xs leading-5 text-subtle">
            关闭后卡片、消息与任务接口都会返回 404；已经在 Hub 中开始的回合仍会按正常流程收尾。
          </p>
        ) : (
          <div className="mt-4 space-y-4 border-t border-line pt-4">
            <div className="space-y-2">
              <p className="text-xs text-subtle">Agent Card URL</p>
              <CopyableValue value={cardURL} label="复制 Agent Card URL" size="md" />
              <p className="text-xs text-subtle">JSON-RPC Endpoint</p>
              <CopyableValue value={config.rpc_url} label="复制 JSON-RPC Endpoint" />
            </div>
            <div className="rounded-lg border border-line bg-surface-muted/40 p-3">
              <div className="flex flex-wrap items-center gap-1.5">
                <KeyRound aria-hidden className="h-3.5 w-3.5 text-accent" />
                <p className="text-xs font-medium text-ink">访问令牌</p>
                {config.required_scopes.map((scope) => (
                  <Badge key={scope} variant="outline" className="font-mono">
                    {scope}
                  </Badge>
                ))}
              </div>
              <p className="mt-1.5 text-xs leading-5 text-muted">
                在
                <Link to="/credentials" className="mx-1 text-accent hover:text-accent-strong">
                  访问令牌
                </Link>
                页面创建包含上述 scope 的个人访问令牌，或在
                <Link to="/virtual-tokens" className="mx-1 text-accent hover:text-accent-strong">
                  虚拟令牌
                </Link>
                页面创建仅授权此 Agent 的虚拟令牌，并替换命令中的{' '}
                <code className="font-mono">$A2A_TOKEN</code>
                。个人访问令牌还会受 Agent ACL 约束；虚拟令牌只使用显式授权。
              </p>
            </div>
            <div className="space-y-3 border-t border-line pt-4">
              <p className="text-xs text-subtle">命令示例</p>
              {commands.map((command) => (
                <CommandBlock key={command.label} label={command.label} value={command.value} />
              ))}
            </div>
          </div>
        )}
      </section>
    </div>
  )
}
