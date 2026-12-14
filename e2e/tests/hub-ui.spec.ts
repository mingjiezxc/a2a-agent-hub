import { existsSync } from 'node:fs'
import { chromium, expect, test } from '@playwright/test'

import { e2eDisabled, hubURL } from '../env'

test.skip(e2eDisabled, 'E2E=0 disables the end-to-end suite')

// Playwright browsers may be absent in minimal CI images. The API-driven suite
// (hub.spec.ts, dev-agent.spec.ts, dev-mcp.spec.ts) does not need them, so the
// browser checks auto-skip instead of failing the run.
function chromiumAvailable(): boolean {
  try {
    return existsSync(chromium.executablePath())
  } catch {
    return false
  }
}

test.describe('web console shell', () => {
  test.skip(
    !chromiumAvailable(),
    'Chromium is not installed; run `pnpm exec playwright install chromium` in e2e/',
  )

  test('serves the SPA and renders the app root without page errors', async ({ page }) => {
    const pageErrors: string[] = []
    page.on('pageerror', (err) => pageErrors.push(err.message))

    const response = await page.goto('/')
    expect(response?.status()).toBe(200)
    await expect(page).toHaveTitle(/A2A Agent Hub/)
    await expect(page.locator('#root')).toBeAttached()
    await page.locator('#root > *').first().waitFor({ state: 'attached' })
    expect(pageErrors).toEqual([])
  })

  test('renders authenticated routes (opt-in)', async ({ page, playwright }) => {
    test.skip(
      process.env.E2E_UI !== '1',
      'Set E2E_UI=1 to exercise the T5 console routes (browser + dev login).',
    )

    // Log in through the API and copy the session/CSRF cookies into the browser
    // context so the console renders as an authenticated admin.
    const api = await playwright.request.newContext({ baseURL: hubURL })
    try {
      const login = await api.post('/api/auth/dev-login', { data: { name: 'E2E UI' } })
      expect(login.status(), await login.text()).toBeLessThan(400)
      const state = await api.storageState()
      await page.context().addCookies(state.cookies)
    } finally {
      await api.dispose()
    }

    for (const route of ['/agents', '/kagent', '/credentials', '/audit']) {
      await page.goto(route)
      await expect(page.locator('#root')).toBeAttached()
      await page.locator('#root > *').first().waitFor({ state: 'attached' })
    }
  })
})
