import { useCallback, useEffect, useState } from 'react'
import { Link } from 'react-router-dom'
import { GlassTabs } from '@/components/liquid-glass/glass-tabs'
import { ApiError, type RequestSnapshot } from '../api/client'
import { requestsApi } from '../api/endpoints'
import { useRequestsChanged } from '../api/live'
import { Button } from '../components/Button'
import { Cover } from '../components/Cover'
import { IconDownload, IconRefresh, IconX } from '../components/icons'
import { inform, notify } from '../components/notify'
import { Empty, ErrorBanner, StateBadge, TrackListSkeleton, expiresIn, relativeTime, roughly, resolutionLabel } from '../components/ui'
import { fromMember } from '../downloads/backends'
import { levelOf, progressLine } from '../downloads/DownloadButton'
import { useDownloads } from '../downloads/DownloadsProvider'

const TABS = [
  { value: 'active', label: 'Aktif', states: 'queued,waiting,processing,ready,delivering,needs_review', empty: 'Şu anda bekleyen talep yok' },
  { value: 'done', label: 'Tamamlanan', states: 'fulfilled', empty: 'Henüz tamamlanan talep yok' },
  { value: 'failed', label: 'Başarısız', states: 'failed,denied', empty: 'Başarısız talep yok' },
  { value: 'cancelled', label: 'İptal', states: 'cancelled', empty: 'İptal edilen talep yok' },
] as const

type Tab = (typeof TABS)[number]['value']

const CANCELLABLE = ['queued', 'waiting', 'processing', 'ready', 'delivering', 'needs_review']
const FINISHED = ['fulfilled', 'cancelled', 'failed', 'denied']

const WAITING: Record<string, string> = {
  provider_cooldown: 'Sağlayıcı beklemede',
  retry_wait: 'Yeniden deneme bekleniyor',
}

export function MyRequests() {
  const [tab, setTab] = useState<Tab>('active')
  const [items, setItems] = useState<RequestSnapshot[] | null>(null)
  const [error, setError] = useState('')
  const [busyId, setBusyId] = useState('')
  const { states, empty } = TABS.find((t) => t.value === tab) ?? TABS[0]

  const load = useCallback(async () => {
    try {
      const res = await requestsApi.list(states)
      setItems(res.requests)
      setError('')
    } catch (err) {
      setError(err instanceof ApiError ? err.message : 'Talepler yüklenemedi.')
    }
  }, [states])

  useEffect(() => {
    setItems(null)
    void load()
  }, [load])
  const live = useRequestsChanged(() => void load())

  async function act(id: string, fn: () => Promise<string>, failed: string) {
    setBusyId(id)
    setError('')
    try {
      notify(await fn())
      void load()
    } catch (err) {
      setError(err instanceof ApiError ? err.message : failed)
    } finally {
      setBusyId('')
    }
  }

  const cancel = (id: string) => act(id, () => requestsApi.cancel(id).then(() => 'Talep iptal edildi'), 'İptal edilemedi.')
  const retry = (id: string) => act(id, () => requestsApi.retry(id).then(() => 'Talep yeniden sıraya alındı'), 'Yeniden denenemedi.')

  async function fallback(id: string) {
    setBusyId(id)
    setError('')
    try {
      const res = await requestsApi.fallback(id)
      if (res.ready) notify('Web indirmesi hazır')
      else if (res.needs_acquisition) inform('Web için yeniden hazırlanıyor')
      else inform('Web indirmesi şu anda kullanılamıyor')
      void load()
    } catch (err) {
      setError(err instanceof ApiError ? err.message : 'Web indirmesi başlatılamadı.')
    } finally {
      setBusyId('')
    }
  }

  return (
    <>
      <div className="page-title">
        <h1>Taleplerim</h1>
        {live && (
          <span className="badge ok" title="Değişiklikler kendiliğinden gelir">
            <span className="dot" />
            canlı
          </span>
        )}
      </div>

      <div className="stack">
        <div style={{ overflowX: 'auto', scrollbarWidth: 'none' }}>
          <GlassTabs<Tab> aria-label="Talep durumu" size="lg" value={tab} onValueChange={setTab} options={TABS} />
        </div>

        {error && <ErrorBanner message={error} onRetry={() => void load()} />}
        {!items && !error && <TrackListSkeleton rows={4} />}

        {items && items.length === 0 && (
          <Empty
            title={empty}
            hint={tab === 'active' ? 'Bir parça seçin; dosya hazır olunca kendiliğinden iner.' : undefined}
            action={
              tab === 'active' ? (
                <Button variant="primary" asChild>
                  <Link to="/">Parça bul</Link>
                </Button>
              ) : undefined
            }
          />
        )}

        {items && items.length > 0 && (
          <div className="card card-tight list arrive">
            {items.map((r) => (
              <Row
                key={r.request_id}
                r={r}
                busy={busyId === r.request_id}
                onCancel={() => void cancel(r.request_id)}
                onRetry={() => void retry(r.request_id)}
                onFallback={() => void fallback(r.request_id)}
              />
            ))}
          </div>
        )}
      </div>
    </>
  )
}

