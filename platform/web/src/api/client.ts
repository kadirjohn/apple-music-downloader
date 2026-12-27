// Typed client for /api/platform/v1. Every call is same-origin and cookie-authenticated;
// mutations attach the CSRF token returned by /auth/me or /auth/login.

export interface ApiErrorBody {
  error: { code: string; message: string; details?: Record<string, unknown> }
  request_id?: string
}

export class ApiError extends Error {
  readonly status: number
  readonly code: string
  readonly details?: Record<string, unknown>
  constructor(status: number, code: string, message: string, details?: Record<string, unknown>) {
    super(message)
    this.status = status
    this.code = code
    this.details = details
  }
}

let csrfToken = ''
export function setCsrfToken(token: string) {
  csrfToken = token
}
export function getCsrfToken() {
  return csrfToken
}

const BASE = '/api/platform/v1'

async function request<T>(method: string, path: string, body?: unknown, headers?: Record<string, string>): Promise<T> {
  const init: RequestInit = {
    method,
    credentials: 'same-origin',
    headers: { Accept: 'application/json', ...(headers ?? {}) },
  }
  if (body !== undefined) {
    init.body = JSON.stringify(body)
    ;(init.headers as Record<string, string>)['Content-Type'] = 'application/json'
  }
  if (method !== 'GET' && method !== 'HEAD' && csrfToken) {
    ;(init.headers as Record<string, string>)['X-CSRF-Token'] = csrfToken
  }
  const res = await fetch(path.startsWith('/api') ? path : BASE + path, init)
  if (res.status === 204) return undefined as T
  const text = await res.text()
  const data = text ? JSON.parse(text) : undefined
  if (!res.ok) {
    const err = data as ApiErrorBody | undefined
    throw new ApiError(
      res.status,
      err?.error?.code ?? 'unknown',
      err?.error?.message ?? `HTTP ${res.status}`,
      err?.error?.details,
    )
  }
  return data as T
}

export const api = {
  get: <T>(p: string) => request<T>('GET', p),
  post: <T>(p: string, body?: unknown, headers?: Record<string, string>) => request<T>('POST', p, body, headers),
  put: <T>(p: string, body?: unknown) => request<T>('PUT', p, body),
  patch: <T>(p: string, body?: unknown) => request<T>('PATCH', p, body),
  delete: <T>(p: string, body?: unknown) => request<T>('DELETE', p, body),
  // upload sends multipart/form-data. The body is a FormData built by the caller, so the
  // browser streams the file and never holds a JSON-encoded copy in memory.
  upload: async <T>(p: string, form: FormData, onProgress?: (fraction: number) => void): Promise<T> => {
    // XMLHttpRequest is used only for upload progress; fetch cannot report it.
    return await new Promise<T>((resolve, reject) => {
      const xhr = new XMLHttpRequest()
      xhr.open('POST', p.startsWith('/api') ? p : BASE + p, true)
      xhr.withCredentials = true
      if (csrfToken) xhr.setRequestHeader('X-CSRF-Token', csrfToken)
      xhr.upload.onprogress = (e) => {
        if (e.lengthComputable && onProgress) onProgress(e.loaded / e.total)
      }
      xhr.onerror = () => reject(new ApiError(0, 'network_error', 'Sunucuya ulaşılamadı.'))
      xhr.onload = () => {
        let data: unknown
        try {
          data = xhr.responseText ? JSON.parse(xhr.responseText) : undefined
        } catch {
          data = undefined
        }
        if (xhr.status >= 200 && xhr.status < 300) {
          resolve(data as T)
          return
        }
        const err = data as ApiErrorBody | undefined
        reject(new ApiError(xhr.status, err?.error?.code ?? 'unknown', err?.error?.message ?? `HTTP ${xhr.status}`, err?.error?.details))
      }
      xhr.send(form)
    })
  },
}

// -- DTOs -------------------------------------------------------------------

export type DeliveryMode = 'telegram_native' | 'local_ephemeral' | 'local_library' | 'web_remote'

export interface UserDTO {
  user_id: string
  username: string
  role: string
  permissions: string[]
  allowed_modes: DeliveryMode[]
  is_admin: boolean
}

export interface MeResponse {
  authenticated: boolean
  user?: UserDTO
  csrf_token?: string
}

export interface ProfileAvailability {
  profile_id: string
  display_name: string
  availability: 'ready' | 'needs_acquisition' | 'needs_review' | 'unavailable'
  delivery_modes: DeliveryMode[]
  actual_codec?: string
  actual_container?: string
  bytes?: number
}

export interface SearchResult {
  track_id: string
  title: string
  artist: string
  album?: string
  artwork_url?: string
  duration_ms?: number
  tags: string[]
  available_profiles: ProfileAvailability[]
  source_mapped: boolean
}

export interface SearchResponse {
  query: string
  query_kind: string
  results: SearchResult[]
  count: number
}

export interface TrackDetail extends SearchResult {
  isrc?: string
  release_date?: string
  permitted_modes: DeliveryMode[]
  fallback_allowed: boolean
}

export interface ETA {
  low_seconds: number
  high_seconds: number
  confidence: 'low' | 'medium' | 'high'
  updated_at: string
}

export type RequestState =
  | 'queued' | 'waiting' | 'processing' | 'ready' | 'delivering'
  | 'fulfilled' | 'needs_review' | 'failed' | 'cancelled' | 'denied'

export interface RequestSnapshot {
  request_id: string
  track_id: string
  title?: string
  artist?: string
  profile_id?: string
  state: RequestState
  resolution_kind: string
  first_request_for_user: boolean
  delivery_preference: string
  fallback_allowed: boolean
  active_delivery_mode: DeliveryMode | null
  created_at: string
  updated_at: string
  queue_position?: number | null
  jobs_ahead?: number
  eta?: ETA | null
  /** 0–1 live server-side acquisition progress while state is `processing`. */
  progress?: number
  progress_stage?: string
  /** The file's size, once it has been prepared. */
  bytes?: number
  waiting_reason?: string
  next_eligible_at?: string | null
  availability?: { available_until?: string | null; grant_endpoint?: string }
}

export interface RequestList {
  requests: RequestSnapshot[]
  total: number
}

export interface DownloadGrant {
  url: string
  expires_at: string
}

export interface StatusResponse {
  status: 'normal' | 'degraded' | 'maintenance'
  maintenance: string
  reason: string
  until: string | null
  accepting_requests: boolean
  cache_delivery: boolean
  delivery_modes: DeliveryMode[]
  /** Whether the public catalog needs no account. The server always sends it. */
  login_required: boolean
  /** The configured public base URL, when the server reports one. */
  public_url?: string
}
