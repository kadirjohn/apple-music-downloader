import { useEffect, type CSSProperties } from 'react'
import { GlassLayer } from '@/components/liquid-glass/glass-layer'
import { Button } from '../components/Button'
import { Equalizer } from '../components/Cover'
import { IconCheck, IconDownload, IconX } from '../components/icons'
import { formatBytes, roughly } from '../components/ui'
import type { Wanted } from './backends'
import { useDownloads, type Download } from './DownloadsProvider'

/**
 * A ring that closes smoothly as the file arrives. Reads progress via an object ref or
 * directly from DownloadsProvider (see LiveRing) so GlassSwap never sees a changing
 * primitive prop and never re-blurs or remounts the circle on every percentage tick.
 */
export function Ring({ progress }: { progress?: number }) {
  const unknown = progress === undefined
  const clamped = unknown ? 0.25 : Math.min(1, Math.max(0, progress))
  return (
    <svg
      className={unknown ? 'ring is-unknown' : clamped === 0 ? 'ring is-zero' : 'ring'}
      viewBox="0 0 20 20"
      aria-hidden="true"
      style={{ '--p': clamped } as CSSProperties}
    >
      <circle cx="10" cy="10" r="7.5" />
      <circle cx="10" cy="10" r="7.5" pathLength="1" />
    </svg>
  )
}

/** Live-updating progress ring whose props stay stable across ticks so GlassSwap never re-blurs it. */
function LiveRing({ trackId }: { trackId: string }) {
  const { forTrack } = useDownloads()
  return <Ring progress={progressView(forTrack(trackId)).fraction ?? undefined} />
}

const LABEL: Record<Download['stage'], string> = {
  queued: 'Sırada',
  preparing: 'Hazırlanıyor',
  ready: 'Dosyayı al',
  connecting: 'Bağlanıyor',
  receiving: 'İniyor',
  saving: 'Kaydediliyor',
  done: 'İndirildi',
  handed_off: 'Tarayıcı indiriyor',
  failed: 'Yeniden dene',
}

function stageText(stage?: string): string {
  switch (stage) {
    case 'resolving':
      return 'Apple Music bağlantısı kuruluyor'
    case 'downloading':
      return 'Apple Music’ten hazırlanıyor'
    case 'decrypting':
      return 'Ses çözülüyor'
    case 'packaging':
      return 'Dosya paketleniyor'
    default:
      return 'Sunucuda hazırlanıyor'
  }
}

/** Everything the page says about one download, so no two parts of it can disagree. */
export interface ProgressView {
  /** The meter is on screen. */
  busy: boolean
  /** Its heading. */
  badge: string
  /**
   * Bytes received on this device ÷ the file's size, in whole percent steps. Null while
   * that cannot be said. The server's own preparation is never counted in it.
   */
  fraction: number | null
  /** Where the cover's water stands; undefined when it is simply a cover. */
  level: number | undefined
  /** The line of text under the button. */
  note: string
}

export function progressView(d: Download | undefined, isAsking = false): ProgressView {
  const idle: ProgressView = { busy: false, badge: '', fraction: null, level: undefined, note: '' }
  const waiting = { ...idle, busy: true, level: 0 }
  if (isAsking) return { ...waiting, badge: 'İsteniyor' }
  if (!d) return idle
  switch (d.stage) {
    case 'queued': {
      const ahead = (d.position ?? 1) - 1
      const place = ahead > 0 ? `Sırada · önünde ${ahead} parça var` : 'Sırada · birazdan başlıyor'
      const note = d.etaSeconds ? `${place} · yaklaşık ${roughly(d.etaSeconds)}` : `${place}, hazır olunca kendiliğinden iner`
      return { ...waiting, badge: 'Sırada', note }
    }
    case 'preparing': {
      const what = stageText(d.progressStage)
      return { ...waiting, badge: what, note: d.etaSeconds ? `${what} · yaklaşık ${roughly(d.etaSeconds)}` : what }
    }
    case 'ready':
      return { ...idle, note: d.expiresInSeconds ? `Hazır · ${roughly(d.expiresInSeconds)} içinde alınmalı` : 'Hazır · cihaza aktarılabilir' }
    case 'connecting':
      return { ...waiting, badge: 'Bağlanıyor', fraction: 0, note: 'Bağlanıyor…' }
    case 'receiving': {
      const received = d.received ?? 0
      const total = d.bytes ?? 0
      const badge = 'Cihaza aktarılıyor'
      if (!total || received > total) {
        // More than announced means the size was wrong: the water stays at the top rather than falling.
        return { ...waiting, badge, level: total ? 1 : 0, note: `${formatBytes(received)} indi` }
      }
      const percent = Math.floor((Math.max(0, received) * 100) / total)
      const amount = received ? ` · ${formatBytes(received)} / ${formatBytes(total)}` : ''
      return { busy: true, badge, fraction: percent / 100, level: percent / 100, note: `Cihaza iniyor${amount} · %${percent}` }
    }
    case 'saving':
      return { busy: true, badge: 'Kaydediliyor', fraction: 1, level: 1, note: 'Kaydediliyor' }
    case 'done':
      return { ...idle, fraction: 1, level: 1, note: d.note ?? 'İndirilenlere kaydedildi' }
    case 'handed_off':
      return { ...idle, note: 'Tarayıcı indiriyor; indirme listesinden izlenir' }
    case 'failed':
      return { ...idle, note: d.problem ?? 'İndirilemedi' }
  }
}

/** What stands under the button while something is happening, or nothing. */
export function progressLine(d: Download | undefined): string {
  return progressView(d).note
}

