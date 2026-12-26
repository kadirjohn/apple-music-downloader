import { useEffect, useState } from 'react'
import { ApiError } from '../../api/client'
import { adminApi } from '../../api/endpoints'
import { Button } from '../../components/Button'
import { Cover } from '../../components/Cover'
import { IconRefresh, IconSparkle } from '../../components/icons'
import { notify } from '../../components/notify'
import { Empty, ErrorBanner, Skeleton } from '../../components/ui'

interface EngineAlbum {
  id: string
  name: string
  artist_name: string
  release_date?: string
  track_count?: number
  state?: string
  artwork?: { url?: string }
}

function resolveArt(raw?: string): string | undefined {
  if (!raw) return undefined
  return raw.replace('{w}', '160').replace('{h}', '160')
}

export function AlacRepair() {
  const [enabled, setEnabled] = useState(false)
  const [url, setUrl] = useState('https://repair.amdl.dev')
  const [albums, setAlbums] = useState<EngineAlbum[] | null>(null)
  const [error, setError] = useState('')
  const [saving, setSaving] = useState(false)
  const [repairingId, setRepairingId] = useState<string | null>(null)
  const [lastReport, setLastReport] = useState<string>('')

  const load = () =>
    adminApi
      .alacRepair()
      .then((res) => {
        setEnabled(res.enabled)
        setUrl(res.url || 'https://repair.amdl.dev')
        setAlbums(res.albums?.items ?? [])
        setError('')
      })
      .catch((e) => setError(e instanceof ApiError ? e.message : 'ALAC onarım durumu yüklenemedi.'))

  useEffect(() => {
    void load()
  }, [])

  async function saveConfig() {
    setSaving(true)
    setError('')
    try {
      const updated = await adminApi.putAlacRepair(enabled, url.trim() || 'https://repair.amdl.dev')
      setEnabled(updated.enabled)
      setUrl(updated.url)
      notify(updated.enabled ? 'Otomatik ALAC onarımı etkinleştirildi' : 'Otomatik ALAC onarımı kapatıldı')
    } catch (e) {
      setError(e instanceof ApiError ? e.message : 'Ayar kaydedilemedi.')
    } finally {
      setSaving(false)
    }
  }

  async function repairAlbum(album: EngineAlbum) {
    setRepairingId(album.id)
    setError('')
    setLastReport('')
    try {
      const res = await adminApi.repairAlacRecord('albums', album.id)
      const repaired = Number(res.repaired ?? res.fixed ?? 0)
      const clean = Number(res.already_clean ?? res.clean ?? 0)
      const skipped = Number(res.skipped ?? 0)
      const summary = `${album.name}: ${repaired} onarıldı, ${clean} zaten temiz, ${skipped} atlandı.`
      setLastReport(summary)
      notify('ALAC onarımı tamamlandı', { description: summary })
      void load()
    } catch (e) {
      setError(e instanceof ApiError ? e.message : 'ALAC onarımı başarısız oldu.')
    } finally {
      setRepairingId(null)
    }
  }

  if (error && albums === null) return <ErrorBanner message={error} onRetry={load} />
  if (albums === null) return <Skeleton lines={5} />

  return (
    <div className="stack">
      <div className="page-title">
        <h1>ALAC Onarım (Remote v2)</h1>
        <span className="spacer" />
        <Button variant="glass" iconOnly icon={<IconRefresh />} aria-label="Yenile" title="Yenile" onClick={() => void load()} />
      </div>

      {error && <ErrorBanner message={error} />}
      {lastReport && (
        <div className="banner ok" role="status">
          <IconSparkle size={16} />
          <span>{lastReport}</span>
        </div>
      )}

      <div className="card stack">
        <div className="row-between">
          <div>
            <h2>Otomatik kayıpsız onarım</h2>
            <p className="small muted" style={{ margin: '4px 0 0' }}>
              Ses dosyası karşıya yüklenmeden ISRC ve challenge-response ile bozuk ALAC kuyruk bitlerini bit-birebir onarır.
            </p>
          </div>
          <span className={`badge ${enabled ? 'ok' : 'warn'}`}>{enabled ? 'Etkin' : 'Kapalı'}</span>
        </div>

        <div className="field-grid">
          <label className="row" style={{ gap: 'var(--s-2)', cursor: 'pointer' }}>
            <input type="checkbox" checked={enabled} onChange={(e) => setEnabled(e.target.checked)} />
            <span>İndirmelerde otomatik ALAC onarımı çalıştır</span>
          </label>
          <div>
            <label htmlFor="alac-url">Onarım sunucusu (HTTPS)</label>
            <input id="alac-url" value={url} onChange={(e) => setUrl(e.target.value)} placeholder="https://repair.amdl.dev" />
          </div>
        </div>

        <div className="row">
          <Button variant="primary" busy={saving} disabled={saving} onClick={() => void saveConfig()}>
            Ayarları kaydet
          </Button>
        </div>
      </div>

      <div className="card stack">
        <div className="card-header">
          <h2>Motor arşivindeki albümler</h2>
          <span className="card-sub">{albums.length} kayıt</span>
        </div>
        {albums.length === 0 ? (
          <Empty title="Kayıtlı albüm yok" hint="AMDL motorunda indirilen albümler burada görünür." icon="info" />
        ) : (
          <div className="table-wrap">
            <table className="responsive">
              <thead>
                <tr>
                  <th>Albüm</th>
                  <th>Durum</th>
                  <th />
                </tr>
              </thead>
              <tbody>
                {albums.map((a) => (
                  <tr key={a.id}>
                    <td>
                      <div className="row" style={{ flexWrap: 'nowrap' }}>
                        <Cover title={a.name} src={resolveArt(a.artwork?.url)} />
                        <div>
                          <strong>{a.name}</strong>
                          <div className="small muted">{a.artist_name}{a.release_date ? ` · ${a.release_date.slice(0, 4)}` : ''}</div>
                        </div>
                      </div>
                    </td>
                    <td data-label="Durum">
                      <span className="badge info">{a.state || 'done'}</span>
                    </td>
                    <td data-label="">
                      <Button
                        size="sm"
                        variant="glass"
                        icon={<IconSparkle size={14} />}
                        busy={repairingId === a.id}
                        disabled={!enabled || repairingId !== null}
                        onClick={() => void repairAlbum(a)}
                      >
                        ALAC Onar
                      </Button>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </div>
    </div>
  )
}
