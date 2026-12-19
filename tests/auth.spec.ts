import { test, expect } from '@playwright/test'
import { credentials, fillCredentials, register, login, logout } from './auth'

test('未登录时旧入口和缓存不能打开账本', async ({ page }) => {
  await page.addInitScript(() => {
    localStorage.setItem('swift:mode', 'demo')
    localStorage.setItem('swift:trial:v1', '{}')
    localStorage.setItem('swift:local:v1', '{}')
  })
  for (const path of ['/', '/start', '/b/personal/new', '/settings']) {
    await page.goto(path)
    await expect(page.getByRole('button', { name: '登录', exact: true })).toBeVisible()
    await expect(page.locator('body')).not.toContainText(/看看样例|演示模式|创建个人本|获取验证码/)
    await expect(page.locator('.shell')).toHaveCount(0)
  }
})

test('注册校验、重复邮箱、错误密码和重新登录', async ({ page }) => {
  const user = credentials()
  await page.goto('/b/personal/accounts')
  const button = (name: string) => page.getByRole('button', { name, exact: true })
  await button('注册账号').click()
  await fillCredentials(page, { ...user, password: '123' })
  await page.getByLabel('确认密码').fill('123')
  await button('注册').click()
  await expect(page.locator('main').getByRole('alert')).toContainText('8 至 128')
  await fillCredentials(page, user)
  await button('注册').click()
  await expect(page.locator('main').getByRole('alert')).toContainText('不一致')
  await page.getByLabel('确认密码').fill(user.password)
  await button('注册').click()
  for (const name of ['日常钱包', '支付宝', '微信支付']) {
    await expect(page.getByRole('heading', { name, exact: true })).toBeVisible()
  }
  const original = await (await page.request.get('/api/v1/session')).json()
  const cookie = (await page.context().cookies()).find((c) => c.name === 'st_session')
  expect(cookie).toMatchObject({ httpOnly: true, sameSite: 'Lax' })
  await page.reload()
  await expect(page.locator('.shell')).toBeVisible()
  await logout(page)
  await page.reload()
  await button('注册账号').click()
  await fillCredentials(page, { ...user, email: user.email.toUpperCase() })
  await page.getByLabel('确认密码').fill(user.password)
  await button('注册').click()
  await expect(page.locator('main').getByRole('alert')).toContainText('已注册')
  await button('去登录').click()
  await login(page, { ...user, password: 'incorrect' })
  await expect(page.locator('main').getByRole('alert')).toContainText('邮箱或密码错误')
  await login(page, { ...user, email: user.email.toUpperCase() })
  await expect(page.locator('.shell')).toBeVisible()
  const restored = await (await page.request.get('/api/v1/session')).json()
  expect(restored.default_book_id).toBe(original.default_book_id)
  expect(restored.csrf_token).not.toEqual(original.csrf_token)
})

test('同一设备退出换号隔离流水、偏好和草稿', async ({ page }) => {
  await page.goto('/')
  const first = await register(page)
  const original = await (await page.request.get('/api/v1/session')).json()
  await page.keyboard.press('n')
  await page.getByLabel('金额', { exact: true }).fill('32')
  await page.getByLabel('用途').fill('私人午餐')
  await page.getByRole('button', { name: /保存支出/ }).click()
  await expect(page.getByText('私人午餐', { exact: true }).first()).toBeVisible()
  await page.keyboard.press('n')
  await page.getByLabel('金额', { exact: true }).fill('75')
  await page.keyboard.press('Escape')
  await page.getByRole('button', { name: '隐藏金额' }).click()
  await expect(page.getByRole('button', { name: '显示金额' })).toBeVisible()
  await logout(page)
  await register(page)
  const other = await (await page.request.get('/api/v1/session')).json()
  expect(other.user.id).not.toEqual(original.user.id)
  expect([403, 404]).toContain((await page.request.get('/api/v1/books/' + original.default_book_id)).status())
  await expect(page.locator('body')).not.toContainText('私人午餐')
  await expect(page.locator('.heroNumber')).toContainText('0.00')
  await page.keyboard.press('n')
  await expect(page.getByLabel('金额', { exact: true })).toHaveValue('')
  await page.keyboard.press('Escape')
  await logout(page)
  await login(page, first)
  await page.getByRole('button', { name: '显示金额' }).click()
  await expect(page.locator('.heroNumber')).toContainText('32.00')
})

