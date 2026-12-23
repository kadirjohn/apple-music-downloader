import { useCallback, useEffect, useState } from 'react'
import { Link } from 'react-router-dom'
import { ApiError, type RequestSnapshot } from '../api/client'
import { requestsApi } from '../api/endpoints'
import { connect } from '../api/events'
import { Empty, ErrorBanner, formatDuration, Skeleton, StateBadge } from '../components/ui'

const TABS: { key: string; label: string; states: string }[] = [
  { key: 'active', label: 'Aktif', states: 'queued,waiting,processing,ready,delivering,needs_review' },
  { key: 'done', label: 'Tamamlanan', states: 'fulfilled' },
  { key: 'failed', label: 'Hata', states: 'failed,denied' },
  { key: 'cancelled', label: 'İptal', states: 'cancelled' },
]

export function MyRequests() {
  const [tab, setTab] = useState(TABS[0])
  const [items, setItems] = useState<RequestSnapshot[] | null>(null)
  const [error, setError] = useState('')
  const [notice, setNotice] = useState('')
  const [live, setLive] = useState(false)

  const load = useCallback(async () => {
    try {
      const res = await requestsApi.list(tab.states)
      setItems(res.requests)
    } catch (err) {
      setError(err instanceof ApiError ? err.message : 'Talepler yüklenemedi.')
    }
  }, [tab.states])

  useEffect(() => {
    setItems(null)
    load()
    // Server push: each state change arrives as an event and triggers a refetch.
    // If the stream is unavailable the client falls back to bounded polling, so the
    // page stays correct either way.
    setLive(false)
    const disconnect = connect({
      onEvent: (ev) => {
        setLive(true)
        if (
          ev.type === 'request_updated' ||
          ev.type === 'fallback_ready' ||
          ev.type === 'request_created' ||
          ev.type === 'delivery_updated'
        ) {
          load()
        }
      },
      onResync: load,
      pollIntervalMs: 5000,
      fallback: load,
    })
    return disconnect
  }, [load])

  async function download(id: string) {
    try {
      const grant = await requestsApi.grant(id)
      // Same-origin navigation carries the session cookie to the download route.
      window.location.assign(grant.url)
    } catch (err) {
      setError(err instanceof ApiError ? err.message : 'İndirme bağlantısı alınamadı.')
    }
  }

  async function cancel(id: string) {
    try {
      await requestsApi.cancel(id)
      setNotice('Talep iptal edildi.')
      load()
    } catch (err) {
      setError(err instanceof ApiError ? err.message : 'İptal edilemedi.')
    }
  }

  async function fallback(id: string) {
    try {
      const res = await requestsApi.fallback(id)
      setNotice(res.ready ? 'Web indirmesi hazır.' : res.needs_acquisition ? 'Web için yeniden hazırlanıyor.' : 'Web alternatifi şu anda kullanılamıyor.')
      load()
    } catch (err) {
      setError(err instanceof ApiError ? err.message : 'Fallback başlatılamadı.')
    }
  }

  return (
    <div className="stack">
      <div className="row">
        <h1 style={{ margin: 0 }}>Taleplerim</h1>
        {live && <span className="badge ok" title="Canlı güncellemeler açık">canlı</span>}
      </div>
      <div className="tabs">
        {TABS.map((t) => (
          <button key={t.key} className={tab.key === t.key ? 'active' : ''} onClick={() => setTab(t)}>
            {t.label}
          </button>
        ))}
      </div>
      {error && <ErrorBanner message={error} />}
      {notice && <div className="banner info">{notice}</div>}
      {!items && <Skeleton lines={4} />}
      {items && items.length === 0 && <Empty title="Bu sekmede talep yok." />}
      {items && items.length > 0 && (
        <div className="card">
          {items.map((r) => (
            <div key={r.request_id} className="list-item">
              <div>
                <Link to={`/tracks/${r.track_id}`}>
                  <strong>{r.title ?? r.track_id}</strong>
                </Link>
                <div className="muted small">{r.artist}</div>
                <div className="small muted">
                  {r.resolution_kind} · {new Date(r.created_at).toLocaleString('tr-TR')}
                </div>
              </div>
              <div className="row">
                <StateBadge state={r.state} />
                {typeof r.queue_position === 'number' && r.queue_position > 0 && (
                  <span className="small muted">
                    Sıran ~{r.queue_position}
                    {r.eta ? ` · ${formatDuration(r.eta.low_seconds)}–${formatDuration(r.eta.high_seconds)}` : ''}
                  </span>
                )}
                {r.availability?.available_until && (
                  <span className="small muted">Erişim: {new Date(r.availability.available_until).toLocaleTimeString('tr-TR')}</span>
                )}
                {r.state === 'ready' && r.active_delivery_mode === 'local_ephemeral' && (
                  <button className="primary" onClick={() => download(r.request_id)}>
                    İndir
                  </button>
                )}
                {r.delivery_preference === 'telegram_first' && r.state !== 'fulfilled' && r.state !== 'cancelled' && (
                  <button onClick={() => fallback(r.request_id)}>Web alternatifi</button>
                )}
                {!['fulfilled', 'cancelled', 'failed', 'denied'].includes(r.state) && (
                  <button className="danger" onClick={() => cancel(r.request_id)}>
                    İptal
                  </button>
                )}
              </div>
            </div>
          ))}
        </div>
      )}
    </div>
  )
}
