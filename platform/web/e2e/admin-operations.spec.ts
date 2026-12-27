import { expect, test } from '@playwright/test'

const USER = process.env.E2E_USER ?? 'owner'
const PASS = process.env.E2E_PASS ?? 'owner-password-123'

async function login(page: import('@playwright/test').Page) {
  await page.goto('/login')
  await page.getByLabel('Kullanıcı adı').fill(USER)
  await page.getByLabel('Parola').fill(PASS)
  await page.getByRole('button', { name: 'Giriş yap' }).click()
}

/** Navigate within the admin shell; a second login would land on the login form. */
async function openSection(page: import('@playwright/test').Page, section: string) {
  await page.getByRole('link', { name: 'Yönetim' }).click()
  await page.getByLabel('Yönetim bölümleri').getByRole('link', { name: section }).click()
}

async function openAdmin(page: import('@playwright/test').Page, section: string) {
  await login(page)
  await openSection(page, section)
}

// These three operations existed in the API but had no screen: an operator could read
// cooldowns, quotas and rights but could not change any of them. Each test drives the
// real form and then reloads, so a value that only lives in React state fails.

test('an operator can change the cooldown mode and daily quota', async ({ page }) => {
  await openAdmin(page, 'Sağlayıcılar')
  await expect(page.getByRole('heading', { name: 'Sağlayıcılar' })).toBeVisible()

  await page.getByRole('button', { name: 'Limitleri düzenle' }).click()
  await page.getByLabel('Soğuma modu').selectOption('adaptive')
  await page.getByLabel('Günlük kota').fill('321')
  await page.getByLabel('Sabit soğuma (sn)').fill('37')

  const save = page.getByRole('button', { name: 'Kaydet' })
  await expect(save).toBeEnabled()
  await save.click()

  await page.reload()
  // The stored policy, not the form state, must show the new values.
  await expect(page.getByText('Uyarlanabilir').first()).toBeVisible()
  await expect(page.getByText('321', { exact: false }).first()).toBeVisible()

  // Restore so the rest of the suite sees the seeded policy.
  await page.getByRole('button', { name: 'Limitleri düzenle' }).click()
  await page.getByLabel('Soğuma modu').selectOption('fixed')
  await page.getByLabel('Günlük kota').fill('200')
  await page.getByLabel('Sabit soğuma (sn)').fill('30')
  await page.getByRole('button', { name: 'Kaydet' }).click()
  await expect(page.getByText('Sabit').first()).toBeVisible()
})

test('an operator can edit a user quota and it survives a reload', async ({ page }) => {
  await openAdmin(page, 'Kullanıcılar')
  await expect(page.getByRole('heading', { name: 'Kullanıcılar' })).toBeVisible()

  await page.getByRole('button', { name: `${USER} limitlerini düzenle` }).click()
  const fields = page.locator('.field-grid input')
  await fields.nth(0).fill('123')
  await fields.nth(1).fill('9')
  await fields.nth(2).fill('13')
  await page.getByRole('button', { name: 'Kaydet' }).click()

  await page.reload()
  const row = page.locator('tr', { hasText: USER })
  await expect(row.getByText('günlük 123 · aktif 9 · toplu 13')).toBeVisible()
})

test('an operator can add a track and grant it rights', async ({ page }) => {
  const title = `E2E Parça ${Date.now().toString().slice(-6)}`

  await openAdmin(page, 'Kütüphane')
  await page.getByRole('button', { name: 'Yeni parça' }).click()
  await page.getByLabel('Başlık').fill(title)
  await page.getByLabel('Sanatçı').fill('E2E Sanatçı')
  await page.getByLabel('Kaynak kimliği').fill(`e2e:${title}`)
  await page.getByRole('button', { name: 'Parçayı ekle' }).click()
  await expect(page.getByText(title).first()).toBeVisible()

  // A track alone is not requestable; the rights record is what admits it.
  await openSection(page, 'Haklar')
  await page.getByRole('button', { name: 'Yeni izin kaydı' }).click()
  await page.getByLabel('Kapsam anahtarı').fill(`e2e:${title}`)
  await page.getByLabel('Dağıtım yetki referansı').fill('E2E-LICENCE-1')
  const option = page.locator('#rp-track option', { hasText: title })
  const value = await option.first().getAttribute('value')
  expect(value).toBeTruthy()
  await page.locator('#rp-track').selectOption(value!)
  await page.getByLabel(/Uzak depo/).check()
  await page.getByRole('button', { name: 'İzin kaydını oluştur' }).click()

  const row = page.locator('tr', { hasText: `e2e:${title}` })
  await expect(row).toBeVisible()
  // The status must be localized, and the new retention permission must be listed.
  await expect(row.getByText('Onaylı')).toBeVisible()
  await expect(row.getByText(/uzak depo/)).toBeVisible()
})

test('the admin request list shows every request', async ({ page }) => {
  // The list was permanently empty: an unfiltered call compiled to `user_id = ''`.
  // The test creates its own request first so it does not depend on another spec having
  // run, which made it pass or fail according to file order.
  await login(page)
  await page.getByLabel('Arama').fill('Night')
  await page.getByRole('button', { name: 'Ara' }).click()
  const result = page.locator('a.track-row').first()
  await expect(result).toBeVisible()
  await result.click()
  await Promise.all([
    page.waitForResponse((r) => r.request().method() === 'POST' && r.url().endsWith('/requests') && r.ok()),
    page.getByRole('main').getByRole('button', { name: 'İndir', exact: true }).click(),
  ])

  await page.goto('/admin/requests')
  await expect(page.getByRole('heading', { name: 'Talepler' })).toBeVisible()
  const payload = await page.evaluate(async () => {
    const res = await fetch('/api/platform/v1/admin/requests', { credentials: 'same-origin' })
    return res.ok ? res.json() : null
  })
  expect((payload as { total: number }).total).toBeGreaterThan(0)
  // The table itself must render at least one row, not just the API.
  await expect(page.locator('tbody tr')).not.toHaveCount(0)
  await expect(page.getByText('Talep yok')).toHaveCount(0)
})
