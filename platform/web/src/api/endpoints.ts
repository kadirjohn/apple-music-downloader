// Endpoint wrappers grouped by surface. Kept thin: the client owns transport, the
// pages own presentation.
import { api, type DownloadGrant, type MeResponse, type RequestList, type RequestSnapshot, type SearchResponse, type StatusResponse, type TrackDetail } from './client'
import { browseQuery } from './guest'
import type { LiveSearchResponse, RecognizeResponse, ArtistAlbumsQuery, ArtistDiscographyResponse, CatalogAlbumDetail } from './guest'

export interface InvitePreview {
  role: string
  expires_at: string
}

export interface AuthProviders {
  oidcEnabled: boolean
  oidcLabel: string
}

export const authApi = {
  me: () => api.get<MeResponse>('/auth/me'),
  providers: () => api.get<AuthProviders>('/auth/providers'),
  login: (username: string, password: string) => api.post<{ csrf_token: string; user: MeResponse['user'] }>('/auth/login', { username, password }),
  logout: () => api.post<void>('/auth/logout'),
  changePassword: (current_password: string, new_password: string) =>
    api.post<void>('/auth/password/change', { current_password, new_password }),
  acceptInvite: (token: string, username: string, password: string) =>
    api.post<{ csrf_token: string; user: MeResponse['user'] }>('/auth/invite/accept', { token, username, password }),
  previewInvite: (token: string) => api.get<InvitePreview>(`/auth/invite?token=${encodeURIComponent(token)}`),
}

export const catalogApi = {
  search: (q: string, limit = 25) => api.get<SearchResponse>(`/catalog/search?q=${encodeURIComponent(q)}&limit=${limit}`),
  suggestions: async (q: string) => {
    const res = await api.get<{ suggestions?: string[] }>(`/catalog/suggestions?q=${encodeURIComponent(q)}`)
    return res.suggestions ?? []
  },
  liveSearch: (q: string, limit = 12) => api.get<LiveSearchResponse>(`/catalog/live-search?q=${encodeURIComponent(q)}&limit=${limit}`),
  getAlbum: (id: string, storefront?: string) =>
    api.get<CatalogAlbumDetail>(`/catalog/albums/${encodeURIComponent(id)}${browseQuery({ storefront })}`),
  getPlaylist: (id: string, storefront?: string) =>
    api.get<CatalogAlbumDetail>(`/catalog/playlists/${encodeURIComponent(id)}${browseQuery({ storefront })}`),
  getArtistAlbums: (id: string, query: ArtistAlbumsQuery = {}) =>
    api.get<ArtistDiscographyResponse>(`/catalog/artists/${encodeURIComponent(id)}/albums${browseQuery(query)}`),
  recognize: (pcmB64: string) => api.post<RecognizeResponse>('/catalog/recognize', { pcm_b64: pcmB64 }),
  track: (id: string) => api.get<TrackDetail>(`/catalog/tracks/${encodeURIComponent(id)}`),
  resolve: (input: string) => api.post<{ kind: string; track_id?: string; unmapped?: boolean; message?: string }>('/catalog/resolve', { input }),
}

export const requestsApi = {
  create: (trackId: string, profileId: string, preference: string, fallback: boolean, idempotencyKey: string) =>
    api.post<RequestSnapshot>('/requests', { track_id: trackId, profile_id: profileId, delivery_preference: preference, fallback_allowed: fallback }, { 'Idempotency-Key': idempotencyKey }),
  list: (states?: string) => api.get<RequestList>(`/requests${states ? `?state=${states}` : ''}`),
  get: (id: string) => api.get<RequestSnapshot>(`/requests/${encodeURIComponent(id)}`),
  cancel: (id: string) => api.post<{ request_id: string; state: string }>(`/requests/${encodeURIComponent(id)}/cancel`),
  fallback: (id: string) => api.post<{ ready: boolean; needs_acquisition: boolean; unavailable: boolean; reason: string }>(`/requests/${encodeURIComponent(id)}/fallback`, { reason: 'user_selected' }),
  grant: (id: string) => api.post<DownloadGrant>(`/requests/${encodeURIComponent(id)}/download-grant`),
  deliveries: (id: string) => api.get<{ deliveries: unknown[] }>(`/requests/${encodeURIComponent(id)}/deliveries`),
  myLimits: () => api.get<{ daily_request_limit: number; max_active_requests: number; max_batch_tracks: number; active_requests: number }>('/me/limits'),
  retry: (id: string) => api.post<{ request_id: string; state: string }>(`/requests/${encodeURIComponent(id)}/retry`),
  redeliver: (id: string, mode: string) =>
    api.post<{ delivery_id: string; mode: string; state: string }>(`/requests/${encodeURIComponent(id)}/deliveries`, { mode }),
}

