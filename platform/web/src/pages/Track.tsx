import { useEffect, useState } from 'react'
import { useNavigate, useParams } from 'react-router-dom'
import { ApiError, type TrackDetail } from '../api/client'
import { catalogApi, requestsApi } from '../api/endpoints'
import { Art, clockDuration, ErrorBanner, Skeleton, StateBadge, TagList, formatBytes } from '../components/ui'
import { IconCheck, IconDownload, IconSend } from '../components/icons'

type Preference = 'telegram_first' | 'web_download'

export function Track() {
  const { trackId } = useParams<{ trackId: string }>()
  const navigate = useNavigate()
  const [track, setTrack] = useState<TrackDetail | null>(null)
  const [profileId, setProfileId] = useState('')
  const [preference, setPreference] = useState<Preference>('web_download')
  const [fallback, setFallback] = useState(true)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const [result, setResult] = useState<{ request_id: string; state: string } | null>(null)

  useEffect(() => {
    if (!trackId) return
    catalogApi
      .track(trackId)
      .then((t) => {
        setTrack(t)
        // Preselect the first profile that can be produced right now; a profile the
        // source cannot serve is never preselected, so the default is always actionable.
        const first =
          t.available_profiles.find((p) => p.availability === 'ready') ??
          t.available_profiles.find((p) => p.availability === 'needs_acquisition')
        setProfileId(first?.profile_id ?? '')
        if (!t.permitted_modes.includes('telegram_native')) setPreference('web_download')
      })
      .catch((err) => setError(err instanceof ApiError ? err.message : 'Parça yüklenemedi.'))
  }, [trackId])

  async function submit() {
    if (!trackId || !profileId) return
    setBusy(true)
    setError('')
    try {
      const req = await requestsApi.create(trackId, profileId, preference, fallback, crypto.randomUUID())
      setResult(req)
    } catch (err) {
      setError(err instanceof ApiError ? err.message : 'Talep oluşturulamadı.')
    } finally {
      setBusy(false)
    }
  }

  if (!track && !error) return <Skeleton lines={5} />
  if (!track) return <ErrorBanner message={error} />

  const canTelegram = track.permitted_modes.includes('telegram_native')
  const usable = track.available_profiles.filter((p) => p.availability !== 'unavailable')

  return (
    <div className="stack">
      <div className="card">
        <div className="row" style={{ alignItems: 'flex-start', gap: 'var(--s-5)' }}>
          <Art text={track.title} size="xl" />
          <div className="grow" style={{ minWidth: 0 }}>
            <div className="eyebrow">Parça</div>
            <h1 style={{ marginTop: 'var(--s-1)' }}>{track.title}</h1>
            <p className="muted" style={{ marginTop: 'var(--s-2)' }}>
              {track.artist}
              {track.album ? ` · ${track.album}` : ''}
            </p>
            <div className="row" style={{ marginTop: 'var(--s-3)' }}>
              {track.duration_ms ? <span className="badge">{clockDuration(track.duration_ms)}</span> : null}
              {track.isrc ? <span className="badge mono">{track.isrc}</span> : null}
              {track.release_date ? <span className="badge">{track.release_date}</span> : null}
              {!track.source_mapped && <span className="badge warn">Kaynak eşleşmesi yok</span>}
            </div>
            {track.tags.length > 0 && (
              <div style={{ marginTop: 'var(--s-3)' }}>
                <TagList tags={track.tags} />
              </div>
            )}
          </div>
        </div>
      </div>

      <div className="card">
        <div className="card-header">
          <h2>Kalite</h2>
          <span className="card-sub">{usable.length} kullanılabilir profil</span>
        </div>
        {usable.length === 0 ? (
          <p className="muted small">Bu parça için kullanılabilir kalite profili yok.</p>
        ) : (
          <div
            className="radio-cards"
            role="radiogroup"
            aria-label="Kalite profili"
            style={{ gridTemplateColumns: 'repeat(auto-fill, minmax(260px, 1fr))' }}
          >
            {usable.map((p) => {
              const selected = profileId === p.profile_id
              return (
                <div
                  key={p.profile_id}
                  className={`radio-card${selected ? ' selected' : ''}`}
                  role="radio"
                  aria-checked={selected}
                  tabIndex={0}
                  onClick={() => setProfileId(p.profile_id)}
                  onKeyDown={(e) => {
                    if (e.key === 'Enter' || e.key === ' ') {
                      e.preventDefault()
                      setProfileId(p.profile_id)
                    }
                  }}
                >
                  <div className="row-between">
                    <div className="title">{p.display_name}</div>
                    <StateBadge state={p.availability} />
                  </div>
                  <div className="hint" style={{ marginTop: 'var(--s-2)' }}>
                    {p.actual_container ? p.actual_container.toUpperCase() : 'Biçim hazırlanacak'}
                    {p.actual_codec ? ` · ${p.actual_codec}` : ''}
                    {p.bytes ? ` · ${formatBytes(p.bytes)}` : ''}
                  </div>
                  {p.delivery_modes?.length > 0 && (
                    <div className="hint xs" style={{ marginTop: 'var(--s-1)' }}>
                      {p.delivery_modes.map((m) => (m === 'telegram_native' ? 'Telegram' : 'Web')).join(' · ')}
                    </div>
                  )}
                </div>
              )
            })}
          </div>
        )}
      </div>

      <div className="card">
        <div className="card-header">
          <h2>Teslim yöntemi</h2>
        </div>
        <div className="radio-cards">
          {canTelegram && (
            <div
              className={`radio-card${preference === 'telegram_first' ? ' selected' : ''}`}
              role="radio"
              aria-checked={preference === 'telegram_first'}
              tabIndex={0}
              onClick={() => setPreference('telegram_first')}
              onKeyDown={(e) => {
                if (e.key === 'Enter' || e.key === ' ') {
                  e.preventDefault()
                  setPreference('telegram_first')
                }
              }}
            >
              <div className="row" style={{ gap: 'var(--s-2)' }}>
                <IconSend size={16} />
                <div className="title">Telegram</div>
              </div>
              <div className="hint">Dosya Telegram'a gönderilir; ulaşmazsa web indirmesine dönülür.</div>
            </div>
          )}
          <div
            className={`radio-card${preference === 'web_download' ? ' selected' : ''}`}
            role="radio"
            aria-checked={preference === 'web_download'}
            tabIndex={0}
            onClick={() => setPreference('web_download')}
            onKeyDown={(e) => {
              if (e.key === 'Enter' || e.key === ' ') {
                e.preventDefault()
                setPreference('web_download')
              }
            }}
          >
            <div className="row" style={{ gap: 'var(--s-2)' }}>
              <IconDownload size={16} />
              <div className="title">Web'den indir</div>
            </div>
            <div className="hint">Dosya hazırlanır ve kısa süreli bir indirme bağlantısı verilir.</div>
          </div>
        </div>

        {canTelegram && preference === 'telegram_first' && (
          <label
            className="row small"
            style={{ marginTop: 'var(--s-4)', marginBottom: 0, cursor: 'pointer' }}
          >
            <input type="checkbox" checked={fallback} onChange={(e) => setFallback(e.target.checked)} />
            Telegram ulaşmazsa web indirmesine izin ver
          </label>
        )}

        {error && (
          <div style={{ marginTop: 'var(--s-4)' }}>
            <ErrorBanner message={error} />
          </div>
        )}

        <div className="row" style={{ marginTop: 'var(--s-5)' }}>
          {result ? (
            <>
              <span className="badge ok">
                <IconCheck size={13} />
                Talep oluşturuldu
              </span>
              <button className="primary" onClick={() => navigate('/requests')}>
                Taleplerime git
              </button>
            </>
          ) : (
            <button className="primary" disabled={busy || !profileId} onClick={submit}>
              {busy ? <span className="spinner" /> : <IconDownload size={16} />}
              {busy ? 'Gönderiliyor…' : 'Talebi oluştur'}
            </button>
          )}
          {!profileId && <span className="small faint">Önce bir kalite profili seçin.</span>}
        </div>
      </div>
    </div>
  )
}
