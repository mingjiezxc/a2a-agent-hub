import { execFileSync } from 'node:child_process'
import { join } from 'node:path'

import { e2eDir, e2eDisabled, repoRoot } from './env'

/**
 * Builds the CLI the tests shell out to (mcp-smoke). The web servers are built
 * lazily by e2e/scripts/run.sh so Playwright can start them in any order.
 */
export default async function globalSetup(): Promise<void> {
  if (e2eDisabled) return
  execFileSync('bash', [join(e2eDir, 'scripts', 'build.sh'), 'mcp-smoke'], {
    cwd: repoRoot,
    stdio: 'inherit',
    env: { ...process.env },
  })
}
