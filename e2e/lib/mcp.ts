import { spawnSync } from 'node:child_process'

import { mcpSmokeBin } from '../env'

export interface MCPRun {
  status: number
  stdout: string
  stderr: string
  json?: unknown
}

/**
 * Runs the mcp-smoke CLI. Never throws: callers assert on `status` and parse
 * `json` from stdout. `json` stays undefined when stdout is not JSON.
 */
export function runMCPSmoke(args: string[], timeoutMs = 90_000): MCPRun {
  const res = spawnSync(mcpSmokeBin, args, {
    encoding: 'utf8',
    timeout: timeoutMs,
    maxBuffer: 8 * 1024 * 1024,
  })
  const stdout = res.stdout ?? ''
  let json: unknown
  try {
    json = JSON.parse(stdout)
  } catch {
    json = undefined
  }
  return {
    status: res.status ?? -1,
    stdout,
    stderr: res.stderr ?? (res.error ? String(res.error) : ''),
    json,
  }
}
