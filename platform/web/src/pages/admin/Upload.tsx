import { useEffect, useState } from 'react'
import { ApiError } from '../../api/client'
import { adminApi, type AdminTrack, type IngestResult } from '../../api/endpoints'
import { Button } from '../../components/Button'
import { IconFile, IconUpload } from '../../components/icons'
import { ErrorBanner, Skeleton, clockDuration, formatBytes } from '../../components/ui'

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
  const [over, setOver] = useState(false)

  useEffect(() => {
    adminApi
      .tracks()
      .then((r) => setTracks(r.tracks))
      .catch((e) => setError(e instanceof ApiError ? e.message : 'Parça listesi yüklenemedi.'))
    adminApi
      .storeProfiles('upload')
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
    } catch (e) {
      setError(e instanceof ApiError ? e.message : 'Yükleme başarısız oldu.')
    } finally {
      setBusy(false)
    }
  }

  if (!tracks && !error) return <Skeleton lines={5} />
  if (error && !tracks) return <ErrorBanner message={error} />

  return (
    <div className="stack">
      <h1>Dosya yükle</h1>
      <p className="muted">
        Dağıtma hakkınız olan bir ses dosyasını bir parçaya bağlayın. Dosya önce doğrulanır, ilk talep geldiğinde kullanılır.
      </p>
      {error && <ErrorBanner message={error} />}

      <div className="card stack">
        <div>
          <label htmlFor="track">Parça</label>
          <select id="track" value={trackId} onChange={(e) => setTrackId(e.target.value)}>
            <option value="">Seçin…</option>
            {(tracks ?? []).map((t) => (
              <option key={t.track_id} value={t.track_id}>
                {t.title} · {t.artist}
                {t.rights_mapped ? '' : ' (hak kaydı yok)'}
              </option>
            ))}
          </select>
        </div>
        <div>
          <label htmlFor="profile">Kalite profili</label>
          <select id="profile" value={profileId} onChange={(e) => setProfileId(e.target.value)}>
            {profiles.length === 0 && <option value="">Kullanılabilir profil yok</option>}
            {profiles.map((p) => (
              <option key={p.profile_id} value={p.profile_id}>
                {p.display_name}
              </option>
            ))}
          </select>
        </div>
        <label
          className={`dropzone ${over ? 'over' : ''}`}
          onDragOver={(e) => {
            e.preventDefault()
            setOver(true)
          }}
          onDragLeave={() => setOver(false)}
          onDrop={(e) => {
            e.preventDefault()
            setOver(false)
            const dropped = e.dataTransfer.files[0]
            if (dropped) setFile(dropped)
          }}
        >
          {file ? <IconFile size={28} /> : <IconUpload size={28} />}
          <strong>{file ? file.name : 'Dosyayı buraya bırakın ya da seçin'}</strong>
          <span className="small">{file ? formatBytes(file.size) : 'WAV, FLAC, M4A, MP3 ya da OGG'}</span>
          <input
            type="file"
            aria-label="Ses dosyası"
            accept=".wav,.flac,.m4a,.mp3,.ogg,audio/*"
            onChange={(e) => {
              if (e.target.files?.[0]) setFile(e.target.files[0])
              // The same file can be chosen again after a failed attempt.
              e.target.value = ''
            }}
          />
        </label>
        {busy && (
          <div role="status">
            <div className="row-between small muted" style={{ marginBottom: 6 }}>
              <span>{progress < 1 ? 'Yükleniyor' : 'Doğrulanıyor'}</span>
              <span>%{Math.round(progress * 100)}</span>
            </div>
            <div className="meter">
              <span style={{ width: `${progress * 100}%` }} />
            </div>
          </div>
        )}
        <Button variant="primary" onClick={() => void submit()} busy={busy} disabled={busy || !trackId || !profileId || !file}>
          Yükle
        </Button>
      </div>

      {result && (
        <div className="card stack">
          <h2>Kaydedildi</h2>
          <div className="table-wrap"><table className="responsive">
            <tbody>
              <tr>
                <th>Biçim</th>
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
                <td>{clockDuration(result.duration_ms)}</td>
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
                <th>Geri getirme</th>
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
