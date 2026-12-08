import { expect, test } from '@playwright/test'

import { devMCPURL, e2eDisabled } from '../env'
import { runMCPSmoke } from '../lib/mcp'

test.skip(e2eDisabled, 'E2E=0 disables the end-to-end suite')

const endpoint = `${devMCPURL}/mcp`

test.describe('dev-mcp fixture + mcp-smoke client', () => {
  test('lists echo/add tools over Streamable HTTP', () => {
    const run = runMCPSmoke(['-url', endpoint])
    expect(run.status, run.stderr).toBe(0)
    const out = run.json as any
    expect(out.server?.name).toBe('dev-mcp')
    expect(out.protocol_version).toBeTruthy()
    expect(out.tools.map((t: { name: string }) => t.name)).toEqual(
      expect.arrayContaining(['echo', 'add']),
    )
  })

  test('calls echo', () => {
    const run = runMCPSmoke([
      '-url',
      endpoint,
      '-tool',
      'echo',
      '-args',
      JSON.stringify({ text: 'hello e2e' }),
    ])
    expect(run.status, run.stderr).toBe(0)
    const out = run.json as any
    expect(out.call?.is_error).toBe(false)
    expect(out.call?.text).toBe('hello e2e')
  })

  test('calls add', () => {
    const run = runMCPSmoke([
      '-url',
      endpoint,
      '-tool',
      'add',
      '-args',
      JSON.stringify({ a: 7, b: 35 }),
    ])
    expect(run.status, run.stderr).toBe(0)
    expect((run.json as any).call?.text).toBe('42')
  })

  test('exits non-zero for an unknown tool', () => {
    const run = runMCPSmoke(['-url', endpoint, '-tool', 'nope'])
    expect(run.status).toBe(2)
    expect(run.stderr).toContain('not advertised')
  })

  test('exits non-zero for invalid -args', () => {
    const run = runMCPSmoke(['-url', endpoint, '-tool', 'echo', '-args', 'not-json'])
    expect(run.status).toBe(3)
    expect(run.stderr).toContain('JSON object')
  })
})
