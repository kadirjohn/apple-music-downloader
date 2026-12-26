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
// The preset name is rendered through its human label (never the raw enum), and the
// selected card must match the one the header announces.
test('storage page reflects the active preset from the server', async ({ page }) => {
  await login(page)
  await page.getByRole('link', { name: 'Depolama' }).click()

  const line = page.getByText(/Aktif: .+ · sürüm \d+/)
  await expect(line).toBeVisible()
  const label = (await line.innerText()).match(/Aktif: (.+) · sürüm/)![1]
  // No raw backend enum may reach the screen.
  expect(label).not.toMatch(/[a-z]_[a-z]/)
  await expect(page.locator('.radio-card.selected')).toHaveCount(1)
  await expect(page.locator('.radio-card.selected')).toContainText(label)
})

test('dashboard shows the maintenance mode', async ({ page }) => {
  await login(page)
  await expect(page.getByText('Bakım ve sağlık')).toBeVisible()
  await expect(page.getByText('Normal', { exact: true })).toBeVisible()
})

// Choosing a preset must work without a mouse: the cards were click-only divs with no
// role, so keyboard and assistive-technology users could not change the preset at all.
test('a preset can be chosen with the keyboard alone', async ({ page }) => {
  await login(page)
  await page.getByRole('link', { name: 'Depolama' }).click()

  const cards = page.getByRole('radiogroup', { name: 'Depolama yöntemi' }).getByRole('radio')
  await expect(cards).toHaveCount(4)
  // Every card exposes a localized title, never the raw enum key.
  for (const text of await cards.allInnerTexts()) {
    expect(text).not.toMatch(/[a-z]+_[a-z]+/)
  }

  const target = page.getByRole('radio', { name: /Yerel kütüphane/ })
  await target.focus()
  await page.keyboard.press('Space')
  await expect(target).toHaveAttribute('aria-checked', 'true')
})