function Row({ r, busy, onCancel, onRetry, onFallback }: { r: RequestSnapshot; busy: boolean; onCancel: () => void; onRetry: () => void; onFallback: () => void }) {
  const { items, collect } = useDownloads()
  const item = items.find((d) => d.id === r.request_id)
  const receiving = item?.stage === 'connecting' || item?.stage === 'receiving' || item?.stage === 'saving'
  const settled = item?.stage === 'done'
  // The server says what it can serve right now, whatever the mode; follow it.
  const canDownload = Boolean(r.availability?.grant_endpoint)
  // Its file was cleaned up. That is not a failure: the track can be prepared again.
  const expired = r.state === 'ready' && !canDownload
  const canFallback = r.delivery_preference === 'telegram_first' && !canDownload && !FINISHED.includes(r.state)
  const waiting = r.waiting_reason && r.waiting_reason !== 'queue' ? (WAITING[r.waiting_reason] ?? 'Duraklatıldı') : ''

  const line = receiving || item?.stage === 'handed_off'
    ? progressLine(item)
    : r.queue_position
      ? `Sırada ${r.queue_position}.${r.eta ? ` · yaklaşık ${roughly(r.eta.high_seconds)}` : ''}`
      : expired
        ? 'Dosya artık sunucuda değil.'
        : r.availability?.available_until
          ? `Sunucuda ${expiresIn(r.availability.available_until)} daha kalır`
          : ''

  return (
    <div className="list-item">
      <Cover title={r.title ?? '?'} level={receiving || settled ? levelOf(item) : undefined} settled={settled} />
      <div className="grow">
        <div className="row" style={{ gap: 'var(--s-1) var(--s-2)' }}>
          <Link to={`/tracks/${r.track_id}`} className="truncate" style={{ fontWeight: 650, color: 'var(--text)' }}>
            {r.title ?? r.track_id}
          </Link>
          <StateBadge state={r.state} />
          {waiting && <span className="badge warn">{waiting}</span>}
        </div>
        <div className="small muted truncate">
          {[r.artist, resolutionLabel(r.resolution_kind), relativeTime(r.created_at)].filter(Boolean).join(' · ')}
        </div>
        {line && <div className="small faint">{line}</div>}
      </div>
      <div className="actions">
        {canDownload && (
          <Button size="sm" icon={<IconDownload size={15} />} busy={receiving} disabled={busy || receiving} aria-label="İndir" title="İndir" onClick={() => void collect(fromMember(r))}>
            <span className="label">İndir</span>
          </Button>
        )}
        {canFallback && (
          <Button size="sm" disabled={busy} onClick={onFallback}>
            Web’den al
          </Button>
        )}
        {expired && (
          <Link to={`/tracks/${r.track_id}`} className="btn sm">
            <IconRefresh size={15} />
            Yeniden hazırla
          </Link>
        )}
        {(r.state === 'failed' || r.state === 'denied') && (
          <Button size="sm" icon={<IconRefresh size={15} />} disabled={busy} onClick={onRetry}>
            Yeniden dene
          </Button>
        )}
        {CANCELLABLE.includes(r.state) && (
          <Button size="sm" variant="ghost" iconOnly icon={<IconX size={16} />} disabled={busy} onClick={onCancel} aria-label="Talebi iptal et" title="Talebi iptal et" />
        )}
      </div>
    </div>
  )
}
