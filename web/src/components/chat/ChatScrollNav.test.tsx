import type { ComponentProps } from 'react'
import { describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen } from '@testing-library/react'
import { ChatScrollNav } from './ChatScrollNav'
import { TooltipProvider } from '../ui/Tooltip'

const TURNS = [
  { index: 0, preview: '第一问' },
  { index: 1, preview: '第二问' },
  { index: 2, preview: '' },
]

function renderNav(overrides: Partial<ComponentProps<typeof ChatScrollNav>> = {}) {
  const onJumpToTurn = vi.fn()
  const onBackToBottom = vi.fn()
  render(
    <TooltipProvider>
      <ChatScrollNav
        turns={TURNS}
        activeTurnIndex={1}
        showBackToBottom
        onJumpToTurn={onJumpToTurn}
        onBackToBottom={onBackToBottom}
        {...overrides}
      />
    </TooltipProvider>,
  )
  return { onJumpToTurn, onBackToBottom }
}

describe('ChatScrollNav', () => {
  it('hides turn navigation when there is only one turn', () => {
    renderNav({ turns: [{ index: 0, preview: '只有一轮' }], activeTurnIndex: 0 })
    expect(screen.queryByRole('navigation', { name: '对话轮次' })).not.toBeInTheDocument()
  })

  it('renders numbered turn buttons and marks the active turn', () => {
    const { onJumpToTurn } = renderNav()

    expect(screen.getByRole('navigation', { name: '对话轮次' })).toBeInTheDocument()
    const first = screen.getByRole('button', { name: '第 1 轮：第一问' })
    const active = screen.getByRole('button', { name: '第 2 轮：第二问' })
    const emptyPreview = screen.getByRole('button', { name: '第 3 轮对话' })

    expect(first).toHaveTextContent('1')
    expect(first).not.toHaveAttribute('aria-current')
    expect(active).toHaveAttribute('aria-current', 'true')
    expect(emptyPreview).toHaveTextContent('3')

    fireEvent.click(first)
    expect(onJumpToTurn).toHaveBeenCalledWith(0)
  })

  it('shows the back-to-bottom button only when requested', () => {
    const onBackToBottom = vi.fn()
    const { rerender } = render(
      <TooltipProvider>
        <ChatScrollNav
          turns={TURNS}
          activeTurnIndex={1}
          showBackToBottom
          onJumpToTurn={vi.fn()}
          onBackToBottom={onBackToBottom}
        />
      </TooltipProvider>,
    )

    const button = screen.getByRole('button', { name: '回到最下面' })
    expect(button).toBeInTheDocument()
    fireEvent.click(button)
    expect(onBackToBottom).toHaveBeenCalledTimes(1)

    rerender(
      <TooltipProvider>
        <ChatScrollNav
          turns={TURNS}
          activeTurnIndex={1}
          showBackToBottom={false}
          onJumpToTurn={vi.fn()}
          onBackToBottom={vi.fn()}
        />
      </TooltipProvider>,
    )
    expect(screen.queryByRole('button', { name: '回到最下面' })).not.toBeInTheDocument()
  })
})
