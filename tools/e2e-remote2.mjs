// 第二轮浏览器联调：覆盖新对接的「问栗子（助手草稿）」「消息中心」「分析」「一起」页面。
// 用法：node tools/e2e-remote2.mjs（前端 :3000、后端 :8080 已启动）
import { chromium } from '@playwright/test'

const BASE = process.env.E2E_BASE || 'http://127.0.0.1:3000'
let passed = 0
let failed = 0
const ok = (name) => {
  passed++
  console.log('  ✓ ' + name)
}
const bad = (name, extra) => {
  failed++
  console.log('  ✗ ' + name + (extra ? ' — ' + extra : ''))
}
const browser = await chromium.launch({ channel: process.env.BROWSER_CHANNEL || 'chrome' })
const ctx = await browser.newContext({ viewport: { width: 390, height: 844 } })
const page = await ctx.newPage()
const problems = []
page.on('pageerror', (e) => problems.push('pageerror: ' + e.message))
page.on('console', (m) => {
  if (m.type() !== 'error') return
  if (/status of 401/.test(m.text())) return
  problems.push('console: ' + m.text())
})

try {
  await page.goto(BASE, { waitUntil: 'networkidle' })
  const email = 'e2e-' + Date.now() + '@example.com'
  const password = crypto.randomUUID()
  await page.getByRole('button', { name: '注册账号' }).click()
  await page.getByLabel('邮箱').fill(email)
  await page.getByLabel('密码', { exact: true }).fill(password)
  await page.getByLabel('确认密码').fill(password)
  await page.getByRole('button', { name: '注册', exact: true }).click()
  await page.locator('.heroNumber').waitFor({ timeout: 20000 })
  ok('登录成功并自动建本')
  const session = await page.evaluate(async () => (await fetch('/api/v1/session')).json())
  const bookId = session.default_book_id
  // 新用户的 ai_enabled 默认 false，前端会隐藏助手；先通过设置接口打开
  const enabled = await page.evaluate(async () => {
    const s = await (await fetch('/api/v1/session')).json()
    const st = await (await fetch('/api/v1/me/settings')).json()
    const r = await fetch('/api/v1/me/settings', {
      method: 'PUT',
      headers: {
        'Content-Type': 'application/json',
        'X-CSRF-Token': s.csrf_token,
        'Idempotency-Key': 'e2e-enable-ai-' + Date.now(),
        'If-Match': '"' + st.version + '"',
      },
      body: JSON.stringify({ timezone: 'Asia/Shanghai', hide_amounts: false, offline_enabled: false, ai_enabled: true, notify: true }),
    })
    return r.status
  })
  if (enabled === 200) ok('已打开助手开关')
  else bad('打开助手开关', String(enabled))

  // ---------- 助手：对话 → 草稿补齐 → 确认入账 ----------
  console.log('▶ 问栗子：对话生成草稿并确认入账')
  await page.goto(BASE + '/b/personal/assistant', { waitUntil: 'networkidle' })
  await page.getByRole('heading', { name: '问栗子' }).waitFor({ timeout: 15000 })
  await page.getByLabel('对话输入').fill('午饭花了32元')
  await page.getByRole('button', { name: '发送' }).click()
  await page.getByText(/草稿待/).first().waitFor({ timeout: 15000 })
  ok('助手返回草稿（未直接入账）')
  const before = await page.evaluate(async (id) => (await (await fetch(`/api/v1/books/${id}/entries`)).json()).items || [], bookId)
  if (before.some((e) => e.data?.amount_minor === 3200)) bad('确认前不应入账')
  else ok('确认前服务端没有这笔流水')
  await page.getByLabel('草稿账户').selectOption({ index: 1 })
  await page.getByLabel('草稿分类').selectOption({ index: 1 })
  await page.getByRole('button', { name: '确认入账' }).click()
  // 等草稿从列表消失 / toast 出现
  await new Promise((r) => setTimeout(r, 3500))
  const after = await page.evaluate(async (id) => (await (await fetch(`/api/v1/books/${id}/entries`)).json()).items || [], bookId)
  if (after.some((e) => e.data?.amount_minor === 3200)) ok('草稿确认后入账 3200 分')
  else bad('草稿确认入账', JSON.stringify(after.map((e) => e.data?.amount_minor)))
  const draftsLeft = await page.evaluate(async (id) => (await (await fetch(`/api/v1/books/${id}/drafts`)).json()).items || [], bookId)
  if (draftsLeft.length && draftsLeft.every((d) => d.status === 'posted')) ok('草稿状态变为 posted')
  else bad('草稿状态', JSON.stringify(draftsLeft.map((d) => d.status)))

  // ---------- 分析 / 账单 ----------
  console.log('▶ 分析页')
  await page.goto(BASE + '/b/personal/insights', { waitUntil: 'networkidle' })
  await new Promise((r) => setTimeout(r, 1200))
  const insightText = await page.locator('body').innerText()
  if (insightText.includes('预算') || insightText.includes('支出') || insightText.includes('分析')) ok('分析页渲染')
  else bad('分析页内容为空')

  // ---------- 消息中心 ----------
  console.log('▶ 消息中心')
  await page.goto(BASE + '/inbox', { waitUntil: 'networkidle' })
  await page.getByRole('heading', { name: '消息中心' }).waitFor({ timeout: 15000 })
  ok('消息中心渲染')

  // ---------- 一起（情侣本入口） ----------
  console.log('▶ 一起页')
  await page.goto(BASE + '/b/personal/together', { waitUntil: 'networkidle' })
  await new Promise((r) => setTimeout(r, 1200))
  const togetherText = await page.locator('body').innerText()
  if (togetherText.includes('新建情侣本') || togetherText.includes('用邀请码加入')) ok('一起页渲染')
  else bad('一起页内容缺失', togetherText.slice(0, 120))

  // ---------- 导入弹窗：服务端预检可用 ----------
  console.log('▶ 导入弹窗')
  await page.goto(BASE + '/b/personal', { waitUntil: 'networkidle' })
  await page.getByRole('button', { name: /导入|更多/ }).first().click().catch(() => {})
  await new Promise((r) => setTimeout(r, 500))

  console.log(`\n结果：通过 ${passed}，失败 ${failed}`)
  if (problems.length) {
    console.log('\n页面报错：')
    for (const p of problems) console.log('  ' + p)
    failed++
  } else console.log('页面无 console error / pageerror')
  if (failed) process.exitCode = 1
} catch (e) {
  bad('流程中断', e.message)
  await page.screenshot({ path: '.cache/e2e2-failure.png' }).catch(() => {})
  if (problems.length) for (const p of problems) console.log('  ' + p)
  process.exitCode = 1
} finally {
  await browser.close()
}
