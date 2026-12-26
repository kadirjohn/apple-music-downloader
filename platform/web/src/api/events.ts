// Event-stream client.
//
// The server owns a durable ledger: a reconnect with the last seen id replays
// everything missed, so this hook never needs to reconcile state on its own. When
// the stream is unavailable (proxy hiccup, offline tab) it degrades to bounded
// polling instead of failing.

export interface StreamEvent {
  id: number
  type: string
  data: Record<string, unknown>
}

export interface SubscribeOptions {
  /** Called for every event, in ledger order. */
  onEvent: (ev: StreamEvent) => void
  /** Called when the stream reconnects after a gap, so callers can refetch state. */
  onResync?: () => void
  /** Called whenever the stream opens (true) or drops (false). */
  onOpen?: (open: boolean) => void
  /** Fallback poll interval when SSE is unavailable (ms). Default 5000. */
  pollIntervalMs?: number
  /** The polling fallback, used when SSE cannot connect. */
  fallback?: () => void
}

// connect opens the stream and keeps it open, reconnecting with the last id.
// Returns a disposer.
export function connect(opts: SubscribeOptions): () => void {
  let lastId = 0
  let closed = false
  let source: EventSource | null = null
  let pollTimer: number | undefined
  let retry = 0
  let sawEvent = false

  const startPolling = () => {
    if (pollTimer !== undefined || !opts.fallback) return
    const interval = opts.pollIntervalMs ?? 5000
    pollTimer = window.setInterval(() => opts.fallback?.(), interval)
  }
  const stopPolling = () => {
    if (pollTimer !== undefined) {
      window.clearInterval(pollTimer)
      pollTimer = undefined
    }
  }

  const handle = (type: string) => (ev: MessageEvent) => {
    const id = Number(ev.lastEventId)
    if (Number.isFinite(id) && id > 0) {
      // A jump means events were missed while disconnected: tell the caller to
      // refetch, because per-event deltas may be stale.
      if (sawEvent && id > lastId + 1 && opts.onResync) opts.onResync()
      lastId = id
    }
    sawEvent = true
    let data: Record<string, unknown> = {}
    try {
      data = ev.data ? (JSON.parse(ev.data) as Record<string, unknown>) : {}
    } catch {
      // A malformed frame is dropped rather than breaking the stream.
      return
    }
    opts.onEvent({ id, type, data })
  }

  const open = () => {
    if (closed) return
    const url = lastId > 0 ? `/api/platform/v1/events?cursor=${lastId}` : '/api/platform/v1/events'
    source = new EventSource(url, { withCredentials: true })

    source.onopen = () => {
      retry = 0
      stopPolling()
      opts.onOpen?.(true)
    }
    // The server names its events; listen for each type the platform emits.
    for (const type of EVENT_TYPES) {
      source.addEventListener(type, handle(type) as EventListener)
    }
    source.onmessage = handle('message')
    source.onerror = () => {
      source?.close()
      source = null
      if (closed) return
      opts.onOpen?.(false)
      // Back off, then fall back to polling so the UI stays correct if the stream is
      // blocked (some proxies buffer event streams).
      retry++
      const delay = Math.min(30_000, 1000 * 2 ** Math.min(retry, 5))
      if (retry >= 3) startPolling()
      window.setTimeout(open, delay)
    }
  }

  open()
  return () => {
    closed = true
    source?.close()
    stopPolling()
  }
}

// EVENT_TYPES mirrors the event names the backend emits.
export const EVENT_TYPES = [
  'request_created',
  'request_joined_job',
  'request_cache_hit',
  'request_updated',
  'queue_position_changed',
  'job_state_changed',
  'provider_cooldown_changed',
  'delivery_updated',
  'delivery_fallback_offered',
  'fallback_ready',
  'asset_location_health_changed',
  'maintenance_changed',
  'download_grant_expired',
] as const
