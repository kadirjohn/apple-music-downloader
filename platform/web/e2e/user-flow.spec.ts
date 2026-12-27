import { readFile } from 'node:fs/promises'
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
  // One press: the worker prepares the file and it comes down by itself.
  const [download] = await Promise.all([
    page.waitForEvent('download', { timeout: 45_000 }),
    page.getByRole('main').getByRole('button', { name: 'İndir', exact: true }).click(),
  ])
  const bytes = await readFile((await download.path())!)
  expect(bytes.length).toBeGreaterThan(1000)

  // The request is settled, so finished downloads do not use up the member's open requests.
  await page.getByRole('link', { name: 'Taleplerim' }).click()
  await page.getByRole('radio', { name: 'Tamamlanan' }).or(page.getByRole('tab', { name: 'Tamamlanan' })).first().click()
  await expect(page.locator('.list-item').first()).toBeVisible()
  await page.goBack()

  // The same file again comes from this browser: the server is not asked to prepare it twice.
  await page.reload()
  let asked = 0
  page.on('request', (r) => {
    if (r.method() === 'POST') asked++
  })
  const again = page.getByRole('main').getByRole('button', { name: 'Cihazdan indir', exact: true })
  const [copy] = await Promise.all([page.waitForEvent('download'), again.click()])
  expect((await readFile((await copy.path())!)).equals(bytes)).toBe(true)
  expect(asked).toBe(0)

  // A member keeps a copy in this browser too, and it plays without asking the server.
  await page.getByRole('link', { name: 'Bu cihazda' }).click()
  const kept = page.locator('.main .pub-item').first()
  await expect(kept).toBeVisible()
  await page.route('**/api/**', (route) => route.abort())
  await kept.getByRole('button', { name: /: çal$/ }).click()
  await expect(page.locator('.player')).toBeVisible()
  await expect(page.getByText(/çalınamadı/)).toHaveCount(0)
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
