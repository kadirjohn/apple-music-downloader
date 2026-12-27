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
  artwork_url?: string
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

export type GuestState = 'queued' | 'processing' | 'ready' | 'expired' | 'failed' | 'cancelled'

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
  /** 0–1 live server-side acquisition progress while state is `processing`. */
  progress?: number
  /** Server-side preparation sub-stage: preparing | resolving | downloading | decrypting | packaging. */
  progress_stage?: string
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

export interface LiveCatalogSong {
  apple_id: string
  url: string
  title: string
  artist: string
  album?: string
  artwork_url?: string
  duration_ms?: number
  release_date?: string
  lyric_snippet?: string
  audio_traits?: string[]
  apple_digital_master?: boolean
  content_rating?: string
  artist_id?: string
  album_id?: string
}

/** An album, playlist or artist hit. */
export interface LiveCatalogHit {
  apple_id: string
  url: string
  title: string
  artist?: string
  artist_id?: string
  artwork_url?: string
  release_date?: string
  genre?: string
  track_count?: number
  /** Apple's own artist shelf name; absent when Apple did not say. */
  release_kind?: string
  audio_traits?: string[]
  apple_digital_master?: boolean
  content_rating?: string
}

export interface CatalogTrack {
  id: string
  /** Set for items that are not songs (music videos). */
  kind?: string
  /** Empty when Apple does not offer the track. */
  url: string
  disc_number: number
  track_number: number
  name: string
  artist_name?: string
  album_name?: string
  artwork_url?: string
  duration_ms?: number
  content_rating?: string
  apple_digital_master?: boolean
  audio_traits?: string[]
}

/** An album, or a playlist in the same shape. */
export interface CatalogAlbumDetail {
  storefront: string
  id: string
  url: string
  title: string
  artist_name?: string
  artist_id?: string
  artwork_url?: string
  release_date?: string
  genre?: string
  track_count: number
  disc_count?: number
  content_rating?: string
  apple_digital_master?: boolean
  audio_traits?: string[]
  tracks: CatalogTrack[]
}

export interface ArtistDiscographyResponse {
  storefront: string
  artist: LiveCatalogHit | null
  include?: string
  sections: { id: string; label: string; count: number }[]
  albums: LiveCatalogHit[]
  next_offset: number
}

export interface ArtistAlbumsQuery {
  storefront?: string
  include?: string
  limit?: number
  offset?: number
}

/** The query string of a catalog browse request. */
export function browseQuery(params: ArtistAlbumsQuery): string {
  const q = new URLSearchParams()
  for (const [key, value] of Object.entries(params)) if (value) q.set(key, String(value))
  const text = q.toString()
  return text ? `?${text}` : ''
}

export interface LiveSearchResponse {
  term?: string
  storefront?: string
  enabled: boolean
  results: LiveCatalogSong[]
  albums?: LiveCatalogHit[]
  playlists?: LiveCatalogHit[]
  artists?: LiveCatalogHit[]
}

export interface RecognizeMatchInfo {
  matched: boolean
  title?: string
  artist?: string
  album?: string
  isrc?: string
  apple_music_id?: string
  artwork_url?: string
  offset_sec?: number
}

export interface RecognizeResponse {
  matched: boolean
  storefront?: string
  match: RecognizeMatchInfo
  song?: LiveCatalogSong
  editions?: LiveCatalogSong[]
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

  /** One track by id: what a shared link names. */
  async track(trackId: string): Promise<GuestTrack> {
    await ensureSession()
    return get<GuestTrack>(`/tracks/${encodeURIComponent(trackId)}`)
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

  async suggestions(query: string, signal?: AbortSignal): Promise<string[]> {
    await ensureSession()
    const res = await fetch(`${BASE}/suggestions?q=${encodeURIComponent(query)}`, {
      credentials: 'same-origin',
      headers: { Accept: 'application/json' },
      signal,
    })
    const data = await parse<{ suggestions?: string[] }>(res)
    return data.suggestions ?? []
  },

  async liveSearch(query: string, signal?: AbortSignal): Promise<LiveSearchResponse> {
    await ensureSession()
    const res = await fetch(`${BASE}/live-search`, {
      method: 'POST',
      credentials: 'same-origin',
      headers: mutationHeaders(),
      body: JSON.stringify({ query, limit: 12 }),
      signal,
    })
    return parse<LiveSearchResponse>(res)
  },

  async getAlbum(id: string, storefront?: string): Promise<CatalogAlbumDetail> {
    await ensureSession()
    return get<CatalogAlbumDetail>(`/albums/${encodeURIComponent(id)}${browseQuery({ storefront })}`)
  },

  async getPlaylist(id: string, storefront?: string): Promise<CatalogAlbumDetail> {
    await ensureSession()
    return get<CatalogAlbumDetail>(`/playlists/${encodeURIComponent(id)}${browseQuery({ storefront })}`)
  },

  async getArtistAlbums(id: string, query: ArtistAlbumsQuery = {}): Promise<ArtistDiscographyResponse> {
    await ensureSession()
    return get<ArtistDiscographyResponse>(`/artists/${encodeURIComponent(id)}/albums${browseQuery(query)}`)
  },

  async recognize(pcmB64: string, signal?: AbortSignal): Promise<RecognizeResponse> {
    await ensureSession()
    const res = await fetch(`${BASE}/recognize`, {
      method: 'POST',
      credentials: 'same-origin',
      headers: mutationHeaders(),
      body: JSON.stringify({ pcm_b64: pcmB64 }),
      signal,
    })
    return parse<RecognizeResponse>(res)
  },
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
      return 'Aynı anda daha fazla indirme sıraya alınamıyor. Sıradakilerden biri bitince yeniden deneyin.'
    case 'guest_daily_limit':
      return 'Günlük indirme sınırına ulaşıldı. Yarın tekrar deneyin.'
    case 'rate_limited':
      return 'Çok fazla istek gönderildi. Kısa bir süre sonra tekrar deneyin.'
    case 'not_available':
      return 'Bu parça şu anda indirilemiyor.'
    case 'guest_file_expired':
      return 'Dosyanın hazır olma süresi doldu. Yeniden hazırlayın.'
    case 'link_not_available':
      return 'Bu bağlantı için indirilebilir bir parça bulunamadı.'
    case 'single_track_link_required':
      return 'Tek bir Apple Music parça bağlantısı yapıştırın.'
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
