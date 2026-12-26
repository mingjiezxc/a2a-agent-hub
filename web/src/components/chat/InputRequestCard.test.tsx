import { describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { InputRequestCard } from './InputRequestCard'
import { pendingInputSchema } from '../../lib/schemas'

const toolRequest = pendingInputSchema.parse({
  id: 'ir_1',
  turn_id: 'tr_1',
  conversation_id: 'cv_1',
  kind: 'tool_approval',
  hint: '需要批准集群变更',
  tools: [
    { id: 'tool-1', call_id: 'call-1', name: 'kubectl_apply', args: { namespace: 'mystore' } },
    { id: 'tool-2', name: 'kubectl_delete', args: { namespace: 'mystore' } },
  ],
})

describe('InputRequestCard tool approval', () => {
  it('requires a decision for every tool and submits the selected values', async () => {
    const onSubmit = vi.fn(async () => undefined)
    render(
      <InputRequestCard
        request={toolRequest}
        onSubmit={onSubmit}
        onCancel={vi.fn()}
      />,
    )
    const submit = screen.getByRole('button', { name: '提交决定' })
    expect(submit).toBeDisabled()
    expect(screen.getByText('kubectl_apply')).toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: '全部批准' }))
    await waitFor(() => expect(submit).toBeEnabled())
    fireEvent.click(submit)
    await waitFor(() =>
      expect(onSubmit).toHaveBeenCalledWith({
        kind: 'tool_approval',
        approvals: [
          { id: 'tool-1', approved: true },
          { id: 'tool-2', approved: true },
        ],
      }),
    )
  })

  it('sends an optional multiline note with the decision', async () => {
    const onSubmit = vi.fn(async () => undefined)
    render(
      <InputRequestCard request={toolRequest} onSubmit={onSubmit} onCancel={vi.fn()} />,
    )
    fireEvent.click(screen.getByRole('button', { name: '全部批准' }))
    fireEvent.change(screen.getByLabelText('备注（可选）'), {
      target: { value: '  第一行\n第二行  ' },
    })
    fireEvent.click(screen.getByRole('button', { name: '提交决定' }))
    await waitFor(() =>
      expect(onSubmit).toHaveBeenCalledWith({
        kind: 'tool_approval',
        approvals: [
          { id: 'tool-1', approved: true },
          { id: 'tool-2', approved: true },
        ],
        note: '第一行\n第二行',
      }),
    )
  })

  it('collects a rejection reason when rejecting', async () => {
    const onSubmit = vi.fn(async () => undefined)
    render(
      <InputRequestCard request={toolRequest} onSubmit={onSubmit} onCancel={vi.fn()} />,
    )
    const rejectButtons = screen.getAllByRole('button', { name: '拒绝' })
    fireEvent.click(rejectButtons[0])
    fireEvent.click(rejectButtons[1])
    fireEvent.change(screen.getAllByLabelText('拒绝原因（可选）')[0], {
      target: { value: '不在范围内' },
    })
    fireEvent.click(screen.getByRole('button', { name: '提交决定' }))
    await waitFor(() =>
      expect(onSubmit).toHaveBeenCalledWith({
        kind: 'tool_approval',
        approvals: [
          { id: 'tool-1', approved: false, rejection_reason: '不在范围内' },
          { id: 'tool-2', approved: false },
        ],
      }),
    )
  })
})

const askRequest = pendingInputSchema.parse({
  id: 'ir_2',
  kind: 'ask_user',
  questions: [
    { question: 'Which region?', choices: ['us-east-1', 'eu-west-1'] },
    { question: 'Which tags?', choices: ['a', 'b', 'c'], multiple: true },
    { question: 'Anything else?' },
  ],
})

describe('InputRequestCard ask_user', () => {
  it('submits positional answers for select, multi-select and free text', async () => {
    const onSubmit = vi.fn(async () => undefined)
    render(
      <InputRequestCard request={askRequest} onSubmit={onSubmit} onCancel={vi.fn()} />,
    )
    const submit = screen.getByRole('button', { name: '提交决定' })
    expect(submit).toBeDisabled()
    fireEvent.click(screen.getByLabelText('eu-west-1'))
    fireEvent.click(screen.getByLabelText('a'))
    fireEvent.click(screen.getByLabelText('c'))
    fireEvent.change(screen.getByLabelText(/Anything else\?/), { target: { value: 'just this' } })
    await waitFor(() => expect(submit).toBeEnabled())
    fireEvent.click(submit)
    await waitFor(() =>
      expect(onSubmit).toHaveBeenCalledWith({
        kind: 'ask_user',
        answers: [['eu-west-1'], ['a', 'c'], ['just this']],
      }),
    )
  })
})

describe('InputRequestCard ask_user note', () => {
  it('includes a note with answers and omits it when blank', async () => {
    const onSubmit = vi.fn(async () => undefined)
    render(
      <InputRequestCard request={askRequest} onSubmit={onSubmit} onCancel={vi.fn()} />,
    )
    fireEvent.click(screen.getByLabelText('us-east-1'))
    fireEvent.click(screen.getByLabelText('a'))
    fireEvent.change(screen.getByLabelText(/Anything else\?/), { target: { value: '补充' } })
    fireEvent.change(screen.getByLabelText('备注（可选）'), {
      target: { value: '  多行\n备注  ' },
    })
    fireEvent.click(screen.getByRole('button', { name: '提交决定' }))
    await waitFor(() =>
      expect(onSubmit).toHaveBeenCalledWith({
        kind: 'ask_user',
        answers: [['us-east-1'], ['a'], ['补充']],
        note: '多行\n备注',
      }),
    )
  })
})

describe('InputRequestCard unknown', () => {
  it('offers only cancellation', async () => {
    const onCancel = vi.fn(async () => undefined)
    const request = pendingInputSchema.parse({
      id: 'ir_3',
      kind: 'unknown',
      hint: 'not supported',
    })
    render(<InputRequestCard request={request} onSubmit={vi.fn()} onCancel={onCancel} />)
    expect(screen.queryByRole('button', { name: '提交决定' })).not.toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: '取消任务' }))
    await waitFor(() => expect(onCancel).toHaveBeenCalled())
  })
})

describe('InputRequestCard long ask_user', () => {
  it('does not repeat the request text when it equals the question and scrolls long content', () => {
    const question = '诊断结论：请核对变更范围后确认是否继续执行，并核对 kubectl diff 结果后确认是否执行。'
    const request = pendingInputSchema.parse({
      id: 'ir_dup',
      turn_id: 'tr_dup',
      conversation_id: 'cv_dup',
      kind: 'ask_user',
      text: question,
      questions: [{ question, choices: ['确认执行', '取消'] }],
    })
    render(<InputRequestCard request={request} onSubmit={vi.fn()} onCancel={vi.fn()} />)

    expect(screen.getAllByText(question)).toHaveLength(1)
    const scroller = screen.getByText(question).closest('[data-input-scroll]')
    expect(scroller).not.toBeNull()
    expect(scroller).toHaveClass('overflow-y-auto', 'max-h-[45dvh]')
  })

  it('renders markdown in ask_user questions as formatting', () => {
    const request = pendingInputSchema.parse({
      id: 'ir_md',
      turn_id: 'tr_md',
      conversation_id: 'cv_md',
      kind: 'ask_user',
      questions: [{ question: '执行 `kubectl apply` 吗？', choices: ['确认执行'] }],
    })
    render(<InputRequestCard request={request} onSubmit={vi.fn()} onCancel={vi.fn()} />)

    const code = screen.getByText('kubectl apply')
    expect(code.tagName).toBe('CODE')
  })
})
