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
  const [creating, setCreating] = useState(false)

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

  return (
    <div className="stack">
      <div className="page-title">
        <h1>Kütüphane</h1>
        <span className="spacer" />
        <button className="primary" onClick={() => setCreating(true)}>
          Yeni parça
        </button>
      </div>
      {error && <ErrorBanner message={error} />}
      {notice && <div className="banner info">{notice}</div>}
      {creating && (
        <NewTrackForm
          onClose={() => setCreating(false)}
          onCreated={async (title) => {
            setCreating(false)
            setNotice(`“${title}” eklendi. Talebe açılması için bir hak kaydı gerekir.`)
            const r = await adminApi.tracks()
            setTracks(r.tracks)
          }}
          onError={setError}
        />
      )}
      {tracks.length === 0 && (
        <Empty title="Katalog boş." hint="Yukarıdan yeni parça ekleyin ya da demo kataloğu yükleyin." />
      )}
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

// Adding a track was impossible from the panel: the API accepted a new catalogue entry
// but no screen offered one. A track alone is not requestable — it needs a rights record
// — so the form says so instead of leaving the operator with a silent dead end.
function NewTrackForm({
  onClose,
  onCreated,
  onError,
}: {
  onClose: () => void
  onCreated: (title: string) => void
  onError: (msg: string) => void
}) {
  const [form, setForm] = useState({
    title: '',
    artist: '',
    album: '',
    isrc: '',
    source_kind: 'fixture',
    external_id: '',
    duration_ms: 0,
  })
  const [busy, setBusy] = useState(false)

  const ready = form.title.trim() !== '' && form.artist.trim() !== '' && form.external_id.trim() !== ''

  function set(key: keyof typeof form) {
    return (e: React.ChangeEvent<HTMLInputElement | HTMLSelectElement>) =>
      setForm((f) => ({ ...f, [key]: e.target.value }))
  }

  async function submit(e: React.FormEvent) {
    e.preventDefault()
    if (!ready) return
    setBusy(true)
    onError('')
    try {
      await adminApi.createTrack({
        title: form.title.trim(),
        artist: form.artist.trim(),
        album: form.album.trim(),
        isrc: form.isrc.trim(),
        source_kind: form.source_kind,
        external_id: form.external_id.trim(),
        duration_ms: Number(form.duration_ms) || 0,
      })
      onCreated(form.title.trim())
    } catch (err) {
      onError(err instanceof ApiError ? err.message : 'Parça eklenemedi.')
    } finally {
      setBusy(false)
    }
  }

  return (
    <form className="card stack" onSubmit={submit}>
      <div className="row-between">
        <h2 style={{ margin: 0 }}>Yeni parça</h2>
        <button type="button" className="ghost sm" onClick={onClose}>
          Kapat
        </button>
      </div>
      <div className="field-grid">
        <div>
          <label htmlFor="nt-title">Başlık</label>
          <input id="nt-title" value={form.title} onChange={set('title')} required />
        </div>
        <div>
          <label htmlFor="nt-artist">Sanatçı</label>
          <input id="nt-artist" value={form.artist} onChange={set('artist')} required />
        </div>
        <div>
          <label htmlFor="nt-album">Albüm</label>
          <input id="nt-album" value={form.album} onChange={set('album')} />
        </div>
        <div>
          <label htmlFor="nt-isrc">ISRC</label>
          <input id="nt-isrc" value={form.isrc} onChange={set('isrc')} placeholder="TR-ABC-26-00001" />
        </div>
        <div>
          <label htmlFor="nt-source">Kaynak türü</label>
          <select id="nt-source" value={form.source_kind} onChange={set('source_kind')}>
            <option value="fixture">Fixture (geliştirme)</option>
            <option value="upload">Yüklenen dosya</option>
            <option value="licensed_remote">Yetkili uzak kaynak</option>
          </select>
        </div>
        <div>
          <label htmlFor="nt-external">Kaynak kimliği</label>
          <input
            id="nt-external"
            value={form.external_id}
            onChange={set('external_id')}
            placeholder="song:ornek"
            required
          />
        </div>
        <div>
          <label htmlFor="nt-duration">Süre (sn)</label>
          <input
            id="nt-duration"
            type="number"
            min={0}
            value={Math.round(form.duration_ms / 1000)}
            onChange={(e) => setForm((f) => ({ ...f, duration_ms: Number(e.target.value) * 1000 }))}
          />
        </div>
      </div>
      <p className="small faint" style={{ margin: 0 }}>
        Parça eklendikten sonra Haklar sayfasından bir izin kaydı bağlamadan talep kabul edilmez.
      </p>
      <div className="row">
        <button className="primary" disabled={!ready || busy}>
          {busy ? <span className="spinner" /> : null}
          Parçayı ekle
        </button>
      </div>
    </form>
  )
}
