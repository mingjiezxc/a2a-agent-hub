import { useId, type KeyboardEvent } from 'react'
import { ArrowUp, Square } from 'lucide-react'
import { Kbd } from '../ui/Surface'
import { Button } from '../ui/Button'
import { Spinner } from '../ui/Feedback'
import { cn } from '../../lib/utils'

export function Composer({
  value,
  onChange,
  onSend,
  onCancel,
  disabled,
  streaming,
  canCancel,
  cancelling,
  agentName,
  placeholder,
}: {
  value: string
  onChange: (value: string) => void
  onSend: () => void
  onCancel: () => void
  disabled: boolean
  streaming: boolean
  canCancel: boolean
  cancelling: boolean
  agentName: string
  placeholder?: string
}) {
  const inputId = useId()
  const canSend = !disabled && !streaming && value.trim().length > 0

  function handleKeyDown(event: KeyboardEvent<HTMLTextAreaElement>) {
    if (event.key !== 'Enter' || event.shiftKey) return
    event.preventDefault()
    if (event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229) return
    if (canSend) onSend()
  }

  return (
    <div className="shrink-0 border-t border-line bg-canvas/80 px-3 py-3 backdrop-blur sm:px-5">
      <div className="mx-auto w-full max-w-3xl">
        <div
          className={cn(
            'rounded-xl border border-line bg-surface p-2 shadow-card transition-colors',
            'focus-within:border-accent focus-within:ring-2 focus-within:ring-accent/15',
          )}
        >
          <label htmlFor={inputId} className="sr-only">
            输入消息
          </label>
          <textarea
            id={inputId}
            rows={1}
            value={value}
            onChange={(event) => onChange(event.target.value)}
            onKeyDown={handleKeyDown}
            disabled={disabled}
            placeholder={placeholder ?? '输入消息，按 Enter 发送，Shift + Enter 换行'}
            className="composer-textarea max-h-40 min-h-11 w-full resize-y bg-transparent px-2 py-1.5 text-sm text-ink placeholder:text-subtle focus-visible:outline-none disabled:cursor-not-allowed disabled:opacity-60"
          />
          <div className="flex flex-wrap items-center gap-2 px-1">
            <p className="hidden items-center gap-1 text-xs text-subtle sm:flex">
              <Kbd>Enter</Kbd> 发送 · <Kbd>Shift</Kbd> + <Kbd>Enter</Kbd> 换行
            </p>
            <p className="text-xs text-subtle sm:hidden">
              {agentName ? `发送给 ${agentName}` : '选择 Agent 后发送'}
            </p>
            <div className="ml-auto flex items-center gap-2">
              {agentName ? (
                <span className="hidden max-w-52 truncate text-xs text-subtle md:inline">
                  发送给 {agentName}
                </span>
              ) : null}
              {streaming ? (
                <Button
                  variant="secondary"
                  size="sm"
                  onClick={onCancel}
                  disabled={!canCancel || cancelling}
                  title={canCancel ? '取消本轮回复' : '等待回合开始后即可取消'}
                >
                  {cancelling ? (
                    <Spinner label="正在取消" />
                  ) : (
                    <Square aria-hidden className="h-3.5 w-3.5" />
                  )}
                  {cancelling ? '取消中…' : '停止'}
                </Button>
              ) : (
                <Button
                  variant="primary"
                  size="sm"
                  onClick={onSend}
                  disabled={!canSend}
                  aria-label="发送消息"
                >
                  <ArrowUp aria-hidden className="h-4 w-4" />
                  发送
                </Button>
              )}
            </div>
          </div>
        </div>
        <p className="mt-1.5 text-center text-xs text-subtle">
          Agent 的回复可能包含不准确内容，请自行核验重要信息。
        </p>
      </div>
    </div>
  )
}
