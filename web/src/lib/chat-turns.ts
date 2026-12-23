import type { ChatMessage } from './schemas'

/** One user-initiated exchange, including every reply until the next user message. */
export interface ChatTurn {
  index: number
  key: string
  preview: string
  messages: ChatMessage[]
}

export interface ChatTurnGrouping {
  leadingMessages: ChatMessage[]
  turns: ChatTurn[]
}

export const CHAT_PREVIEW_LIMIT = 60

/** Normalizes user text into a single-line navigation preview. */
export function chatPreview(text: string, maxLength = CHAT_PREVIEW_LIMIT): string {
  const normalized = text.replace(/\s+/g, ' ').trim()
  if (!normalized) return ''
  if (normalized.length <= maxLength) return normalized
  return `${normalized.slice(0, Math.max(0, maxLength - 1)).trimEnd()}…`
}

/**
 * Splits the rendered transcript into turns. Messages before the first user
 * message stay as leading content and are not addressable from turn navigation.
 */
export function buildChatTurns(messages: ChatMessage[]): ChatTurnGrouping {
  const leadingMessages: ChatMessage[] = []
  const turns: ChatTurn[] = []
  let current: ChatTurn | null = null

  for (const message of messages) {
    if (message.role === 'user') {
      current = {
        index: turns.length,
        key: message.id,
        preview: chatPreview(message.content),
        messages: [message],
      }
      turns.push(current)
    } else if (current) {
      current.messages.push(message)
    } else {
      leadingMessages.push(message)
    }
  }

  return { leadingMessages, turns }
}
