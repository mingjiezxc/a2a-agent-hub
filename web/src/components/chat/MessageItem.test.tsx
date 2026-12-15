import { describe, expect, it } from 'vitest'
import { render, screen } from '@testing-library/react'
import { MessageItem } from './MessageItem'
import { messageSchema } from '../../lib/schemas'

describe('MessageItem failure state', () => {
  it('shows error_code and reason instead of an empty reply', () => {
    const message = messageSchema.parse({
      id: 'msg_1',
      role: 'assistant',
      content: '',
      error_code: '1006',
      error_message: '上游服务调用失败：Agent 任务执行失败: boom',
    })
    render(<MessageItem message={message} agentName="sre-dev-agent" />)
    const alert = screen.getByRole('alert')
    expect(alert).toHaveTextContent('1006')
    expect(alert).toHaveTextContent('boom')
    expect(screen.queryByText('（空回复）')).not.toBeInTheDocument()
  })

  it('shows the code and a fallback when an old row has no reason', () => {
    const message = messageSchema.parse({
      id: 'msg_2',
      role: 'assistant',
      content: '',
      error_code: '1008',
    })
    render(<MessageItem message={message} agentName="sre-dev-agent" />)
    const alert = screen.getByRole('alert')
    expect(alert).toHaveTextContent('1008')
    expect(alert).toHaveTextContent('未记录失败原因')
  })
})
