import { createHash } from 'node:crypto'
import { expect, test, type APIRequestContext, type Page } from '@playwright/test'

/**
 * The download a phone user actually performs.
 *
 * The earlier suites drove desktop: open the track, press the sheet's button, then reach
 * past the sheet to the queue row and press a *second* button. On a phone the sheet is
 * modal over a scrim, so that second button was unusable, and the sheet's own button
 * re-requested the file instead of collecting it — the visitor saw "İndir" forever and
 * the browser received nothing.
 *
 * These tests therefore never close the sheet and never force a click: they press the
 * one primary action, wait for a real `download` event, and compare bytes and hashes.
 */

const ADMIN = { username: 'owner', password: process.env.E2E_PASS ?? 'owner-password-123' }

async function setAccess(request: APIRequestContext, loginRequired: boolean) {
  const me = await request.get('/api/platform/v1/auth/me')
  let csrf = me.ok() ? ((await me.json()).csrf_token as string | undefined) : undefined
  if (!csrf) {
    const login = await request.post('/api/platform/v1/auth/login', { data: ADMIN })
    expect(login.ok(), `admin login: ${await login.text()}`).toBeTruthy()
    csrf = (await login.json()).csrf_token as string
  }
  const cur = await (await request.get('/api/platform/v1/admin/settings/access')).json()
  const res = await request.put('/api/platform/v1/admin/settings/access', {
    headers: { 'X-CSRF-Token': csrf },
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

function sha256(buf: Buffer): string {
  return createHash('sha256').update(buf).digest('hex')
}

/** Search, open the first result, and return the sheet's single primary action. */
async function openFirstResult(page: Page, term: string) {
  await page.goto('/public')
  await page.getByRole('searchbox', { name: 'Parça ara' }).fill(term)
  await page.keyboard.press('Enter')
  await expect(page.locator('.pub-result').first()).toBeVisible()
  await page.locator('.pub-result').first().click()
  const sheet = page.locator('.pub-detail')
  await expect(sheet).toBeVisible()
  return sheet.locator('.sheet-action')
}

test.describe('mobile download', () => {
  // A real phone viewport, not just a narrow window.
  test.use({ viewport: { width: 390, height: 844 } })

  test('the sheet gets from request to file without closing it or forcing a click', async ({ page, request }) => {
    await setAccess(request, false)

    // Count the calls this flow makes, so "one admission" is measured rather than assumed.
    const posts: string[] = []
    const mediaGets: string[] = []
    page.on('request', (r) => {
      const url = new URL(r.url())
      if (r.method() === 'POST' && url.pathname.endsWith('/guest/requests')) posts.push(url.pathname)
      if (r.method() === 'GET' && url.pathname.includes('/guest/downloads/')) mediaGets.push(url.pathname)
    })

    const action = await openFirstResult(page, 'Night')

    // First press: create the request. The button must not claim the file has arrived.
    await action.click()

    // The same button now reflects real state until the file is ready or downloadable.
    await expect(action).toHaveText(/Dosyayı al|İndir|Hazırlanıyor|Sırada|İptal/, { timeout: 45_000 })

    // Wait until the sheet offers the file, then take it — still without touching the
    // backdrop or the list underneath.
    await expect(action).toHaveText('Dosyayı al', { timeout: 45_000 })
    const [download] = await Promise.all([
      page.waitForEvent('download', { timeout: 30_000 }),
      action.click(),
    ])

    const fs = await import('node:fs/promises')
    const bytes = await fs.readFile((await download.path())!)
    expect(bytes.length).toBeGreaterThan(1000)
    expect(download.suggestedFilename()).toMatch(/\.wav$/)

    // Exactly one admission and one media transfer for this action: the bug showed up as
    // a second POST that returned 201 and produced no file.
    expect(posts, `admission posts: ${JSON.stringify(posts)}`).toHaveLength(1)
    expect(mediaGets, `media gets: ${JSON.stringify(mediaGets)}`).toHaveLength(1)

    // The archive recorded the file with the same identity the server reported.
    const stored = await page.evaluate(async () => {
      const db: IDBDatabase = await new Promise((res, rej) => {
        const q = indexedDB.open('amdl-guest-v1')
        q.onsuccess = () => res(q.result)
        q.onerror = () => rej(q.error)
      })
      const rows: Array<{ bytes: number; key: string }> = await new Promise((res, rej) => {
        const g = db.transaction('files', 'readonly').objectStore('files').getAll()
        g.onsuccess = () => res(g.result)
        g.onerror = () => rej(g.error)
      })
      return rows
    })
    expect(stored.length).toBe(1)
    expect(stored[0].bytes).toBe(bytes.length)
  })

  test('a second deliberate download after the file is gone produces a new request', async ({ page, request }) => {
    await setAccess(request, false)

    const requestIDs: string[] = []
    page.on('response', async (r) => {
      const url = new URL(r.url())
      if (r.request().method() === 'POST' && url.pathname.endsWith('/guest/requests') && r.ok()) {
        const body = await r.json().catch(() => null)
        if (body?.request_id) requestIDs.push(body.request_id)
      }
    })

    const action = await openFirstResult(page, 'Night')

    // Switch the browser copy off *first*, so nothing is kept locally and the second
    // download genuinely has to go back to the server. Turning it off afterwards would
    // leave a local copy whose presence changes the button to "Cihazdan indir" — the
    // right behaviour, but it would never exercise the expiry path under test.
    const keep = page.getByRole('checkbox', { name: /Bu tarayıcıda da sakla/ })
    await expect(keep).toBeChecked()
    await page.locator('label.pub-keep').click()
    await expect(keep).not.toBeChecked()

    await action.click()
    await expect(action).toHaveText('Dosyayı al', { timeout: 45_000 })
    const [first] = await Promise.all([page.waitForEvent('download', { timeout: 30_000 }), action.click()])
    const fs = await import('node:fs/promises')
    const firstBytes = await fs.readFile((await first.path())!)
    expect(firstBytes.length).toBeGreaterThan(1000)

    // Nothing was archived, and the request has now been delivered. Drive it to a terminal
    // state the way the product does — cancel — so the next click is a genuinely new
    // attempt rather than a replay of this one. Waiting out the 10-minute ready window
    // would test the clock, not the bug: the defect was that *any* terminal state left the
    // intent bound to the finished record.
    expect(requestIDs[0]).toBeTruthy()
    // Cancel through the page so the request carries the guest session and its CSRF
    // token; a bare request context has neither.
    const rowCancel = page.locator('.pub-list button', { hasText: 'İptal' }).first()
    if (await rowCancel.count()) {
      await rowCancel.click()
      await expect(rowCancel).toHaveCount(0, { timeout: 10_000 })
    }
    await page.reload()
    const action2 = await openFirstResult(page, 'Night')
    await action2.click()

    // The old code replayed the first, now-expired record and returned 201 with nothing
    // to download. A fresh request must reach ready and hand back real bytes again.
    await expect(action2).toHaveText('Dosyayı al', { timeout: 45_000 })
    const [second] = await Promise.all([page.waitForEvent('download', { timeout: 30_000 }), action2.click()])
    const secondBytes = await fs.readFile((await second.path())!)
    expect(secondBytes.length).toBe(firstBytes.length)
    expect(sha256(secondBytes)).toBe(sha256(firstBytes))

    // Two distinct admissions: a reused intent would have produced identical ids.
    expect(new Set(requestIDs).size, `request ids: ${JSON.stringify(requestIDs)}`).toBeGreaterThan(1)
  })

  test('the search field keeps room for a pasted link on a narrow screen', async ({ page, request }) => {
    await setAccess(request, false)
    await page.goto('/public')
    const input = page.getByRole('searchbox', { name: 'Parça ara' })
    await input.fill('https://music.apple.com/us/song/gece-yolu/1002')

    const box = await input.boundingBox()
    // 85px was the measured width before the fix: room for "https://" and nothing else.
    expect(box!.width).toBeGreaterThan(200)

    // No sideways scroll, and the header stayed on one line.
    const m = await page.evaluate(() => ({
      overflowX: document.documentElement.scrollWidth - document.documentElement.clientWidth,
      headerH: Math.round(document.querySelector('.pub-header')!.getBoundingClientRect().height),
      navH: Math.max(
        ...Array.from(document.querySelectorAll('.pub-nav a, .pub-nav button')).map((e) =>
          Math.round(e.getBoundingClientRect().height),
        ),
      ),
    }))
    expect(m.overflowX).toBe(0)
    expect(m.navH).toBeLessThanOrEqual(48)
  })
})
