// 端到端联调脚本：真实浏览器 + 真实后端。
// 用法：node tools/e2e-remote.mjs
// 前置：后端在 127.0.0.1:8080、前端在 127.0.0.1:3000。
import { chromium } from '@playwright/test'

const BASE = process.env.E2E_BASE || 'http://127.0.0.1:3000'
const browser = await chromium.launch({ channel: process.env.BROWSER_CHANNEL || 'chrome' })
const ctx = await browser.newContext({ viewport: { width: 390, height: 844 } })
const page = await ctx.newPage()
const problems = []
page.on('pageerror', (e) => problems.push('pageerror: ' + e.message))
page.on('console', (m) => {
  if (m.type() !== 'error') return
  // 启动时探测会话必然 401（未登录），不算问题
  if (/status of 401/.test(m.text())) return
  problems.push('console: ' + m.text())
})

const step = (name) => console.log('▶ ' + name)
const ok = (name) => console.log('  ✓ ' + name)
const fail = (name, extra) => {
  console.log('  ✗ ' + name + (extra ? ' — ' + extra : ''))
  process.exitCode = 1
}

try {
  step('打开首页，应停在登录页')
  await page.goto(BASE, { waitUntil: 'networkidle' })
  await page.getByRole('heading', { name: '爪爪记账' }).waitFor({ timeout: 15000 })
  ok('登录页渲染')

  const email = 'e2e-' + Date.now() + '@example.com'
  const password = crypto.randomUUID()
  await page.getByRole('button', { name: '注册账号' }).click()
  await page.getByLabel('邮箱').fill(email)
  await page.getByLabel('密码', { exact: true }).fill(password)
  await page.getByLabel('确认密码').fill(password)
  await page.getByRole('button', { name: '注册', exact: true }).click()
  await page.locator('.heroNumber').waitFor({ timeout: 20000 })
  ok('登录成功，进入个人本首页')

  step('首次登录应自动创建个人本、日常钱包与默认分类')
  const session = await page.evaluate(async () => {
    const r = await fetch('/api/v1/session')
    return r.json()
  })
  if (!session.default_book_id) throw new Error('没有默认账本')
  ok('默认账本 ' + session.default_book_id)

  step('记一笔：午饭 26 元')
  await page.locator('.bottomNav .addButton').click()
  await page.getByRole('button', { name: '2', exact: true }).click()
  await page.getByRole('button', { name: '6', exact: true }).click()
  await page.getByLabel('用途').fill('联调午饭')
  await page.getByRole('button', { name: /保存支出/ }).click()
  await page.getByText('联调午饭').first().waitFor({ timeout: 15000 })
  ok('流水出现「联调午饭」')

  step('刷新后仍在（数据来自服务端）')
  await page.reload({ waitUntil: 'networkidle' })
  await page.getByText('联调午饭').first().waitFor({ timeout: 20000 })
  ok('刷新后仍可见')

  step('后端核对：流水只入账一次')
  const list = await page.evaluate(async (bookId) => {
    const r = await fetch(`/api/v1/books/${bookId}/entries`)
    return r.json()
  }, session.default_book_id)
  const mine = list.items.filter((e) => e.data?.merchant === '联调午饭')
  if (mine.length !== 1) throw new Error(`期望 1 笔，实际 ${mine.length} 笔`)
  if (mine[0].data.amount_minor !== 2600) throw new Error('金额不是 2600 分')
  ok(`后端有且仅有 1 笔，金额 ${mine[0].data.amount_minor} 分`)

  step('更正金额为 28 元')
  await page.getByText('联调午饭').first().click()
  await page.getByRole('button', { name: '更正' }).click()
  await page.getByLabel('金额', { exact: true }).fill('28')
  await page.getByRole('button', { name: /保存更正/ }).click()
  await new Promise((r) => setTimeout(r, 2500))
  const after = await page.evaluate(async (bookId) => {
    const r = await fetch(`/api/v1/books/${bookId}/entries`)
    return r.json()
  }, session.default_book_id)
  const revised = after.items.filter((e) => e.data?.merchant === '联调午饭')
  if (revised.length !== 1) throw new Error(`更正后应仍为 1 笔，实际 ${revised.length} 笔`)
  if (revised[0].data.amount_minor !== 2800) throw new Error('更正后金额不是 2800 分')
  if (revised[0].version < 2) throw new Error('版本号没有递增')
  ok(`更正生效：金额 ${revised[0].data.amount_minor} 分，版本 ${revised[0].version}`)

  step('作废该笔')
  await page.getByText('联调午饭').first().click()
  await page.getByRole('button', { name: '作废流水' }).click()
  await page.getByRole('button', { name: '确认作废' }).click()
  await new Promise((r) => setTimeout(r, 2500))
  const voided = await page.evaluate(async (bookId) => {
    const r = await fetch(`/api/v1/books/${bookId}/entries?status=voided`)
    return r.json()
  }, session.default_book_id)
  if (!voided.items.some((e) => e.data?.merchant === '联调午饭')) throw new Error('作废后查不到该笔')
  ok('作废生效，流水保留编号')

  step('新建账户')
  await page.goto(BASE + '/b/personal/accounts', { waitUntil: 'networkidle' })
  await page.getByRole('button', { name: /添加账户/ }).click()
  await page.getByLabel('账户名称').fill('联调工资卡')
  await page.getByRole('button', { name: '保存账户' }).click()
  await page.getByText('联调工资卡').first().waitFor({ timeout: 15000 })
  ok('账户已创建')

  step('设置预算')
  await page.goto(BASE + '/b/personal/budget', { waitUntil: 'networkidle' })
  const setBudget = page.getByRole('button', { name: /设本月预算|调整额度/ })
  await setBudget.click()
  await page.getByLabel('月预算').fill('4800')
  await page.getByRole('button', { name: /应用到整月/ }).click()
  await new Promise((r) => setTimeout(r, 2500))
  const budget = await page.evaluate(async (bookId) => {
    const now = new Date(Date.now() + 8 * 3600000).toISOString().slice(0, 7)
    const r = await fetch(`/api/v1/books/${bookId}/budgets/${now}`)
    return r.json()
  }, session.default_book_id)
  if (budget.limit_minor !== 480000) throw new Error('预算不是 480000 分，实际 ' + budget.limit_minor)
  ok(`预算已保存 ${budget.limit_minor} 分，剩余 ${budget.remaining_minor} 分`)

  step('退出登录')
  await page.goto(BASE + '/settings', { waitUntil: 'networkidle' })
  await page.getByRole('button', { name: '退出登录' }).first().click()
  await page.getByLabel('邮箱').waitFor({ timeout: 15000 })
  ok('已退出，回到登录页')

  if (problems.length) {
    console.log('\n页面报错：')
    for (const p of problems) console.log('  ' + p)
    process.exitCode = 1
  } else {
    console.log('\n页面无 console error / pageerror')
  }
} catch (e) {
  fail('流程中断', e.message)
  await page.screenshot({ path: '/tmp/e2e-failure.png' }).catch(() => {})
  if (problems.length) for (const p of problems) console.log('  ' + p)
} finally {
  await browser.close()
}