/** The level a track's cover stands at: undefined when it is simply a cover. */
export function levelOf(d: Download | undefined, asking = false): number | undefined {
  return progressView(d, asking).level
}

/** What a track's button says and does at this moment. */
function useAction(wanted: Wanted | null) {
  const { start, collect, forTrack, asking, saved, exportSaved } = useDownloads()
  const d = wanted ? forTrack(wanted.trackId) : undefined
  const isAsking = wanted !== null && asking.has(wanted.trackId)
  const waiting = isAsking || progressView(d).busy
  const over = d?.stage === 'done' || d?.stage === 'handed_off'
  const copy = wanted ? saved(wanted) : undefined

  function press() {
    if (!wanted || waiting || over) return
    if (d?.stage === 'ready') void collect(d)
    else if (copy) void exportSaved(copy.key).then((ok) => (ok ? undefined : start(wanted)))
    else void start(wanted)
  }

  // Keep the button label stable per stage so GlassSwap plays its blur morph once on
  // stage transitions instead of continuously re-blurring on every percentage tick.
  const label = isAsking ? 'İsteniyor' : d ? LABEL[d.stage] : copy ? 'Cihazdan indir' : 'İndir'

  const icon = isAsking ? (
    <Ring />
  ) : (d?.stage === 'connecting' || d?.stage === 'receiving' || d?.stage === 'saving') && wanted ? (
    <LiveRing trackId={wanted.trackId} />
  ) : waiting ? (
    <Equalizer />
  ) : d?.stage === 'done' ? (
    <IconCheck />
  ) : (
    <IconDownload />
  )
  return { d, waiting, press, label, icon }
}

const PROGRESS_OPTICS = { pointerLight: false }

/** Liquid Glass progress meter shown while a track is queued, preparing, or transferring. */
export function GlassProgressBar({ wanted }: { wanted: Wanted | null }) {
  const { forTrack, asking } = useDownloads()
  const d = wanted ? forTrack(wanted.trackId) : undefined
  const isAsking = wanted !== null && asking.has(wanted.trackId)
  const { busy, badge, fraction } = progressView(d, isAsking)
  if (!busy) return null

  const pct = fraction === null ? undefined : Math.round(fraction * 100)

  return (
    <div className="glass-progress" role="progressbar" aria-label={badge} aria-valuemin={0} aria-valuemax={100} aria-valuenow={pct}>
      <div className="glass-progress-meta">
        <span className="glass-progress-stage">
          <span className={`glass-progress-dot ${d?.stage === 'queued' || isAsking ? 'is-queued' : 'is-active'}`} aria-hidden="true" />
          {badge}
        </span>
        <span className="glass-progress-pct">{pct === undefined ? '…' : `%${pct}`}</span>
      </div>
      <div className="glass-progress-track" data-glass-host="">
        <GlassLayer surface="hybrid" swell={false} optics={PROGRESS_OPTICS} />
        <div className="glass-progress-clip">
          {/* Keyed, so the indeterminate sweep never shrinks into 0% and looks like a step back. */}
          <div
            key={pct === undefined ? 'indeterminate' : 'measured'}
            className={pct === undefined ? 'glass-progress-fill is-indeterminate' : 'glass-progress-fill'}
            style={pct === undefined ? undefined : ({ '--pct': `${pct}%` } as CSSProperties)}
          />
        </div>
      </div>
    </div>
  )
}

/**
 * The page's one action for a track, saying what it really is at every moment: ask, wait,
 * receive, done; or, with a copy already here, save that copy without the server.
 */
export function DownloadButton({ wanted, disabled }: { wanted: Wanted | null; disabled?: boolean }) {
  const { cancel, show } = useDownloads()
  const { d, waiting, press, label, icon } = useAction(wanted)
  const trackId = wanted?.trackId
  useEffect(() => (trackId ? show(trackId) : undefined), [trackId, show])
  return (
    <>
      <Button
        variant="primary"
        size="lg"
        className="sheet-action"
        icon={icon}
        disabled={disabled || !wanted}
        aria-busy={waiting || undefined}
        onClick={press}
      >
        {label}
      </Button>
      {d && (d.stage === 'queued' || d.stage === 'preparing' || d.stage === 'connecting' || d.stage === 'receiving') && (
        <Button variant="glass" size="lg" iconOnly icon={<IconX />} aria-label="İptal" title="İptal" onClick={() => void cancel(d)} />
      )}
    </>
  )
}

/** The line under that button: how far it is, and the way out if the browser refused the file. */
export function DownloadNote({ wanted }: { wanted: Wanted | null }) {
  const { forTrack, saved } = useDownloads()
  const d = wanted ? forTrack(wanted.trackId) : undefined
  const kept = !d && wanted && saved(wanted)
  return (
    <p className={d?.stage === 'failed' ? 'sheet-note err' : 'sheet-note'}>
      {kept ? 'Bu tarayıcıda bir kopyası var; sunucuya gitmeden iner' : progressLine(d)}
      {d?.again && (
        <button type="button" className="text-btn" onClick={d.again}>
          Yeniden kaydet
        </button>
      )}
    </p>
  )
}

/** The same action beside a search result, as an icon. */
export function QuickDownload({ wanted }: { wanted: Wanted }) {
  const { waiting, press, label, icon } = useAction(wanted)
  return (
    <Button
      variant="ghost"
      iconOnly
      icon={icon}
      aria-label={`${wanted.title}: ${label}`}
      title={label}
      aria-busy={waiting || undefined}
      onClick={press}
    />
  )
}
