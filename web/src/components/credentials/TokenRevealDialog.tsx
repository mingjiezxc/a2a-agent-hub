import { useState } from 'react'
import { Copy, ShieldAlert } from 'lucide-react'
import type { CreatedCredential } from '../../lib/schemas'
import { copyText } from '../../lib/clipboard'
import { formatDateTime } from '../../lib/format'
import { Button } from '../ui/Button'
import { Modal } from '../ui/Dialog'
import { InlineAlert } from '../ui/Feedback'
import { useToast } from '../ui/Toast'

/**
 * One-time credential reveal. The token is only ever rendered from the create
 * response and is gone from the UI as soon as this dialog closes. It is
 * intentionally not dismissible by overlay click or Escape.
 */
export function TokenRevealDialog({
  credential,
  onClose,
}: {
  credential: CreatedCredential | null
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
    notify({ title: '令牌已复制', variant: 'success' })
  }

  function handleClose() {
    setCopied(false)
    onClose()
  }

  return (
    <Modal
      open={credential !== null}
      onOpenChange={(open) => {
        if (!open) handleClose()
      }}
      title="访问令牌已创建"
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
            <p className="mb-1.5 text-xs font-medium text-ink">令牌</p>
            <div className="flex items-stretch gap-2">
              <input
                readOnly
                value={credential.token}
                aria-label="完整访问令牌"
                onFocus={(event) => event.currentTarget.select()}
                className="token-value min-w-11 flex-1 px-3 py-2 select-all"
              />
              <Button variant="secondary" onClick={() => void handleCopy()} aria-label="复制完整令牌">
                <Copy aria-hidden className="h-4 w-4" />
                {copied ? '已复制' : '复制'}
              </Button>
            </div>
            <p className="mt-1.5 text-xs text-subtle">
              前缀 <code className="font-mono">{credential.prefix}</code> · 名称{' '}
              {credential.name}
            </p>
          </div>

          <div>
            <p className="mb-1.5 text-xs font-medium text-ink">MCP 客户端配置</p>
            <pre
              tabIndex={0}
              role="region"
              aria-label="MCP 客户端配置示例"
              className="token-value overflow-x-auto p-3 text-xs leading-5"
            >
{`POST /mcp
Authorization: Bearer ${credential.token}`}
            </pre>
          </div>

          <dl className="grid grid-cols-2 gap-3 rounded-lg border border-line bg-surface-muted/40 p-3 text-xs">
            <div>
              <dt className="text-subtle">权限范围</dt>
              <dd className="mt-1 flex flex-wrap gap-1">
                {credential.scopes.map((scope) => (
                  <span key={scope} className="rounded bg-surface px-1.5 py-0.5 font-mono text-ink">
                    {scope}
                  </span>
                ))}
              </dd>
            </div>
            <div>
              <dt className="text-subtle">有效期至</dt>
              <dd className="mt-1 text-ink">{formatDateTime(credential.expires_at)}</dd>
            </div>
          </dl>

          <p className="flex items-start gap-1.5 text-xs leading-5 text-subtle">
            <ShieldAlert aria-hidden className="mt-0.5 h-3.5 w-3.5 shrink-0" />
            不要把令牌写入代码仓库、日志或截图。怀疑泄露时请立即在列表中撤销。
          </p>
        </div>
      ) : null}
    </Modal>
  )
}
