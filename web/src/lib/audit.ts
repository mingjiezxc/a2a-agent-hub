import { endOfDayISO, startOfDayISO } from './format'

/** Audit filters are kept as local `YYYY-MM-DD` strings in the form state. */
export interface AuditFilterValues {
  action: string
  outcome: string
  actor: string
  from: string
  to: string
}

export const EMPTY_AUDIT_FILTERS: AuditFilterValues = {
  action: 'all',
  outcome: 'all',
  actor: '',
  from: '',
  to: '',
}

export interface AuditQueryOptions {
  cursor?: string
  limit?: number
}

/**
 * Builds the query params for both `/api/audit` and `/api/audit/export.csv`.
 * Exported separately so the filter bar and the CSV link stay in sync.
 */
export function auditQueryParams(
  filters: AuditFilterValues,
  options: AuditQueryOptions = {},
): Record<string, string | number | undefined> {
  const params: Record<string, string | number | undefined> = {}
  if (filters.action && filters.action !== 'all') params.action = filters.action
  if (filters.outcome && filters.outcome !== 'all') params.outcome = filters.outcome
  const actor = filters.actor.trim()
  if (actor) params.actor = actor
  const from = startOfDayISO(filters.from)
  if (from) params.from = from
  const to = endOfDayISO(filters.to)
  if (to) params.to = to
  if (options.limit) params.limit = options.limit
  if (options.cursor) params.cursor = options.cursor
  return params
}

export function auditQueryString(
  filters: AuditFilterValues,
  options: AuditQueryOptions = {},
): string {
  const search = new URLSearchParams()
  for (const [key, value] of Object.entries(auditQueryParams(filters, options))) {
    if (value !== undefined && value !== '') search.set(key, String(value))
  }
  return search.toString()
}

export function auditFiltersActive(filters: AuditFilterValues): boolean {
  return (
    filters.action !== 'all' ||
    filters.outcome !== 'all' ||
    filters.actor.trim() !== '' ||
    filters.from !== '' ||
    filters.to !== ''
  )
}

export interface UsageFilterValues {
  from: string
  to: string
  agentId: string
  userId: string
}

export function usageQueryParams(
  filters: UsageFilterValues,
  options: { limit?: number; cursor?: string } = {},
): Record<string, string | number | undefined> {
  const params: Record<string, string | number | undefined> = {}
  if (filters.from) params.from = filters.from
  if (filters.to) params.to = filters.to
  if (filters.agentId && filters.agentId !== 'all') params.agent_id = filters.agentId
  if (filters.userId && filters.userId !== 'all') params.user_id = filters.userId
  if (options.limit) params.limit = options.limit
  if (options.cursor) params.cursor = options.cursor
  return params
}

export function usageQueryString(
  filters: UsageFilterValues,
  options: { limit?: number; cursor?: string } = {},
): string {
  const search = new URLSearchParams()
  for (const [key, value] of Object.entries(usageQueryParams(filters, options))) {
    if (value !== undefined && value !== '') search.set(key, String(value))
  }
  return search.toString()
}
