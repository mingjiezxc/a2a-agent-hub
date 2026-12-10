import { dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

/** Absolute path of the e2e/ directory. */
export const e2eDir = dirname(fileURLToPath(import.meta.url))
/** Absolute path of the repository root. */
export const repoRoot = resolve(e2eDir, '..')

export const e2eDisabled = process.env.E2E === '0'

/**
 * PostgreSQL DSN used by the E2E hub (TimescaleDB required). Decrypt
 * `.deploy/pg_e2e_dsn.genc` with genc and export it as E2E_DATABASE_URL.
 */
export const e2eDatabaseURL = (process.env.E2E_DATABASE_URL ?? '').trim()

export const hubPort = Number(process.env.E2E_HUB_PORT ?? 18789)
export const hubURL = process.env.E2E_HUB_URL ?? `http://127.0.0.1:${hubPort}`

export const devAgentPort = Number(process.env.E2E_DEV_AGENT_PORT ?? 9999)
export const devAgentURL = process.env.E2E_DEV_AGENT_URL ?? `http://127.0.0.1:${devAgentPort}`

export const devMCPPort = Number(process.env.E2E_DEV_MCP_PORT ?? 9998)
export const devMCPURL = process.env.E2E_DEV_MCP_URL ?? `http://127.0.0.1:${devMCPPort}`

export const binDir = join(e2eDir, '.tmp', 'bin')
export const mcpSmokeBin = join(binDir, 'mcp-smoke')
