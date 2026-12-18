import { defineConfig } from '@playwright/test'
const port = process.env.E2E_PORT || '3000'
const baseURL = 'http://127.0.0.1:' + port
export default defineConfig({
  testDir: './tests',
  testMatch: '**/*.spec.ts',
  timeout: 30000,
  use: {
    baseURL,
    channel: process.env.BROWSER_CHANNEL || 'chrome',
    screenshot: 'only-on-failure',
  },
  webServer: {
    command: 'npm run ' + (process.env.E2E_PRODUCTION ? 'start' : 'dev') + ' -- -H 127.0.0.1 -p ' + port,
    url: baseURL,
    reuseExistingServer: true,
  },
})
