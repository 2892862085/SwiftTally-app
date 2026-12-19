import { expect, test } from '@playwright/test'

// The Go tests exercise EasyCaptcha itself. Keep browser tests independent of
// site-wide SMTP and administrator settings, including when run in parallel.
const image =
  'data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII='
for (const [mode, label, answer, keyboard] of [
  ['normal', '普通', 'aB23', 'text'],
  ['arithmetic', '算术', '12', 'numeric'],
  ['chinese', '中文', '小花猫', 'text'],
]) {
  test('注册图形验证码 · ' + label + '模式切图后清空旧答案并恢复冷却', async ({ page }) => {
    await page.setViewportSize({ width: 320, height: 800 })
    let id = 0,
      sent = false
    const email = 'captcha@example.com'
    await page.route('**/api/v1/auth/signup', (route) =>
      route.fulfill({ json: { email: true, picture: true, picture_type: mode, site_key: '' } }),
    )
    await page.route('**/api/v1/auth/puzzle', (route) =>
      route.fulfill({ json: { id: String(++id), type: mode, image } }),
    )
    await page.route('**/api/v1/auth/cooldown', (route) =>
      route.fulfill({ json: { retry_after: sent ? 60 : 0 } }),
    )
    await page.route('**/api/v1/auth/code', async (route) => {
      const data = route.request().postDataJSON()
      sent = data.puzzle === String(id) && data.email === email && data.answer === answer
      await route.fulfill({ status: sent ? 200 : 422, json: { retry_after: sent ? 60 : 0 } })
    })
    const open = async () => {
      await page.goto('/')
      await page.getByRole('button', { name: '注册账号' }).click()
      await page.getByLabel('邮箱', { exact: true }).fill(email)
    }
    await open()
    const input = page.getByLabel('图形验证码', { exact: true })
    await expect(input).toBeEnabled()
    await expect(input).toHaveAttribute('inputmode', keyboard)
    const send = page.getByRole('button', { name: '发送验证码', exact: true })
    await expect(send).toBeDisabled()
    await input.fill('old')
    const before = id
    await page.getByRole('button', { name: '换一张' }).click()
    await expect(input).toHaveValue('')
    await expect(input).toBeEnabled()
    expect(id).toBeGreaterThan(before)
    await expect(send).toBeDisabled()
    await input.fill(answer)
    await send.click()
    await expect(page.getByText(/邮件已发送/)).toBeVisible()
    expect(sent).toBeTruthy()
    await open()
    await expect(page.getByRole('button', { name: /秒后重发/ })).toBeDisabled()
    await expect(input).toHaveCount(0)
  })
}
