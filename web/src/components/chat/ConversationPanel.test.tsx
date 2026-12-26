import { describe, expect, it, vi } from 'vitest'
import { fireEvent, screen, waitFor } from '@testing-library/react'
import { ConversationPanel } from './ConversationPanel'
import ChatPage from '../../pages/ChatPage'
import { agentSchema, conversationSchema } from '../../lib/schemas'
import {
  errorResponse,
  jsonResponse,
  renderWithProviders,
  urlOf,
} from '../../test/harness'

const CONVERSATION = conversationSchema.parse({
  id: 'cv_1',
  agent_id: 'ag_1',
  agent_name: '研究 Agent',
  title: '旧标题',
  last_message: '你好',
})

function stubFetch(
  handler: (input: RequestInfo | URL, init?: RequestInit) => Promise<Response> | Response,
) {
  const mock = vi.fn(
    async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => handler(input, init),
  )
  vi.stubGlobal('fetch', mock)
  return mock
}

function renderPanel(onRename: (conversation: typeof CONVERSATION, title: string) => Promise<boolean>) {
  return renderWithProviders(
    <ConversationPanel
      conversations={[CONVERSATION]}
      activeId="cv_1"
      isLoading={false}
      error={null}
      onRetry={vi.fn()}
      onSelect={vi.fn()}
      onNew={vi.fn()}
      onDelete={vi.fn()}
      onRename={onRename}
    />,
  )
}

describe('ConversationPanel rename', () => {
  it('renames inline with Enter and exits edit mode', async () => {
    const onRename = vi.fn(async () => true)
    renderPanel(onRename)

    fireEvent.click(screen.getByRole('button', { name: '重命名会话：旧标题' }))
    const input = screen.getByLabelText('会话标题')
    fireEvent.change(input, { target: { value: ' 新标题 ' } })
    fireEvent.keyDown(input, { key: 'Enter' })

    await waitFor(() => expect(onRename).toHaveBeenCalledWith(CONVERSATION, '新标题'))
    await waitFor(() => expect(screen.queryByLabelText('会话标题')).not.toBeInTheDocument())
  })

  it('ignores Enter while an IME composition is active', () => {
    const onRename = vi.fn(async () => true)
    renderPanel(onRename)

    fireEvent.click(screen.getByRole('button', { name: '重命名会话：旧标题' }))
    const input = screen.getByLabelText('会话标题')
    fireEvent.change(input, { target: { value: '新标题' } })
    fireEvent.keyDown(input, { key: 'Enter', isComposing: true })
    // Safari can report the confirming Enter with keyCode 229 after compositionend.
    fireEvent.keyDown(input, { key: 'Enter', keyCode: 229 })

    expect(onRename).not.toHaveBeenCalled()
    expect(screen.getByLabelText('会话标题')).toBeInTheDocument()
  })

  it('ignores Escape while an IME composition is active', () => {
    const onRename = vi.fn(async () => true)
    renderPanel(onRename)

    fireEvent.click(screen.getByRole('button', { name: '重命名会话：旧标题' }))
    const input = screen.getByLabelText('会话标题')
    fireEvent.keyDown(input, { key: 'Escape', isComposing: true })
    fireEvent.keyDown(input, { key: 'Escape', keyCode: 229 })

    expect(onRename).not.toHaveBeenCalled()
    expect(screen.getByLabelText('会话标题')).toBeInTheDocument()
  })

  it('cancels with Escape without calling the API', () => {
    const onRename = vi.fn(async () => true)
    renderPanel(onRename)

    fireEvent.click(screen.getByRole('button', { name: '重命名会话：旧标题' }))
    const input = screen.getByLabelText('会话标题')
    fireEvent.change(input, { target: { value: '新标题' } })
    fireEvent.keyDown(input, { key: 'Escape' })

    expect(onRename).not.toHaveBeenCalled()
    expect(screen.queryByLabelText('会话标题')).not.toBeInTheDocument()
    expect(screen.getByRole('button', { name: '重命名会话：旧标题' })).toBeInTheDocument()
  })

  it('rejects an empty title locally', () => {
    const onRename = vi.fn(async () => true)
    renderPanel(onRename)

    fireEvent.click(screen.getByRole('button', { name: '重命名会话：旧标题' }))
    const input = screen.getByLabelText('会话标题')
    fireEvent.change(input, { target: { value: '   ' } })
    fireEvent.keyDown(input, { key: 'Enter' })

    expect(onRename).not.toHaveBeenCalled()
    expect(screen.getByRole('alert')).toHaveTextContent('请输入会话标题')
    expect(screen.getByLabelText('会话标题')).toBeInTheDocument()
  })
})

