import { useEffect, useState } from 'react'
import { ApiError } from '../../api/client'
import { adminApi, type AdminTrack } from '../../api/endpoints'
import { Empty, ErrorBanner, Skeleton, tagLabel } from '../../components/ui'

export function Library() {
  const [tracks, setTracks] = useState<AdminTrack[] | null>(null)
  const [error, setError] = useState('')
  const [notice, setNotice] = useState('')
  const [editing, setEditing] = useState<AdminTrack | null>(null)
  const [primary, setPrimary] = useState('')
  const [manual, setManual] = useState('')

  useEffect(() => {
    adminApi.tracks().then((r) => setTracks(r.tracks)).catch((e) => setError(e instanceof ApiError ? e.message : 'Kütüphane yüklenemedi.'))
  }, [])

  async function save() {
    if (!editing) return
    try {
      await adminApi.setTags(editing.track_id, primary, manual.split(/[\s,]+/).filter(Boolean))
      setNotice('Etiketler güncellendi.')
      setEditing(null)
      const r = await adminApi.tracks()
      setTracks(r.tracks)
    } catch (err) {
      setError(err instanceof ApiError ? err.message : 'Etiketler kaydedilemedi.')
    }
  }

  if (error && !tracks) return <ErrorBanner message={error} />
  if (!tracks) return <Skeleton lines={4} />
  if (tracks.length === 0) return <Empty title="Katalog boş." hint="platform seed-fixture ile demo katalog yükleyin." />

  return (
    <div className="stack">
      <h1>Kütüphane</h1>
      {error && <ErrorBanner message={error} />}
      {notice && <div className="banner info">{notice}</div>}
      <div className="card">
        <div className="table-wrap"><table className="responsive">
          <thead>
            <tr>
              <th>Parça</th>
              <th>Hak eşleşmesi</th>
              <th>Etiketler</th>
              <th />
            </tr>
          </thead>
          <tbody>
            {tracks.map((t) => (
              <tr key={t.track_id}>
                <td>
                  <strong>{t.title}</strong>
                  <div className="muted small">{t.artist}</div>
                </td>
                <td>{t.rights_mapped ? <span className="badge ok">Eşleşti</span> : <span className="badge warn">Eksik</span>}</td>
                <td className="small muted">{t.tags.map(tagLabel).join(' ') || '—'}</td>
                <td>
                  <button
                    onClick={() => {
                      setEditing(t)
                      setPrimary(t.tags[0] ?? '')
                      setManual(t.tags.slice(1).join(' '))
                    }}
                  >
                    Düzenle
                  </button>
                </td>
              </tr>
            ))}
          </tbody>
        </table></div>
      </div>
      {editing && (
        <div className="card stack">
          <h2>Etiketler — {editing.title}</h2>
          <div>
            <label htmlFor="primary">Birincil etiket</label>
            <input id="primary" value={primary} onChange={(e) => setPrimary(e.target.value)} style={{ width: '100%' }} />
          </div>
          <div>
            <label htmlFor="manual">Ek etiketler (boşluk veya virgülle)</label>
            <input id="manual" value={manual} onChange={(e) => setManual(e.target.value)} style={{ width: '100%' }} />
          </div>
          <div className="row">
            <button className="primary" onClick={save}>
              Kaydet
            </button>
            <button className="ghost" onClick={() => setEditing(null)}>
              Vazgeç
            </button>
          </div>
        </div>
      )}
    </div>
  )
}