export interface TelegramLinkState {
  links: { link_id: string; bot_id: string; consented_at: string }[]
  bots: { bot_id: string; username: string; display_name: string }[]
  vault_configured: boolean
}

export interface TelegramLinkToken {
  bot_id: string
  token: string
  deep_link: string
  expires_at: string
  command: string
}

export const myTelegramApi = {
  state: () => api.get<TelegramLinkState>('/me/telegram'),
  link: (botId?: string) => api.post<TelegramLinkToken>('/me/telegram/link', botId ? { bot_id: botId } : {}),
  unlink: (botId?: string) => api.post<{ revoked: number }>('/me/telegram/unlink', botId ? { bot_id: botId } : {}),
}

export const statusApi = {
  status: () => api.get<StatusResponse>('/status'),
}

export interface AccessSettings {
  login_required: boolean
  guest_max_active: number
  guest_daily_limit: number
  guest_ready_ttl_seconds: number
  /** When guest access closes by itself; null while it has no deadline. */
  guest_open_until: string | null
  version: number
  eligible_track_count: number
  share_url: string
  local_only: boolean
  /** Visitors may bring a new song by its Apple Music link. */
  guest_links: boolean
}

export const adminApi = {
  access: () => api.get<AccessSettings>('/admin/settings/access'),
  putAccess: (body: {
    login_required: boolean
    guest_max_active: number
    guest_daily_limit: number
    guest_ready_ttl_seconds: number
    /** Seconds until access closes, 0 for no deadline. Left out, the deadline stays. */
    guest_open_seconds?: number
    version: number
  }) => api.put<AccessSettings>('/admin/settings/access', body),
  dashboard: (days = 30) => api.get<DashboardResponse>(`/admin/dashboard?days=${days}`),
  queue: (state?: string) => api.get<{ jobs: AdminJob[]; total: number }>(`/admin/queue${state ? `?state=${state}` : ''}`),
  pauseJob: (id: string) => api.post(`/admin/queue/${id}/pause`),
  resumeJob: (id: string) => api.post(`/admin/queue/${id}/resume`),
  cancelJob: (id: string) => api.post<{ cancelled: boolean; affected_watchers: number }>(`/admin/queue/${id}/cancel`),
  users: () => api.get<{ users: AdminUser[]; total: number }>('/admin/users'),
  patchUser: (id: string, patch: { role?: string; status?: string }) => api.patch(`/admin/users/${id}`, patch),
  setUserLimits: (id: string, limits: { daily_request_limit: number; max_active_requests: number; max_batch_tracks: number }) => api.put(`/admin/users/${id}/limits`, limits),
  invite: (role: string, ttlHours = 72) => api.post<{ invite_id: string; token: string }>('/admin/invites', { role, ttl_hours: ttlHours }),
  storage: () => api.get<StoragePolicy>('/admin/storage/policy'),
  putStorage: (body: Record<string, unknown>) => api.put<{ version: number }>('/admin/storage/policy', body),
  storageUsage: () => api.get<StorageUsage>('/admin/storage/usage'),
  remoteStore: () => api.get<RemoteStoreStatus>('/admin/storage/remote'),
  testRemoteStore: () => api.post<RemoteStoreStatus>('/admin/storage/remote/test'),
  providers: () => api.get<ProvidersResponse>('/admin/providers'),
  putProviderLimits: (id: string, body: Record<string, unknown>) => api.put(`/admin/providers/${id}/limits`, body),
  pauseProvider: (id: string) => api.post(`/admin/providers/${id}/pause`),
  resumeProvider: (id: string) => api.post(`/admin/providers/${id}/resume`),
  maintenance: () => api.get<MaintenanceState>('/admin/settings/maintenance'),
  putMaintenance: (body: Record<string, unknown>) => api.put<MaintenanceState>('/admin/settings/maintenance', body),
  backups: () => api.get<{ backups: BackupRun[] }>('/admin/backups'),
  createBackup: () => api.post<BackupRun>('/admin/backups'),
  restoreCheck: (id: string) => api.post<RestoreReport>(`/admin/backups/${id}/restore-check`),
  rights: () => api.get<{ policies: RightsPolicy[]; total: number }>('/admin/rights/policies'),
  revokePolicy: (id: string) => api.post(`/admin/rights/policies/${id}/revoke`),
  tracks: () => api.get<{ tracks: AdminTrack[]; total: number }>('/admin/tracks'),
  createTrack: (body: {
    title: string
    artist: string
    album?: string
    isrc?: string
    source_kind: string
    external_id: string
    duration_ms?: number
  }) => api.post<{ track_id: string }>('/admin/tracks', body),
  setTags: (id: string, primary: string, manual: string[]) => api.put(`/admin/tracks/${id}/tags`, { primary, manual }),
  deliveries: () => api.get<{ deliveries: AdminDelivery[]; total: number; uncertain_operations: number }>('/admin/deliveries'),
  amdl: () => api.get<{ enabled: boolean; reachable?: boolean; status?: Record<string, unknown> }>('/admin/amdl/status'),
  retryJob: (id: string) => api.post<{ job_id: string; state: string }>(`/admin/queue/${id}/retry`),
  setJobPriority: (id: string, priority: number) => api.post<{ job_id: string; priority: number }>(`/admin/queue/${id}/priority`, { priority }),
  assets: (limit = 25, offset = 0) => api.get<{ assets: AdminAsset[]; total: number }>(`/admin/assets?limit=${limit}&offset=${offset}`),
  asset: (id: string) => api.get<AdminAssetDetail>(`/admin/assets/${encodeURIComponent(id)}`),
  checkAssetHealth: (id: string) => api.post<{ checked: number; locations: Record<string, unknown> }>(`/admin/assets/${encodeURIComponent(id)}/check-health`),
  reconcileAsset: (id: string) => api.post<{ state: string; recoverability: string }>(`/admin/assets/${encodeURIComponent(id)}/reconcile`),
  restoreAsset: (id: string) => api.post<{ asset_id: string; job_id: string }>(`/admin/assets/${encodeURIComponent(id)}/restore`),
  addMapping: (trackId: string, body: Record<string, unknown>) =>
    api.post<{ source_mapping_id: string; created: boolean }>(`/admin/tracks/${encodeURIComponent(trackId)}/source-mappings`, body),
  tagPreview: (changes: { track_id: string; primary_tag: string; tags: string[] }[]) =>
    api.post<{ preview: { track_id: string; valid: boolean; primary_slug?: string; added?: string[] }[] }>('/admin/tags/bulk-preview', { changes }),
  tagApply: (changes: { track_id: string; primary_tag: string; tags: string[] }[]) =>
    api.post<{ applied: number; failures: { track_id: string; error: string }[] }>('/admin/tags/bulk-apply', { changes }),
  patchPolicy: (id: string, body: Record<string, unknown>) =>
    api.patch<{ scope_key: string; version: number; status: string }>(`/admin/rights/policies/${encodeURIComponent(id)}`, body),
  createPolicy: (body: Record<string, unknown>) => api.post<{ policy_id: string; version: number }>('/admin/rights/policies', body),
  cleanupPreview: () => api.post<{ removable: number; protected: number; locations: CleanupCandidate[] }>('/admin/storage/cleanup-preview'),
  cleanup: () => api.post<{ removed: number; protected: number; candidates: number }>('/admin/storage/cleanup'),
  audit: (limit = 50, offset = 0) =>
    api.get<{ entries: AuditEntry[]; total: number }>(`/admin/audit?limit=${limit}&offset=${offset}`),
  logs: (limit = 100) => api.get<{ entries: LogEntry[]; source: string; hint: string }>(`/admin/logs?limit=${limit}`),
  metricsSummary: (days = 30) => api.get<DashboardResponse['summary']>(`/admin/metrics/summary?days=${days}`),
  userDetail: (id: string) => api.get<AdminUserDetail>(`/admin/users/${encodeURIComponent(id)}`),
  telegramRoutes: () => api.get<{ routes: TelegramRoute[] }>('/admin/telegram/routes'),
  putTelegramRoutes: (routes: { route_id?: string; target_id: string; scope: string; priority: number; enabled: boolean }[]) =>
    api.put<{ routes: TelegramRoute[] }>('/admin/telegram/routes', { routes }),
  testTarget: (id: string) => api.post<{ sent: boolean; error_code?: string; detail?: string }>(`/admin/telegram/targets/${encodeURIComponent(id)}/test`),
  importReview: () => api.post<{ candidates: ImportCandidate[] }>('/admin/telegram/import-review'),
  targets: () => api.get<{ targets: TelegramTarget[] }>('/admin/telegram/targets'),
  // upload streams a licensed file; only the measured facts come back.
  ingestUpload: (trackId: string, profileId: string, file: File, onProgress?: (fraction: number) => void) => {
    const form = new FormData()
    form.set('track_id', trackId)
    form.set('profile_id', profileId)
    form.set('file', file, file.name)
    return api.upload<IngestResult>('/admin/ingest/uploads', form, onProgress)
  },
  bots: () => api.get<{ bots: TelegramBot[] }>('/admin/telegram/bots'),
  storeProfiles: (sourceID = '') => api.get<{ profiles: { profile_id: string; display_name: string; enabled: boolean; expected_container: string }[] }>(
    `/admin/profiles${sourceID ? `?source_id=${encodeURIComponent(sourceID)}` : ''}`,
  ),
  alacRepair: () =>
    api.get<{
      enabled: boolean
      url: string
      albums: { items?: { id: string; name: string; artist_name: string; release_date?: string; track_count?: number; state?: string; artwork?: { url?: string } }[] }
    }>('/admin/engine/alac-repair'),
  putAlacRepair: (enabled: boolean, url: string) => api.put<{ enabled: boolean; url: string }>('/admin/engine/alac-repair', { enabled, url }),
  repairAlacRecord: (kind: 'albums' | 'playlists', id: string, songId?: string) =>
    api.post<Record<string, unknown>>(`/admin/engine/library/${kind}/${encodeURIComponent(id)}/repair-alac`, songId ? { song_id: songId } : {}),
  cloudAccounts: () =>
    api.get<{ accounts: { id: string; name: string; region: string; enabled: boolean; apple_library: boolean; state: string; needs_login: boolean; default: boolean }[] }>(
      '/admin/cloud/accounts',
    ),
  cloudTracks: (accountId: string, uploadedOnly = false) =>
    api.get<{ tracks?: Record<string, unknown>[]; items?: Record<string, unknown>[] }>(
      `/admin/cloud/tracks?account_id=${encodeURIComponent(accountId)}${uploadedOnly ? '&uploaded_only=true' : ''}`,
    ),
  cloudEditTracks: (body: Record<string, unknown>) => api.patch<Record<string, unknown>>('/admin/cloud/tracks', body),
  cloudDeleteTracks: (body: Record<string, unknown>) => api.delete<Record<string, unknown>>('/admin/cloud/tracks', body),
  cloudUploadFile: (form: FormData, onProgress?: (fraction: number) => void) =>
    api.upload<Record<string, unknown>>('/admin/cloud/uploads/file', form, onProgress),
  cloudTransferPreview: (body: Record<string, unknown>) => api.post<Record<string, unknown>>('/admin/cloud/transfers/preview', body),
  cloudStartTransfer: (body: Record<string, unknown>) => api.post<Record<string, unknown>>('/admin/cloud/transfers', body),
  cloudJobs: (accountId?: string) =>
    api.get<{ jobs?: Record<string, unknown>[]; items?: Record<string, unknown>[] }>(
      `/admin/cloud/jobs${accountId ? `?account_id=${encodeURIComponent(accountId)}` : ''}`,
    ),
  cloudCancelJob: (jobId: string) => api.post<Record<string, unknown>>(`/admin/cloud/jobs/${encodeURIComponent(jobId)}/cancel`),
  cloudRetryJob: (jobId: string) => api.post<Record<string, unknown>>(`/admin/cloud/jobs/${encodeURIComponent(jobId)}/retry`),
  cloudDeleteJob: (jobId: string) => api.delete<void>(`/admin/cloud/jobs/${encodeURIComponent(jobId)}`),
}

