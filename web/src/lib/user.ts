import type { UserSummary } from './schemas'

/** Compact avatar initials: one CJK character, or up to two Latin initials. */
export function initials(name: string): string {
  const trimmed = name.trim()
  if (!trimmed) return 'U'
  if (/[\u3400-\u9fff]/.test(trimmed)) return Array.from(trimmed)[0]
  const parts = trimmed.split(/\s+/).filter(Boolean)
  if (parts.length >= 2) return `${parts[0][0] ?? ''}${parts[1][0] ?? ''}`.toUpperCase()
  return Array.from(trimmed).slice(0, 2).join('').toUpperCase()
}

/** Name-first identity; open_id is never used as a label. */
export function displayName(user: UserSummary): string {
  return user.name || user.email || user.union_id || user.lark_user_id || user.id
}

/** Secondary line for a user row: email or a Lark identity, never open_id. */
export function identityHint(user: UserSummary): string {
  return user.email || user.union_id || user.lark_user_id || user.id
}
