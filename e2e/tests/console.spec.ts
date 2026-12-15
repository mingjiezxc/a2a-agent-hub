import { existsSync } from 'node:fs'
import {
  chromium,
  expect,
  test,
  type APIRequestContext,
  type APIResponse,
  type Page,
} from '@playwright/test'

import { devAgentURL, e2eDisabled, hubURL } from '../env'

/**
 * Console page audit: every authenticated route must render without page errors,
 * and the console's write paths (agents, chat, lark, credentials, audit filters,
 * theme) must work against the real hub.
 *
 * Opt-in because it needs Chromium + the dev login secret used by the e2e
 * harness: `cd e2e && E2E_UI=1 pnpm test tests/console.spec.ts`.
 *
 * Access control is covered by the “restricts an agent…” test below (admin
 * session, T3/T4). The revoked-conversation composer state is a member-only view
 * (admins bypass ACL), so it is covered by Vitest (AgentAccessPanel.test) plus
 * the Go chat 403 tests instead of a browser fixture. Lark `/agents` and
 * `/agent` command handling happens on the Feishu event side and is covered by
 * internal/lark handler tests; the browser tests cover bindings, the edit PATCH
 * and test-message errors.
 */
test.skip(e2eDisabled, 'E2E=0 disables the end-to-end suite')

function chromiumAvailable(): boolean {
  try {
    return existsSync(chromium.executablePath())
  } catch {
    return false
  }
}

test.skip(
  process.env.E2E_UI !== '1',
  'Set E2E_UI=1 to audit every console page (browser + dev login).',
)
test.skip(
  !chromiumAvailable(),
  'Chromium is not installed; run `pnpm exec playwright install chromium` in e2e/',
)

async function readData<T = any>(response: APIResponse): Promise<T> {
  const text = await response.text()
  let body: any
  try {
    body = JSON.parse(text)
  } catch {
    throw new Error(
      `expected JSON, got HTTP ${response.status()}: ${text.slice(0, 200)}`,
    )
  }
  if (!response.ok() || body.code !== 0) {
    throw new Error(
      `HTTP ${response.status()} code=${body.code} message=${body.message ?? ''} trace=${body.trace_id ?? ''}`,
    )
  }
  return body.data as T
}

/**
 * Collects browser-level failures for a page. HTTP 4xx responses are logged by
 * Chromium as “Failed to load resource” console errors; those are filtered
 * because the scenarios assert on visible UI for expected-error paths. Anything
 * else — including uncaught exceptions and React errors — must remain empty.
 */
function collectPageErrors(page: Page): string[] {
  const errors: string[] = []
  page.on('pageerror', (error) => errors.push(`pageerror: ${error.message}`))
  page.on('console', (message) => {
    if (message.type() !== 'error') return
    const text = message.text()
    if (text.includes('Failed to load resource')) return
    if (text.includes('favicon')) return
    errors.push(`console.error: ${text}`)
  })
  return errors
}