export interface IngestResult {
  track_id: string
  profile_id: string
  source_mapping_id: string
  asset_id: string
  container: string
  codec: string
  mime_type: string
  bytes: number
  sha256: string
  duration_ms?: number
  recoverability: string
}

export interface AdminAsset {
  asset_id: string
  track_id: string
  profile_id: string
  title?: string
  artist?: string
  state: string
  recoverability: string
  container?: string
  codec?: string
  bytes?: number
  duration_ms?: number
  locations?: Record<string, unknown>
}

export interface AdminAssetDetail {
  asset: AdminAsset
  source_mapping: { source_id: string; source_kind: string; external_id: string } | null
  locations: Record<string, unknown>
  recoverable_now: boolean
}

export interface CleanupCandidate {
  location_id: string
  asset_id: string
  bytes: number
  available_until: string
}

export interface AuditEntry {
  actor_user_id: string
  action: string
  resource_type: string
  resource_id: string
  outcome: string
  created_at: string
}

export interface LogEntry {
  request_id: string
  method: string
  path: string
  status: number
  elapsed_ms: number
  at: string
}

export interface AdminUserDetail {
  user_id: string
  username: string
  role: string
  status: string
  limits: { daily_request_limit: number; max_active_requests: number; max_batch_tracks: number }
  active_requests: number
  telegram_links: { link_id: string; bot_id: string; consented_at: string }[]
}

