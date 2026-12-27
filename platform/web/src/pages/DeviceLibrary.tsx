import { useCallback, useEffect, useState, type CSSProperties } from 'react'
import { Link } from 'react-router-dom'
import { GlassLayer } from '@/components/liquid-glass/glass-layer'
import { GlassTabs } from '@/components/liquid-glass/glass-tabs'
import { Button } from '../components/Button'
import { confirm } from '../components/confirm'
import { Cover, Equalizer } from '../components/Cover'
import { IconDownload, IconPlay, IconTrash } from '../components/icons'
import { notify, warn } from '../components/notify'
import { Empty, ErrorBanner, TrackListSkeleton, formatBytes, relativeTime } from '../components/ui'
import {
  CACHE_LIMIT_PRESETS,
  DeviceStorageError,
  clear,
  exportBlob,
  get,
  getCacheLimit,
  list,
  onLibraryChanged,
  remove,
  setCacheLimit,
  space,
  type DeviceFileMeta,
} from '../downloads/deviceLibrary'
import { usePlayer } from '../player/player'

const METER_OPTICS = { pointerLight: false }

function coverSrcFor(home: string, f: DeviceFileMeta): string | undefined {
  if (f.artworkDataUrl) return f.artworkDataUrl
  if (f.artworkUrl) return f.artworkUrl
  if (!f.trackId) return undefined
  return home === '/public'
    ? `/api/platform/v1/guest/tracks/${encodeURIComponent(f.trackId)}/artwork`
    : `/api/platform/v1/catalog/tracks/${encodeURIComponent(f.trackId)}/artwork`
}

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
  const [cacheLimit, setCacheLimitState] = useState<number>(() => getCacheLimit())
  const { current, playing, toggle, stop } = usePlayer()

  const reload = useCallback(async () => {
    try {
      setFiles(await list())
      setError('')
      setRoom(await space())
      setCacheLimitState(getCacheLimit())
    } catch (err) {
      setFiles([])
      setError(err instanceof DeviceStorageError ? err.message : 'Tarayıcıdaki kayıtlar okunamadı.')
    }
  }, [])

  useEffect(() => {
    void reload()
    return onLibraryChanged(() => void reload())
  }, [reload])

  function chooseCacheLimit(raw: string) {
    const next = Number(raw)
    setCacheLimit(next)
    setCacheLimitState(next)
  }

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
  const effectiveCap = cacheLimit > 0 ? cacheLimit : (room?.quota ?? 0)
  const usedForMeter = cacheLimit > 0 ? bytes : (room?.used ?? bytes)
  const usedPct = effectiveCap > 0 ? Math.min(100, Math.max(bytes > 0 ? 1.5 : 0, (usedForMeter / effectiveCap) * 100)) : 0
  const selectedPreset = String(CACHE_LIMIT_PRESETS.some((p) => p.bytes === cacheLimit) ? cacheLimit : 0)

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

      {files !== null && (
        <div className="cache-controls">
          <div className="cache-controls-top">
            <span className="small muted">Önbellek limiti</span>
            <GlassTabs
              aria-label="Tarayıcı önbellek limiti"
              size="sm"
              value={selectedPreset}
              onValueChange={chooseCacheLimit}
              options={CACHE_LIMIT_PRESETS.map((p) => ({ value: String(p.bytes), label: p.label }))}
            />
          </div>
          {effectiveCap > 0 && (
            <div className="shelf-space">
              <span className="small muted">
                {files.length} dosya · {formatBytes(bytes)}
                {cacheLimit > 0
                  ? ` / ${formatBytes(cacheLimit)} seçili limit`
                  : room
                    ? ` · tarayıcının ayırdığı ${formatBytes(room.quota)} içinde`
                    : ''}
              </span>
              <div className="glass-progress-track" data-glass-host="" aria-hidden="true">
                <GlassLayer surface="hybrid" swell={false} optics={METER_OPTICS} />
                <div className="glass-progress-clip">
                  <div className="glass-progress-fill" style={{ '--pct': `${usedPct}%` } as CSSProperties} />
                </div>
              </div>
            </div>
          )}
        </div>
      )}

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
          {files.length > 5 && (
            <div className="row-between">
              <span />
              <input type="search" className="compact" value={filter} onChange={(e) => setFilter(e.target.value)} placeholder="Bu cihazda ara" aria-label="Bu cihazda ara" />
            </div>
          )}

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
                    <Cover title={f.title} src={coverSrcFor(home, f)} />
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
