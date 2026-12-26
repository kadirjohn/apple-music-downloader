import { useCallback, useEffect, useState } from 'react'
import { Link } from 'react-router-dom'
import { Button } from '../components/Button'
import { confirm } from '../components/confirm'
import { Cover, Equalizer } from '../components/Cover'
import { IconDownload, IconPlay, IconTrash } from '../components/icons'
import { notify, warn } from '../components/notify'
import { Empty, ErrorBanner, TrackListSkeleton, formatBytes, relativeTime } from '../components/ui'
import { DeviceStorageError, clear, exportBlob, get, list, onLibraryChanged, remove, space, type DeviceFileMeta } from '../downloads/deviceLibrary'
import { usePlayer } from '../player/player'

/**
 * "Bu cihazda": the files this browser keeps.
 *
 * Nothing on this page asks the server for media. Every row is already here, so it plays,
 * and is saved to the disk again, with the network unplugged.
 */
export function DeviceLibrary({ home }: { home: string }) {
  const [files, setFiles] = useState<DeviceFileMeta[] | null>(null)
  const [error, setError] = useState('')
  const [filter, setFilter] = useState('')
  const [room, setRoom] = useState<{ used: number; quota: number } | null>(null)
  const { current, playing, toggle, stop } = usePlayer()

  const reload = useCallback(async () => {
    try {
      setFiles(await list())
      setError('')
      setRoom(await space())
    } catch (err) {
      setFiles([])
      setError(err instanceof DeviceStorageError ? err.message : 'Tarayıcıdaki kayıtlar okunamadı.')
    }
  }, [])

  useEffect(() => {
    void reload()
    return onLibraryChanged(() => void reload())
  }, [reload])

  async function exportOne(meta: DeviceFileMeta) {
    const file = await get(meta.key)
    if (!file) {
      // The row outlived its bytes (a browser may clear either). It must stop promising.
      await remove(meta.key)
      warn(`${meta.title} artık bu tarayıcıda yok`, { description: 'Tarayıcı yer açmak için silmiş. Yeniden indirebilirsin.' })
      return
    }
    if (exportBlob(file.blob, file.filename)) notify(`${meta.title} indirildi`)
    else warn('Tarayıcı indirmeyi başlatmadı', { description: 'Yeniden dene.' })
  }

  async function removeOne(meta: DeviceFileMeta) {
    if (current?.key === meta.key) stop()
    await remove(meta.key)
  }

  async function clearAll() {
    const yes = await confirm({
      title: 'Bu tarayıcıdaki tüm parçalar silinsin mi?',
      description: 'İndirilenler klasöründeki dosyalar yerinde kalır.',
      action: 'Tümünü sil',
    })
    if (!yes) return
    stop()
    await clear()
    notify('Bu tarayıcıdaki arşiv temizlendi')
  }

  const needle = filter.trim().toLocaleLowerCase('tr')
  const shown = files?.filter((f) => !needle || `${f.title} ${f.artist} ${f.album ?? ''}`.toLocaleLowerCase('tr').includes(needle))
  const bytes = files?.reduce((sum, f) => sum + (f.bytes || 0), 0) ?? 0

  return (
    <>
      <div className="page-title">
        <h1>Bu cihazda</h1>
        <span className="spacer" />
        {files && files.length > 0 && (
          <Button variant="glass" icon={<IconTrash />} onClick={() => void clearAll()}>
            Arşivi temizle
          </Button>
        )}
      </div>

      {error && <ErrorBanner message={error} />}
      {files === null && <TrackListSkeleton rows={4} />}

      {files && files.length === 0 && !error && (
        <Empty
          title="Bu tarayıcıda kayıtlı parça yok"
          hint="İndirdiğin parçaların bir kopyası burada durur; internetsiz dinler, sunucuya gitmeden yeniden kaydedersin."
          action={
            <Button variant="primary" asChild>
              <Link to={home}>Parça ara</Link>
            </Button>
          }
        />
      )}

      {files && shown && files.length > 0 && (
        <div className="stack">
          <div className="row-between">
            <div className="shelf-space" style={{ flex: 1 }}>
              <span className="small muted">
                {files.length} dosya · {formatBytes(bytes)}
                {room ? ` · tarayıcının ayırdığı ${formatBytes(room.quota)} içinde` : ''}
              </span>
              {room && (
                <div className="meter" aria-hidden="true">
                  <span style={{ width: `${Math.min(100, Math.max(1, (room.used / room.quota) * 100))}%` }} />
                </div>
              )}
            </div>
            {files.length > 5 && (
              <input type="search" className="compact" value={filter} onChange={(e) => setFilter(e.target.value)} placeholder="Bu cihazda ara" aria-label="Bu cihazda ara" />
            )}
          </div>

          <div className="arrive">
            {shown.map((f) => {
              const isCurrent = current?.key === f.key
              return (
                <div className={`pub-item ${isCurrent ? 'is-current' : ''}`} key={f.key}>
                  <button
                    type="button"
                    className="cover-play"
                    aria-label={isCurrent && playing ? `${f.title}: duraklat` : `${f.title}: çal`}
                    onClick={() => toggle(f)}
                  >
                    <Cover title={f.title} />
                    <span className="glyph">{isCurrent ? <Equalizer paused={!playing} /> : <IconPlay size={20} />}</span>
                  </button>
                  <div className="meta">
                    <span className="title">{f.title}</span>
                    <span className="sub">{[f.artist, f.format, formatBytes(f.bytes), relativeTime(f.savedAt)].filter(Boolean).join(' · ')}</span>
                  </div>
                  <div className="actions">
                    <Button icon={<IconDownload size={16} />} aria-label="Cihazdan indir" title="Cihazdan indir" onClick={() => void exportOne(f)}>
                      <span className="label">Cihazdan indir</span>
                    </Button>
                    <Button variant="ghost" iconOnly icon={<IconTrash size={18} />} aria-label="Kaldır" title="Kaldır" onClick={() => void removeOne(f)} />
                  </div>
                </div>
              )
            })}
            {shown.length === 0 && <Empty title="Eşleşen parça yok" icon="info" />}
          </div>
          <p className="small faint">Yalnızca bu tarayıcıda ve bu adreste görünür. Bu tarayıcıyı kullanan herkes açabilir.</p>
        </div>
      )}
    </>
  )
}