export interface TelegramRoute {
  route_id: string
  target_id: string
  scope: string
  priority: number
  enabled: boolean
  chat_id?: string
  bot_id?: string
}

export interface TelegramTarget {
  target_id: string
  bot_id: string
  chat_id: string
  chat_type: string
  display_name: string
  enabled: boolean
}

export interface TelegramBot {
  bot_id: string
  username: string
  display_name: string
  status: string
  enabled: boolean
  update_mode: string
}

export interface ImportCandidate {
  asset_id: string
  bot_id: string
  chat_id: string
  message_id: number
  health: string
  eligible: boolean
  reason: string
}

export interface DashboardResponse {
  summary: {
    window_days: number
    total_requests: number
    resolution_counts: Record<string, number>
    requests_by_state: Record<string, number>
    jobs_by_state: Record<string, number>
    deliveries_by_state: Record<string, number>
    unique_acquisitions: number
    joined_requests: number
    cache_hits: number
    delivery_fallbacks: number
    rate_limit_events: number
    error_events: number
    bytes_delivered: number
    telemetry_coverage: string
    daily: { day: string; requests: number; acquisitions: number; cache_hits: number; errors: number }[]
  }
  queue_depth: Record<string, number>
  staging_bytes: number
  staging_locations: number
  library_bytes: number
  library_locations: number
  maintenance: MaintenanceState
}

