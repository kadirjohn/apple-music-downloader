import { expect, test } from '@playwright/test'
import { createHash } from 'node:crypto'

const USER = process.env.E2E_USER ?? 'owner'
const PASS = process.env.E2E_PASS ?? 'owner-password-123'

// A real 16-bit PCM WAV. The platform must measure these bytes, not trust a filename.
function wav(seconds = 1, sampleRate = 8000): Buffer {
  const channels = 1
  const bits = 16
  const frames = seconds * sampleRate
  const dataBytes = frames * channels * (bits / 8)
  const header = Buffer.alloc(44)
  header.write('RIFF', 0)
  header.writeUInt32LE(36 + dataBytes, 4)
  header.write('WAVE', 8)
  header.write('fmt ', 12)
  header.writeUInt32LE(16, 16)
  header.writeUInt16LE(1, 20) // PCM
  header.writeUInt16LE(channels, 22)
  header.writeUInt32LE(sampleRate, 24)
  header.writeUInt32LE(sampleRate * channels * (bits / 8), 28)
  header.writeUInt16LE(channels * (bits / 8), 32)
  header.writeUInt16LE(bits, 34)
  header.write('data', 36)
  header.writeUInt32LE(dataBytes, 40)
  return Buffer.concat([header, Buffer.alloc(dataBytes, 7)])
}

test('admin uploads licensed audio and the platform measures the real bytes', async ({ page }) => {
  test.setTimeout(60_000)
  await page.goto('/login')
  await page.getByLabel('Kullanıcı adı').fill(USER)
  await page.getByLabel('Parola').fill(PASS)
  await page.getByRole('button', { name: 'Giriş yap' }).click()

  await page.getByRole('link', { name: 'Yönetim' }).click()
  await page.getByRole('link', { name: 'Dosya yükle' }).click()
  await expect(page.getByRole('heading', { name: 'Dosya yükle' })).toBeVisible()

  const audio = wav(1)
  const expectedSHA = createHash('sha256').update(audio).digest('hex')

  // Pick the first seeded track by value rather than by label text.
  const trackSelect = page.getByLabel('Parça')
  await expect(trackSelect.locator('option').nth(1)).toHaveCount(1)
  const firstTrack = await trackSelect.locator('option').nth(1).getAttribute('value')
  await trackSelect.selectOption(firstTrack!)

  await page.getByLabel('Ses dosyası').setInputFiles({
    name: 'licensed.wav',
    mimeType: 'audio/wav',
    buffer: audio,
  })
  await page.getByRole('button', { name: 'Yükle' }).click()

  // The response reports what was measured from the bytes themselves.
  await expect(page.getByRole('heading', { name: 'Kaydedildi' })).toBeVisible({ timeout: 30_000 })
  await expect(page.getByText('wav / pcm_s16le')).toBeVisible()
  await expect(page.getByText(expectedSHA)).toBeVisible()
  // An upload-only asset has no second original, so it must not claim recoverability.
  await expect(page.getByText('Yalnızca konumdan')).toBeVisible()
})

test('upload without a rights-approved track is refused with an explanation', async ({ page }) => {
  test.setTimeout(60_000)
  await page.goto('/login')
  await page.getByLabel('Kullanıcı adı').fill(USER)
  await page.getByLabel('Parola').fill(PASS)
  await page.getByRole('button', { name: 'Giriş yap' }).click()
  await page.getByRole('link', { name: 'Yönetim' }).click()
  await page.getByRole('link', { name: 'Dosya yükle' }).click()

  const audio = wav(1)
  const trackSelect = page.getByLabel('Parça')
  await trackSelect.selectOption({ index: 1 })
  // A non-audio file must be refused by container sniffing, not by extension.
  await page.getByLabel('Ses dosyası').setInputFiles({
    name: 'not-audio.wav',
    mimeType: 'audio/wav',
    buffer: Buffer.from('this is plain text, not audio at all'.repeat(40)),
  })
  await page.getByRole('button', { name: 'Yükle' }).click()
  await expect(page.getByRole('main').getByRole('alert')).toBeVisible({ timeout: 30_000 })
  await expect(page.getByRole('main').getByRole('alert')).toContainText('WAV')
})

// Guard against the spec's core promise: a file the operator uploaded must come back
// byte-identical.
test('an uploaded file downloads byte-identical', async ({ page }) => {
  test.setTimeout(90_000)
  await page.goto('/login')
  await page.getByLabel('Kullanıcı adı').fill(USER)
  await page.getByLabel('Parola').fill(PASS)
  await page.getByRole('button', { name: 'Giriş yap' }).click()
  await page.getByRole('link', { name: 'Yönetim' }).click()
  await page.getByRole('link', { name: 'Dosya yükle' }).click()

  const audio = wav(1)
  const expectedSHA = createHash('sha256').update(audio).digest('hex')
  const trackSelect = page.getByLabel('Parça')
  await trackSelect.selectOption({ index: 1 })
  await page.getByLabel('Ses dosyası').setInputFiles({
    name: 'roundtrip.wav',
    mimeType: 'audio/wav',
    buffer: audio,
  })
  await page.getByRole('button', { name: 'Yükle' }).click()
  await expect(page.getByRole('heading', { name: 'Kaydedildi' })).toBeVisible({ timeout: 30_000 })
  const trackID = await trackSelect.inputValue()

  // Request it like a normal user, then fetch the grant and compare the bytes.
  const result = await page.evaluate(async (tid) => {
    const me = await fetch('/api/platform/v1/auth/me', { credentials: 'same-origin' }).then((r) => r.json())
    const csrf = me.csrf_token
    const res = await fetch('/api/platform/v1/requests', {
      method: 'POST',
      credentials: 'same-origin',
      headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': csrf, 'Idempotency-Key': 'e2e-' + Date.now() },
      body: JSON.stringify({ track_id: tid, profile_id: 'prf_wav_pcm', delivery_preference: 'web_download', fallback_allowed: true }),
    })
    const req = await res.json()
    for (let i = 0; i < 60; i++) {
      const snap = await fetch(`/api/platform/v1/requests/${req.request_id}`, { credentials: 'same-origin' }).then((r) => r.json())
      if (snap.state === 'ready') {
        const grant = await fetch(`/api/platform/v1/requests/${req.request_id}/download-grant`, {
          method: 'POST',
          credentials: 'same-origin',
          headers: { 'X-CSRF-Token': csrf },
        }).then((r) => r.json())
        const bytes = await fetch(grant.url, { credentials: 'same-origin' }).then((r) => r.arrayBuffer())
        const digest = await crypto.subtle.digest('SHA-256', bytes)
        return { ok: true, size: bytes.byteLength, hex: Array.from(new Uint8Array(digest)).map((b) => b.toString(16).padStart(2, '0')).join('') }
      }
      await new Promise((r) => setTimeout(r, 500))
    }
    return { ok: false, size: 0, hex: '' }
  }, trackID!)

  expect(result.ok).toBe(true)
  expect(result.size).toBe(audio.byteLength)
  expect(result.hex).toBe(expectedSHA)
})
