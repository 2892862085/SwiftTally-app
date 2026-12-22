import { randomUUID } from 'node:crypto'
import { expect, type Page } from '@playwright/test'

export const credentials = (): { email: string; password: string } => ({
  email: 'cat' + randomUUID().slice(0, 10) + '@example.com',
  password: randomUUID(),
})

export async function fillCredentials(page: Page, values: ReturnType<typeof credentials>) {
  await page.getByLabel('邮箱').fill(values.email)
  await page.getByLabel('密码', { exact: true }).fill(values.password)
}

export async function register(page: Page, values = credentials(), displayName?: string) {
  await page.getByRole('button', { name: '注册账号' }).click()
  await fillCredentials(page, values)
  if (displayName) await page.getByLabel('用户名').fill(displayName)
  await page.getByLabel('确认密码').fill(values.password)
  await page.getByRole('button', { name: '注册', exact: true }).click()
  await expect(page.locator('.shell')).toBeVisible({ timeout: 15000 })
  return values
}

export async function login(page: Page, values: ReturnType<typeof credentials>) {
  await fillCredentials(page, values)
  await page.getByRole('button', { name: '登录', exact: true }).click()
}

export async function logout(page: Page) {
  await page.getByRole('button', { name: '进入设置' }).click()
  await page.locator('main').getByRole('button', { name: '退出登录' }).click()
  await expect(page.getByRole('button', { name: '登录', exact: true })).toBeVisible()
}
