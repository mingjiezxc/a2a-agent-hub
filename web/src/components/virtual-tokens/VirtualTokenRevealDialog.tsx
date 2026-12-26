import { useState } from 'react'
import { Copy, ShieldAlert } from 'lucide-react'
import type { Agent, CreatedVirtualToken } from '../../lib/schemas'
import { copyText } from '../../lib/clipboard'
import { absoluteURL } from '../../lib/local-config'
import { Button } from '../ui/Button'
import { Modal } from '../ui/Dialog'
import { InlineAlert } from '../ui/Feedback'
import { useToast } from '../ui/Toast'

/**
 * One-time virtual-token reveal. The secret exists only in the create response
 * and this component's props; it is dropped when the dialog closes.
 */
export function VirtualTokenRevealDialog({
  credential,
  agents,
  onClose,
}: {
  credential: CreatedVirtualToken | null
  agents: Agent[]
  onClose: () => void
}) {
  const { notify } = useToast()
  const [copied, setCopied] = useState(false)

  async function handleCopy() {
    if (!credential) return
    const ok = await copyText(credential.token)
    if (!ok) {
      notify({ title: '复制失败', description: '请手动选择令牌文本复制', variant: 'error' })
      return
    }
    setCopied(true)
    notify({ title: '虚拟令牌已复制', variant: 'success' })
  }

  function handleClose() {
    setCopied(false)
    onClose()
  }

  const firstAgentID = credential?.agent_ids[0] ?? ''
  const firstAgent = agents.find((agent) => agent.id === firstAgentID)
  const cardURL = firstAgentID
    ? absoluteURL(`/a2a/agents/${encodeURIComponent(firstAgentID)}/.well-known/agent-card.json`)
    : ''
  const rpcURL = firstAgentID
    ? absoluteURL(`/a2a/agents/${encodeURIComponent(firstAgentID)}/rpc`)
    : ''

  return (
    <Modal
      open={credential !== null}
      onOpenChange={(open) => {
        if (!open) handleClose()
      }}
      title="虚拟令牌已创建"
      description="请立即复制完整令牌并保存到安全的密码管理器。关闭后将无法再次查看。"
      size="md"
      preventClose
      footer={
        <Button variant="primary" onClick={handleClose}>
          我已安全保存，关闭
        </Button>
      }
    >
      {credential ? (
        <div className="space-y-4">
          <InlineAlert tone="warning" title="这是唯一一次显示完整令牌">
            服务端只保存令牌哈希。若丢失，只能撤销并重新创建。
          </InlineAlert>

          <div>
            <p className="mb-1.5 text-xs font-medium text-ink">虚拟令牌</p>
            <div className="flex items-stretch gap-2">
              <input
                readOnly
                value={credential.token}
                aria-label="完整虚拟令牌"
                onFocus={(event) => event.currentTarget.select()}
                className="token-value min-w-11 flex-1 px-3 py-2 select-all"
              />
              <Button
                variant="secondary"
                onClick={() => void handleCopy()}
                aria-label="复制完整虚拟令牌"
              >
                <Copy aria-hidden className="h-4 w-4" />
                {copied ? '已复制' : '复制'}
              </Button>
            </div>
            <p className="mt-1.5 text-xs text-subtle">
              名称 {credential.name} · 前缀 <code className="font-mono">{credential.prefix}</code>
            </p>
          </div>

          <div>
            <p className="mb-1.5 text-xs font-medium text-ink">
              A2A 调用示例
              {firstAgent ? `（${firstAgent.name || firstAgent.id}）` : ''}
            </p>
            <pre
              tabIndex={0}
              role="region"
              aria-label="A2A 调用示例"
              className="token-value overflow-x-auto p-3 text-xs leading-5"
            >
{`${cardURL ? `GET  ${cardURL}\n` : ''}${rpcURL ? `POST ${rpcURL}\n` : ''}Authorization: Bearer ${credential.token}`}
            </pre>
            <p className="mt-1.5 text-xs leading-5 text-subtle">
              其他已授权 Agent 使用各自路径下的 Card 与 RPC 地址。JSON-RPC 方法仍是 A2A 协议方法。
            </p>
          </div>

          <dl className="grid grid-cols-2 gap-3 rounded-lg border border-line bg-surface-muted/40 p-3 text-xs">
            <div>
              <dt className="text-subtle">固定能力</dt>
              <dd className="mt-1 text-ink">读取 Card、发送消息、查询/取消任务</dd>
            </div>
            <div>
              <dt className="text-subtle">授权 Agent</dt>
              <dd className="mt-1 text-ink">
                {credential.agent_ids
                  .map((id) => agents.find((agent) => agent.id === id)?.name || id)
                  .join('、')}
              </dd>
            </div>
          </dl>

          <p className="flex items-start gap-1.5 text-xs leading-5 text-subtle">
            <ShieldAlert aria-hidden className="mt-0.5 h-3.5 w-3.5 shrink-0" />
            不要把令牌写入代码仓库、日志或截图。该令牌仅用于 A2A 入站接口，不能访问 MCP 或管理员
            API；怀疑泄露时请立即在列表中撤销。
          </p>
        </div>
      ) : null}
    </Modal>
  )
}
