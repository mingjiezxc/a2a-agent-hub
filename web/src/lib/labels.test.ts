import { describe, expect, it } from 'vitest'
import { AUDIT_ACTION_OPTIONS, auditActionLabel } from './labels'

const KUBE_AUDIT_ACTIONS = [
  'kube.cluster.create',
  'kube.cluster.update',
  'kube.cluster.delete',
  'kube.cluster.test',
  'kube.association.create',
  'kube.association.update',
  'kube.association.delete',
  'kube.association.sync',
  'kube.resource.preview',
  'kube.resource.apply',
  'kube.resource.adopt',
  'kube.resource.delete',
  'kube.configmap.create',
  'kube.configmap.update',
  'kube.configmap.delete',
  'kube.secret.create',
  'kube.secret.update',
  'kube.secret.delete',
  'kube.mcp.deploy',
  'kube.mcp.update',
  'kube.mcp.delete',
]

const VIRTUAL_TOKEN_AUDIT_ACTIONS = [
  'virtual_token.create',
  'virtual_token.update',
  'virtual_token.revoke',
]

describe('audit labels', () => {
  it('maps every kube audit action to a readable label and keeps filter options unique', () => {
    const values = AUDIT_ACTION_OPTIONS.map((option) => option.value)
    expect(new Set(values).size).toBe(values.length)
    for (const action of KUBE_AUDIT_ACTIONS) {
      expect(values).toContain(action)
      expect(auditActionLabel(action)).not.toBe(action)
    }
  })

  it('maps virtual-token lifecycle actions to readable labels', () => {
    const values = AUDIT_ACTION_OPTIONS.map((option) => option.value)
    for (const action of VIRTUAL_TOKEN_AUDIT_ACTIONS) {
      expect(values).toContain(action)
      expect(auditActionLabel(action)).not.toBe(action)
    }
  })
})
