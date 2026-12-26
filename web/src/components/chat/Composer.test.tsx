import { fireEvent, render, screen } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { Composer } from './Composer'

function renderComposer() {
  const onSend = vi.fn()
  render(
    <Composer
      value="你好"
      onChange={vi.fn()}
      onSend={onSend}
      onCancel={vi.fn()}
      disabled={false}
      streaming={false}
      canCancel={false}
      cancelling={false}
      agentName="研究 Agent"
    />,
  )
  return { onSend, textarea: screen.getByLabelText('输入消息') }
}

describe('Composer keyboard handling', () => {
  it('sends on Enter and leaves Shift+Enter for a newline', () => {
    const { onSend, textarea } = renderComposer()

    fireEvent.keyDown(textarea, { key: 'Enter', shiftKey: true })
    expect(onSend).not.toHaveBeenCalled()

    fireEvent.keyDown(textarea, { key: 'Enter' })
    expect(onSend).toHaveBeenCalledTimes(1)
  })

  it('does not send while an IME composition is active', () => {
    const { onSend, textarea } = renderComposer()

    fireEvent.keyDown(textarea, { key: 'Enter', isComposing: true })
    // Safari can report the confirming Enter with keyCode 229 after compositionend.
    fireEvent.keyDown(textarea, { key: 'Enter', keyCode: 229 })

    expect(onSend).not.toHaveBeenCalled()
  })
})