describe('ChatPage rename integration', () => {
  it('PATCHes the title and refreshes the conversation queries', async () => {
    const agent = agentSchema.parse({ id: 'ag_1', name: '研究 Agent', status: 'online' })
    const renamed = { ...CONVERSATION, title: '新标题' }
    let listCalls = 0
    let detailCalls = 0
    const mock = stubFetch((input, init) => {
      const url = urlOf(input)
      const method = init?.method ?? 'GET'
      if (method === 'PATCH' && url.includes('/api/conversations/cv_1')) {
        return jsonResponse(renamed)
      }
      if (url.includes('/api/conversations/cv_1')) {
        detailCalls += 1
        return jsonResponse({ conversation: CONVERSATION, messages: [] })
      }
      if (url.includes('/api/conversations')) {
        listCalls += 1
        return jsonResponse([CONVERSATION])
      }
      if (url.includes('/api/agents')) return jsonResponse([agent])
      return jsonResponse(null)
    })

    renderWithProviders(<ChatPage />, { route: '/?c=cv_1&agent=ag_1' })

    fireEvent.click(await screen.findByRole('button', { name: '重命名会话：旧标题' }))
    const input = screen.getByLabelText('会话标题')
    fireEvent.change(input, { target: { value: '新标题' } })
    fireEvent.keyDown(input, { key: 'Enter' })

    await waitFor(() => {
      const call = mock.mock.calls.find((entry) => entry[1]?.method === 'PATCH')
      expect(call, 'PATCH /api/conversations/cv_1 must be sent').toBeTruthy()
      expect(urlOf(call![0])).toContain('/api/conversations/cv_1')
      expect(JSON.parse(String(call![1]?.body))).toEqual({ title: '新标题' })
    })

    expect(await screen.findByText('会话已重命名')).toBeInTheDocument()
    await waitFor(() => expect(listCalls).toBeGreaterThanOrEqual(2))
    await waitFor(() => expect(detailCalls).toBeGreaterThanOrEqual(2))
  })

  it('keeps edit mode and toasts when the rename fails', async () => {
    const agent = agentSchema.parse({ id: 'ag_1', name: '研究 Agent', status: 'online' })
    stubFetch((input, init) => {
      const url = urlOf(input)
      const method = init?.method ?? 'GET'
      if (method === 'PATCH' && url.includes('/api/conversations/cv_1')) {
        return errorResponse(1001, 400, '标题过长')
      }
      if (url.includes('/api/conversations/cv_1')) {
        return jsonResponse({ conversation: CONVERSATION, messages: [] })
      }
      if (url.includes('/api/conversations')) return jsonResponse([CONVERSATION])
      if (url.includes('/api/agents')) return jsonResponse([agent])
      return jsonResponse(null)
    })

    renderWithProviders(<ChatPage />, { route: '/?c=cv_1&agent=ag_1' })

    fireEvent.click(await screen.findByRole('button', { name: '重命名会话：旧标题' }))
    const input = screen.getByLabelText('会话标题')
    fireEvent.change(input, { target: { value: '新标题' } })
    fireEvent.keyDown(input, { key: 'Enter' })

    expect(await screen.findByText('重命名失败')).toBeInTheDocument()
    expect(screen.getByText('标题过长')).toBeInTheDocument()
    expect(screen.getByLabelText('会话标题')).toBeInTheDocument()
  })
})
