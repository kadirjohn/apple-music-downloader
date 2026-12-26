import { createHash } from 'node:crypto'
import { expect, test, type APIRequestContext } from '@playwright/test'

/**
 * The download path, end to end, with real bytes.
 *
 * The test watches Playwright's own `download` event, hashes what the browser saved, and
 * compares it with what the server reported. A green "İndir" button on its own proves
 * nothing: the assertion is on the file.
 */

const ADMIN = { username: 'owner', password: process.env.E2E_PASS ?? 'owner-password-123' }

/**
 * Set the access policy, signing in only if this context has no session yet.
 *
 * A second login on an authenticated context is itself a mutation and needs the
 * existing session's CSRF token, so re-logging in for every save would fail.
 */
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

test.describe('guest download', () => {
  // Each test opens access itself; no teardown closes it, so a run that dies
  // midway cannot leave the feature silently disabled for the next one.

  test('a visitor downloads a real file, it is stored on the device, and the second copy needs no server', async ({
    page,
    request,
  }) => {
    await setAccess(request, false)

    await page.goto('/public')
    await page.getByRole('searchbox', { name: 'Parça ara' }).fill('Gece')
    await page.keyboard.press('Enter')
    await page.locator('.pub-result').first().click()

    // Saving in the browser is off by default; opt in before downloading.
    const keep = page.getByRole('switch', { name: /Bu tarayıcıda da sakla/ })
    await expect(keep).not.toBeChecked()
    await keep.click()
    await expect(keep).toBeChecked()

    // One press: the page asks, waits, and hands the file over by itself when it is ready.
    const [download] = await Promise.all([
      page.waitForEvent('download', { timeout: 45_000 }),
      page.locator('.pub-detail button.primary').click(),
    ])
    const path = await download.path()
    expect(path).toBeTruthy()
    const fs = await import('node:fs/promises')
    const bytes = await fs.readFile(path!)
    expect(bytes.length).toBeGreaterThan(1000)
    const firstHash = sha256(bytes)
    expect(download.suggestedFilename()).toMatch(/\.wav$/)

    // It was stored in IndexedDB, with the same size the server reported.
    const stored = await page.evaluate(async () => {
      const db: IDBDatabase = await new Promise((res, rej) => {
        const q = indexedDB.open('amdl-guest-v1')
        q.onsuccess = () => res(q.result)
        q.onerror = () => rej(q.error)
      })
      const rows: Array<{ bytes: number; title: string }> = await new Promise((res, rej) => {
        const g = db.transaction('files', 'readonly').objectStore('files').getAll()
        g.onsuccess = () => res(g.result)
        g.onerror = () => rej(g.error)
      })
      return rows
    })
    expect(stored.length).toBe(1)
    expect(stored[0].bytes).toBe(bytes.length)

    // Open the device archive and let the app settle, so the shell's own bootstrap
    // (/auth/me and friends) is not mistaken for part of the download.
    await page.goto('/public/device')
    await expect(page.locator('.pub-item').first()).toBeVisible()
    await page.waitForLoadState('networkidle')

    // Now the real test: block every server call and download it again from the device.
    const serverCalls: string[] = []
    await page.route('**/api/**', (route) => {
      serverCalls.push(`${route.request().method()} ${new URL(route.request().url()).pathname}`)
      return route.abort()
    })

    const [second] = await Promise.all([
      page.waitForEvent('download', { timeout: 30_000 }),
      page.getByRole('button', { name: 'Cihazdan indir' }).first().click(),
    ])
    const secondBytes = await fs.readFile((await second.path())!)
    expect(secondBytes.length).toBe(bytes.length)
    expect(sha256(secondBytes)).toBe(firstHash)
    // Nothing about the second copy touched the network.
    expect(serverCalls, `unexpected server calls: ${JSON.stringify(serverCalls)}`).toHaveLength(0)
  })

  test('with the browser copy switched off the file still downloads and is not listed', async ({ page, request }) => {
    await setAccess(request, false)

    await page.goto('/public')
    await page.getByRole('searchbox', { name: 'Parça ara' }).fill('Quiet')
    await page.keyboard.press('Enter')
    await page.locator('.pub-result').first().click()

    const keep = page.getByRole('switch', { name: /Bu tarayıcıda da sakla/ })
    await expect(keep).not.toBeChecked()

    const [download] = await Promise.all([
      page.waitForEvent('download', { timeout: 45_000 }),
      page.locator('.pub-detail button.primary').click(),
    ])
    expect(await download.path()).toBeTruthy()

    // The device archive must not claim a copy it never wrote.
    await page.goto('/public/device')
    const rowsForThisTrack = page.locator('.pub-item', { hasText: 'Quiet Harbour' })
    await expect(rowsForThisTrack).toHaveCount(0)
  })

  test('a second tab does not start a download it never asked for', async ({ page, request }) => {
    await setAccess(request, false)
    await page.goto('/public')
    // Asked for by another tab of the same visitor: the request is in this session's list.
    const other = await page.context().newPage()
    await other.goto('/public')
    let started = false
    other.on('download', () => {
      started = true
    })

    await page.getByRole('searchbox', { name: 'Parça ara' }).fill('Quiet')
    await page.keyboard.press('Enter')
    await page.locator('.pub-result').first().click()
    await Promise.all([page.waitForEvent('download', { timeout: 45_000 }), page.locator('.pub-detail button.primary').click()])
    // The other tab looks again when it is reloaded, and must still leave the file alone.
    await other.reload()
    await expect(other.getByRole('heading', { name: 'Keep it offline' })).toBeVisible()
    await other.waitForLoadState('networkidle')
    expect(started).toBe(false)
  })

  test('storage being refused still yields a downloadable file', async ({ page, request }) => {
    await setAccess(request, false)
    // Make IndexedDB refuse every open, as a browser with storage disabled would.
    await page.addInitScript(() => {
      const original = indexedDB.open.bind(indexedDB)
      // @ts-expect-error deliberately replacing the browser API for the test
      indexedDB.open = () => {
        const req = {
          onsuccess: null as null | (() => void),
          onerror: null as null | (() => void),
          onupgradeneeded: null,
          onblocked: null,
          error: new DOMException('denied', 'SecurityError'),
        }
        setTimeout(() => req.onerror?.(), 0)
        return req
      }
      void original
    })

    await page.goto('/public')
    await page.getByRole('searchbox', { name: 'Parça ara' }).fill('Paper')
    await page.keyboard.press('Enter')
    await page.locator('.pub-result').first().click()
    const [download] = await Promise.all([
      page.waitForEvent('download', { timeout: 45_000 }),
      page.locator('.pub-detail button.primary').click(),
    ])
    const fs = await import('node:fs/promises')
    const bytes = await fs.readFile((await download.path())!)
    expect(bytes.length).toBeGreaterThan(1000)
  })
})
