import { describe, expect, it } from 'vitest'
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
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

describe('MessageItem attachments', () => {
  it('renders saved attachment parts with a download link and metadata', () => {
    const message = messageSchema.parse({
      id: 'msg_att',
      role: 'user',
      content: '用户发送了 1 个附件：\n1. report.pdf — 文件，application/pdf，1.5 KB',
      parts: [
        {
          type: 'attachment',
          id: 'att_1',
          name: 'report.pdf',
          kind: 'file',
          mime: 'application/pdf',
          size_bytes: 1536,
          url: '/api/attachments/att_1/content',
        },
      ],
    })
    render(<MessageItem message={message} agentName="sre-dev-agent" />)
    const link = screen.getByRole('link', { name: 'report.pdf' })
    expect(link).toHaveAttribute('href', '/api/attachments/att_1/content')
    expect(link).toHaveAttribute('target', '_blank')
    expect(screen.getByText('1 个附件')).toBeInTheDocument()
    expect(screen.getByText('1.5 KB')).toBeInTheDocument()
    expect(screen.getByText('application/pdf')).toBeInTheDocument()
  })

  it('shows attachment-only messages without the empty-message placeholder', () => {
    const message = messageSchema.parse({
      id: 'msg_att_only',
      role: 'user',
      content: '',
      parts: [
        {
          type: 'attachment',
          id: 'att_2',
          name: 'photo.png',
          kind: 'image',
          mime: 'image/png',
          size_bytes: 2048,
          url: '/api/attachments/att_2/content',
        },
      ],
    })
    render(<MessageItem message={message} agentName="sre-dev-agent" />)
    expect(screen.queryByText('（空消息）')).not.toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'photo.png' })).toHaveAttribute(
      'href',
      '/api/attachments/att_2/content',
    )
  })

  it('ignores malformed parts and keeps the plain user message', () => {
    const message = messageSchema.parse({
      id: 'msg_bad_parts',
      role: 'user',
      content: 'plain text',
      parts: [{ type: 'attachment' }, 'junk', null, { type: 'other', id: 'x' }],
    })
    render(<MessageItem message={message} agentName="sre-dev-agent" />)
    expect(screen.getByText('plain text')).toBeInTheDocument()
    expect(screen.queryByRole('list', { name: '附件' })).not.toBeInTheDocument()
  })
})


describe('MessageItem process panel', () => {
  it('shows persisted thoughts and tools collapsed and expandable', () => {
    const message = messageSchema.parse({
      id: 'msg_process',
      role: 'assistant',
      content: '最终答案',
      thoughts: '内部推理：先取服务列表',
      tools: [{ id: 'call-1', name: 'list_services', status: 'ok', source: 'agent', duration_ms: 30 }],
    })
    render(<MessageItem message={message} agentName="sre-dev-agent" />)
    expect(screen.getByText('最终答案')).toBeInTheDocument()
    const summary = screen.getByText(/思考与工具过程/)
    const details = summary.closest('details')
    expect(details).not.toHaveAttribute('open')
    expect(details).toHaveTextContent('内部推理：先取服务列表')
    expect(details).toHaveTextContent('list_services')
  })

  it('shows complete reasoning and tool args/result without card-style budgets', async () => {
    const longThought = '推理'.repeat(3000) // > Lark card's 1400-byte excerpt cap
    const manyTools = Array.from({ length: 45 }, (_, i) => ({
      id: `call-${i}`,
      name: `tool_${i}`,
      status: 'ok',
      source: 'agent',
      args: { cmd: `echo ${i}` },
      result: { stdout: `output-${i}` },
    }))
    const message = messageSchema.parse({
      id: 'msg_full_process',
      role: 'assistant',
      content: '最终答案',
      thoughts: longThought,
      tools: manyTools,
    })
    render(<MessageItem message={message} agentName="sre-dev-agent" />)
    expect(screen.getByText(longThought)).toBeInTheDocument()
    expect(screen.getAllByText(/工具调用 · 45/)).toHaveLength(1)
    const toggles = screen.getAllByText('查看入参与结果')
    expect(toggles).toHaveLength(45)
    await userEvent.setup().click(toggles[0])
    expect(screen.getByText(/"cmd": "echo 0"/)).toBeInTheDocument()
    expect(screen.getByText(/"stdout": "output-0"/)).toBeInTheDocument()
  })

  it('shows tool errors in the process panel', () => {
    const message = messageSchema.parse({
      id: 'msg_tool_error',
      role: 'assistant',
      content: '失败',
      tools: [{ id: 'call-err', name: 'run_shell', status: 'error', error: 'permission denied' }],
    })
    render(<MessageItem message={message} agentName="sre-dev-agent" />)
    expect(screen.getByText('查看入参与结果')).toBeInTheDocument()
    expect(screen.getByText('permission denied')).toBeInTheDocument()
  })

  it('omits the process panel for a plain assistant message', () => {
    const message = messageSchema.parse({
      id: 'msg_plain',
      role: 'assistant',
      content: '只有答案',
    })
    render(<MessageItem message={message} agentName="sre-dev-agent" />)
    expect(screen.queryByText(/思考与工具过程/)).not.toBeInTheDocument()
    expect(screen.queryByText('思考过程')).not.toBeInTheDocument()
  })
})

