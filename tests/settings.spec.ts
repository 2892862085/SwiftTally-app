import { test, expect, type Page } from '@playwright/test'
import { register } from './auth'
const button = (p: Page, name: string) => p.getByRole('button', { name, exact: true })

test('用户名、分类图标和 JSON 导入导出随账号保存', async ({ page: p }) => {
  await p.setViewportSize({ width: 390, height: 844 })
  await p.goto('/settings')
  await register(p)
  await button(p, '个人资料').click()
  await p.getByLabel('用户名', { exact: true }).fill('小团子')
  await button(p, '保存用户名').click()
  await expect(p.locator('main .notice').first()).toContainText('小团子')
  await expect(p.locator('.bookname')).toHaveText('小团子的账本')
  await p.reload()
  await expect(p.locator('main .notice').first()).toContainText('小团子')
  await expect(p.locator('.bookname')).toHaveText('小团子的账本')
  await button(p, '分类管理').click()
  await expect(p.getByRole('dialog').getByText('小团子的账本')).toBeVisible()
  await button(p, '新建分类').click()
  await p.getByLabel('分类名称').fill('猫粮')
  await button(p, 'SVG').click()
  const svg =
    '<svg t="1234" class="icon" viewBox="0 0 1024 1024" xmlns="http://www.w3.org/2000/svg" p-id="1259"><path d="M100 100L900 100L900 900Z" fill="#2B83ED" p-id="1"/></svg>'
  await p.getByLabel('阿里 iconfont SVG 代码').fill(svg)
  await button(p, '添加分类').click()
  await p.getByLabel('猫粮', { exact: true }).check()
  const downloading = p.waitForEvent('download')
  await button(p, '导出 JSON (1)').click()
  const file = await downloading
  const content = JSON.parse(await (await import('node:fs/promises')).readFile(await file.path(), 'utf8'))
  expect(content.categories[0].icon.svg).toBe(svg)
  await p.getByLabel('导入分类 JSON').setInputFiles({
    name: 'test.json',
    mimeType: 'application/json',
    buffer: Buffer.from(
      JSON.stringify({ categories: [...content.categories, { kind: 'expense', name: '猫窝', svg: '' }] }),
    ),
  })
  await button(p, '确认导入').click()
  await expect(p.getByLabel('猫窝', { exact: true })).toBeVisible()
  await button(p, '编辑猫窝').click()
  await expect(button(p, '猫爪图标')).toHaveAttribute('aria-pressed', 'true')
  await button(p, '爱心图标').click()
  await button(p, '保存分类').click()
  await expect(p.getByText('已保存「猫窝」')).toBeVisible()
  await p.keyboard.press('Escape')
  await p.reload()
  await button(p, '分类管理').click()
  await button(p, '编辑猫窝').click()
  await expect(button(p, '爱心图标')).toHaveAttribute('aria-pressed', 'true')
})

test('手输分类可复用，作废末笔流水后从选择器移除', async ({ page: p }) => {
  await p.goto('/')
  await register(p)
  await p.keyboard.press('n')
  await button(p, '更多').click()
  await p.getByLabel('输入新分类').fill('宠物美容')
  await p.getByLabel('金额', { exact: true }).fill('62')
  await p.getByLabel('用途').fill('小猫洗澡')
  await p.getByRole('button', { name: /保存支出/ }).click()
  await p.getByRole('button', { name: /小猫洗澡/ }).waitFor()
  await p.keyboard.press('n')
  await button(p, '更多').click()
  await expect(button(p, '宠物美容')).toBeVisible()
  await p.keyboard.press('Escape')
  await p.getByRole('button', { name: /小猫洗澡/ }).click()
  await button(p, '作废流水').click()
  await button(p, '确认作废').click()
  await expect(p.locator('.heroNumber')).toContainText('0.00')
  await p.keyboard.press('n')
  await button(p, '更多').click()
  await expect(button(p, '宠物美容')).toHaveCount(0)
})

test('只读 MCP 安装文件仅可下载一次，未授权调用和撤销后访问被拒绝', async ({ page: p }) => {
  await p.goto('/settings')
  await register(p)
  await button(p, 'MCP 连接').click()
  await button(p, '只读').click()
  await expect(p.getByLabel('创建记账草稿')).toBeDisabled()
  await button(p, '创建密钥并生成安装提示').click()
  const prompt = await p.getByLabel('安装提示词').inputValue()
  expect(prompt.includes('st_')).toBeFalsy()
  const url = prompt.match(/https?:\/\/[^\s（]+\.md/)![0]
  const doc = await p.request.get(url)
  expect(doc.status()).toBe(200)
  expect((await p.request.get(url)).status()).toBe(404)
  const token = (await doc.text()).match(/st_[A-Z2-7]{40,}/)?.[0]
  expect(!!token).toBeTruthy()
  async function rpc(method: string, params = {}) {
    return p.request.post('/mcp', {
      headers: { Authorization: 'Bearer ' + token },
      data: { jsonrpc: '2.0', id: 1, method, params },
    })
  }
  const names = (await (await rpc('tools/list')).json()).result.tools.map((t: { name: string }) => t.name)
  expect(names).toContain('spending_summary')
  expect(names).not.toContain('entry_prepare')
  expect(names).not.toContain('entry_record')
  expect(
    (await (await rpc('tools/call', { name: 'entry_prepare', arguments: {} })).json()).error,
  ).toBeTruthy()
  await button(p, '撤销').click()
  await expect(p.getByText(/已撤销/)).toBeVisible()
  expect((await rpc('tools/list')).status()).toBe(403)
})

