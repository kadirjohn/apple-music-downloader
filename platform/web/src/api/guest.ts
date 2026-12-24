// Guest (unauthenticated) API client.
//
// Deliberately separate from `client.ts`: that module keeps the *member* CSRF token in
// module state and attaches it to every mutation. A visitor's token is a different value
// with a different lifetime, so it lives here and is never written into the member
// client. Nothing in this file persists anything to storage — the session itself is an
// HttpOnly cookie the page cannot read, and the CSRF token is held in memory for exactly
// as long as the page lives.

export interface GuestLimits {
  max_active: number
  daily_limit: number
  active: number
  used_today: number
}

export interface GuestSession {
  csrf_token: string
  expires_at: string
  limits: GuestLimits
}

export interface GuestProfile {
  profile_id: string
  display_name: string
  format?: string
  bytes?: number
  ready: boolean
}

export interface GuestTrack {
  track_id: string
  title: string
  artist: string
  album?: string
  duration_ms?: number
  profiles: GuestProfile[]
  /** Opaque local-copy key: track + profile + revision, never a title or a URL. */
  revision: string
}

export interface GuestSearchResult {
  query: string
  query_kind: 'text' | 'url' | 'invalid'
  results: GuestTrack[]
  count: number
  /** A stable code, not a sentence: the page owns the copy. */
  message?: string
}

export type GuestState = 'queued' | 'ready' | 'expired' | 'failed' | 'cancelled'

export interface GuestRequest {
  request_id: string
  track_id: string
  state: GuestState
  title?: string
  artist?: string
  album?: string
  profile?: string
  profile_id?: string
  revision?: string
  queue_position?: number
  eta_seconds?: number
  created_at: string
  expires_at?: string
  expires_in_seconds?: number
  message?: string
  file?: { bytes: number; mime: string; filename: string; sha256: string }
}

export interface GuestGrant {
  url: string
  expires_at: string
}

/** The error envelope every endpoint returns, with a code the page maps to copy. */
export class GuestError extends Error {
  readonly status: number
  readonly code: string
  constructor(status: number, code: string, message: string) {
    super(message)
    this.status = status
    this.code = code
  }
}

const BASE = '/api/platform/v1/guest'

// csrf lives in memory only. A reload calls ensureSession, which rotates it.
let csrf = ''
let sessionInFlight: Promise<GuestSession> | null = null

async function parse<T>(res: Response): Promise<T> {
  const text = await res.text()
  const data = text ? JSON.parse(text) : undefined
  if (!res.ok) {
    const code = data?.error?.code ?? 'unknown'
    throw new GuestError(res.status, code, data?.error?.message ?? `HTTP ${res.status}`)
  }
  return data as T
}

/** Establish or resume the visitor session. Concurrent callers share one request. */
export async function ensureSession(): Promise<GuestSession> {
  if (sessionInFlight) return sessionInFlight
  sessionInFlight = (async () => {
    const res = await fetch(`${BASE}/session`, {
      method: 'POST',
      credentials: 'same-origin',
      headers: { 'Content-Type': 'application/json', 'X-AMDL-Client': 'web' },
      body: '{}',
    })
    const data = await parse<GuestSession>(res)
    csrf = data.csrf_token
    return data
  })()
  try {
    return await sessionInFlight
  } finally {
    sessionInFlight = null
  }
}

function mutationHeaders(extra?: Record<string, string>): Record<string, string> {
  return {
    'Content-Type': 'application/json',
    // The server requires both: a cross-site form can set a content type but cannot set
    // a custom header, so the pair is what makes "JSON from our own page" enforceable.
    'X-AMDL-Client': 'web',
    'X-CSRF-Token': csrf,
    ...(extra ?? {}),
  }
}

async function post<T>(path: string, body: unknown, extra?: Record<string, string>): Promise<T> {
  const res = await fetch(BASE + path, {
    method: 'POST',
    credentials: 'same-origin',
    headers: mutationHeaders(extra),
    body: JSON.stringify(body ?? {}),
  })
  return parse<T>(res)
}

async function get<T>(path: string): Promise<T> {
  const res = await fetch(BASE + path, { credentials: 'same-origin', headers: { Accept: 'application/json' } })
  return parse<T>(res)
}