export interface AdminJob {
  job_id: string
  track_id: string
  title: string
  artist: string
  profile_id: string
  state: string
  sponsor: string
  watchers: number
  attempt_count: number
  max_attempts: number
  next_attempt_at: string
  last_error_code: string
  paused_reason: string
}

export interface AdminUser {
  user_id: string
  username: string
  role: string
  status: string
  created_at: string
  limits: { daily_request_limit: number; max_active_requests: number; max_batch_tracks: number }
}

// Mirrors the server's StoragePolicyRow JSON (snake_case).
export interface StoragePolicy {
  preset: string
  capabilities: string[]
  allow_fallback: boolean
  fallback_consent_required: boolean
  ephemeral_ttl_seconds: number
  grant_ttl_seconds: number
  library_enabled: boolean
  library_retention_days: number
  version: number
  updated_by: string
  updated_at: string
}

export interface StorageUsage {
  ephemeral: { count: number; bytes: number }
  library: { count: number; bytes: number }
  staging_reserved_bytes: number
}

/** The rate-limit policy contract (`internal/limits.Policy`). */
export interface ProviderPolicy {
  policy_id?: string
  scope_id?: string
  mode?: 'fixed' | 'adaptive'
  daily_budget?: number
  window_seconds?: number
  min_interval_seconds?: number
  fixed_cooldown_seconds?: number
  transient_base_wait_seconds?: number
  transient_max_wait_seconds?: number
  success_hold_down_seconds?: number
  max_concurrent?: number
  max_attempts?: number
  version?: number
}

