import { describe, expect, it } from 'vitest'
import {
  agentAccessSchema,
  agentDetailSchema,
  agentSourceDetailSchema,
  groupListSchema,
  groupSchema,
  kagentSourceResponseSchema,
  messageSchema,
} from './schemas'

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

describe('kagent schemas', () => {
  it('parses the source brief and the kagent snapshot on an agent', () => {
    const parsed = agentDetailSchema.parse({
      id: 'ag_1',
      source: {
        id: 'src_1',
        name: 'kagent 集群',
        kind: 'kagent',
        ref: 'kagent/kagent/test-echo',
        state: 'active',
        ready: true,
      },
      kagent: {
        namespace: 'kagent',
        name: 'test-echo',
        ready: true,
        model: { config: 'default-model-config', provider: 'OpenAI', model: 'deepseek-flash' },
        tools: [{ server: 'echo-mcp', discovered_count: '2', tools: ['echo'] }],
      },
    })
    expect(parsed.source?.ref).toBe('kagent/kagent/test-echo')
    expect(parsed.kagent?.model?.model).toBe('deepseek-flash')
    expect(parsed.kagent?.tools[0]?.discovered_count).toBe(2)
  })

  it('defaults an agent without a source and parses a source detail', () => {
    const plain = agentDetailSchema.parse({ id: 'ag_2' })
    expect(plain.source).toBeNull()
    expect(plain.kagent).toBeNull()

    const detail = agentSourceDetailSchema.parse({
      source: {
        id: 'src_1',
        name: 'kagent 集群',
        namespace: 'kagent',
        controller_url: 'http://kagent-controller.kagent.svc.cluster.local:8083',
        status: 'ok',
        agent_count: '2',
        default_access_mode: 'restricted',
      },
      items: [{ ref: 'kagent/kagent/test-echo', name: 'test-echo', ready: '1', state: 'active' }],
    })
    expect(detail.source.agent_count).toBe(2)
    expect(detail.source.default_access_mode).toBe('restricted')
    expect(detail.items[0]?.ready).toBe(true)
  })

  it('parses a create/sync response and coerces counts', () => {
    const parsed = kagentSourceResponseSchema.parse({
      source: { id: 'src_1', name: 'kagent 集群', namespace: 'kagent' },
      sync: { scanned: '2', created: '1', errors: ['one'] },
    })
    expect(parsed.sync?.created).toBe(1)
    expect(parsed.sync?.errors).toEqual(['one'])
  })
})

describe('message failure fields', () => {
  it('parses error_code and error_message from a failed reply', () => {
    const parsed = messageSchema.parse({
      id: 'msg_1',
      role: 'assistant',
      content: '',
      error_code: '1006',
      error_message: '上游服务调用失败：Agent 任务执行失败: boom',
    })
    expect(parsed.error_code).toBe('1006')
    expect(parsed.error_message).toBe('上游服务调用失败：Agent 任务执行失败: boom')
  })

  it('defaults missing failure fields to empty strings', () => {
    const parsed = messageSchema.parse({ id: 'msg_2', role: 'assistant', content: 'ok' })
    expect(parsed.error_code).toBe('')
    expect(parsed.error_message).toBe('')
  })
})
