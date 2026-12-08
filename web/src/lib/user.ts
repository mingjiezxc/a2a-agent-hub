/** Compact avatar initials: one CJK character, or up to two Latin initials. */
export function initials(name: string): string {
  const trimmed = name.trim()
  if (!trimmed) return 'U'
  if (/[\u3400-\u9fff]/.test(trimmed)) return Array.from(trimmed)[0]
  const parts = trimmed.split(/\s+/).filter(Boolean)
  if (parts.length >= 2) return `${parts[0][0] ?? ''}${parts[1][0] ?? ''}`.toUpperCase()
  return Array.from(trimmed).slice(0, 2).join('').toUpperCase()
}
