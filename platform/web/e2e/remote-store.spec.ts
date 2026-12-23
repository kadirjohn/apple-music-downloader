import { expect, test } from '@playwright/test'

const USER = process.env.E2E_USER ?? 'owner'
const PASS = process.env.E2E_PASS ?? 'owner-password-123'

test('admin can see the Remote Web panel and its disabled guidance', async ({ page }) => {
  await page.goto('/login')
  await page.getByLabel('Kullanıcı adı').fill(USER)
  await page.getByLabel('Parola').fill(PASS)
  await page.getByRole('button', { name: 'Giriş yap' }).click()
  await page.getByRole('link', { name: 'Yönetim' }).click()
  await page.getByRole('link', { name: 'Uzak Depo' }).click()

  await expect(page.getByRole('heading', { name: 'Uzak Depo' })).toBeVisible()
  // With no object store configured the panel explains exactly what to set.
  await expect(page.getByText('Kapalı')).toBeVisible()
  await expect(page.getByText('PLATFORM_REMOTE_STORE_ENABLED=true')).toBeVisible()
})
