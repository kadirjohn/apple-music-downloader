import { expect, test } from '@playwright/test'

const USER = process.env.E2E_USER ?? 'owner'
const PASS = process.env.E2E_PASS ?? 'owner-password-123'

test('user can log in, search, request and download a prepared file', async ({ page }) => {
  // Go straight to /login rather than relying on what "/" happens to do. That route
  // depends on the access setting — with guest access open, "/" is the public catalog —
  // and a login test should not change meaning according to another feature's state.
  await page.goto('/login')
  await expect(page.getByRole('heading', { name: 'Giriş yap' })).toBeVisible()
  await page.getByLabel('Kullanıcı adı').fill(USER)
  await page.getByLabel('Parola').fill(PASS)
  await page.getByRole('button', { name: 'Giriş yap' }).click()

  await expect(page.getByRole('heading', { name: 'Ara' })).toBeVisible()
  await page.getByLabel('Arama').fill('Night')
  await page.getByRole('button', { name: 'Ara' }).click()

  const firstResult = page.locator('a.track-row').first()
  await expect(firstResult).toBeVisible()
  await firstResult.click()

  await expect(page.getByRole('heading', { name: 'Kalite' })).toBeVisible()
  await page.getByRole('button', { name: 'Talebi oluştur' }).click()
  await expect(page.getByText('Talep oluşturuldu')).toBeVisible()

  await page.getByRole('button', { name: 'Taleplerime git' }).click()
  // The worker prepares the file; the newest row becomes ready and exposes a download
  // button. Scoping to the first row keeps the assertion about *this* request.
  const firstRow = page.locator('.list-item').first()
  await expect(firstRow.getByText('Hazır', { exact: true })).toBeVisible({ timeout: 30_000 })
  await expect(firstRow.getByRole('button', { name: 'İndir' })).toBeVisible()
})

test('admin dashboard shows real metrics', async ({ page }) => {
  await page.goto('/login')
  await page.getByLabel('Kullanıcı adı').fill(USER)
  await page.getByLabel('Parola').fill(PASS)
  await page.getByRole('button', { name: 'Giriş yap' }).click()

  await page.getByRole('link', { name: 'Yönetim' }).click()
  await expect(page.getByRole('heading', { name: 'Genel bakış' })).toBeVisible()
  await expect(page.getByText('Toplam talep')).toBeVisible()
  await expect(page.getByText('Telemetri kapsamı')).toBeVisible()

  await page.getByRole('link', { name: 'Depolama' }).click()
  await expect(page.getByRole('heading', { name: 'Depolama ve Teslimat' })).toBeVisible()

  await page.getByRole('link', { name: 'Kuyruk' }).click()
  await expect(page.getByRole('heading', { name: 'Kuyruk' })).toBeVisible()
})

test('mobile viewport keeps navigation usable', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 })
  await page.goto('/login')
  await page.getByLabel('Kullanıcı adı').fill(USER)
  await page.getByLabel('Parola').fill(PASS)
  await page.getByRole('button', { name: 'Giriş yap' }).click()
  await expect(page.getByRole('link', { name: 'Taleplerim' })).toBeVisible()
  await page.getByRole('link', { name: 'Taleplerim' }).click()
  await expect(page.getByRole('heading', { name: 'Taleplerim' })).toBeVisible()
})