test('会话失效回到登录，重新验证后保留原账号草稿', async ({ page }) => {
  await page.goto('/')
  const user = await register(page)
  await page.keyboard.press('n')
  await page.getByLabel('金额', { exact: true }).fill('45')
  await page.context().clearCookies()
  await page.getByRole('button', { name: /保存支出/ }).click()
  await expect(page.locator('main').getByRole('alert')).toContainText('会话已过期')
  await login(page, user)
  await expect(page.locator('.shell')).toBeVisible()
  await page.keyboard.press('n')
  await expect(page.getByLabel('金额', { exact: true })).toHaveValue('45')
})

test('接口校验、并发注册、退出撤销及失败次数限制', async ({ request }) => {
  const user = credentials()
  const post = (path: string, data: typeof user, origin?: string) =>
    request.post('/api/v1/auth/' + path, {
      data,
      headers: { 'Idempotency-Key': crypto.randomUUID(), ...(origin ? { Origin: origin } : {}) },
    })
  expect((await post('register', { ...user, email: 'bad@' })).status()).toBe(422)
  expect((await post('register', { ...user, password: '        ' })).status()).toBe(422)
  expect((await post('register', user, 'https://other.example.com')).status()).toBe(403)
  const attempts = await Promise.all([post('register', user), post('register', user)])
  expect(attempts.map((r) => r.status()).sort()).toEqual([201, 409])
  const response = attempts.find((r) => r.status() === 201)!
  const session = await response.json()
  expect(JSON.stringify(session)).not.toContain(user.password)
  expect((await (await request.get('/api/v1/books')).json()).items).toHaveLength(1)
  const cookie = response.headers()['set-cookie'].split(';')[0]
  const url = '/api/v1/session'
  expect((await request.delete(url, { headers: { 'Idempotency-Key': crypto.randomUUID() } })).status()).toBe(
    401,
  )
  expect(
    (
      await request.delete(url, {
        headers: { 'Idempotency-Key': crypto.randomUUID(), 'X-CSRF-Token': session.csrf_token },
      })
    ).status(),
  ).toBe(200)
  expect((await request.get(url, { headers: { Cookie: cookie } })).status()).toBe(401)
  for (let i = 0; i < 5; i++)
    expect((await post('login', { ...user, password: 'incorrect' })).status()).toBe(401)
  expect((await post('login', user)).status()).toBe(429)
})

test('退出后其他标签页同步回到登录界面', async ({ page, context }) => {
  await page.goto('/')
  const first = await register(page)
  const second = await context.newPage()
  await second.goto('/settings')
  await expect(second.getByText(first.email, { exact: false })).toBeVisible()
  await logout(page)
  await expect(second.getByRole('button', { name: '登录', exact: true })).toBeVisible()
  await expect(second.locator('.shell')).toHaveCount(0)
  await second.close()
})

test('登录 Cookie 空闲期为半小时，读会话不续期，交互续期需要 CSRF', async ({ request }) => {
  const response = await request.post('/api/v1/auth/register', {
    headers: { 'Idempotency-Key': crypto.randomUUID() },
    data: credentials(),
  })
  expect(response.status()).toBe(201)
  const session = await response.json()
  const age = Number(response.headers()['set-cookie'].match(/Max-Age=(\d+)/)?.[1])
  expect(age).toBeGreaterThan(1795)
  expect(age).toBeLessThanOrEqual(1800)
  const path = '/api/v1/session'
  const read = await (await request.get(path)).json()
  expect(Date.parse(read.expires_at)).toBe(Date.parse(session.expires_at))
  const send = (csrf: string) =>
    request.post(path + '/activity', {
      headers: { 'X-CSRF-Token': csrf, 'Idempotency-Key': crypto.randomUUID() },
      data: {},
    })
  expect((await send('bad-token')).status()).toBe(401)
  const updated = await send(session.csrf_token)
  expect(updated.status()).toBe(200)
  const next = await updated.json()
  expect(Date.parse(next.expires_at)).toBeGreaterThan(Date.parse(session.expires_at))
  expect(updated.headers()['cache-control']).toContain('no-store')
})

test('停留在网页不会自动续期，到时遮住账本并要求重新登录', async ({ page }) => {
  await page.clock.install()
  await page.goto('/')
  await register(page)
  let renewals = 0
  page.on('request', (r) => {
    if (r.url().endsWith('/session/activity')) renewals++
  })
  await page.clock.fastForward(29 * 60000)
  await expect(page.locator('.shell')).toBeVisible()
  await page.clock.fastForward(61000)
  await expect(page.locator('main').getByRole('alert')).toContainText('会话已过期')
  await expect(page.locator('.shell')).toHaveCount(0)
  expect(renewals).toBe(0)
})
