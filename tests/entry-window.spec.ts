import { randomUUID } from 'node:crypto'
import { readFile } from 'node:fs/promises'
import { test, expect } from '@playwright/test'
import { monthOf, monthShift, shanghai } from '../lib/ledger'
import { register } from './auth'

test('按月读取，跨月退款关联原单，设置页导出整本', async ({ page }) => {
  await page.goto('/b/personal/entries')
  await register(page)
  const month = monthOf(shanghai())
  const prev = monthShift(month, -1)
  const session = await (await page.request.get('/api/v1/session')).json()
  const base = '/api/v1/books/' + session.default_book_id
  const accounts = await (await page.request.get(base + '/accounts')).json()
  const account_id = accounts.items[0].id
  const post = async (path: string, data: object, version?: string) => {
    const response = await page.request.post(base + path, {
      data,
      headers: {
        'Idempotency-Key': randomUUID(),
        'X-CSRF-Token': session.csrf_token,
        ...(version ? { 'If-Match': version } : {}),
      },
    })
    expect(response.ok(), await response.text()).toBeTruthy()
    return response.json()
  }
  const expense = await post('/entries', {
    kind: 'expense',
    currency: 'CNY',
    amount_minor: 5000,
    account_id,
    new_category: { name: '餐饮' },
    merchant: '上月餐费',
    occurred_at: prev + '-01T00:00:15+08:00',
  })
  const balanceChange = async () => {
    const account = await (await page.request.get(base + '/accounts/' + account_id)).json()
    return account.movement_minor
  }
  await post(
    '/entries/' + expense.id + '/revisions',
    { amount_minor: 4200, occurred_at: month + '-01T00:00:00+08:00', reason: '改到本月' },
    '"1"',
  )
  expect(await balanceChange()).toBe(-4200)
  await post('/entries/' + expense.id + '/restore', { revision: 1, reason: '恢复上月原单' }, '"2"')
  expect(await balanceChange()).toBe(-5000)
  const refund = await post(
    '/entries/' + expense.id + '/refunds',
    { amount_minor: 1300, currency: 'CNY', account_id, occurred_at: month + '-01T00:00:00+08:00' },
    '"3"',
  )
  expect(await balanceChange()).toBe(-3700)
  const requests: URLSearchParams[] = []
  page.on('request', (r) => {
    const u = new URL(r.url())
    if (r.method() === 'GET' && u.pathname === base + '/entries') requests.push(u.searchParams)
  })
  // 模拟回到前台，合并另一端新增的两笔，仅当月退款应出现在列表中。
  await page.evaluate(() => document.dispatchEvent(new Event('visibilitychange')))
  await expect(page.locator('.entry')).toHaveCount(1)
  expect(requests.map((q) => q.get('changed_after'))).toEqual(['0'])
  requests.length = 0
  // 导出到分钟后仍应通过原流水 ID 识别历史重复项。
  const preview = await post('/imports/preview', {
    source: 'csv',
    rows: [
      {
        row_no: 1,
        external_id: expense.id,
        occurred_at: prev + '-01T00:00:00+08:00',
        amount_minor: 5000,
        merchant: '上月餐费',
        kind: 'expense',
      },
    ],
  })
  expect(preview.rows[0]).toMatchObject({ state: 'duplicate', entry_id: expense.id })
  await page.reload()
  await expect(page.locator('.entry')).toHaveCount(1)
  expect(requests.length).toBeGreaterThan(0)
  expect(
    requests.every((q) => q.get('from') === month + '-01' && q.get('to') === monthShift(month, 1) + '-01'),
  ).toBeTruthy()
  await page.locator('.entry').click()
  await page.getByRole('button', { name: /关联 · 上月餐费/ }).click()
  const dialog = page.getByRole('dialog')
  await expect(dialog).toContainText('剩余可退')
  await expect(dialog).toContainText('37.00')
  await page.keyboard.press('Escape')
  await expect(page.locator('.entry')).toContainText('上月餐费')
  await page.getByRole('button', { name: '下个月', exact: true }).click()
  await expect(page.locator('.entry')).toContainText('13.00')
  await page.getByRole('button', { name: '进入设置' }).click()
  const download = page.waitForEvent('download')
  await page.getByRole('button', { name: '导出个人账本 JSON' }).click()
  const full = JSON.parse(await readFile(await (await download).path(), 'utf8'))
  expect(full.book.entries.map((e: { id: string }) => e.id).sort()).toEqual([expense.id, refund.id].sort())

  await post('/entries/' + refund.id + '/void', { reason: '撤销退款' }, '"1"')
  expect(await balanceChange()).toBe(-5000)
  const voided = await post('/entries/' + expense.id + '/void', { reason: '撤销支出' }, '"3"')
  expect(await balanceChange()).toBe(0)
  await post('/entries/' + expense.id + '/restore', { revision: 1 }, '"' + voided.version + '"')
  expect(await balanceChange()).toBe(-5000)
})

test('同月万笔可查到最后一条，按筛选结果分页渲染', async ({ page }) => {
  const month = monthOf(shanghai())
  const count = 10001
  await page.route('**/entries?*', async (route) => {
    const q = new URL(route.request().url()).searchParams
    const start = Number(q.get('cursor') || 0)
    const limit = Number(q.get('limit'))
    const items = Array.from({ length: Math.min(limit, count - start) }, (_, i) => ({
      id: 'e' + (start + i),
      status: 'posted',
      version: 1,
      kind: 'expense',
      data: {
        amount_minor: 100,
        merchant: '测试笔数' + (start + i),
        occurred_at: month + '-01T00:01:00+08:00',
      },
    }))
    await route.fulfill({
      json: { items, next_cursor: start + limit < count ? String(start + limit) : undefined },
    })
  })
  await page.goto('/b/personal/entries')
  await register(page)
  await expect(page.getByText(/共 10001 笔/)).toContainText('10,001.00')
  await expect(page.locator('.entry')).toHaveCount(100)
  await page.getByRole('button', { name: '下一页', exact: true }).click()
  await expect(page.getByText('第 2 / 101 页')).toBeVisible()
  await page.getByLabel('搜索流水').fill('测试笔数10000')
  await expect(page.locator('.entry')).toHaveCount(1)
  await expect(page.locator('.entry')).toContainText('测试笔数10000')
})
