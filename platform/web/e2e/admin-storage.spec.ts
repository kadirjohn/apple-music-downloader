import { expect, test } from '@playwright/test'

const USER = process.env.E2E_USER ?? 'owner'
const PASS = process.env.E2E_PASS ?? 'owner-password-123'

async function login(page: import('@playwright/test').Page) {
  await page.goto('/login')
  await page.getByLabel('Kullanıcı adı').fill(USER)
  await page.getByLabel('Parola').fill(PASS)
  await page.getByRole('button', { name: 'Giriş yap' }).click()
  await page.getByRole('link', { name: 'Yönetim' }).click()
}

// The storage preset must load with the active card selected and its version shown.
// Both regressed when the server DTO leaked Go field names, so this pins the contract.
test('storage page reflects the active preset from the server', async ({ page }) => {
  await login(page)
  await page.getByRole('link', { name: 'Depolama' }).click()
  await expect(page.getByText(/Aktif preset: \w+ . sürüm \d+/)).toBeVisible()
  await expect(page.locator('.radio-card.selected')).toHaveCount(1)
})

test('dashboard shows the maintenance mode', async ({ page }) => {
  await login(page)
  await expect(page.getByText('Bakım ve sağlık')).toBeVisible()
  await expect(page.getByText('Normal', { exact: true })).toBeVisible()
})
