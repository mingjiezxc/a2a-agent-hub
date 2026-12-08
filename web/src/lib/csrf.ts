/**
 * CSRF token resolution.
 *
 * The contract says mutating requests must send `X-CSRF-Token` equal to the
 * `a2a_csrf` cookie. `/api/me` also returns `csrf_token`, which we keep as a
 * fallback for embeddings/tests where the cookie is not readable.
 */

const CSRF_COOKIE = 'a2a_csrf'
let fallbackToken = ''

export function readCookie(name: string): string {
  if (typeof document === 'undefined' || !document.cookie) return ''
  const encoded = `${encodeURIComponent(name)}=`
  for (const part of document.cookie.split(';')) {
    const entry = part.trim()
    if (entry.startsWith(encoded)) return decodeURIComponent(entry.slice(encoded.length))
    if (entry.startsWith(`${name}=`)) return decodeURIComponent(entry.slice(name.length + 1))
  }
  return ''
}

export function setCsrfFallback(token: string): void {
  fallbackToken = token || ''
}

export function getCsrfToken(): string {
  return readCookie(CSRF_COOKIE) || fallbackToken
}
