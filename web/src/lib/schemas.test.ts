import { describe, expect, it } from 'vitest'
import { agentAccessSchema, groupListSchema, groupSchema } from './schemas'

const GROUP = {
  id: 'grp_1',
  name: '研发组',
  description: '',
  is_default: true,
  member_count: 2,
  agent_count: 1,
  created_at: '2026-12-10T00:00:00Z',
  updated_at: '2026-12-10T00:00:00Z',
}

describe('group schemas', () => {
  it('accepts a bare array and an items wrapper', () => {
    expect(groupListSchema.parse([GROUP])).toHaveLength(1)
    const wrapped = groupListSchema.parse({ items: [GROUP] })
    expect(wrapped[0]?.id).toBe('grp_1')
  })

  it('defaults missing collections and coerces counts and booleans', () => {
    const parsed = groupSchema.parse({ id: 'grp_2', member_count: '3', is_default: '1' })
    expect(parsed.members).toEqual([])
    expect(parsed.member_count).toBe(3)
    expect(parsed.is_default).toBe(true)
  })

  it('parses an agent ACL that carries group entries', () => {
    const parsed = agentAccessSchema.parse({
      mode: 'restricted',
      allow: [],
      deny: [],
      allow_groups: [{ id: 'grp_1', name: '研发组', member_count: '2' }],
      deny_groups: [],
    })
    expect(parsed.allow_groups[0]?.member_count).toBe(2)
    expect(parsed.deny_groups).toEqual([])
  })

  it('defaults the group lists when an older payload omits them', () => {
    const parsed = agentAccessSchema.parse({ mode: 'open', allow: [], deny: [] })
    expect(parsed.allow_groups).toEqual([])
    expect(parsed.deny_groups).toEqual([])
  })
})
