import { describe, expect, it } from 'vitest'
import {
  auditQueryParams,
  auditQueryString,
  auditFiltersActive,
  EMPTY_AUDIT_FILTERS,
  usageQueryParams,
  usageQueryString,
} from './audit'

describe('audit filter helpers', () => {
  it('maps action, outcome, actor and local date boundaries into query params', () => {
    const params = auditQueryParams({
      action: 'agent.create',
      outcome: 'failure',
      actor: ' 张三 ',
      from: '2026-12-01',
      to: '2026-12-02',
    })
    expect(params.action).toBe('agent.create')
    expect(params.outcome).toBe('failure')
    expect(params.actor).toBe('张三')
    expect(params.from).toBe(new Date('2026-12-01T00:00:00').toISOString())
    expect(params.to).toBe(new Date('2026-12-02T23:59:59.999').toISOString())
  })

  it('omits defaults and empty values', () => {
    expect(auditQueryParams(EMPTY_AUDIT_FILTERS)).toEqual({})
    expect(auditQueryString(EMPTY_AUDIT_FILTERS)).toBe('')
    expect(auditFiltersActive(EMPTY_AUDIT_FILTERS)).toBe(false)
    expect(auditFiltersActive({ ...EMPTY_AUDIT_FILTERS, outcome: 'failure' })).toBe(true)
  })

  it('serializes cursor, limit and CSV filter parity', () => {
    const filters = { ...EMPTY_AUDIT_FILTERS, action: 'auth.login.success', from: '2026-12-01' }
    const search = auditQueryString(filters, { limit: 50, cursor: 'au_99' })
    const parsed = new URLSearchParams(search)
    expect(parsed.get('action')).toBe('auth.login.success')
    expect(parsed.get('limit')).toBe('50')
    expect(parsed.get('cursor')).toBe('au_99')
    expect(parsed.get('from')).toBe(new Date('2026-12-01T00:00:00').toISOString())
  })
})

describe('usage filter helpers', () => {
  it('maps agent/user ids while skipping all', () => {
    const params = usageQueryParams(
      { from: '2026-12-01T00:00:00Z', to: '', agentId: 'ag_1', userId: 'all' },
      { limit: 20 },
    )
    expect(params).toEqual({
      from: '2026-12-01T00:00:00Z',
      agent_id: 'ag_1',
      limit: 20,
    })
    expect(usageQueryString({ from: '', to: '', agentId: 'all', userId: 'all' })).toBe('')
  })
})
