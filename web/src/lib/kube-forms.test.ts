import { describe, expect, it } from 'vitest'
import { validateCAPEMInput } from './kube-forms'

describe('validateCAPEMInput', () => {
  it('accepts raw PEM and base64-encoded PEM', () => {
    expect(validateCAPEMInput('')).toBe('')
    expect(
      validateCAPEMInput('-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----'),
    ).toBe('')
    expect(
      validateCAPEMInput(
        'LS0tLS1CRUdJTiBDRVJUSUZJQ0FURS0tLS0tCk1JSUIKLS0tLS1FTkQgQ0VSVElGSUNBVEUtLS0tLQ==',
      ),
    ).toBe('')
  })

  it('rejects values that are neither PEM nor base64 PEM', () => {
    expect(validateCAPEMInput('not a certificate')).toBe('CA 证书不是有效的 PEM')
    expect(validateCAPEMInput('-----BEGIN CERTIFICATE-----')).toBe('CA 证书不是有效的 PEM')
  })
})
