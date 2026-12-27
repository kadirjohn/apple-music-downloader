import { useCallback, useEffect, useState, type FormEvent } from 'react'
import { ApiError } from '../../api/client'
import { adminApi } from '../../api/endpoints'
import { Button } from '../../components/Button'
import { IconCloud, IconRefresh, IconUpload } from '../../components/icons'
import { notify } from '../../components/notify'
import { Empty, ErrorBanner, Skeleton } from '../../components/ui'

interface CloudAccount {
  id: string
  name: string
  region: string
  enabled: boolean
  apple_library: boolean
  state: string
  needs_login: boolean
  default: boolean
}

type Tab = 'tracks' | 'upload' | 'transfer'

export function CloudLibrary() {
  const [accounts, setAccounts] = useState<CloudAccount[] | null>(null)
  const [accountId, setAccountId] = useState('')
  const [tab, setTab] = useState<Tab>('tracks')
  const [uploadedOnly, setUploadedOnly] = useState(true)
  const [tracks, setTracks] = useState<Record<string, unknown>[]>([])
  const [jobs, setJobs] = useState<Record<string, unknown>[]>([])
  const [loadingTracks, setLoadingTracks] = useState(false)
  const [error, setError] = useState('')

  // Upload form
  const [file, setFile] = useState<File | null>(null)
  const [title, setTitle] = useState('')
  const [artist, setArtist] = useState('')
  const [album, setAlbum] = useState('')
  const [uploading, setUploading] = useState(false)
  const [uploadPct, setUploadPct] = useState(0)

  // Transfer form
  const [transferUrl, setTransferUrl] = useState('')
  const [targetAccountId, setTargetAccountId] = useState('')
  const [preview, setPreview] = useState<Record<string, unknown> | null>(null)
  const [transferBusy, setTransferBusy] = useState(false)

  // Edit modal
  const [editing, setEditing] = useState<Record<string, unknown> | null>(null)
  const [editTitle, setEditTitle] = useState('')
  const [editArtist, setEditArtist] = useState('')
  const [editAlbum, setEditAlbum] = useState('')

  useEffect(() => {
    adminApi
      .cloudAccounts()
      .then((res) => {
        setAccounts(res.accounts)
        const def = res.accounts.find((a) => a.default) ?? res.accounts[0]
        if (def) {
          setAccountId(def.id)
          setTargetAccountId(def.id)
        }
      })
      .catch((e) => setError(e instanceof ApiError ? e.message : 'Hesaplar yüklenemedi.'))
  }, [])

  const loadJobs = useCallback(() => {
    adminApi
      .cloudJobs(accountId || undefined)
      .then((res) => setJobs(res.jobs ?? res.items ?? []))
      .catch(() => undefined)
  }, [accountId])

  const loadTracks = useCallback(() => {
    if (!accountId) return
    setLoadingTracks(true)
    setError('')
    adminApi
      .cloudTracks(accountId, uploadedOnly)
      .then((res) => setTracks(res.tracks ?? res.items ?? []))
      .catch((e) => setError(e instanceof ApiError ? e.message : 'Bulut parçaları yüklenemedi.'))
      .finally(() => setLoadingTracks(false))
  }, [accountId, uploadedOnly])

  useEffect(() => {
    if (!accountId) return
    void loadJobs()
    if (tab === 'tracks') void loadTracks()
  }, [accountId, tab, loadJobs, loadTracks])

  async function submitUpload(e: FormEvent) {
    e.preventDefault()
    if (!file || !accountId) return
    setUploading(true)
    setUploadPct(0)
    setError('')
    try {
      const form = new FormData()
      form.set('account_id', accountId)
      form.set('file', file, file.name)
      const meta: Record<string, string> = {}
      if (title.trim()) meta.title = title.trim()
      if (artist.trim()) meta.artist = artist.trim()
      if (album.trim()) meta.album = album.trim()
      if (Object.keys(meta).length > 0) form.set('metadata', JSON.stringify(meta))
      await adminApi.cloudUploadFile(form, (f) => setUploadPct(Math.round(f * 100)))
      notify('Bulut yükleme görevi kuyruğa alındı')
      setFile(null)
      setTitle('')
      setArtist('')
      setAlbum('')
      setTab('transfer')
      void loadJobs()
    } catch (err) {
      setError(err instanceof ApiError ? err.message : 'Yükleme başlatılamadı.')
    } finally {
      setUploading(false)
    }
  }

  async function runTransferPreview() {
    if (!transferUrl.trim() || !targetAccountId) return
    setTransferBusy(true)
    setError('')
    setPreview(null)
    try {
      const res = await adminApi.cloudTransferPreview({
        target_account_id: targetAccountId,
        source_account_id: accountId || undefined,
        url: transferUrl.trim(),
      })
      setPreview(res)
    } catch (err) {
      setError(err instanceof ApiError ? err.message : 'Önizleme alınamadı.')
    } finally {
      setTransferBusy(false)
    }
  }

  async function startTransfer() {
    if (!transferUrl.trim() || !targetAccountId) return
    setTransferBusy(true)
    setError('')
    try {
      await adminApi.cloudStartTransfer({
        target_account_id: targetAccountId,
        source_account_id: accountId || undefined,
        url: transferUrl.trim(),
      })
      notify('Bölge transfer görevi başlatıldı')
      setPreview(null)
      setTransferUrl('')
      void loadJobs()
    } catch (err) {
      setError(err instanceof ApiError ? err.message : 'Transfer başlatılamadı.')
    } finally {
      setTransferBusy(false)
    }
  }

  async function saveTrackEdit() {
    if (!editing || !accountId) return
    const id = String(editing.id ?? editing.cloud_id ?? '')
    if (!id) return
    try {
      await adminApi.cloudEditTracks({
        account_id: accountId,
        track_ids: [id],
        patch: { title: editTitle.trim(), artist: editArtist.trim(), album: editAlbum.trim() },
      })
      notify('Bulut parçası güncellendi')
      setEditing(null)
      void loadTracks()
    } catch (err) {
      setError(err instanceof ApiError ? err.message : 'Güncelleme başarısız oldu.')
    }
  }

  async function deleteTrack(t: Record<string, unknown>) {
    const id = String(t.id ?? t.cloud_id ?? '')
    if (!id || !accountId) return
    try {
      await adminApi.cloudDeleteTracks({ account_id: accountId, track_ids: [id] })
      notify('Parça bulut arşivinden silindi')
      void loadTracks()
    } catch (err) {
      setError(err instanceof ApiError ? err.message : 'Silinemedi.')
    }
  }

  if (accounts === null && !error) return <Skeleton lines={5} />

  return (
    <div className="stack">
      <div className="page-title">
        <h1>Apple Music Bulut Arşivi</h1>
        <span className="spacer" />
        <Button variant="glass" iconOnly icon={<IconRefresh />} aria-label="Yenile" title="Yenile" onClick={() => { void loadTracks(); void loadJobs() }} />
      </div>

      {error && <ErrorBanner message={error} />}

      <div className="card row-between" style={{ flexWrap: 'wrap', gap: 'var(--s-3)' }}>
        <div className="row" style={{ gap: 'var(--s-2)' }}>
          <IconCloud size={18} />
          <label htmlFor="cloud-acc" style={{ margin: 0 }}>Hesap:</label>
          <select id="cloud-acc" value={accountId} onChange={(e) => setAccountId(e.target.value)}>
            {(accounts ?? []).map((a) => (
              <option key={a.id} value={a.id}>
                {a.name || a.id} ({a.region.toUpperCase()})
              </option>
            ))}
          </select>
        </div>
        <div className="row" style={{ gap: 'var(--s-2)' }}>
          <Button size="sm" variant={tab === 'tracks' ? 'primary' : 'glass'} onClick={() => setTab('tracks')}>
            Bulut Parçaları
          </Button>
          <Button size="sm" variant={tab === 'upload' ? 'primary' : 'glass'} onClick={() => setTab('upload')}>
            Dosya Yükle
          </Button>
          <Button size="sm" variant={tab === 'transfer' ? 'primary' : 'glass'} onClick={() => setTab('transfer')}>
            Bölge Transferi & Görevler ({jobs.length})
          </Button>
        </div>
      </div>

      {tab === 'tracks' && (
        <div className="card stack">
          <div className="row-between">
            <h2>iCloud Müzik Arşivi</h2>
            <label className="row small" style={{ gap: 'var(--s-2)', cursor: 'pointer' }}>
              <input type="checkbox" checked={uploadedOnly} onChange={(e) => setUploadedOnly(e.target.checked)} />
              <span>Yalnızca yüklenenler</span>
            </label>
          </div>
          {loadingTracks ? (
            <Skeleton lines={4} />
          ) : tracks.length === 0 ? (
            <Empty title="Bulut parçası yok" hint="Dosya Yükle sekmesinden yerel ses dosyalarını doğrudan iCloud arşivine yükleyebilirsin." icon="info" />
          ) : (
            <div className="table-wrap">
              <table className="responsive">
                <thead>
                  <tr>
                    <th>Parça</th>
                    <th>Albüm</th>
                    <th>Durum</th>
                    <th />
                  </tr>
                </thead>
                <tbody>
                  {tracks.map((t, idx) => {
                    const name = String(t.title ?? t.name ?? 'Bilinmeyen')
                    const art = String(t.artist ?? t.artist_name ?? '')
                    const alb = String(t.album ?? t.album_name ?? '—')
                    const st = String(t.status ?? t.match_status ?? 'cloud')
                    return (
                      <tr key={String(t.id ?? t.cloud_id ?? idx)}>
                        <td>
                          <strong>{name}</strong>
                          <div className="small muted">{art}</div>
                        </td>
                        <td data-label="Albüm" className="small muted">{alb}</td>
                        <td data-label="Durum"><span className="badge info">{st}</span></td>
                        <td data-label="">
                          <div className="row" style={{ gap: 'var(--s-2)' }}>
                            <Button
                              size="sm"
                              onClick={() => {
                                setEditing(t)
                                setEditTitle(name)
                                setEditArtist(art)
                                setEditAlbum(alb === '—' ? '' : alb)
                              }}
                            >
                              Düzenle
                            </Button>
                            <Button size="sm" variant="danger" onClick={() => void deleteTrack(t)}>
                              Sil
                            </Button>
                          </div>
                        </td>
                      </tr>
                    )
                  })}
                </tbody>
              </table>
            </div>
          )}

          {editing && (
            <div className="card stack" style={{ background: 'var(--surface-2)' }}>
              <h3>Metadata düzenle</h3>
              <div className="field-grid">
                <div>
                  <label htmlFor="ce-title">Parça adı</label>
                  <input id="ce-title" value={editTitle} onChange={(e) => setEditTitle(e.target.value)} />
                </div>
                <div>
                  <label htmlFor="ce-artist">Sanatçı</label>
                  <input id="ce-artist" value={editArtist} onChange={(e) => setEditArtist(e.target.value)} />
                </div>
                <div>
                  <label htmlFor="ce-album">Albüm</label>
                  <input id="ce-album" value={editAlbum} onChange={(e) => setEditAlbum(e.target.value)} />
                </div>
              </div>
              <div className="row">
                <Button variant="primary" onClick={() => void saveTrackEdit()}>Kaydet</Button>
                <Button variant="ghost" onClick={() => setEditing(null)}>Vazgeç</Button>
              </div>
            </div>
          )}
        </div>
      )}

      {tab === 'upload' && (
        <form className="card stack" onSubmit={(e) => void submitUpload(e)}>
          <h2>iCloud Müzik Arşivine Dosya Yükle</h2>
          <p className="small muted" style={{ margin: 0 }}>
            Yerel bir ses dosyasını (M4A, ALAC, FLAC, MP3, WAV) doğrudan seçili Apple Music hesabının bulut arşivine yükler.
          </p>
          <div>
            <label htmlFor="cu-file">Ses dosyası</label>
            <input
              id="cu-file"
              type="file"
              accept="audio/*,.m4a,.mp3,.flac,.wav,.aac,.alac"
              onChange={(e) => setFile(e.target.files?.[0] ?? null)}
              required
            />
          </div>
          <div className="field-grid">
            <div>
              <label htmlFor="cu-title">Parça adı (isteğe bağlı)</label>
              <input id="cu-title" value={title} onChange={(e) => setTitle(e.target.value)} placeholder="Dosya etiketinden okunur" />
            </div>
            <div>
              <label htmlFor="cu-artist">Sanatçı (isteğe bağlı)</label>
              <input id="cu-artist" value={artist} onChange={(e) => setArtist(e.target.value)} />
            </div>
            <div>
              <label htmlFor="cu-album">Albüm (isteğe bağlı)</label>
              <input id="cu-album" value={album} onChange={(e) => setAlbum(e.target.value)} />
            </div>
          </div>
          {uploading && (
            <div className="small muted">Yükleniyor: %{uploadPct}</div>
          )}
          <div className="row">
            <Button variant="primary" type="submit" icon={<IconUpload size={16} />} busy={uploading} disabled={!file || !accountId || uploading}>
              Buluta yükle
            </Button>
          </div>
        </form>
      )}

      {tab === 'transfer' && (
        <div className="stack">
          <div className="card stack">
            <h2>Bölgeler Arası Transfer</h2>
            <p className="small muted" style={{ margin: 0 }}>
              Bir Apple Music albümünü veya çalma listesini katalog-öncelikli eşleştirme ile hedef hesabın bölgesine aktarır.
            </p>
            <div className="field-grid">
              <div>
                <label htmlFor="ct-url">Apple Music albüm veya çalma listesi URL'si</label>
                <input
                  id="ct-url"
                  value={transferUrl}
                  onChange={(e) => setTransferUrl(e.target.value)}
                  placeholder="https://music.apple.com/..."
                />
              </div>
              <div>
                <label htmlFor="ct-target">Hedef hesap</label>
                <select id="ct-target" value={targetAccountId} onChange={(e) => setTargetAccountId(e.target.value)}>
                  {(accounts ?? []).map((a) => (
                    <option key={a.id} value={a.id}>
                      {a.name || a.id} ({a.region.toUpperCase()})
                    </option>
                  ))}
                </select>
              </div>
            </div>
            <div className="row">
              <Button variant="glass" disabled={!transferUrl.trim() || transferBusy} onClick={() => void runTransferPreview()}>
                Önizle
              </Button>
              <Button variant="primary" busy={transferBusy} disabled={!transferUrl.trim() || transferBusy} onClick={() => void startTransfer()}>
                Transferi başlat
              </Button>
            </div>
            {preview && (
              <pre className="small" style={{ margin: 0, padding: 'var(--s-3)', borderRadius: 12, background: 'var(--surface-2)', overflow: 'auto', maxHeight: 220 }}>
                {JSON.stringify(preview, null, 2)}
              </pre>
            )}
          </div>

          <div className="card stack">
            <div className="card-header">
              <h2>Bulut Görevleri</h2>
              <span className="card-sub">{jobs.length} görev</span>
            </div>
            {jobs.length === 0 ? (
              <Empty title="Henüz bulut görevi yok" hint="Yükleme veya transfer başlattığında burada canlı takip edebilirsin." icon="info" />
            ) : (
              <div className="table-wrap">
                <table className="responsive">
                  <thead>
                    <tr>
                      <th>Görev</th>
                      <th>Tür</th>
                      <th>Durum</th>
                      <th />
                    </tr>
                  </thead>
                  <tbody>
                    {jobs.map((j, idx) => {
                      const jid = String(j.id ?? idx)
                      const st = String(j.status ?? 'unknown')
                      const kind = String(j.kind ?? 'upload')
                      const label = String(j.display_name ?? j.title ?? jid)
                      return (
                        <tr key={jid}>
                          <td><strong>{label}</strong></td>
                          <td data-label="Tür" className="small muted">{kind}</td>
                          <td data-label="Durum"><span className={`badge ${st === 'completed' ? 'ok' : st === 'failed' ? 'err' : 'info'}`}>{st}</span></td>
                          <td data-label="">
                            <div className="row" style={{ gap: 'var(--s-2)' }}>
                              {(st === 'queued' || st === 'running') && (
                                <Button size="sm" variant="danger" onClick={() => void adminApi.cloudCancelJob(jid).then(loadJobs)}>
                                  İptal
                                </Button>
                              )}
                              {st === 'failed' && (
                                <Button size="sm" onClick={() => void adminApi.cloudRetryJob(jid).then(loadJobs)}>
                                  Tekrar dene
                                </Button>
                              )}
                              {(st === 'completed' || st === 'failed' || st === 'cancelled') && (
                                <Button size="sm" variant="ghost" onClick={() => void adminApi.cloudDeleteJob(jid).then(loadJobs)}>
                                  Kaldır
                                </Button>
                              )}
                            </div>
                          </td>
                        </tr>
                      )
                    })}
                  </tbody>
                </table>
              </div>
            )}
          </div>
        </div>
      )}
    </div>
  )
}
