import { render, screen } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { toolCallSchema } from '../../lib/schemas'
import { TurnActivity } from './MessageParts'

describe('TurnActivity', () => {
  it('starts collapsed even while live so tool traffic does not expand the panel', () => {
    const tools = [
      toolCallSchema.parse({
        id: 'call-1',
        name: 'gitlab_search',
        status: 'running',
        source: 'agent',
      }),
    ]
    const { container, rerender } = render(
      <TurnActivity thoughts="先想一想" tools={tools} live />,
    )
    const details = container.querySelector('details')
    expect(details).not.toBeNull()
    expect(details).not.toHaveAttribute('open')
    expect(screen.getByText('实时')).toBeInTheDocument()
    expect(screen.getByText(/思考与工具过程 · 1 个工具/)).toBeInTheDocument()

    // A reader who opens the panel keeps it open across live updates.
    ;(details as HTMLDetailsElement).open = true
    rerender(<TurnActivity thoughts="继续思考" tools={tools} live />)
    expect(details).toHaveAttribute('open')
  })
})
