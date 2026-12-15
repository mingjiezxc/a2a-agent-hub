import { describe, expect, it } from 'vitest'
import {
  configMapDetailSchema,
  mcpInputSchema,
  normalizeAPIServerInput,
  normalizeControllerURLInput,
} from './kube'

const baseMCPInput = {
  namespace: 'team',
  name: 'demo',
  template: 'streamable-http',
  image: 'registry.example.com/mcp:1.0.0',
  protocol: 'STREAMABLE_HTTP',
  port: 8080,
  path: '/mcp',
  replicas: 1,
  cpu_request: '100m',
  cpu_limit: '1',
  memory_request: '128Mi',
  memory_limit: '512Mi',
}

describe('Kube response schemas tolerate null collections from stale backend data', () => {
  it('normalizes ConfigMap data and binary_keys', () => {
    const parsed = configMapDetailSchema.parse({
      name: 'cm',
      namespace: 'team',
      managed: true,
      data: null,
      binary_keys: null,
      resource_version: '1',
    })
    expect(parsed.data).toEqual({})
    expect(parsed.binary_keys).toEqual([])
  })

  it('normalizes MCP env/file_mounts/image_pull_secrets', () => {
    const parsed = mcpInputSchema.parse({
      ...baseMCPInput,
      env: null,
      file_mounts: null,
      image_pull_secrets: null,
    })
    expect(parsed.env).toEqual([])
    expect(parsed.file_mounts).toEqual([])
    expect(parsed.image_pull_secrets).toEqual([])
  })
})

describe('Kube URL input validation', () => {
  it('validates controller URLs like the backend', () => {
    expect(normalizeControllerURLInput('https://kagent.example.com/').value).toBe(
      'https://kagent.example.com',
    )
    expect(normalizeControllerURLInput('https://user:pass@kagent.example.com').error).not.toBe('')
    expect(normalizeControllerURLInput('https://kagent.example.com/path with space').error).not.toBe(
      '',
    )
    expect(normalizeControllerURLInput('ftp://kagent.example.com').error).not.toBe('')
  })

  it('validates API Server hosts and ports', () => {
    expect(normalizeAPIServerInput('https://api.example.com:6443/').value).toBe(
      'https://api.example.com:6443',
    )
    for (const raw of [
      'https://:443',
      'https://api.example.com:',
      'https://api.example.com:0',
      'https://user:pass@api.example.com',
      'https://api.example.com/path',
    ]) {
      expect(normalizeAPIServerInput(raw).error, raw).not.toBe('')
    }
  })
})