test.describe.serial('console page audit', () => {
  let api: APIRequestContext
  let csrf = ''
  let baseAgentId = ''
  let baseAgentName = ''
  let fakeLarkAppId = ''
  let fakeLarkAppName = ''
  let fakeLarkAppKey = ''
  let fakeLarkMsgAppId = ''
  let fakeLarkMsgAppName = ''
  let adminUserId = ''
  let adminName = ''
  let createdBaseAgent = false

  function mutate(path: string, payload: unknown) {
    return api.post(path, {
      data: payload,
      headers: { 'X-CSRF-Token': csrf },
    })
  }

  async function authenticate(page: Page) {
    const state = await api.storageState()
    await page.context().addCookies(state.cookies)
  }

  test.beforeAll(async ({ playwright }) => {
    api = await playwright.request.newContext({ baseURL: hubURL })
    const login = await api.post('/api/auth/dev-login', { data: { name: 'E2E Console' } })
    expect(login.status(), await login.text()).toBeLessThan(400)

    const me = await readData<any>(await api.get('/api/me'))
    csrf = me.csrf_token ?? ''
    if (!csrf) {
      const state = await api.storageState()
      csrf = state.cookies.find((cookie) => cookie.name === 'a2a_csrf')?.value ?? ''
    }
    expect(csrf, 'GET /api/me must expose a CSRF token for mutating calls').not.toBe('')

    adminUserId = me.user?.id ?? ''
    adminName = me.user?.name ?? ''
    expect(adminUserId, 'GET /api/me must expose the admin user id').not.toBe('')
    expect(adminName, 'GET /api/me must expose the admin user name').not.toBe('')

    // `agents.url` is unique. hub.spec.ts may have registered the dev-agent
    // already (file order is not guaranteed), so reuse it when present and only
    // delete the one this file created.
    const agents = await readData<any[]>(await api.get('/api/agents'))
    const existing = (agents ?? []).find((agent) => agent.url === devAgentURL)
    if (existing) {
      baseAgentId = existing.id
      baseAgentName = existing.name
    } else {
      baseAgentName = `Console Agent ${Date.now()}`
      const agent = await readData<any>(
        await mutate('/api/agents', {
          name: baseAgentName,
          description: 'created by console e2e',
          url: devAgentURL,
          auth: { type: 'none' },
        }),
      )
      baseAgentId = agent.id
      createdBaseAgent = true
    }

    // A fake, disabled Lark app: no tenant credentials, so nothing tries to
    // connect; it only exists so the console can exercise the edit + PATCH path.
    fakeLarkAppName = `Console Fake ${Date.now()}`
    fakeLarkAppKey = `cli_console_${Date.now()}`
    const app = await readData<any>(
      await mutate('/api/lark/apps', {
        name: fakeLarkAppName,
        app_id: fakeLarkAppKey,
        app_secret: 'e2e-fake-secret',
        mode: 'ws',
        enabled: false,
      }),
    )
    fakeLarkAppId = app.id

    // A second fake app keeps the test-message error path independent from the
    // binding/PATCH test above.
    fakeLarkMsgAppName = `Console Msg ${Date.now()}`
    const msgApp = await readData<any>(
      await mutate('/api/lark/apps', {
        name: fakeLarkMsgAppName,
        app_id: `cli_console_msg_${Date.now()}`,
        app_secret: 'e2e-fake-secret',
        mode: 'ws',
        enabled: false,
      }),
    )
    fakeLarkMsgAppId = msgApp.id
  })

  test.afterAll(async () => {
    if (!api) return
    if (createdBaseAgent && baseAgentId) {
      await api
        .delete(`/api/agents/${baseAgentId}`, {
          params: { cascade: 'true' },
          headers: { 'X-CSRF-Token': csrf },
        })
        .catch(() => undefined)
    }
    for (const appId of [fakeLarkAppId, fakeLarkMsgAppId].filter(Boolean)) {
      await api
        .delete(`/api/lark/apps/${appId}`, {
          headers: { 'X-CSRF-Token': csrf },
        })
        .catch(() => undefined)
    }
    await api.dispose()
  })

  test('every console route renders without page errors', async ({ page }) => {
    await authenticate(page)
    const errors = collectPageErrors(page)

    const routes = [
      '/',
      '/agents',
      `/agents/${baseAgentId}`,
      '/kube',
      '/kube/clusters',
      '/kube/config',
      '/kube/mcp',
      '/lark',
      '/credentials',
      '/groups',
      '/users',
      '/audit',
      '/observability',
      '/settings',
    ]

    for (const route of routes) {
      errors.length = 0
      const response = await page.goto(route)
      expect(response?.status(), `${route} must be served`).toBeLessThan(400)
      await expect(page.locator('#root > *').first(), `${route} shell`).toBeVisible()
      await expect(page, `${route} must stay authenticated`).not.toHaveURL(/\/login/)
      await page.waitForLoadState('networkidle')
      expect(errors, `${route} produced browser errors`).toEqual([])
    }

    errors.length = 0
    await page.goto('/definitely-not-a-console-route')
    await expect(page.getByRole('heading', { name: '页面不存在' })).toBeVisible()
    expect(errors, '404 route produced browser errors').toEqual([])
  })

  test('guards console routes for anonymous visitors', async ({ page }) => {
    const errors = collectPageErrors(page)

    await page.goto('/login')
    await expect(page.getByRole('heading', { name: '登录控制台' })).toBeVisible()

    await page.goto('/agents')
    await expect(page).toHaveURL(/\/login/)
    await expect(page.getByRole('heading', { name: '登录控制台' })).toBeVisible()

    expect(errors).toEqual([])
  })

  test('creates, edits and deletes an agent from the console', async ({ page }) => {
    await authenticate(page)
    const errors = collectPageErrors(page)
    const name = `Console CRUD ${Date.now()}`
    // A unique, closed local port keeps `agents.url` unique across runs; the
    // failed card fetch is expected and the agent is still saved.
    const unreachableURL = `http://127.0.0.1:1/console-e2e-${Date.now()}`

    await page.goto('/agents')
    await expect(page.getByRole('heading', { name: 'Agents' })).toBeVisible()

    await page.getByRole('button', { name: '添加 Agent' }).click()
    const createDialog = page.getByRole('dialog')
    await createDialog.getByLabel('Agent URL').fill(unreachableURL)
    await createDialog.getByLabel('名称').fill(name)
    await createDialog.getByRole('button', { name: '添加 Agent' }).click()
    await expect(page.getByRole('link', { name, exact: true })).toBeVisible({
      timeout: 30_000,
    })

    const renamed = `${name} 改`
    await page.getByRole('button', { name: `编辑 ${name}` }).click()
    const editDialog = page.getByRole('dialog')
    await editDialog.getByLabel('名称').fill(renamed)
    await editDialog.getByRole('button', { name: '保存修改' }).click()
    await expect(page.getByRole('link', { name: renamed, exact: true })).toBeVisible({
      timeout: 30_000,
    })

    await page.getByRole('button', { name: `删除 ${renamed}` }).click()
    await page.getByRole('dialog').getByRole('button', { name: '删除 Agent' }).click()
    await expect(page.getByRole('link', { name: renamed, exact: true })).not.toBeVisible()

    expect(errors).toEqual([])
  })

  test('sends, renames and deletes a chat conversation', async ({ page }) => {
    await authenticate(page)
    const errors = collectPageErrors(page)

    await page.goto('/')
    await page.getByLabel('选择 Agent').selectOption({ label: baseAgentName })
    await page.getByLabel('输入消息').fill('hello from console e2e')
    await page.getByRole('button', { name: '发送消息' }).click()
    await expect(page.getByText('dev-agent echo: hello from console e2e')).toBeVisible({
      timeout: 60_000,
    })

    const title = `控制台会话 ${Date.now()}`
    const renameButton = page.getByRole('button', { name: /^重命名会话：/ }).first()
    await expect(renameButton).toBeVisible()
    await renameButton.click()
    await page.getByLabel('会话标题').fill(title)
    await page.getByLabel('会话标题').press('Enter')
    await expect(page.getByRole('button', { name: `重命名会话：${title}` })).toBeVisible()

    await page.getByRole('button', { name: `删除会话：${title}` }).click()
    await page.getByRole('dialog').getByRole('button', { name: '删除' }).click()
    await expect(page.getByRole('button', { name: `重命名会话：${title}` })).not.toBeVisible()

    expect(errors).toEqual([])
  })

  test('restricts an agent from the access panel and shows the restricted badge', async ({
    page,
  }) => {
    await authenticate(page)
    const errors = collectPageErrors(page)

    await page.goto(`/agents/${baseAgentId}`)
    await expect(page.getByRole('heading', { name: baseAgentName })).toBeVisible()

    await page.getByRole('tab', { name: '访问控制' }).click()
    await page.getByRole('radio', { name: /受限/ }).check()
    await page.getByLabel('搜索用户加入白名单').fill(adminName)
    await page.getByRole('button', { name: `添加 ${adminName} 到白名单` }).click()

    const putResponse = page.waitForResponse(
      (response) =>
        response.request().method() === 'PUT' &&
        response.url().includes(`/api/agents/${baseAgentId}/access`),
    )
    await page.getByRole('button', { name: '保存访问控制' }).click()

    const response = await putResponse
    expect(response.status(), await response.text()).toBe(200)
    expect(response.request().postDataJSON()).toEqual({
      mode: 'restricted',
      allow_user_ids: [adminUserId],
      deny_user_ids: [],
      allow_group_ids: [],
      deny_group_ids: [],
    })
    await expect(page.getByText('访问控制已保存', { exact: true })).toBeVisible()

    await page.goto('/agents')
    await expect(page.getByRole('heading', { name: 'Agents' })).toBeVisible()
    await expect(page.getByText('受限').first()).toBeVisible()

    // Restore the fixture: admin bypasses ACL either way, but later specs must
    // not inherit a restricted agent.
    const restore = await api.put(`/api/agents/${baseAgentId}/access`, {
      data: { mode: 'open', allow_user_ids: [], deny_user_ids: [] },
      headers: { 'X-CSRF-Token': csrf },
    })
    expect(restore.status(), await restore.text()).toBe(200)

    expect(errors).toEqual([])
  })

  test('creates a group, grants it access and deletes it', async ({ page }) => {
    await authenticate(page)
    const errors = collectPageErrors(page)
    const groupName = `E2E 组 ${Date.now()}`

    await page.goto('/groups')
    await expect(page.getByRole('heading', { name: '用户组', exact: true })).toBeVisible()
    await page.getByRole('button', { name: '新建用户组' }).first().click()
    const dialog = page.getByRole('dialog')
    await dialog.getByLabel('名称').fill(groupName)
    await dialog.getByLabel('新用户默认加入').click()
    await dialog.getByLabel('搜索成员').fill(adminName)
    await dialog.getByRole('button', { name: `添加 ${adminName}` }).click()

    const created = page.waitForResponse(
      (response) =>
        response.request().method() === 'POST' && response.url().endsWith('/api/groups'),
    )
    await dialog.getByRole('button', { name: '保存' }).click()
    const createdResponse = await created
    expect(createdResponse.status(), await createdResponse.text()).toBe(201)
    const group = (await createdResponse.json()).data
    expect(group.name).toBe(groupName)
    expect(group.is_default).toBe(true)
    expect(group.members.map((member: any) => member.id)).toContain(adminUserId)
    await expect(page.getByText('用户组已创建', { exact: true })).toBeVisible()
    await expect(page.getByText(groupName).first()).toBeVisible()

    // Assign the group to the agent allow list from the access panel.
    await page.goto(`/agents/${baseAgentId}`)
    await page.getByRole('tab', { name: '访问控制' }).click()
    await page.getByRole('radio', { name: /受限/ }).check()
    await page.getByLabel('搜索用户组加入白名单').fill(groupName)
    await page.getByRole('button', { name: `添加 ${groupName} 到组白名单` }).click()
    const putResponse = page.waitForResponse(
      (response) =>
        response.request().method() === 'PUT' &&
        response.url().includes(`/api/agents/${baseAgentId}/access`),
    )
    await page.getByRole('button', { name: '保存访问控制' }).click()
    const saved = await putResponse
    expect(saved.status(), await saved.text()).toBe(200)
    expect(saved.request().postDataJSON()).toEqual({
      mode: 'restricted',
      allow_user_ids: [],
      deny_user_ids: [],
      allow_group_ids: [group.id],
      deny_group_ids: [],
    })

    // Deleting the group warns about the agents that reference it.
    await page.goto('/groups')
    await page.getByRole('button', { name: `删除用户组 ${groupName}` }).click()
    const confirm = page.getByRole('dialog')
    await expect(confirm.getByText(/1 个 Agent/).first()).toBeVisible()
    const deleteResponse = page.waitForResponse(
      (response) =>
        response.request().method() === 'DELETE' &&
        response.url().includes(`/api/groups/${group.id}`),
    )
    await confirm.getByRole('button', { name: '删除' }).click()
    expect((await deleteResponse).status()).toBe(200)
    await expect(page.getByText(groupName)).toHaveCount(0)

    // Restore the fixture: the group is gone, the agent must stay open.
    const restore = await api.put(`/api/agents/${baseAgentId}/access`, {
      data: {
        mode: 'open',
        allow_user_ids: [],
        deny_user_ids: [],
        allow_group_ids: [],
        deny_group_ids: [],
      },
      headers: { 'X-CSRF-Token': csrf },
    })
    expect(restore.status(), await restore.text()).toBe(200)
    expect(errors).toEqual([])
  })

  test('edits a fake lark app, binds an agent and saves through PATCH', async ({ page }) => {
    await authenticate(page)
    const errors = collectPageErrors(page)
    const renamed = `${fakeLarkAppName} 改`

    await page.goto('/lark')
    await expect(page.getByRole('heading', { name: '飞书应用' })).toBeVisible()

    const patchResponse = page.waitForResponse(
      (response) =>
        response.request().method() === 'PATCH' &&
        response.url().includes(`/api/lark/apps/${fakeLarkAppId}`),
    )
    await page.getByRole('button', { name: `编辑 ${fakeLarkAppName}` }).click()
    const dialog = page.getByRole('dialog')
    await dialog.getByLabel('应用名称').fill(renamed)
    await dialog.getByLabel('搜索 Agent').fill(baseAgentName)
    await dialog.getByRole('checkbox', { name: baseAgentName }).click()
    await expect(dialog.getByRole('button', { name: `移除 ${baseAgentName}` })).toBeVisible()
    await dialog.getByRole('button', { name: '保存修改' }).click()

    const response = await patchResponse
    expect(response.status(), await response.text()).toBe(200)
    const body = response.request().postDataJSON()
    expect(body.app_id).toBe(fakeLarkAppKey)
    expect(body.brand).toBeTruthy()
    expect(body.agent_ids).toEqual([baseAgentId])
    expect(body.default_agent_id).toBe(baseAgentId)

    await expect(page.getByText('飞书应用已更新', { exact: true })).toBeVisible()
    await expect(page.getByRole('button', { name: `编辑 ${renamed}` })).toBeVisible()

    expect(errors).toEqual([])
  })

  test('surfaces the backend error for a lark test message', async ({ page }) => {
    await authenticate(page)
    const errors = collectPageErrors(page)
    const testMessageCalls: string[] = []

    await page.route(`**/api/lark/apps/${fakeLarkMsgAppId}/test-message`, async (route) => {
      testMessageCalls.push(route.request().method())
      await route.fulfill({
        status: 502,
        contentType: 'application/json',
        body: JSON.stringify({
          code: 1006,
          data: null,
          message: '发送测试卡片失败：模拟上游错误',
          trace_id: 'e2e-test-message',
        }),
      })
    })

    await page.goto('/lark')
    await expect(page.getByRole('heading', { name: '飞书应用' })).toBeVisible()

    const card = page.locator('article').filter({ hasText: fakeLarkMsgAppName })
    await expect(card).toBeVisible()
    await card.getByText('配置清单与连接操作').click()
    await card.getByRole('button', { name: '发送测试消息' }).click()

    const dialog = page.getByRole('dialog')
    await dialog.getByLabel('chat_id').fill('oc_console_e2e')
    await dialog.getByRole('button', { name: '发送测试消息' }).click()

    await expect(page.getByText('发送测试卡片失败：模拟上游错误', { exact: true })).toBeVisible()
    expect(testMessageCalls).toEqual(['POST'])

    expect(errors).toEqual([])
  })

  test('creates, reveals and revokes a personal access token', async ({ page }) => {
    await authenticate(page)
    const errors = collectPageErrors(page)
    const name = `Console Token ${Date.now()}`

    await page.goto('/credentials')
    await expect(page.getByRole('heading', { name: '访问令牌' })).toBeVisible()

    await page.getByRole('button', { name: '创建令牌' }).click()
    const createDialog = page.getByRole('dialog')
    await createDialog.getByLabel('名称').fill(name)
    await createDialog.getByRole('button', { name: '创建令牌' }).click()

    const tokenInput = page.getByLabel('完整访问令牌')
    await expect(tokenInput).toBeVisible()
    await expect(tokenInput).toHaveValue(/^ahub_/)
    await page.getByRole('button', { name: '我已安全保存，关闭' }).click()

    await expect(page.getByRole('button', { name: `撤销令牌 ${name}` })).toBeVisible()
    await page.getByRole('button', { name: `撤销令牌 ${name}` }).click()
    await page.getByRole('dialog').getByRole('button', { name: '撤销令牌' }).click()
    await expect(page.getByRole('button', { name: `撤销令牌 ${name}` })).not.toBeVisible()

    expect(errors).toEqual([])
  })

  test('filters audit events and keeps the CSV export in sync', async ({ page }) => {
    await authenticate(page)
    const errors = collectPageErrors(page)

    await page.goto('/audit')
    await expect(page.getByRole('heading', { name: '审计日志' })).toBeVisible()

    await page.getByLabel('动作').selectOption('agent.create')
    await page.getByRole('button', { name: '查询' }).click()
    await expect(page.locator('table').getByText('新增 Agent', { exact: true }).first()).toBeVisible()

    const csv = page.getByRole('link', { name: '导出 CSV' })
    await expect(csv).toHaveAttribute('href', /action=agent\.create/)
    await expect(csv).toHaveAttribute('download', '')

    expect(errors).toEqual([])
  })

  test('observability presets switch the usage window', async ({ page }) => {
    await authenticate(page)
    const errors = collectPageErrors(page)

    await page.goto('/observability')
    await expect(page.getByRole('heading', { name: '可观测' })).toBeVisible()

    const ranges = page.getByRole('group', { name: '时间范围' })
    await ranges.getByRole('button', { name: '近 7 天' }).click()
    await expect(ranges.getByRole('button', { name: '近 7 天' })).toHaveAttribute(
      'aria-pressed',
      'true',
    )
    await expect(page.getByRole('heading', { name: '按 Agent' })).toBeVisible()

    expect(errors).toEqual([])
  })

  test('settings switches theme and renders health', async ({ page }) => {
    await authenticate(page)
    const errors = collectPageErrors(page)

    await page.goto('/settings')
    await expect(page.getByRole('heading', { name: '设置' })).toBeVisible()

    const themes = page.getByRole('group', { name: '主题模式' })
    await themes.getByRole('button', { name: '深色' }).click()
    await expect(page.locator('html')).toHaveClass(/dark/)
    await themes.getByRole('button', { name: '跟随系统' }).click()

    await expect(page.getByRole('heading', { name: '版本与健康' })).toBeVisible()
    await expect(page.getByText('健康检查为公开端点', { exact: false })).toBeVisible()

    expect(errors).toEqual([])
  })
})
