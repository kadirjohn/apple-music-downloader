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

  // Created outside this tab, the way another device of the same member would: this tab did
  // not ask for the file, so it shows the row and leaves the download to the person.
  await expect(page.getByRole('heading', { name: 'Ara' })).toBeVisible()
  await page.getByRole('link', { name: 'Taleplerim' }).click()
  await expect(page.getByText('canlı', { exact: true })).toBeVisible({ timeout: 15_000 })
  const title = await page.evaluate(async () => {
    const api = '/api/platform/v1'
    const { csrf_token } = await (await fetch(`${api}/auth/me`)).json()
    const { results } = await (await fetch(`${api}/catalog/search?q=Quiet`)).json()
    const res = await fetch(`${api}/requests`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': csrf_token, 'Idempotency-Key': `e2e-${Date.now()}` },
      body: JSON.stringify({
        track_id: results[0].track_id,
        profile_id: results[0].available_profiles[0].profile_id,
        delivery_preference: 'web_download',
        fallback_allowed: true,
      }),
    })
    if (!res.ok) throw new Error(await res.text())
    return results[0].title as string
  })

  // The row appears and becomes ready without a reload.
  const row = page.locator('.list-item', { hasText: title }).first()
  await expect(row.getByText('Hazır', { exact: true })).toBeVisible({ timeout: 30_000 })
  const [download] = await Promise.all([
    page.waitForEvent('download', { timeout: 30_000 }),
    row.getByRole('button', { name: 'İndir' }).click(),
  ])
  expect(await download.path()).toBeTruthy()
})
