import { randomBytes } from 'node:crypto'
import { existsSync, mkdirSync, mkdtempSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { defineConfig, devices } from '@playwright/test'

import {
  devAgentPort,
  devAgentURL,
  devMCPPort,
  devMCPURL,
  e2eDisabled,
  hubPort,
  hubURL,
  repoRoot,
} from './env'

// Each run gets a throwaway SQLite database and a fresh encryption key unless
// the caller pins them. The hub derives MCP_PUBLIC_URL from PUBLIC_BASE_URL but
// we set it explicitly to keep the endpoint obvious in the MCP smoke output.
const dataDir = process.env.E2E_DATA_DIR
  ? resolve(process.env.E2E_DATA_DIR)
  : mkdtempSync(join(tmpdir(), 'a2a-hub-e2e-'))
if (!existsSync(dataDir)) {
  mkdirSync(dataDir, { recursive: true })
}
const hubEnv: Record<string, string> = {
  APP_ENV: 'development',
  APP_ADDR: `127.0.0.1:${hubPort}`,
  PUBLIC_BASE_URL: hubURL,
  DB_PATH: join(dataDir, 'e2e.db'),
  AUTH_DEV_LOGIN: '1',
  APP_ENCRYPTION_KEY:
    process.env.APP_ENCRYPTION_KEY ?? randomBytes(32).toString('base64'),
  A2A_ALLOW_PRIVATE_HOSTS: 'true',
  A2A_CARD_TIMEOUT: '15s',
  A2A_TURN_TIMEOUT: '60s',
  MCP_ALLOW_PRIVATE_HOSTS: 'true',
  MCP_TOOL_TIMEOUT: '30s',
  MCP_PUBLIC_URL: `${hubURL}/mcp`,
  LOG_LEVEL: process.env.E2E_LOG_LEVEL ?? 'warn',
}

export default defineConfig({
  testDir: './tests',
  outputDir: './test-results',
  globalSetup: './global-setup.ts',
  timeout: 120_000,
  expect: { timeout: 15_000 },
  fullyParallel: false,
  workers: 1,
  forbidOnly: !!process.env.CI,
  retries: 0,
  reporter: process.env.CI ? [['github'], ['list']] : [['list']],
  use: {
    baseURL: hubURL,
    trace: 'retain-on-failure',
    screenshot: 'only-on-failure',
    video: 'off',
  },
  projects: [
    {
      name: 'chromium',
      use: { ...devices['Desktop Chrome'] },
    },
  ],
  webServer: e2eDisabled
    ? undefined
    : [
        {
          command: `bash e2e/scripts/run.sh dev-agent -addr 127.0.0.1:${devAgentPort} -base-url ${devAgentURL} -log-level warn`,
          url: `${devAgentURL}/healthz`,
          cwd: repoRoot,
          reuseExistingServer: !process.env.CI,
          timeout: 120_000,
          stdout: 'ignore',
          stderr: 'pipe',
        },
        {
          command: `bash e2e/scripts/run.sh dev-mcp -addr 127.0.0.1:${devMCPPort} -log-level warn`,
          url: `${devMCPURL}/healthz`,
          cwd: repoRoot,
          reuseExistingServer: !process.env.CI,
          timeout: 120_000,
          stdout: 'ignore',
          stderr: 'pipe',
        },
        {
          // Never reuse the hub: it owns a temporary DB and its own credentials.
          command: 'bash e2e/scripts/run.sh server',
          url: `${hubURL}/healthz`,
          cwd: repoRoot,
          reuseExistingServer: false,
          timeout: 180_000,
          env: hubEnv,
          stdout: 'ignore',
          stderr: 'pipe',
        },
      ],
})
