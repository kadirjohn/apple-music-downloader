import { requestsApi } from '../api/endpoints'
import { ApiError, type RequestSnapshot } from '../api/client'
import { GuestError, guestApi, guestMessage, type GuestRequest } from '../api/guest'
import { onRequestsChanged } from '../api/live'
import { TransferError } from './transfer'

/** What is needed to ask for a track and to recognise its file later. */
export interface Wanted {
  trackId: string
  profileId: string
  title: string
  artist: string
  album?: string
  format?: string
  /** Same-origin artwork endpoint, used to persist an offline cover in IndexedDB. */
  artworkUrl?: string
  /** The server's opaque version of the file. Members are not given one. */
  revision?: string
  /** The file's size, once it has been prepared. */
  bytes?: number
}

/** One request, in the same words whoever asked for it. */
export interface Remote extends Wanted {
  id: string
  /** `gone`: nothing is left to do with it here (cancelled, expired, sent elsewhere). */
  phase: 'queued' | 'preparing' | 'ready' | 'failed' | 'gone'
  /** Waiting for something other than its turn: a cooldown, a retry, a pause. */
  held?: boolean
  position?: number
  etaSeconds?: number
  /** 0–1 live server-side acquisition progress while `phase` is `preparing`. */
  progress?: number
  progressStage?: string
  expiresInSeconds?: number
  sha256?: string
}

/** The two ways of getting a file, as a visitor and as a member, behind one shape. */
export interface Backend {
  kind: 'guest' | 'member'
  list(): Promise<Remote[]>
  create(wanted: Wanted, idempotencyKey: string): Promise<Remote>
  cancel(id: string): Promise<unknown>
  /** A single-use address for the file. */
  grant(id: string): Promise<{ url: string }>
  /** How often to look while something is being prepared. */
  pollMs: number
  /** Called back when the server says something changed, where it can. */
  watch?(fn: () => void): () => void
}

function fromGuest(r: GuestRequest): Remote {
  return {
    id: r.request_id,
    trackId: r.track_id,
    profileId: r.profile_id ?? '',
    revision: r.revision,
    title: r.title ?? 'Parça',
    artist: r.artist ?? '',
    album: r.album,
    format: r.profile,
    artworkUrl: `/api/platform/v1/guest/tracks/${encodeURIComponent(r.track_id)}/artwork`,
    phase:
      r.state === 'processing'
        ? 'preparing'
        : r.state === 'queued' || r.state === 'ready' || r.state === 'failed'
          ? r.state
          : 'gone',
    position: r.queue_position,
    etaSeconds: r.eta_seconds,
    progress: r.progress,
    progressStage: r.progress_stage,
    expiresInSeconds: r.expires_in_seconds,
    bytes: r.file?.bytes,
    sha256: r.file?.sha256,
  }
}

export function fromMember(r: RequestSnapshot): Remote {
  const reachable = Boolean(r.availability?.grant_endpoint)
  return {
    id: r.request_id,
    trackId: r.track_id,
    profileId: r.profile_id ?? '',
    title: r.title ?? 'Parça',
    artist: r.artist ?? '',
    artworkUrl: `/api/platform/v1/catalog/tracks/${encodeURIComponent(r.track_id)}/artwork`,
    phase: reachable
      ? 'ready'
      : r.state === 'processing'
        ? 'preparing'
        : r.state === 'queued' || r.state === 'waiting'
          ? 'queued'
          : r.state === 'failed' || r.state === 'denied'
            ? 'failed'
            : 'gone',
    held: r.waiting_reason !== undefined && r.waiting_reason !== 'queue',
    position: r.queue_position ?? undefined,
    etaSeconds: r.eta?.high_seconds,
    progress: r.progress,
    progressStage: r.progress_stage,
    bytes: r.bytes,
  }
}

export const guestBackend: Backend = {
  kind: 'guest',
  list: async () => (await guestApi.list()).map(fromGuest),
  create: async (w, key) => fromGuest(await guestApi.create(w.trackId, w.profileId, key)),
  cancel: guestApi.cancel,
  grant: guestApi.grant,
  pollMs: 1000,
}

export const memberBackend: Backend = {
  kind: 'member',
  list: async () =>
    (await requestsApi.list('queued,waiting,processing,ready,delivering,failed')).requests
      // A request for Telegram is delivered there; this device has nothing to wait for.
      .filter((r) => r.delivery_preference !== 'telegram_first')
      .map(fromMember),
  create: async (w, key) => {
    const made = fromMember(await requestsApi.create(w.trackId, w.profileId, 'web_download', true, key))
    return { ...w, ...made, title: w.title, artist: w.artist, bytes: made.bytes ?? w.bytes }
  },
  cancel: requestsApi.cancel,
  grant: requestsApi.grant,
  // Only while something is waiting: the event stream carries no preparation stages.
  pollMs: 1500,
  watch: onRequestsChanged,
}

/** The sentence for a failed step. Codes never reach the screen. */
export function explain(err: unknown): string {
  if (err instanceof GuestError) return guestMessage(err.code)
  if (err instanceof ApiError) return err.message
  if (err instanceof TransferError) {
    return err.code === 'incomplete' || err.code === 'download_failed'
      ? 'Dosya yarıda kaldı. Yeniden deneyin.'
      : guestMessage(err.code)
  }
  return 'Sunucuya ulaşılamadı. Bağlantınızı kontrol edin.'
}
