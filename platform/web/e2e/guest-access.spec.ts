import playwright, { expect, test, type APIRequestContext, type Page } from '@playwright/test'

/**
 * Public access: the administrator's switch, the visitor's experience, and the
 * boundary between them.
 *
 * Every test here drives the real Go server through a real browser. Where a test needs
 * a prepared file it asks the server for one; nothing is stubbed.
 */

const ADMIN = { username: 'owner', password: process.env.E2E_PASS ?? 'owner-password-123' }

/**
 * Sign in on a request context, idempotently.
 *
 * A second login in a context that already holds a session is a mutation like any
 * other, so the server demands the CSRF token from that session. Learning it from
 * /auth/me keeps this helper usable however many times a test needs to re-target
 * access (a stale-version test saves twice by design).
 */
async function adminSession(request: APIRequestContext) {
  const me = await request.get('/api/platform/v1/auth/me')
  const existing = me.ok() ? ((await me.json()).csrf_token as string | undefined) : undefined
  const login = await request.post('/api/platform/v1/auth/login', {
    data: ADMIN,
    headers: existing ? { 'X-CSRF-Token': existing } : {},
  })
  expect(login.ok(), `admin login: ${await login.text()}`).toBeTruthy()
  const body = await login.json()
  return { csrf: body.csrf_token as string, cookie: (await request.storageState()).cookies }
}

async function setAccess(request: APIRequestContext, loginRequired: boolean) {
  const session = await adminSession(request)
  const current = await request.get('/api/platform/v1/admin/settings/access')
  expect(current.ok()).toBeTruthy()
  const cur = await current.json()
  const res = await request.put('/api/platform/v1/admin/settings/access', {
    headers: { 'X-CSRF-Token': session.csrf },
    data: {
      login_required: loginRequired,
      guest_max_active: cur.guest_max_active,
      guest_daily_limit: cur.guest_daily_limit,
      guest_ready_ttl_seconds: cur.guest_ready_ttl_seconds,
      version: cur.version,
    },
  })
  expect(res.ok(), `set access: ${await res.text()}`).toBeTruthy()
}

const flip = (page: Page, name: string) => page.getByRole('switch', { name }).click()

