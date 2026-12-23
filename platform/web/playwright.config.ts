import { defineConfig } from '@playwright/test'

// Runs against a live platform instance (BASE_URL) so the tests exercise the real
// Go server, SQLite database and fixture provider — not mocks.
export default defineConfig({
  testDir: './e2e',
  timeout: 60_000,
  expect: { timeout: 15_000 },
  fullyParallel: false,
  workers: 1,
  use: {
    baseURL: process.env.BASE_URL ?? 'http://127.0.0.1:18099',
    screenshot: 'only-on-failure',
    trace: 'retain-on-failure',
  },
  reporter: [['list']],
})