export const guestApi = {
  ensureSession,

  async search(query: string, signal?: AbortSignal): Promise<GuestSearchResult> {
    await ensureSession()
    const res = await fetch(`${BASE}/search`, {
      method: 'POST',
      credentials: 'same-origin',
      headers: mutationHeaders(),
      body: JSON.stringify({ query }),
      signal,
    })
    return parse<GuestSearchResult>(res)
  },

  async create(trackId: string, profileId: string, idempotencyKey: string): Promise<GuestRequest> {
    await ensureSession()
    return post<GuestRequest>('/requests', { track_id: trackId, profile_id: profileId }, {
      'Idempotency-Key': idempotencyKey,
    })
  },

  async list(): Promise<GuestRequest[]> {
    await ensureSession()
    const body = await get<{ requests: GuestRequest[] }>('/requests')
    return body.requests
  },

  async get(requestId: string): Promise<GuestRequest> {
    return get<GuestRequest>(`/requests/${encodeURIComponent(requestId)}`)
  },

  async cancel(requestId: string): Promise<GuestRequest> {
    return post<GuestRequest>(`/requests/${encodeURIComponent(requestId)}/cancel`, {})
  },

  async grant(requestId: string): Promise<GuestGrant> {
    return post<GuestGrant>(`/requests/${encodeURIComponent(requestId)}/download-grant`, {})
  },

  /**
   * Hand a granted file straight to the browser's download manager.
   *
   * Used when nothing will be archived: buffering the whole track into a Blob first would
   * read it twice and hold a second copy in memory on a phone. The navigation carries the
   * existing session cookie, and the grant is single-use, so no token is kept afterwards.
   *
   * Returns a discriminated result rather than throwing, because "the browser would not
   * start a direct download" is a condition the caller can recover from by buffering.
   */
  async downloadDirect(
    requestId: string,
    _onProgress?: (received: number, total: number) => void,
    _signal?: AbortSignal,
  ): Promise<
    { kind: 'started' } | { kind: 'too_large' } | { kind: 'error'; code: string }
  > {
    let grant: GuestGrant
    try {
      grant = await this.grant(requestId)
    } catch (err) {
      if (err instanceof GuestError) return { kind: 'error', code: err.code }
      return { kind: 'error', code: 'network_error' }
    }
    // A streaming response cannot be started from a URL for a credential-scoped blob in
    // every browser; the anchor path is the portable one and lets the download manager own
    // the transfer. Failure to start is reported so the caller can buffer instead.
    try {
      const a = document.createElement('a')
      a.href = grant.url
      // No `download` attribute: the server already sends Content-Disposition, and
      // overriding it with a client-side name would lose the server's filename.
      a.rel = 'noopener'
      document.body.appendChild(a)
      a.click()
      a.remove()
      return { kind: 'started' }
    } catch {
      return { kind: 'too_large' }
    }
  },

  /**
   * Stream a granted file. The grant URL is single-use and short-lived, so it is fetched
   * fresh and never stored. `onChunk` receives the accumulated byte count so the UI can
   * show real progress instead of an indeterminate spinner.
   */
  async download(
    requestId: string,
    onChunk?: (received: number, total: number) => void,
    signal?: AbortSignal,
  ): Promise<{ blob: Blob; filename: string }> {
    const grant = await this.grant(requestId)
    const res = await fetch(grant.url, { credentials: 'same-origin', signal })
    if (!res.ok) {
      const text = await res.text()
      let code = 'download_failed'
      try {
        code = JSON.parse(text)?.error?.code ?? code
      } catch {
        /* a non-JSON body is still a failure */
      }
      throw new GuestError(res.status, code, 'Dosya alınamadı.')
    }
    // A JSON body here means an error envelope with a 200, which must not become a file.
    const type = res.headers.get('Content-Type') ?? ''
    if (type.includes('application/json')) {
      throw new GuestError(res.status, 'download_failed', 'Dosya alınamadı.')
    }
    const disposition = res.headers.get('Content-Disposition') ?? ''
    const filename = filenameFrom(disposition) ?? 'amdl-download.bin'
    const total = Number(res.headers.get('Content-Length') ?? 0)

    if (!res.body || !onChunk) {
      const blob = await res.blob()
      return { blob, filename }
    }
    // Read the stream once and build a single Blob from the chunks: no ArrayBuffer copy,
    // no base64 round trip, and the size cap can be enforced as bytes actually arrive.
    const reader = res.body.getReader()
    const parts: Uint8Array[] = []
    let received = 0
    for (;;) {
      const { done, value } = await reader.read()
      if (done) break
      if (value) {
        parts.push(value)
        received += value.length
        onChunk(received, total)
      }
    }
    return { blob: new Blob(parts as BlobPart[], { type: type || 'application/octet-stream' }), filename }
  },
}

function filenameFrom(disposition: string): string | null {
  const star = /filename\*=UTF-8''([^;]+)/i.exec(disposition)
  if (star) {
    try {
      return decodeURIComponent(star[1])
    } catch {
      /* fall through */
    }
  }
  const plain = /filename="?([^";]+)"?/i.exec(disposition)
  return plain ? plain[1] : null
}

/** Map a stable server code onto the sentence a visitor should read. */
export function guestMessage(code: string): string {
  switch (code) {
    case 'guest_disabled':
      return 'Misafir erişimi kapatıldı. Devam etmek için giriş yapın.'
    case 'guest_session_expired':
      return 'Oturumun süresi doldu. Sayfayı yenileyin.'
    case 'csrf_failed':
      return 'İstek doğrulanamadı. Sayfayı yenileyip tekrar deneyin.'
    case 'guest_active_limit':
      return 'Aynı anda en fazla bu kadar indirme sıraya alınabilir.'
    case 'guest_daily_limit':
      return 'Günlük indirme sınırına ulaşıldı. Yarın tekrar deneyin.'
    case 'rate_limited':
      return 'Çok fazla istek gönderildi. Kısa bir süre sonra tekrar deneyin.'
    case 'not_available':
      return 'Bu parça şu anda indirilemiyor.'
    case 'guest_file_expired':
      return 'Dosyanın hazır olma süresi doldu. Yeniden hazırlayın.'
    case 'not_ready':
      return 'Dosya henüz hazır değil.'
    case 'idempotency_conflict':
      return 'Bu istek daha önce farklı bir içerikle gönderildi.'
    case 'network_error':
      return 'Sunucuya ulaşılamadı. Bağlantınızı kontrol edin.'
    default:
      return 'İşlem tamamlanamadı.'
  }
}
