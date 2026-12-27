import { expect, test, type Page } from '@playwright/test'

// Mobile usability is more than "the document does not scroll sideways": a flex child
// with no basis can collapse to zero width and still leave the document within the
// viewport, so these tests measure the *content* boxes of the elements a user must read.

const USER = process.env.E2E_USER ?? 'owner'
const PASS = process.env.E2E_PASS ?? 'owner-password-123'

async function login(page: Page) {
  await page.goto('/login')
  await page.getByLabel('Kullanıcı adı').fill(USER)
  await page.getByLabel('Parola').fill(PASS)
  await page.getByRole('button', { name: 'Giriş yap' }).click()
  await expect(page.getByRole('heading', { name: 'Ara' })).toBeVisible()
}

/** Returns elements that overflow the viewport or are clipped to nothing. */
async function layoutDefects(page: Page) {
  return page.evaluate(() => {
    const out: string[] = []
    const vw = document.documentElement.clientWidth
    if (document.documentElement.scrollWidth > vw + 1) {
      out.push(`document scrolls sideways: ${document.documentElement.scrollWidth} > ${vw}`)
    }
    // A collapsed flex item keeps its own scrollWidth small, so measure the box.
    for (const el of document.querySelectorAll<HTMLElement>('.track-row .meta, .track-row .title, .track-row .who')) {
      const r = el.getBoundingClientRect()
      if (r.width < 40) out.push(`${el.className} collapsed to ${Math.round(r.width)}px`)
      if (el.scrollHeight > r.height + 2 && getComputedStyle(el).textOverflow !== 'ellipsis') {
        out.push(`${el.className} overflows its box vertically`)
      }
    }
    // Anything holding text must be inside the viewport horizontally.
    for (const el of document.querySelectorAll<HTMLElement>('.card, .stat, .list-item, .track-row, table.responsive')) {
      const r = el.getBoundingClientRect()
      if (r.right > vw + 1) out.push(`${el.className} extends past the viewport (${Math.round(r.right)} > ${vw})`)
    }
    return out
  })
}

test('search results stay readable on a 390px viewport', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 })
  await login(page)

  await page.getByLabel('Arama').fill('a')
  await page.getByRole('button', { name: 'Ara' }).click()

  const rows = page.locator('a.track-row')
  await expect(rows.first()).toBeVisible()

  // The title is the whole point of a result row: it must be visible and have width.
  // The row once collapsed to a cover, an internal tag and a status badge, with the
  // song title at 0px — the document still fit the viewport, so an overflow check
  // alone passed while the results were unusable.
  const titles = page.locator('a.track-row .title')
  const count = await titles.count()
  expect(count).toBeGreaterThan(0)
  for (let i = 0; i < count; i++) {
    const box = await titles.nth(i).boundingBox()
    expect(box, `title ${i} has no box`).not.toBeNull()
    expect(box!.width, `title ${i} is unreadably narrow`).toBeGreaterThan(80)
    expect(await titles.nth(i).innerText()).not.toBe('')
  }
  // No internal hashtag may be what the user reads as the artist line.
  const whoText = await page.locator('a.track-row .who').first().innerText()
  expect(whoText).not.toContain('#')

  // Reading order: the title must come before the status badge in the DOM, so a screen
  // reader and a sighted user agree. Reordering badges with CSS `order` had put the
  // status ahead of the song name in the markup.
  const order = await page.locator('a.track-row').first().evaluate((row) => {
    const title = row.querySelector('.meta')
    const badge = row.querySelector('.badge')
    if (!title || !badge) return 'missing'
    return title.compareDocumentPosition(badge) & Node.DOCUMENT_POSITION_FOLLOWING ? 'ok' : 'bad'
  })
  expect(order).toBe('ok')
  // The artist line is the secondary identifier; it must also carry width.
  const who = page.locator('a.track-row .who').first()
  expect((await who.boundingBox())!.width).toBeGreaterThan(80)

  expect(await layoutDefects(page)).toEqual([])

  await page.screenshot({ path: 'test-results/mobile-search.png', fullPage: true })
})

test('user request list stays readable on a 390px viewport', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 })
  await login(page)
  await page.getByRole('link', { name: 'Taleplerim' }).click()
  await expect(page.getByRole('heading', { name: 'Taleplerim' })).toBeVisible()

  const firstTitle = page.locator('.list-item a.truncate').first()
  if (await firstTitle.count()) {
    expect((await firstTitle.boundingBox())!.width).toBeGreaterThan(80)
  }
  expect(await layoutDefects(page)).toEqual([])
  await page.screenshot({ path: 'test-results/mobile-requests.png', fullPage: true })
})

test('a request prepared into the library still offers a download', async ({ page }) => {
  // The download button once appeared only for ephemeral staging, so a request whose
  // file had been committed to the persistent library showed "Hazır" with no way to
  // fetch it. This checks the rendered button against what the API says is fetchable,
  // rather than trusting one hardcoded mode.
  await page.setViewportSize({ width: 390, height: 844 })
  await login(page)

  // Ask from inside the page so the call carries the browser's session cookie.
  await page.evaluate(async () => {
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
  })
  type Listed = { request_id: string; title?: string; availability?: { grant_endpoint?: string } }
  const list = (): Promise<Listed[]> =>
    page.evaluate(async () => {
      const res = await fetch('/api/platform/v1/requests?states=ready,fulfilled')
      return (await res.json()).requests
    })
  await expect
    .poll(async () => (await list()).filter((r) => r.availability?.grant_endpoint).length, { timeout: 30_000 })
    .toBeGreaterThan(0)
  const fetchable = (await list()).filter((r) => r.availability?.grant_endpoint)

  await page.getByRole('link', { name: 'Taleplerim' }).click()
  await expect(page.getByRole('heading', { name: 'Taleplerim' })).toBeVisible()

  // Every fetchable request must offer the button in its own row.
  for (const r of fetchable) {
    const row = page.locator('.list-item', { hasText: r.title ?? r.request_id }).first()
    await expect(row.getByRole('button', { name: 'İndir' })).toBeVisible()
  }
  expect(await layoutDefects(page)).toEqual([])
})
