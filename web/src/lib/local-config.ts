/**
 * Small browser-local preferences for the console. The server has no config
 * endpoint, so links that need deployment knowledge (Grafana) are configurable
 * locally and can be baked in at build time with Vite env vars.
 */

const GRAFANA_BASE_KEY = 'a2a.grafana_base_url'

export function normalizeBaseURL(value: string): string {
  const trimmed = value.trim().replace(/\/+$/, '')
  if (!trimmed) return ''
  try {
    const parsed = new URL(trimmed)
    if (parsed.protocol !== 'http:' && parsed.protocol !== 'https:') return ''
    return `${parsed.origin}${parsed.pathname.replace(/\/+$/, '')}`
  } catch {
    return ''
  }
}

export function defaultGrafanaBaseURL(): string {
  const fromEnv = import.meta.env.VITE_GRAFANA_BASE_URL
  return typeof fromEnv === 'string' ? normalizeBaseURL(fromEnv) : ''
}

export function getGrafanaBaseURL(): string {
  if (typeof window === 'undefined') return defaultGrafanaBaseURL()
  try {
    const stored = window.localStorage.getItem(GRAFANA_BASE_KEY)
    if (stored) return normalizeBaseURL(stored) || defaultGrafanaBaseURL()
  } catch {
    // private mode / storage disabled
  }
  return defaultGrafanaBaseURL()
}

export function setGrafanaBaseURL(value: string): void {
  try {
    const normalized = normalizeBaseURL(value)
    if (normalized) window.localStorage.setItem(GRAFANA_BASE_KEY, normalized)
    else window.localStorage.removeItem(GRAFANA_BASE_KEY)
  } catch {
    // ignore storage errors
  }
}

/**
 * Best-effort Grafana deep link. Deployments can provide an exact template via
 * `VITE_GRAFANA_TRACE_URL_TEMPLATE` (supports `{traceId}`); otherwise we link to
 * Grafana Explore, where the trace id can be searched.
 */
export function grafanaTraceURL(traceId: string, base = getGrafanaBaseURL()): string | null {
  if (!base || !traceId) return null
  const template = import.meta.env.VITE_GRAFANA_TRACE_URL_TEMPLATE
  if (typeof template === 'string' && template.includes('{traceId}')) {
    return template.replaceAll('{traceId}', encodeURIComponent(traceId))
  }
  return `${base}/explore?orgId=1&traceId=${encodeURIComponent(traceId)}`
}

export function absoluteURL(path: string): string {
  if (typeof window === 'undefined') return path
  return new URL(path, window.location.origin).toString()
}
