import { expect, test } from '@playwright/test'

const USER = process.env.E2E_USER ?? 'owner'
const PASS = process.env.E2E_PASS ?? 'owner-password-123'

async function login(page: import('@playwright/test').Page) {
  await page.goto('/login')
  await page.getByLabel('Kullanıcı adı').fill(USER)
  await page.getByLabel('Parola').fill(PASS)
  await page.getByRole('button', { name: 'Giriş yap' }).click()
}

test('request list updates from the live event stream', async ({ page }) => {
  await login(page)

  // Create a request for a seeded track.
  await page.getByLabel('Arama').fill('Quiet')
  await page.getByRole('button', { name: 'Ara' }).click()
  await page.locator('table tbody tr').first().getByRole('link').first().click()
  await expect(page.getByRole('heading', { name: 'Kalite' })).toBeVisible()
  await expect(page.getByRole('button', { name: 'Talebi oluştur' })).toBeEnabled()
  await page.getByRole('button', { name: 'Talebi oluştur' }).click()
  await expect(page.getByText('Talep oluşturuldu')).toBeVisible()
  await page.getByRole('button', { name: 'Taleplerime git' }).click()

  // The stream connects and the row reaches a terminal-ready state without a manual
  // reload; the "canlı" badge confirms the live channel is open.
  await expect(page.getByText('canlı', { exact: true })).toBeVisible({ timeout: 15_000 })
  const firstRow = page.locator('.list-item').first()
  await expect(firstRow.getByText('Hazır', { exact: true })).toBeVisible({ timeout: 30_000 })
})