export interface ProviderRuleEvent {
  provider_id: string
  outcome: string
  http_status: number
  safe_error_code: string
  requested_at: string
  retry_after_ms?: number
  cooldown_until?: string
}

export interface ProvidersResponse {
  providers: {
    provider_id: string
    enabled: boolean
    policy: ProviderPolicy
    next_allowed_at: string
    cooldown_until: string
    paused_reason: string
    used_budget: number
    remaining_budget: number
    configured_budget: number
    telemetry_coverage: string
  }[]
  events: ProviderRuleEvent[]
}

export interface MaintenanceState {
  mode: string
  reason_public: string
  reason_private: string
  set_by: string
  since: string
  until?: string | null
  version: number
}

export interface BackupRun {
  backup_id: string
  kind: string
  state: string
  checksum: string
  bytes: number
  created_at: string
  finished_at?: string
}

export interface RestoreReport {
  backup_id: string
  ok: boolean
  checksum_match: boolean
  schema_version: number
  foreign_keys_ok: boolean
  integrity_ok: boolean
  tables: Record<string, number>
  warnings: string[] | null
}

export interface RightsPolicy {
  id: string
  scope_key: string
  version: number
  status: string
  allowed_web: boolean
  allowed_telegram: boolean
  allow_local_library_retention: boolean
  allow_remote_retention: boolean
  /** Whether an anonymous visitor may download this. Separate from member rights. */
  allow_guest_download: boolean
  expires_at?: string | null
}

export interface AdminTrack {
  track_id: string
  title: string
  artist: string
  album: string
  tags: string[]
  rights_mapped: boolean
}

export interface AdminDelivery {
  delivery_id: string
  request_id: string
  kind: string
  state: string
  attempt_count: number
  last_error_code: string
}

export const telegramApi = {
  bots: () => api.get<{ bots: TelegramBot[] }>('/admin/telegram/bots'),
  createBot: (token: string, displayName: string, apiMode = 'cloud') =>
    api.post<TelegramBot>('/admin/telegram/bots', { token, display_name: displayName, api_mode: apiMode }),
  patchBot: (id: string, patch: { enabled?: boolean; status?: string }) => api.patch(`/admin/telegram/bots/${id}`, patch),
  rotate: (id: string, token: string) => api.post(`/admin/telegram/bots/${id}/rotate-token`, { token }),
  targets: () => api.get<{ targets: TelegramTarget[] }>('/admin/telegram/targets'),
  createTarget: (botId: string, chatId: string, scope: string, route: boolean) =>
    api.post<TelegramTarget>('/admin/telegram/targets', { bot_id: botId, chat_id: chatId, rights_scope: scope, route }),
  verifyTarget: (id: string) => api.post<{ verified: boolean; error_code: string }>(`/admin/telegram/targets/${id}/verify`),
}

export interface TelegramBot {
  bot_id: string
  telegram_bot_user_id: number
  username: string
  display_name: string
  api_mode: string
  update_mode: string
  status: string
  enabled: boolean
  last_validated_at?: string
}

export interface TelegramTarget {
  target_id: string
  bot_id: string
  chat_id: string
  chat_type: string
  display_name: string
  purpose: string
  enabled: boolean
  rights_scope: string
  last_verified_at?: string
  last_error_code?: string
}

export interface RemoteStoreStatus {
  enabled: boolean
  endpoint: string
  bucket: string
  region: string
  reachable?: boolean
  objects?: number
  bytes?: number
  error_code?: string
}
