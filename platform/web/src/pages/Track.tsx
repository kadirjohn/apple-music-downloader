import { useEffect, useState } from 'react'
import { useNavigate, useParams } from 'react-router-dom'
import { ApiError, type TrackDetail } from '../api/client'
import { catalogApi, requestsApi } from '../api/endpoints'
import { ErrorBanner, Skeleton, StateBadge } from '../components/ui'

export function Track() {
  const { trackId } = useParams<{ trackId: string }>()
  const navigate = useNavigate()
  const [track, setTrack] = useState<TrackDetail | null>(null)
  const [profileId, setProfileId] = useState('')
  const [preference, setPreference] = useState<'telegram_first' | 'web_download'>('web_download')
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
        // Prefer a profile that can be prepared right now; fall back to any that is
        // merely preparable. A profile the active source cannot produce is never
        // preselected.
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
      const idem = crypto.randomUUID()
      const req = await requestsApi.create(trackId, profileId, preference, fallback, idem)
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

  return (
    <div className="stack">
      <div className="card">
        <h1>{track.title}</h1>
        <p className="muted">
          {track.artist}
          {track.album ? ` · ${track.album}` : ''}
          {track.duration_ms ? ` · ${Math.round(track.duration_ms / 1000)} sn` : ''}
        </p>
        {track.tags.length > 0 && <p className="small muted">{track.tags.join(' ')}</p>}
      </div>

      <div className="card stack">
        <h2>Kalite</h2>
        <table>
          <thead>
            <tr>
              <th>Profil</th>
              <th>Durum</th>
              <th>Gerçek format</th>
              <th>Boyut</th>
            </tr>
          </thead>
          <tbody>
            {track.available_profiles.map((p) => (
              <tr key={p.profile_id}>
                <td>
                  <label className="row" style={{ margin: 0 }}>
                    <input
                      type="radio"
                      name="profile"
                      checked={profileId === p.profile_id}
                      disabled={p.availability === 'unavailable'}
                      onChange={() => setProfileId(p.profile_id)}
                      style={{ height: 'auto' }}
                    />
                    {p.display_name}
                  </label>
                </td>
                <td>
                  <StateBadge state={p.availability} />
                </td>
                <td className="small muted">
                  {p.actual_codec || p.actual_container ? `${p.actual_codec ?? ''} ${p.actual_container ?? ''}`.trim() : '—'}
                </td>
                <td className="small muted">{p.bytes ? `${(p.bytes / 1024).toFixed(0)} KB` : '—'}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>

      <div className="card stack">
        <h2>Teslim yöntemi</h2>
        <div className="radio-cards">
          {canTelegram && (
            <div
              className={`radio-card ${preference === 'telegram_first' ? 'selected' : ''}`}
              onClick={() => setPreference('telegram_first')}
            >
              <div className="title">Telegram First</div>
              <div className="small muted">Telegram'da teslim; kullanılamazsa web'e geri dönüş.</div>
            </div>
          )}
          <div
            className={`radio-card ${preference === 'web_download' ? 'selected' : ''}`}
            onClick={() => setPreference('web_download')}
          >
            <div className="title">Web'de indir</div>
            <div className="small muted">Dosya hazırlanır, indirme bağlantısı kısa süre geçerli olur.</div>
          </div>
        </div>
        {canTelegram && preference === 'telegram_first' && (
          <label className="row small" style={{ margin: 0 }}>
            <input type="checkbox" checked={fallback} onChange={(e) => setFallback(e.target.checked)} style={{ height: 'auto' }} />
            Telegram kullanılamazsa web indirmesine izin ver
          </label>
        )}
        {error && <ErrorBanner message={error} />}
        {result ? (
          <div className="banner info">
            Talep oluşturuldu (<span className="mono">{result.request_id}</span>).{' '}
            <button className="ghost" onClick={() => navigate('/requests')}>
              Taleplerime git
            </button>
          </div>
        ) : (
          <div className="row">
            <button className="primary" disabled={busy || !profileId} onClick={submit}>
              {busy ? 'Gönderiliyor…' : 'Talebi oluştur'}
            </button>
          </div>
        )}
      </div>
    </div>
  )
}
