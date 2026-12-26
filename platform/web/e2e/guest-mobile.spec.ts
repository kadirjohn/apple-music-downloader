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

    // The sheet stands at the thumb, on the bottom edge of the screen.
    const height = page.viewportSize()!.height
    await expect
      .poll(async () => {
        const box = (await page.locator('.pub-detail').boundingBox())!
        return Math.round(height - (box.y + box.height))
      })
      .toBeLessThanOrEqual(12)
    const sheet = (await page.locator('.pub-detail').boundingBox())!
    expect(sheet.y).toBeGreaterThan(height / 3)
    const close = (await page.getByRole('button', { name: 'Kapat', exact: true }).boundingBox())!
    expect(close.y - sheet.y).toBeLessThan(40)

    // Saving in the browser starts off by default; opt in so this test verifies IndexedDB archiving.
    const keep = page.getByRole('switch', { name: /Bu tarayıcıda da sakla/ })
    await expect(keep).not.toBeChecked()
    await keep.click()
    await expect(keep).toBeChecked()

    // One press. The sheet stays open, the button follows the file, and the file arrives by
    // itself: no second button, nothing behind the scrim to reach for.
    const [download] = await Promise.all([page.waitForEvent('download', { timeout: 45_000 }), action.click()])
    await expect(page.locator('.pub-detail')).toBeVisible()
    await expect(action).toHaveAccessibleName('İndirildi')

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

    // The browser copy is off by default, so nothing is kept locally and the second
    // download genuinely has to go back to the server.
    const keep = page.getByRole('switch', { name: /Bu tarayıcıda da sakla/ })
    await expect(keep).not.toBeChecked()

    const [first] = await Promise.all([page.waitForEvent('download', { timeout: 45_000 }), action.click()])
    const fs = await import('node:fs/promises')
    const firstBytes = await fs.readFile((await first.path())!)
    expect(firstBytes.length).toBeGreaterThan(1000)

    // Nothing was archived and the first request has been delivered. The defect this pins:
    // a finished request once stayed bound to the track, so asking again replayed it and
    // returned 201 with nothing to download.
    expect(requestIDs[0]).toBeTruthy()
    await page.reload()
    const action2 = await openFirstResult(page, 'Night')
    const [second] = await Promise.all([page.waitForEvent('download', { timeout: 45_000 }), action2.click()])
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
