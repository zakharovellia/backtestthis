import { defineConfig } from '@playwright/test'

export default defineConfig({
  testDir: './backtest',
  testMatch: /.*\.spec\.mjs/,
  fullyParallel: false,
  workers: 1,
  retries: 0,
  timeout: 120_000,
  expect: { timeout: 15_000 },
  reporter: [['list']],
  outputDir: './test-results-backtest',
  use: {
    baseURL: 'http://127.0.0.1:5199',
    locale: 'ru-RU',
    viewport: { width: 1440, height: 950 },
    trace: 'off',
    video: 'off',
    screenshot: 'only-on-failure',
    actionTimeout: 15_000,
    navigationTimeout: 30_000,
  },
  webServer: {
    command: 'npm --prefix ../dashboard run dev -- --port 5199 --strictPort',
    url: 'http://127.0.0.1:5199',
    reuseExistingServer: true,
    timeout: 60_000,
  },
})
