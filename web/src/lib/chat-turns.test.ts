import { describe, expect, it } from 'vitest'
import type { ChatMessage } from './schemas'
import { buildChatTurns, chatPreview } from './chat-turns'

function message(id: string, role: string, content: string): ChatMessage {
  return {
    id,
    conversation_id: 'cv_1',
    role,
    content,
    thoughts: '',
    usage: null,
    tools: [],
    trace_id: '',
    error_code: '',
    error_message: '',
    created_at: '2026-12-23T00:00:00Z',
  }
}

describe('chatPreview', () => {
  it('collapses whitespace and trims the preview', () => {
    expect(chatPreview('  第一行\n\n  第二行  ')).toBe('第一行 第二行')
  })

  it('truncates long text to the maximum length including the ellipsis', () => {
    const preview = chatPreview('a'.repeat(80), 10)
    expect(preview).toBe(`${'a'.repeat(9)}…`)
    expect(preview).toHaveLength(10)
  })

  it('returns an empty preview for empty text', () => {
    expect(chatPreview('  \n ')).toBe('')
  })
})

describe('buildChatTurns', () => {
  it('groups each user message with the following non-user messages', () => {
    const messages = [
      message('m1', 'user', '第一问'),
      message('m2', 'assistant', '第一答'),
      message('m3', 'system', '提示'),
      message('m4', 'user', '第二问'),
      message('m5', 'assistant', '第二答'),
    ]

    const { leadingMessages, turns } = buildChatTurns(messages)

    expect(leadingMessages).toEqual([])
    expect(turns).toHaveLength(2)
    expect(turns[0]).toMatchObject({ index: 0, key: 'm1', preview: '第一问' })
    expect(turns[0].messages.map((item) => item.id)).toEqual(['m1', 'm2', 'm3'])
    expect(turns[1]).toMatchObject({ index: 1, key: 'm4', preview: '第二问' })
    expect(turns[1].messages.map((item) => item.id)).toEqual(['m4', 'm5'])
  })

  it('keeps messages before the first user message as leading messages', () => {
    const messages = [
      message('m1', 'system', '会话开始'),
      message('m2', 'assistant', '欢迎'),
      message('m3', 'user', '你好'),
      message('m4', 'assistant', '你好'),
    ]

    const { leadingMessages, turns } = buildChatTurns(messages)

    expect(leadingMessages.map((item) => item.id)).toEqual(['m1', 'm2'])
    expect(turns).toHaveLength(1)
    expect(turns[0].messages.map((item) => item.id)).toEqual(['m3', 'm4'])
  })

  it('returns no turns when there is no user message', () => {
    const messages = [message('m1', 'system', '提示')]

    expect(buildChatTurns(messages)).toEqual({
      leadingMessages: messages,
      turns: [],
    })
  })

  it('uses an empty preview when the user message has no text', () => {
    const { turns } = buildChatTurns([message('m1', 'user', '')])

    expect(turns).toHaveLength(1)
    expect(turns[0].preview).toBe('')
  })
})
