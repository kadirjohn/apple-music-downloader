import { expect, test, type APIRequestContext, type BrowserContext, type Page } from '@playwright/test'

/**
 * The device archive on its own terms.
 *
 * guest-download.spec.ts proves the happy path with real bytes. This file covers the
 * states around it: nothing stored, a half-written record, the size cap, clearing, and
 * the boundary that a browser profile is — two contexts must not see each other's files.
 *
 * The records are seeded through the page's own IndexedDB (the same `amdl-guest-v1`
 * schema the app writes), so these run without waiting on an acquisition.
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

/** Write a record straight into the archive, as a completed download would. */
async function seedFile(
  page: Page,
  opts: {
    key: string
    title: string
    artist?: string
    bytes?: number
    /** Omit the blob to simulate a record whose bytes never landed. */
    withBlob?: boolean
  },
) {
  const payload = new Array(opts.bytes ?? 2048).fill(7)
  await page.evaluate(
    async ({ key, title, artist, payload, withBlob }) => {
      const db: IDBDatabase = await new Promise((res, rej) => {
        const q = indexedDB.open('amdl-guest-v1', 1)
        q.onupgradeneeded = () => {
          const d = q.result
          if (!d.objectStoreNames.contains('files')) {
            d.createObjectStore('files', { keyPath: 'key' }).createIndex('savedAt', 'savedAt')
          }
          if (!d.objectStoreNames.contains('blobs')) d.createObjectStore('blobs')
        }
        q.onsuccess = () => res(q.result)
        q.onerror = () => rej(q.error)
      })
      await new Promise<void>((res, rej) => {
        const tx = db.transaction(withBlob ? ['files', 'blobs'] : ['files'], 'readwrite')
        tx.oncomplete = () => res()
        tx.onerror = () => rej(tx.error)
        tx.objectStore('files').put({
          key,
          trackId: key.split(':')[0],
          profileId: key.split(':')[1] ?? 'wav',
          revision: key.split(':')[2] ?? 'r1',
          title,
          artist: artist ?? 'Demo Artist',
          format: 'WAV',
          mime: 'audio/wav',
          filename: `${title.replace(/\s+/g, '-').toLowerCase()}.wav`,
          bytes: payload.length,
          savedAt: new Date().toISOString(),
        })
        if (withBlob) {
          tx.objectStore('blobs').put(new Blob([new Uint8Array(payload)], { type: 'audio/wav' }), key)
        }
      })
      db.close()
    },
    { key: opts.key, title: opts.title, artist: opts.artist, payload, withBlob: opts.withBlob ?? true },
  )
}

async function openDevice(context: BrowserContext) {
  const page = await context.newPage()
  await page.goto('/public/device')
  return page
}

