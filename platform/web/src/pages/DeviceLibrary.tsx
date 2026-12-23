import { useCallback, useEffect, useState } from 'react'
import { Link } from 'react-router-dom'
import { Cover } from '../guest/Cover'
import {
  DeviceStorageError,
  clear,
  exportBlob,
  get,
  list,
  onLibraryChanged,
  remove,
  usage,
  type DeviceFileMeta,
} from '../guest/deviceLibrary'
import { formatBytes, relativeTime } from '../components/ui'
import { IconAlert, IconDownload, IconInbox } from '../components/icons'

/**
 * "Bu cihazda" — the browser's own archive.
 *
 * Opening this page never contacts the server for media: every row is a file already in
 * IndexedDB, and exporting one reads it straight from the blob. That is what makes the
 * second download work with the network blocked.
 */
export function DeviceLibrary() {
  const [files, setFiles] = useState<DeviceFileMeta[] | null>(null)
  const [totals, setTotals] = useState({ files: 0, bytes: 0 })
  const [error, setError] = useState('')
  const [confirmClear, setConfirmClear] = useState(false)
  const [notice, setNotice] = useState('')

  const reload = useCallback(async () => {
    try {
      const rows = await list()
      setFiles(rows)
      setTotals(await usage())
      setError('')
    } catch (err) {
      // A blocked or broken database is a state to explain, not a crash.
      setFiles([])
      setError(
        err instanceof DeviceStorageError
          ? err.message
          : 'Tarayıcıdaki kayıtlar okunamadı.',
      )
    }
  }, [])

  useEffect(() => {
    void reload()
    return onLibraryChanged(() => void reload())
  }, [reload])

  async function exportOne(meta: DeviceFileMeta) {
    const file = await get(meta.key)
    if (!file) {
      // The row outlived its bytes. Remove the hollow record so the list stops lying.
      await remove(meta.key)
      void reload()
      return
    }
    if (!exportBlob(file.blob, file.filename)) {
      setNotice('Tarayıcı indirmeyi başlatmadı. Tekrar deneyin.')
      return
    }
    setNotice('Dosya indirildi.')
  }

  async function removeOne(key: string) {
    await remove(key)
    void reload()
  }

  async function clearAll() {
    await clear()
    setConfirmClear(false)
    setNotice('Bu sitenin tarayıcı arşivi temizlendi.')
    void reload()
  }

  return (
    <div className="pub-main">
      <div className="pub-device-head">
        <div>
          <h1>Bu cihazda</h1>
          <p className="sub">
            Bu tarayıcı profilinde saklanan dosyalar. Yalnızca bu profil ve bu site
            adresiyle görünür; temizlemek İndirilenler klasörünüze dokunmaz.
          </p>
        </div>
        {files && files.length > 0 && (
          <div className="row" style={{ gap: 'var(--s-2)' }}>
            <span className="small faint" style={{ fontVariantNumeric: 'tabular-nums' }}>
              {totals.files} dosya · {formatBytes(totals.bytes)}
            </span>
            {confirmClear ? (
              <>
                <button className="pub-btn danger" onClick={() => void clearAll()}>
                  Onayla
                </button>
                <button className="pub-btn quiet" onClick={() => setConfirmClear(false)}>
                  Vazgeç
                </button>
              </>
            ) : (
              <button className="pub-btn" onClick={() => setConfirmClear(true)}>
                Arşivi temizle
              </button>
            )}
          </div>
        )}
      </div>

      {notice && (
        <div className="pub-error is-ok" role="status" style={{ marginBottom: 'var(--s-4)' }}>
          <span>{notice}</span>
        </div>
      )}
      {error && (
        <div className="pub-error" role="alert" style={{ marginBottom: 'var(--s-4)' }}>
          <IconAlert size={16} />
          <span>{error}</span>
        </div>
      )}

      {files === null && (
        <div className="pub-empty" aria-busy="true">
          <span className="small">Yükleniyor…</span>
        </div>
      )}

      {files && files.length === 0 && !error && (
        <div className="pub-empty">
          <IconInbox size={26} />
          <strong>Bu tarayıcıda kayıtlı parça yok.</strong>
          <p className="small">İndirdiğiniz dosyalar burada görünecek.</p>
          <Link className="pub-btn solid" to="/public">
            Parça ara
          </Link>
        </div>
      )}

      {files && files.length > 0 && (
        <div className="pub-queue">
          {files.map((f) => (
            <div className="pub-item" key={f.key}>
              <Cover title={f.title} />
              <div className="meta">
                <span className="title">{f.title}</span>
                <span className="sub">
                  {f.artist}
                  {f.format ? ` · ${f.format}` : ''} · {formatBytes(f.bytes)}
                </span>
                <span className="sub">{relativeTime(f.savedAt)}</span>
              </div>
              <div className="actions">
                <button className="pub-btn solid" onClick={() => void exportOne(f)}>
                  <IconDownload size={15} />
                  Cihazdan indir
                </button>
                <button className="pub-btn quiet" onClick={() => void removeOne(f.key)}>
                  Kaldır
                </button>
              </div>
            </div>
          ))}
        </div>
      )}
    </div>
  )
}
