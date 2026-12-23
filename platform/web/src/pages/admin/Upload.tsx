import { useEffect, useRef, useState } from 'react'
import { ApiError } from '../../api/client'
import { adminApi, type AdminTrack, type IngestResult } from '../../api/endpoints'
import { ErrorBanner } from '../../components/ui'

// Upload lets a maintainer add audio they produced or are licensed to distribute.
// The server streams the file to private staging and verifies it; nothing is published
// until someone requests the asset, so this page is an authoring step, not a delivery.
export function Upload() {
  const [tracks, setTracks] = useState<AdminTrack[] | null>(null)
  const [profiles, setProfiles] = useState<{ profile_id: string; display_name: string; enabled: boolean }[]>([])
  const [trackId, setTrackId] = useState('')
  const [profileId, setProfileId] = useState('')
  const [file, setFile] = useState<File | null>(null)
  const [progress, setProgress] = useState(0)
  const [busy, setBusy] = useState(false)
  const [result, setResult] = useState<IngestResult | null>(null)
  const [error, setError] = useState('')
  const inputRef = useRef<HTMLInputElement>(null)

  useEffect(() => {
    adminApi
      .tracks()
      .then((r) => setTracks(r.tracks))
      .catch((e) => setError(e instanceof ApiError ? e.message : 'Parça listesi yüklenemedi.'))
    adminApi
      .storeProfiles()
      .then((r) => {
        const enabled = r.profiles.filter((p) => p.enabled)
        setProfiles(enabled as { profile_id: string; display_name: string; enabled: boolean }[])
        if (enabled[0]) setProfileId(enabled[0].profile_id)
      })
      .catch(() => setProfiles([]))
  }, [])

  async function submit() {
    if (!trackId || !profileId || !file) return
    setBusy(true)
    setError('')
    setResult(null)
    setProgress(0)
    try {
      const res = await adminApi.ingestUpload(trackId, profileId, file, setProgress)
      setResult(res)
      setFile(null)
      if (inputRef.current) inputRef.current.value = ''
    } catch (e) {
      setError(e instanceof ApiError ? e.message : 'Yükleme başarısız oldu.')
    } finally {
      setBusy(false)
    }
  }

  if (!tracks && !error) return <div className="skeleton" style={{ height: 120 }} />
  if (error && !tracks) return <ErrorBanner message={error} />

  return (
    <div className="stack">
      <h1>Dosya yükle</h1>
      <p className="muted">
        Dağıtım hakkına sahip olduğunuz ses dosyasını (WAV, FLAC, M4A, MP3, OGG) ekleyin. Dosya
        geçici alanda doğrulanır; yayına yalnızca bir talep geldiğinde alınır.
      </p>
      {error && <ErrorBanner message={error} />}

      <div className="card stack">
        <div>
          <label htmlFor="track">Parça</label>
          <select id="track" value={trackId} onChange={(e) => setTrackId(e.target.value)} style={{ width: '100%' }}>
            <option value="">Seçin…</option>
            {(tracks ?? []).map((t) => (
              <option key={t.track_id} value={t.track_id}>
                {t.title} — {t.artist}
                {t.rights_mapped ? '' : ' (hak kaydı yok)'}
              </option>
            ))}
          </select>
        </div>
        <div>
          <label htmlFor="profile">Kalite profili</label>
          <select id="profile" value={profileId} onChange={(e) => setProfileId(e.target.value)} style={{ width: '100%' }}>
            {profiles.length === 0 && <option value="">Kullanılabilir profil yok</option>}
            {profiles.map((p) => (
              <option key={p.profile_id} value={p.profile_id}>
                {p.display_name}
              </option>
            ))}
          </select>
        </div>
        <div>
          <label htmlFor="file">Ses dosyası</label>
          <input
            id="file"
            ref={inputRef}
            type="file"
            accept=".wav,.flac,.m4a,.mp3,.ogg,audio/*"
            onChange={(e) => setFile(e.target.files?.[0] ?? null)}
          />
        </div>
        {busy && (
          <div>
            <div className="muted small">Yükleniyor… {Math.round(progress * 100)}%</div>
            <progress value={progress} max={1} style={{ width: '100%' }} />
          </div>
        )}
        <div className="row">
          <button className="primary" onClick={submit} disabled={busy || !trackId || !profileId || !file}>
            Yükle
          </button>
        </div>
      </div>

      {result && (
        <div className="card stack">
          <h2>Kaydedildi</h2>
          <div className="table-wrap"><table className="responsive">
            <tbody>
              <tr>
                <th>Konteyner</th>
                <td>
                  {result.container} / {result.codec}
                </td>
              </tr>
              <tr>
                <th>Boyut</th>
                <td>{formatBytes(result.bytes)}</td>
              </tr>
              <tr>
                <th>Süre</th>
                <td>{result.duration_ms ? `${Math.round(result.duration_ms / 1000)} sn` : '—'}</td>
              </tr>
              <tr>
                <th>SHA-256</th>
                <td className="mono">{result.sha256}</td>
              </tr>
              <tr>
                <th>Varlık</th>
                <td className="mono">{result.asset_id}</td>
              </tr>
              <tr>
                <th>Geri getirilebilirlik</th>
                <td>
                  {result.recoverability === 'location_only' ? (
                    <span className="badge warn">Yalnızca konumdan</span>
                  ) : (
                    <span className="badge ok">Kaynaktan</span>
                  )}
                </td>
              </tr>
            </tbody>
          </table></div>
          {result.recoverability === 'location_only' && (
            <p className="muted small">
              Kalıcı bir kopya (yerel kütüphane veya uzak depo) yayınlanmadığı sürece bu dosya web
              yedeği olarak yeniden üretilemez.
            </p>
          )}
        </div>
      )}
    </div>
  )
}

function formatBytes(n: number): string {
  if (n < 1024) return `${n} B`
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`
  return `${(n / (1024 * 1024)).toFixed(1)} MB`
}