describe('MessageItem HITL history', () => {
  it('keeps the question, tool args and decision visible after confirmation', () => {
    const message = messageSchema.parse({
      id: 'msg_hitl',
      role: 'user',
      content: '已批准工具：kubectl_apply',
      created_at: 1_700_000_000_000,
      parts: [
        {
          type: 'hitl',
          status: 'answered',
          request: {
            id: 'ir_1',
            kind: 'tool_approval',
            hint: '需要批准集群变更',
            tools: [
              {
                id: 'tool-1',
                call_id: 'call-1',
                name: 'kubectl_apply',
                args: { namespace: 'mystore', image: 'example:v2' },
              },
            ],
          },
          decision: {
            kind: 'tool_approval',
            approvals: [{ id: 'tool-1', approved: false, rejection_reason: '范围太大' }],
            note: '先灰度',
          },
        },
      ],
    })
    render(<MessageItem message={message} agentName="sre-dev-agent" />)
    expect(screen.getByText(/确认记录/)).toBeInTheDocument()
    expect(screen.getByText('需要批准集群变更')).toBeInTheDocument()
    expect(screen.getByText('kubectl_apply')).toBeInTheDocument()
    expect(screen.getByText('已拒绝')).toBeInTheDocument()
    expect(screen.getByText('原因：范围太大')).toBeInTheDocument()
    expect(screen.getByText(/example:v2/)).toBeInTheDocument()
    expect(screen.getByText('备注：先灰度')).toBeInTheDocument()
    expect(screen.queryByText('已批准工具：kubectl_apply')).not.toBeInTheDocument()
  })

  it('keeps each ask_user question and selected answer visible', () => {
    const message = messageSchema.parse({
      id: 'msg_hitl_ask',
      role: 'user',
      content: 'Which region?：us-east-1',
      parts: [
        {
          type: 'hitl',
          status: 'answered',
          request: {
            id: 'ir_2',
            kind: 'ask_user',
            questions: [
              { question: 'Which region?', choices: ['us-east-1', 'eu-west-1'] },
              { question: 'Anything else?' },
            ],
          },
          decision: {
            kind: 'ask_user',
            answers: [['us-east-1'], ['pep']],
          },
        },
      ],
    })
    render(<MessageItem message={message} agentName="sre-dev-agent" />)
    expect(screen.getByText('Which region?')).toBeInTheDocument()
    expect(screen.getByText('Anything else?')).toBeInTheDocument()
    expect(screen.getByText('us-east-1')).toBeInTheDocument()
    expect(screen.getByText('pep')).toBeInTheDocument()
  })
})