test.describe('public access', () => {
  // Every test states the policy it needs before it acts, so ordering never
  // matters and a previous failure cannot leave the suite in a misleading state.
  // There is deliberately no teardown that closes access: a run that dies midway
  // would otherwise silently disable the feature the suite exists to test.

  test('login-required sends /public to a sign-in prompt, and the admin screen explains itself', async ({
    page,
    request,
  }) => {
    await setAccess(request, true)
    await page.goto('/public')
    // The gate is enforced by the API: the page offers one way forward.
    await expect(page.getByText('Misafir erişimi kapatıldı')).toBeVisible()
    await expect(page.getByRole('link', { name: 'Giriş yap' }).first()).toBeVisible()
  })

  test('the admin can open access, copy the link, and see how many tracks qualify', async ({ page, request }) => {
    await setAccess(request, true)

    await page.goto('/login')
    await page.getByLabel('Kullanıcı adı').fill(ADMIN.username)
    await page.getByLabel('Parola').fill(ADMIN.password)
    await page.getByRole('button', { name: 'Giriş yap' }).click()
    await expect(page).not.toHaveURL(/\/login/)

    await page.goto('/admin/access')
    // The three questions the page must answer at a glance.
    await expect(page.getByRole('heading', { name: 'Erişim' })).toBeVisible()
    await expect(page.getByRole('heading', { name: 'Paylaşılacak bağlantı' })).toBeVisible()
    await expect(page.getByRole('heading', { name: 'Misafir dosyaları' })).toBeVisible()

    const toggle = page.getByRole('switch', { name: 'Girişsiz indirme' })
    await expect(toggle).not.toBeChecked()

    const save = page.getByRole('button', { name: 'Kaydet' })
    // Nothing changed yet, so saving is not offered.
    await expect(save).toBeDisabled()

    await flip(page, 'Girişsiz indirme')
    await expect(toggle).toBeChecked()
    // Opening is temporary unless the operator says otherwise.
    const duration = page.getByLabel('Açık kalma süresi')
    await expect(duration).toHaveValue('86400')
    await duration.selectOption({ label: '1 saat' })
    await expect(save).toBeEnabled()
    await expect(page.getByText(/parça misafirlere açık|hiçbir parça/)).toBeVisible()

    await save.click()
    await expect(page.getByText('Erişim ayarı kaydedildi')).toBeVisible()
    await expect(duration.locator('option:checked')).toHaveText(/kapanır$/)

    // The effect is real: an anonymous visitor now gets a session.
    //
    // A genuinely anonymous visitor has no cookies, so this runs in a fresh context
    // rather than the one holding the admin session. Reusing the admin context would
    // test a signed-in request and trip CSRF, which is the opposite of the claim.
    const visitor = await playwright.request.newContext({ baseURL: test.info().project.use.baseURL })
    try {
      const anon = await visitor.post('/api/platform/v1/guest/session', {
        headers: { 'Content-Type': 'application/json', 'X-AMDL-Client': 'web' },
        data: {},
      })
      expect(anon.ok(), `guest session after opening access: ${await anon.text()}`).toBeTruthy()
    } finally {
      await visitor.dispose()
    }

    // And the share link is the configured one, not a request-derived host.
    const link = page.getByLabel('Paylaşılacak bağlantı')
    await expect(link).toHaveValue(/\/public$/)
  })

  test('a stale version is reported without losing the edit', async ({ page, request }) => {
    await setAccess(request, true)
    await page.goto('/login')
    await page.getByLabel('Kullanıcı adı').fill(ADMIN.username)
    await page.getByLabel('Parola').fill(ADMIN.password)
    await page.getByRole('button', { name: 'Giriş yap' }).click()
    await expect(page).not.toHaveURL(/\/login/)

    await page.goto('/admin/access')
    await flip(page, 'Girişsiz indirme')

    // Someone else saves first, so this page's version is now behind.
    await setAccess(request, false)

    await page.getByRole('button', { name: 'Kaydet' }).click()
    await expect(page.getByText(/başka bir yerde değiştirildi/i)).toBeVisible()
    // The draft is preserved, not silently discarded.
    await expect(page.getByRole('switch', { name: 'Girişsiz indirme' })).toBeChecked()
  })

  test('the public page is usable without an account and never shows member chrome', async ({ page, request }) => {
    await setAccess(request, false)
    await page.goto('/public')

    await expect(page.getByRole('heading', { name: 'Keep it offline' })).toBeVisible()
    await expect(page.getByRole('link', { name: 'Giriş yap' })).toBeVisible()
    // No member navigation leaks onto the public surface.
    await expect(page.getByRole('link', { name: 'Taleplerim' })).toHaveCount(0)
    await expect(page.getByRole('link', { name: 'Hesap' })).toHaveCount(0)

    await page.getByRole('searchbox', { name: 'Parça ara' }).fill('Gece')
    await page.keyboard.press('Enter')
    await expect(page.locator('.pub-result').first()).toBeVisible()
  })

  test('an album link is explained instead of silently returning nothing', async ({ page, request }) => {
    await setAccess(request, false)
    await page.goto('/public')
    await page.getByRole('searchbox', { name: 'Parça ara' }).fill('https://music.apple.com/us/album/x/123456')
    await page.keyboard.press('Enter')
    await expect(page.getByText('Tek bir Apple Music parça bağlantısı yapıştırın.')).toBeVisible()
  })

  test('a shared track link opens that one song without an account', async ({ page, request, browser }) => {
    await setAccess(request, false)
    await page.goto('/public')
    await page.getByRole('searchbox', { name: 'Parça ara' }).fill('Gece')
    await page.keyboard.press('Enter')
    const row = page.locator('.pub-result').first()
    const title = await row.locator('.title').innerText()
    await row.click()
    await page.context().grantPermissions(['clipboard-read', 'clipboard-write'])
    await page.getByRole('button', { name: 'Paylaş' }).click()
    await expect(page.getByText('Bağlantı kopyalandı')).toBeVisible()
    const url = await page.evaluate(() => navigator.clipboard.readText())
    expect(new URL(url).pathname).toMatch(/^\/public\/t\/trk_/)

    // Someone else, with no session at all.
    const friend = await browser.newContext()
    try {
      const their = await friend.newPage()
      await their.goto(url)
      await expect(their.getByRole('heading', { level: 1, name: title })).toBeVisible()
      await expect(their.getByRole('button', { name: 'İndir' })).toBeEnabled()

      // With guest access closed again, the same link asks for an account and remembers the song.
      await setAccess(request, true)
      await their.reload()
      await expect(their.getByText('Misafir erişimi kapatıldı')).toBeVisible()
      await expect(their.getByRole('main').getByRole('link', { name: 'Giriş yap' })).toHaveAttribute('href', /next=%2Ftracks%2Ftrk_/)
    } finally {
      await friend.close()
      await setAccess(request, false)
    }
  })

  test('a link to an unknown track says so instead of failing silently', async ({ page, request }) => {
    await setAccess(request, false)
    await page.goto('/public/t/trk_does_not_exist')
    await expect(page.getByText('Bu parça paylaşıma açık değil')).toBeVisible()
    await expect(page.getByRole('link', { name: 'Başka parça ara' })).toBeVisible()
  })
})
