import { useCallback, useEffect, useState } from 'react'
import { Link } from 'react-router-dom'
import { ApiError, type RequestSnapshot } from '../api/client'
import { requestsApi } from '../api/endpoints'
import { connect } from '../api/events'
import {
  Art,
  Empty,
  ErrorBanner,
  expiresIn,
  formatDuration,
  Notice,
  relativeTime,
  resolutionLabel,
  Skeleton,
  StateBadge,
} from '../components/ui'
import { IconClock, IconDownload, IconRefresh, IconSend, IconX } from '../components/icons'

const TABS: { key: string; label: string; states: string }[] = [
  { key: 'active', label: 'Aktif', states: 'queued,waiting,processing,ready,delivering,needs_review' },
  { key: 'done', label: 'Tamamlanan', states: 'fulfilled' },
  { key: 'failed', label: 'Başarısız', states: 'failed,denied' },
  { key: 'cancelled', label: 'İptal', states: 'cancelled' },
]

const CANCELLABLE = ['queued', 'waiting', 'processing', 'ready', 'delivering', 'needs_review']

export function MyRequests() {
  const [tab, setTab] = useState(TABS[0])
  const [items, setItems] = useState<RequestSnapshot[] | null>(null)
  const [error, setError] = useState('')
  const [notice, setNotice] = useState('')
  const [live, setLive] = useState(false)
  const [busyId, setBusyId] = useState('')

  const load = useCallback(async () => {
    try {
      const res = await requestsApi.list(tab.states)
      setItems(res.requests)
      setError('')
    } catch (err) {
      setError(err instanceof ApiError ? err.message : 'Talepler yüklenemedi.')
    }
  }, [tab.states])

  useEffect(() => {
    setItems(null)
    load()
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

  async function withBusy(id: string, fn: () => Promise<void>) {
    setBusyId(id)
    setError('')
    try {
      await fn()
    } finally {
      setBusyId('')
    }
  }

  async function download(id: string) {
    await withBusy(id, async () => {
      try {
        const grant = await requestsApi.grant(id)
        window.location.assign(grant.url)
      } catch (err) {
        setError(err instanceof ApiError ? err.message : 'İndirme bağlantısı alınamadı.')
      }
    })
  }

  async function cancel(id: string) {
    await withBusy(id, async () => {
      try {
        await requestsApi.cancel(id)
        setNotice('Talep iptal edildi.')
        load()
      } catch (err) {
        setError(err instanceof ApiError ? err.message : 'İptal edilemedi.')
      }
    })
  }

  async function fallback(id: string) {
    await withBusy(id, async () => {
      try {
        const res = await requestsApi.fallback(id)
        setNotice(
          res.ready
            ? 'Web indirmesi hazır.'
            : res.needs_acquisition
              ? 'Web için yeniden hazırlanıyor.'
              : 'Web alternatifi şu anda kullanılamıyor.',
        )
        load()
      } catch (err) {
        setError(err instanceof ApiError ? err.message : 'Web alternatifi başlatılamadı.')
      }
    })
  }

  async function retry(id: string) {
    await withBusy(id, async () => {
      try {
        await requestsApi.retry(id)
        setNotice('Talep yeniden sıraya alındı.')
        load()
      } catch (err) {
        setError(err instanceof ApiError ? err.message : 'Yeniden denenemedi.')
      }
    })
  }

  return (
    <div className="stack">
      <div className="page-title">
        <h1>Taleplerim</h1>
        {live && (
          <span className="badge ok" title="Canlı güncellemeler açık">
            <span className="dot live" />
            canlı
          </span>
        )}
      </div>

      <div className="tabs" role="tablist">
        {TABS.map((t) => (
          <button
            key={t.key}
            role="tab"
            aria-selected={tab.key === t.key}
            className={tab.key === t.key ? 'active' : ''}
            onClick={() => setTab(t)}
          >
            {t.label}
          </button>
        ))}
      </div>

      {error && <ErrorBanner message={error} onRetry={load} />}
      {notice && <Notice message={notice} />}
      {!items && <Skeleton lines={4} />}

      {items && items.length === 0 && (
        <Empty
          title={
            tab.key === 'active'
              ? 'Şu anda bekleyen talep yok'
              : tab.key === 'done'
                ? 'Henüz tamamlanan talep yok'
                : 'Bu listede kayıt yok'
          }
          hint={tab.key === 'active' ? 'Katalogdan bir parça seçerek yeni talep oluşturabilirsiniz.' : undefined}
          action={
            tab.key === 'active' ? (
              <Link to="/">
                <button className="primary">Parça bul</button>
              </Link>
            ) : undefined
          }
        />
      )}

      {items && items.length > 0 && (
        <div className="card card-tight">
          <div className="list">
            {items.map((r) => {
              const waiting = typeof r.queue_position === 'number' && r.queue_position > 0
              const busy = busyId === r.request_id
              // The server reports every mode it can actually serve right now — an
              // ephemeral file, a persistent library copy or a prepared Telegram
              // delivery. Gating on one literic mode hid the button for the others,
              // so follow the server and offer whichever file exists.
              const canDownload = Boolean(r.availability?.grant_endpoint)
              // A ready request whose file has been cleaned up (ephemeral TTL elapsed,
              // library copy purged) is not a failure — the asset is still known and can
              // be prepared again. Saying only "İptal" leaves the user stuck.
              const expired = r.state === 'ready' && !canDownload
              const canFallback =
                r.delivery_preference === 'telegram_first' &&
                !canDownload &&
                !['fulfilled', 'cancelled', 'failed', 'denied'].includes(r.state)
              return (
                <div
                  key={r.request_id}
                  className="list-item"
                  style={{ alignItems: 'flex-start', padding: 'var(--s-3) var(--s-2)' }}
                >
                  <Art text={r.title ?? '?'} />
                  <div className="grow stack-sm" style={{ minWidth: 0 }}>
                    <div className="row-between" style={{ gap: 'var(--s-2)' }}>
                      <Link to={`/tracks/${r.track_id}`} className="truncate" style={{ fontWeight: 600 }}>
                        {r.title ?? r.track_id}
                      </Link>

                      <StateBadge state={r.state} />
                    </div>
                    <div className="small muted truncate">
                      {r.artist} · {resolutionLabel(r.resolution_kind)} · {relativeTime(r.created_at)}
                    </div>

                    {waiting && (
                      <div className="row small muted" style={{ gap: 'var(--s-2)' }}>
                        <IconClock size={14} />
                        <span>
                          Sırada {r.queue_position}. sırada
                          {r.eta
                            ? ` · tahmini ${formatDuration(r.eta.low_seconds)}–${formatDuration(r.eta.high_seconds)}`
                            : ''}
                        </span>
                        {r.waiting_reason && r.waiting_reason !== 'queue' && (
                          <span className="badge warn">
                            {r.waiting_reason === 'provider_cooldown'
                              ? 'Sağlayıcı beklemede'
                              : r.waiting_reason === 'retry_wait'
                                ? 'Yeniden deneme bekleniyor'
                                : 'Duraklatıldı'}
                          </span>
                        )}
                      </div>
                    )}
                    {r.availability?.available_until && (
                      <div className="small faint">
                        Dosya sunucuda {expiresIn(r.availability.available_until)} daha kalacak
                      </div>
                    )}

                    <div className="row" style={{ gap: 'var(--s-2)', marginTop: 'var(--s-1)' }}>
                      {canDownload && (
                        <button className="primary sm" disabled={busy} onClick={() => download(r.request_id)}>
                          {busy ? <span className="spinner" /> : <IconDownload size={14} />}
                          İndir
                        </button>
                      )}
                      {canFallback && (
                        <button className="sm" disabled={busy} onClick={() => fallback(r.request_id)}>
                          <IconSend size={14} />
                          Web alternatifi
                        </button>
                      )}
                      {expired && (
                      <>
                        <span className="small faint">Dosya artık sunucuda değil.</span>
                        <Link to={`/tracks/${r.track_id}`}>
                          <button className="sm">
                            <IconRefresh size={14} />
                            Yeniden hazırla
                          </button>
                        </Link>
                      </>
                    )}
                    {['failed', 'denied'].includes(r.state) && (
                        <button className="sm" disabled={busy} onClick={() => retry(r.request_id)}>
                          <IconRefresh size={14} />
                          Yeniden dene
                        </button>
                      )}
                      {CANCELLABLE.includes(r.state) && (
                        <button
                          className="danger sm"
                          disabled={busy}
                          onClick={() => cancel(r.request_id)}
                          aria-label="Talebi iptal et"
                        >
                          <IconX size={14} />
                          İptal
                        </button>
                      )}
                    </div>
                  </div>
                </div>
              )
            })}
          </div>
        </div>
      )}
    </div>
  )
}