test('默认授权可起草，关闭 AI 对话仍能核对并确认，重复请求不会多记', async ({ page: p }) => {
  await p.goto('/settings')
  await register(p)
  await button(p, 'MCP 连接').click()
  await button(p, '创建密钥并生成安装提示').click()
  const prompt = await p.getByLabel('安装提示词').inputValue()
  const url = prompt.match(/https?:\/\/[^\s（]+\.md/)![0]
  const doc = await (await p.request.get(url)).text()
  const token = doc.match(/st_[A-Z2-7]{40,}/)?.[0]
  expect(!!token).toBeTruthy()
  async function rpc(method: string, params = {}) {
    const response = await p.request.post('/mcp', {
      headers: { Authorization: 'Bearer ' + token },
      data: { jsonrpc: '2.0', id: 1, method, params },
    })
    expect(response.status()).toBe(200)
    return response.json()
  }
  const init = await rpc('initialize', { protocolVersion: '2025-11-25' })
  expect(init.result.serverInfo.version).toBe('0.2.3-bata')
  const tools = (await rpc('tools/list')).result.tools.map((t: { name: string }) => t.name)
  expect(tools).toContain('entry_prepare')
  expect(tools).not.toContain('entry_record')
  expect(tools).not.toContain('entries_search')
  const call = async (name: string, args = {}) =>
    (await rpc('tools/call', { name, arguments: args })).result?.structuredContent
  const book_id = (await call('books_list')).books[0].id
  expect(await call('entry_options', { book_id: 'unrelated' })).toBeUndefined()
  const options = await call('entry_options', { book_id })
  const args = {
    book_id,
    account_id: options.accounts[0].id,
    new_category: { name: '玩具零食' },
    amount_minor: 1320,
    kind: 'expense',
    currency: 'CNY',
    occurred_at: new Date().toISOString(),
    request_id: crypto.randomUUID(),
  }
  const draft = await call('entry_prepare', args)
  expect(draft.status).toBe('pending_review')
  expect(await call('entry_prepare', args)).toEqual(draft)
  expect(await call('entry_prepare', { ...args, amount_minor: 2000 })).toBeUndefined()
  await button(p, '查看记账草稿').click()
  await expect(p.getByText(/MCP · 玩具零食/)).toBeVisible()
  await button(p, '确认入账').click()
  await expect(button(p, '确认入账')).toHaveCount(0)
  expect((await call('draft_status', { book_id, draft_id: draft.draft_id })).status).toBe('posted')
})

test('用户改名后保留手动设置的个人账本名称', async ({ page }) => {
  await page.goto('/settings')
  await register(page)
  const session = await (await page.request.get('/api/v1/session')).json()
  const path = '/api/v1/books/' + session.default_book_id
  const book = await (await page.request.get(path)).json()
  const response = await page.request.patch(path, {
    headers: {
      'Idempotency-Key': crypto.randomUUID(),
      'X-CSRF-Token': session.csrf_token,
      'If-Match': '"' + book.version + '"',
    },
    data: { name: '小家的账本' },
  })
  expect(response.status()).toBe(200)
  await page.reload()
  await button(page, '个人资料').click()
  await page.getByLabel('用户名', { exact: true }).fill('小菜')
  await button(page, '保存用户名').click()
  await expect(page.locator('main .notice').first()).toContainText('小菜')
  await expect(page.locator('.bookname')).toHaveText('小家的账本')
  expect((await (await page.request.get(path)).json()).name).toBe('小家的账本')
})

test('管理员在列表和详情均可见登录设备，旧数据与当前连接分开标注', async ({ page }) => {
  await page.goto('/settings')
  await register(page)
  if (!(await (await page.request.get('/api/v1/session')).json()).user.is_admin) {
    expect((await page.request.get('/api/v1/admin/users')).status()).toBe(403)
  }
  await page.route('**/api/v1/session', async (route) => {
    const response = await route.fetch()
    const session = await response.json()
    session.user.is_admin = true
    await route.fulfill({ response, json: session })
  })
  await page.route('**/api/v1/admin/users', (route) =>
    route.fulfill({
      json: [
        {
          id: 'one',
          display_name: '用户甲',
          email: 'a@example.com',
          ready: true,
          ip: '203.0.113.5',
          browser: 'Firefox',
          last_login: '2026-12-17T10:00:00Z',
        },
        {
          id: 'two',
          display_name: '用户乙',
          email: 'b@example.com',
          ready: true,
          ip: '',
          browser: '',
          last_login: '2026-12-15T10:00:00Z',
          current_connection: { ip: '127.0.0.1', browser: 'Chrome' },
        },
      ],
    }),
  )
  await page.setViewportSize({ width: 320, height: 760 })
  await page.reload()
  await button(page, '用户管理').click()
  const dialog = page.getByRole('dialog')
  const first = dialog.getByRole('button', { name: /用户甲/ })
  await expect(first).toContainText('203.0.113.5')
  await first.click()
  await expect(dialog.locator('.loginDetails')).toContainText('Firefox')
  await expect(dialog.locator('.loginDetails')).toContainText('203.0.113.5')
  await button(page, '返回用户列表').click()
  await dialog.getByRole('button', { name: /用户乙/ }).click()
  await expect(dialog.locator('.loginDetails')).toContainText('未记录')
  await expect(dialog.locator('.currentConnection')).toContainText('127.0.0.1 · Chrome')
  expect(await dialog.evaluate((el) => el.scrollWidth - el.clientWidth)).toBe(0)
})
