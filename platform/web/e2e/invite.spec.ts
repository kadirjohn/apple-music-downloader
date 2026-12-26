import { expect, test } from '@playwright/test'

const USER = process.env.E2E_USER ?? 'owner'
const PASS = process.env.E2E_PASS ?? 'owner-password-123'

// Invites are the only path by which a non-owner account exists, and the link is
// copied out of the admin screen and opened by someone with no session at all. It must
// therefore render outside the authenticated shell and actually create the account.
test('an invite link creates a working account without a session', async ({ page, browser }) => {
  await page.goto('/login')
  await page.getByLabel('Kullanıcı adı').fill(USER)
  await page.getByLabel('Parola').fill(PASS)
  await page.getByRole('button', { name: 'Giriş yap' }).click()

  await page.getByRole('link', { name: 'Yönetim' }).click()
  await page.getByLabel('Yönetim bölümleri').getByRole('link', { name: 'Kullanıcılar' }).click()
  await expect(page.getByRole('heading', { name: 'Kullanıcılar' })).toBeVisible()

  await page.getByRole('button', { name: 'Davet oluştur' }).click()
  const link = await page.locator('input.mono').inputValue()
  expect(link).toContain('/invite?token=')
  expect(link.startsWith('http')).toBe(true)

  // A fresh browser context has no cookies: exactly the invitee's situation.
  const invitee = await browser.newContext()
  const ip = await invitee.newPage()
  await ip.goto(link)
  await expect(ip.getByRole('heading', { name: 'Hesap oluştur' })).toBeVisible()
  await expect(ip.getByText(/Kullanıcı yetkisi/)).toBeVisible()

  const name = `davetli${Date.now().toString().slice(-6)}`
  await ip.getByLabel('Kullanıcı adı').fill(name)
  await ip.getByLabel('Parola', { exact: true }).fill('davetli-parola-123')
  await ip.getByLabel('Parola (tekrar)').fill('davetli-parola-123')
  await ip.getByRole('button', { name: 'Hesabı oluştur' }).click()

  // Signing up starts a session and lands in the catalogue.
  await expect(ip.getByRole('heading', { name: 'Ara' })).toBeVisible()
  await expect(ip.getByRole('link', { name: `Hesap: ${name}` })).toBeVisible()
  await invitee.close()

  // The token is single use: reopening it must not offer another signup.
  const reuse = await browser.newContext()
  const rp = await reuse.newPage()
  await rp.goto(link)
  await expect(rp.getByRole('heading', { name: 'Davet geçersiz' })).toBeVisible()
  await reuse.close()
})

test('the admin user list shows each account its real role', async ({ page }) => {
  await page.goto('/login')
  await page.getByLabel('Kullanıcı adı').fill(USER)
  await page.getByLabel('Parola').fill(PASS)
  await page.getByRole('button', { name: 'Giriş yap' }).click()

  await page.getByRole('link', { name: 'Yönetim' }).click()
  await page.getByLabel('Yönetim bölümleri').getByRole('link', { name: 'Kullanıcılar' }).click()

  const owner = page.locator('tr', { hasText: USER }).getByRole('combobox', { name: `${USER} rolü` })
  await expect(owner).toHaveValue('owner')
  await expect(owner.locator('option:checked')).toHaveText('Sahip')
})

test('password confirmation blocks a mismatched invite signup', async ({ page }) => {
  await page.goto('/login')
  await page.getByLabel('Kullanıcı adı').fill(USER)
  await page.getByLabel('Parola').fill(PASS)
  await page.getByRole('button', { name: 'Giriş yap' }).click()
  await page.getByRole('link', { name: 'Yönetim' }).click()
  await page.getByLabel('Yönetim bölümleri').getByRole('link', { name: 'Kullanıcılar' }).click()
  await page.getByRole('button', { name: 'Davet oluştur' }).click()
  const link = await page.locator('input.mono').inputValue()

  const ip = await page.context().browser()!.newContext()
  const p = await ip.newPage()
  await p.goto(link)
  await p.getByLabel('Kullanıcı adı').fill('uyusmaz')
  await p.getByLabel('Parola', { exact: true }).fill('bir-parola-123')
  await p.getByLabel('Parola (tekrar)').fill('baska-parola-123')
  await expect(p.getByText('Parolalar eşleşmiyor.')).toBeVisible()
  await expect(p.getByRole('button', { name: 'Hesabı oluştur' })).toBeDisabled()
  await ip.close()
})