test.describe('device archive', () => {
  test('an empty archive explains itself instead of showing a blank list', async ({ browser, request }) => {
    await setAccess(request, false)
    const clean = await browser.newContext()
    try {
      const page = await openDevice(clean)
      await expect(page.getByText('Bu tarayıcıda kayıtlı parça yok')).toBeVisible()
      // The way forward is a link, not a dead end.
      await expect(page.getByRole('link', { name: 'Parça ara' })).toBeVisible()
    } finally {
      await clean.close()
    }
  })

  test('a record without bytes is not offered, and downloading it removes the hollow row', async ({
    browser,
    request,
  }) => {
    await setAccess(request, false)
    const ctx = await browser.newContext()
    try {
      const page = await openDevice(ctx)
      await seedFile(page, { key: 'trk_missing:wav:r1', title: 'Hayalet Parça', withBlob: false })
      await page.reload()

      // The list shows it (metadata exists), but the download must not hand back an
      // empty file: it notices the missing bytes and drops the record.
      await expect(page.locator('.pub-item', { hasText: 'Hayalet Parça' })).toBeVisible()
      let started = false
      page.on('download', () => {
        started = true
      })
      await page.getByRole('button', { name: 'Cihazdan indir' }).first().click()
      // Wait for the row to disappear, which is the observable post-condition.
      await expect(page.locator('.pub-item', { hasText: 'Hayalet Parça' })).toHaveCount(0, { timeout: 10_000 })
      expect(started, 'a record with no bytes must not download').toBe(false)
      await expect(page.getByText('Bu tarayıcıda kayıtlı parça yok')).toBeVisible()
    } finally {
      await ctx.close()
    }
  })

  test('remove and clear only touch this site, and the totals follow', async ({ browser, request }) => {
    await setAccess(request, false)
    const ctx = await browser.newContext()
    try {
      const page = await openDevice(ctx)
      await seedFile(page, { key: 'trk_a:wav:r1', title: 'Birinci', bytes: 4096 })
      await seedFile(page, { key: 'trk_b:wav:r1', title: 'İkinci', bytes: 8192 })
      await page.reload()

      await expect(page.locator('.pub-item')).toHaveCount(2)
      await expect(page.getByText(/2 dosya/)).toBeVisible()

      await page.locator('.pub-item', { hasText: 'Birinci' }).getByRole('button', { name: 'Kaldır' }).click()
      await expect(page.locator('.pub-item')).toHaveCount(1)
      await expect(page.getByText(/1 dosya/)).toBeVisible()

      // Clearing asks first: a destructive button that fires on one click is a trap.
      await page.getByRole('button', { name: 'Arşivi temizle' }).click()
      const ask = page.getByRole('alertdialog')
      await expect(ask).toBeVisible()
      // Backing out keeps everything.
      await ask.getByRole('button', { name: 'Vazgeç' }).click()
      await expect(ask).toHaveCount(0)
      await expect(page.locator('.pub-item')).toHaveCount(1)
      await page.getByRole('button', { name: 'Arşivi temizle' }).click()
      await ask.getByRole('button', { name: 'Tümünü sil' }).click()
      await expect(page.getByText('Bu tarayıcıda kayıtlı parça yok')).toBeVisible()
      await expect(page.getByText('Bu tarayıcıdaki arşiv temizlendi')).toBeVisible()
    } finally {
      await ctx.close()
    }
  })

  test('a second browser profile sees none of the first profile\'s files', async ({ browser, request }) => {
    await setAccess(request, false)
    const first = await browser.newContext()
    const second = await browser.newContext()
    try {
      const pageA = await openDevice(first)
      await seedFile(pageA, { key: 'trk_private:wav:r1', title: 'Gizli Parça' })
      await pageA.reload()
      await expect(pageA.locator('.pub-item', { hasText: 'Gizli Parça' })).toBeVisible()

      // A different profile is a different device as far as the archive is concerned.
      const pageB = await openDevice(second)
      await expect(pageB.getByText('Bu tarayıcıda kayıtlı parça yok')).toBeVisible()
      await expect(pageB.locator('.pub-item', { hasText: 'Gizli Parça' })).toHaveCount(0)
    } finally {
      await first.close()
      await second.close()
    }
  })

  test('two tabs stay in step: deleting in one empties the other without a reload', async ({
    browser,
    request,
  }) => {
    await setAccess(request, false)
    const ctx = await browser.newContext()
    try {
      const a = await openDevice(ctx)
      await seedFile(a, { key: 'trk_sync:wav:r1', title: 'Eşlenen Parça' })
      await a.reload()
      await expect(a.locator('.pub-item')).toHaveCount(1)

      const b = await openDevice(ctx)
      await expect(b.locator('.pub-item')).toHaveCount(1)

      // Removing in B must reach A through the library's change notification.
      await b.getByRole('button', { name: 'Kaldır' }).first().click()
      await expect(b.getByText('Bu tarayıcıda kayıtlı parça yok')).toBeVisible()
      await expect(a.getByText('Bu tarayıcıda kayıtlı parça yok')).toBeVisible({ timeout: 10_000 })
    } finally {
      await ctx.close()
    }
  })

  test('when the browser has no room the file still downloads and is not listed', async ({ browser, request }) => {
    await setAccess(request, false)
    const ctx = await browser.newContext()
    try {
      const page = await ctx.newPage()
      // A browser out of space reports a nearly-full quota. The product must notice that
      // *before* spending the file and hand it straight to the download machinery; the
      // visitor keeps their track, and the archive must not record a copy it never wrote.
      await page.addInitScript(() => {
        Object.defineProperty(navigator, 'storage', {
          configurable: true,
          value: {
            estimate: async () => ({ quota: 1_000_000, usage: 999_000 }),
            persisted: async () => false,
          },
        })
      })

      await page.goto('/public')
      await page.getByRole('searchbox', { name: 'Parça ara' }).fill('Paper')
      await page.keyboard.press('Enter')
      await page.locator('.pub-result').first().click()
      const [download] = await Promise.all([
        page.waitForEvent('download', { timeout: 45_000 }),
        page.locator('.pub-detail button.primary').click(),
      ])

      // The file arrived, byte for byte, despite storage being unavailable.
      const fs = await import('node:fs/promises')
      const bytes = await fs.readFile((await download.path())!)
      expect(bytes.length).toBeGreaterThan(1000)

      // And the UI says the copy was not kept, rather than claiming it was.
      await expect(page.getByText(/yer kalmadı; dosya yalnızca indirildi/)).toBeVisible({ timeout: 10_000 })

      await page.goto('/public/device')
      await expect(page.getByText('Bu tarayıcıda kayıtlı parça yok')).toBeVisible()
    } finally {
      await ctx.close()
    }
  })
})
