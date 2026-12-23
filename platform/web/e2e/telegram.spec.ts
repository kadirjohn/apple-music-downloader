import { expect, test } from '@playwright/test'

const USER = process.env.E2E_USER ?? 'owner'
const PASS = process.env.E2E_PASS ?? 'owner-password-123'

async function login(page: import('@playwright/test').Page) {
  await page.goto('/login')
  await page.getByLabel('Kullanıcı adı').fill(USER)
  await page.getByLabel('Parola').fill(PASS)
  await page.getByRole('button', { name: 'Giriş yap' }).click()
}

test('admin can open Telegram onboarding and sees a clear failure for a bad token', async ({ page }) => {
  await login(page)
  await page.getByRole('link', { name: 'Yönetim' }).click()
  await page.getByLabel('Yönetim bölümleri').getByRole('link', { name: 'Telegram' }).click()

  await expect(page.getByRole('heading', { name: 'Telegram' })).toBeVisible()
  await expect(page.getByText('Kayıtlı bot yok.')).toBeVisible()

  await page.getByLabel('Bot token').fill('999:invalid-token')
  await page.getByRole('button', { name: 'Bot ekle' }).click()
  // An unreachable token surfaces an actionable error instead of a fake success.
  await expect(page.getByRole('alert')).toBeVisible({ timeout: 20_000 })
  await expect(page.getByText('Kayıtlı bot yok.')).toBeVisible()
})
