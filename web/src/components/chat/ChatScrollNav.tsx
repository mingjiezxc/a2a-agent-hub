import { ArrowDown } from 'lucide-react'
import { cn } from '../../lib/utils'
import { Button } from '../ui/Button'
import { Tooltip } from '../ui/Tooltip'

export interface ChatScrollNavTurn {
  index: number
  preview: string
}

export interface ChatScrollNavProps {
  turns: ReadonlyArray<ChatScrollNavTurn>
  activeTurnIndex: number
  showBackToBottom: boolean
  onJumpToTurn: (index: number) => void
  onBackToBottom: () => void
}

/**
 * Floating transcript controls: numbered turn navigation and a return-to-bottom
 * button. It sits over the scroll viewport without taking layout width.
 */
export function ChatScrollNav({
  turns,
  activeTurnIndex,
  showBackToBottom,
  onJumpToTurn,
  onBackToBottom,
}: ChatScrollNavProps) {
  const showTurnNav = turns.length >= 2

  return (
    <div className="pointer-events-none absolute inset-0 z-10">
      {showTurnNav ? (
        <nav
          aria-label="对话轮次"
          className="scroll-elegant pointer-events-auto absolute right-2 top-1/2 flex max-h-[60%] -translate-y-1/2 flex-col gap-1 overflow-y-auto rounded-full border border-line bg-surface/95 p-1 shadow-lg backdrop-blur"
        >
          {turns.map((turn) => {
            const label = turn.preview
              ? `第 ${turn.index + 1} 轮：${turn.preview}`
              : `第 ${turn.index + 1} 轮对话`
            const active = turn.index === activeTurnIndex
            return (
              <Tooltip key={turn.index} label={label} side="left">
                <Button
                  variant={active ? 'soft' : 'ghost'}
                  size="icon-sm"
                  aria-label={label}
                  aria-current={active ? 'true' : undefined}
                  className={cn(
                    'h-8 w-8 rounded-full p-0 text-xs',
                    active ? 'font-semibold ring-1 ring-accent' : 'font-medium',
                  )}
                  onClick={() => onJumpToTurn(turn.index)}
                >
                  {turn.index + 1}
                </Button>
              </Tooltip>
            )
          })}
        </nav>
      ) : null}

      {showBackToBottom ? (
        <Button
          variant="secondary"
          size="sm"
          className={cn(
            'pointer-events-auto absolute bottom-3 bg-surface/95 shadow-lg backdrop-blur',
            showTurnNav ? 'right-12' : 'right-3',
          )}
          onClick={onBackToBottom}
        >
          <ArrowDown aria-hidden className="h-3.5 w-3.5" />
          回到最下面
        </Button>
      ) : null}
    </div>
  )
}
