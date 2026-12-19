import { test, expect, type Page } from '@playwright/test'
import { register } from './auth'
const btn = (p: Page, name: string | RegExp) =>
  p.getByRole('button', { name, exact: typeof name === 'string' })

test('默认钱包可直接转账，刷新后保留转出和转入账户', async ({ page }) => {
  await page.goto('/b/personal/accounts')
  await register(page)
  await expect(page.getByRole('button', { name: '补录余额' })).toHaveCount(3)
  await btn(page, '转账或还款').click()
  const from = page.getByRole('combobox', { name: '转出账户' })
  const to = page.getByRole('combobox', { name: '转入账户' })
  await expect(from).toHaveValue('日常钱包')
  await expect(from.locator('option')).toHaveText(['日常钱包', '支付宝', '微信支付'])
  await from.selectOption('微信支付')
  await to.selectOption('支付宝')
  await page.getByLabel('金额', { exact: true }).fill('16.80')
  await btn(page, /保存转账/).click()
  await expect(page.getByRole('dialog')).toHaveCount(0)
  await page.goto('/b/personal/entries')
  await expect(page.locator('.entry').filter({ hasText: '微信支付 → 支付宝' })).toContainText('16.80')

  // 先转账再补录实际余额，不应重复计算转入的 16.80 元。
  await page.goto('/b/personal/accounts')
  const alipay = page.getByRole('heading', { name: '支付宝', exact: true }).locator('../../..')
  await alipay.getByRole('button', { name: '补录余额' }).click()
  await page.getByLabel('实际余额').fill('120.50')
  await btn(page, '确认调整期初余额').click()
  await expect(alipay).toContainText('120.50')
  await page.reload()
  await expect(alipay).toContainText('120.50')
  await expect(page.getByRole('button', { name: '补录余额' })).toHaveCount(2)
  const session = await (await page.request.get('/api/v1/session')).json()
  const accounts = await page.request.get('/api/v1/books/' + session.default_book_id + '/accounts')
  const { items } = await accounts.json()
  expect(items[1]).toMatchObject({ name: '支付宝', baseline_minor: 10370, balance_minor: 12050 })
  expect(items[2]).not.toHaveProperty('balance_minor')
  expect(items[2]).not.toHaveProperty('free_minor')
})

test('手机端新增、刷新、更正和作废', async ({ page: p }) => {
  await p.setViewportSize({ width: 390, height: 844 })
  await p.goto('/')
  await register(p)
  const hero = p.locator('.heroNumber')
  await expect(hero).toContainText('0.00')
  await p.locator('.bottomNav .addButton').click()
  await btn(p, '2').click()
  await btn(p, '6').click()
  await p.getByLabel('用途').fill('工作午餐')
  await btn(p, /保存支出/).dblclick()
  await expect(hero).toContainText('26.00')
  await p.reload()
  await expect(hero).toContainText('26.00')
  await btn(p, /工作午餐/).click()
  await btn(p, '更正').click()
  await p.getByLabel('金额', { exact: true }).fill('28')
  await btn(p, /保存更正/).click()
  await expect(hero).toContainText('28.00')
  await btn(p, /工作午餐/).click()
  await btn(p, '作废流水').click()
  await btn(p, '确认作废').click()
  await expect(hero).toContainText('0.00')
})

test('创建目标并试算，原有存款保持不变', async ({ page: p }) => {
  await p.goto('/b/personal/goals')
  await register(p)
  await btn(p, '新建目标').first().click()
  await p.getByLabel('目标名称').fill('旅行')
  await p.getByLabel('目标金额').fill('4200')
  await btn(p, '截止日（可选）').click()
  const calendar = p.getByRole('dialog', { name: '截止日（可选）' })
  for (let i = 0; i < 6; i++) await calendar.getByRole('button', { name: '下个月' }).click()
  await calendar.locator('[data-date$="-20"]').click()
  await btn(p, '创建目标').click()
  await btn(p, '存钱试算').click()
  await btn(p, '补充试算依据').click()
  for (const [k, v] of Object.entries({
    cash: '2500',
    income: '8200',
    fixed: '3100',
    living: '2400',
    floor: '1900',
  })) {
    await p.locator('input[name=' + k + ']').fill(v)
  }
  await btn(p, '重新试算').click()
  await btn(p, '采用按期计划').click()
  await btn(p, '查看计划').click()
  await expect(p.getByRole('dialog')).toContainText('已采纳按期计划')
  await expect(p.getByRole('dialog')).toContainText('已存 ¥0')
})

test('导入 CSV 预检、入账和撤回', async ({ page: p }) => {
  await p.goto('/')
  await register(p)
  await btn(p, '导入账单').click()
  const date = new Date(Date.now() + 8 * 3600000).toISOString().slice(0, 10)
  await p.locator('input[type=file]').setInputFiles({
    name: 'ledger.csv',
    mimeType: 'text/csv',
    buffer: Buffer.from(
      '事件号,发生时间,类型,金额元,账户,转入账户,分类,商户或用途,原事件号,状态\nP01,' +
        date +
        'T00:00:00+08:00,支出,50.00,日常钱包,,餐饮,早餐,,成功',
    ),
  })
  await btn(p, /服务端预检/).click()
  await btn(p, /提交入账/).click()
  await expect(p.locator('.heroNumber')).toContainText('50.00')
  await btn(p, '导入账单').click()
  await btn(p, /撤回最近/).click()
  await btn(p, /确认撤回/).click()
  await expect(p.locator('.heroNumber')).toContainText('0.00')
})

test('助手仅生成草稿，确认后再记', async ({ page: p }) => {
  await p.goto('/settings')
  await register(p)
  await p.getByLabel('栗子助手').click()
  await expect(p.getByLabel('栗子助手')).toBeChecked()
  await btn(p, '首页').click()
  const input = p.getByLabel('问栗子', { exact: true })
  await input.fill('午饭花了32元')
  await input.press('Enter')
  await expect(p.getByLabel('对话输入')).toHaveValue('午饭花了32元')
  await btn(p, '发送').click()
  await expect(p.getByText(/草稿待/)).toContainText('32.00')
  await p.getByLabel('草稿账户').selectOption({ index: 1 })
  await p.getByLabel('草稿分类').selectOption({ index: 1 })
  await btn(p, '确认入账').click()
  await expect(p.getByText(/草稿待/)).toHaveCount(0)
  await btn(p, '首页').click()
  await expect(p.locator('.heroNumber')).toContainText('32.00')
})

test('不同宽度首页与键盘均无横向溢出', async ({ page: p }) => {
  await p.goto('/')
  await register(p)
  for (const width of [320, 390, 430, 768, 1024, 1280, 1440]) {
    await p.setViewportSize({ width, height: 844 })
    await expect(p.locator('.hero')).toBeVisible()
    expect(await p.evaluate(() => document.body.scrollWidth)).toBeLessThanOrEqual(width)
    await p.keyboard.press('n')
    const dialog = p.getByRole('dialog')
    await expect(dialog).toBeVisible()
    expect(await dialog.evaluate((d) => d.scrollWidth - d.clientWidth)).toEqual(0)
    await p.keyboard.press('Escape')
    await expect(dialog).not.toBeVisible()
  }
})
