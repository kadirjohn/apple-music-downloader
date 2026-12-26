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
  const clamped = unknown ? 0.25 : Math.min(1, Math.max(0.02, progress))
  return (
    <svg className={unknown ? 'ring is-unknown' : 'ring'} viewBox="0 0 20 20" aria-hidden="true" style={{ '--p': clamped } as CSSProperties}>
      <circle cx="10" cy="10" r="7.5" />
      <circle cx="10" cy="10" r="7.5" pathLength="1" />
    </svg>
  )
}

/** Live-updating progress ring whose props stay stable across ticks so GlassSwap never re-blurs it. */
function LiveRing({ trackId, mode }: { trackId: string; mode: 'preparing' | 'receiving' }) {
  const { forTrack } = useDownloads()
  const d = forTrack(trackId)
  const p = d && (mode === 'receiving' || (mode === 'preparing' && d.progress !== undefined && d.progress > 0)) ? d.progress : undefined
  return <Ring progress={p} />
}

const LABEL: Record<Download['stage'], string> = {
  queued: 'Sırada',
  preparing: 'Hazırlanıyor',
  ready: 'Dosyayı al',
  receiving: 'İniyor',
  done: 'İndirildi',
  failed: 'Yeniden dene',
}

function stageText(stage?: string): string {
  switch (stage) {
    case 'resolving':
      return 'Apple Music bağlantısı kuruluyor'
    case 'downloading':
      return 'Apple Music’ten indiriliyor'
    case 'decrypting':
      return 'Ses çözülüyor'
    case 'packaging':
      return 'Dosya paketleniyor'
    default:
      return 'Sunucuda hazırlanıyor'
  }
}

/** Combined 0–1 progress across server acquisition (0–0.72) and browser transfer (0.72–1). */
export function overallProgress(d: Download | undefined): number | undefined {
  if (!d) return undefined
  switch (d.stage) {
    case 'preparing':
      return d.progress !== undefined ? Math.min(0.72, Math.max(0.03, d.progress * 0.72)) : undefined
    case 'ready':
      return 0.74
    case 'receiving':
      return d.progress !== undefined ? 0.74 + 0.26 * Math.min(1, Math.max(0, d.progress)) : 0.82
    case 'done':
      return 1
    default:
      return undefined
  }
}

/** What stands under the button while something is happening, or nothing. */
export function progressLine(d: Download | undefined): string {
  if (!d) return ''
  switch (d.stage) {
    case 'queued': {
      const ahead = (d.position ?? 1) - 1
      const place = ahead > 0 ? `Sırada · önünde ${ahead} parça var` : 'Sırada · birazdan başlıyor'
      return d.etaSeconds ? `${place} · yaklaşık ${roughly(d.etaSeconds)}` : `${place}, hazır olunca kendiliğinden iner`
    }
    case 'preparing': {
      const what = stageText(d.progressStage)
      if (d.progress !== undefined && d.progress > 0) {
        return `${what} · %${Math.round(d.progress * 100)}`
      }
      return d.etaSeconds ? `${what} · yaklaşık ${roughly(d.etaSeconds)}` : what
    }
    case 'ready':
      return d.expiresInSeconds ? `Hazır · ${roughly(d.expiresInSeconds)} içinde alınmalı` : 'Hazır · cihaza aktarılıyor'
    case 'receiving': {
      const pct = d.progress !== undefined ? ` · %${Math.round(d.progress * 100)}` : ''
      return d.received ? `Cihaza iniyor · ${formatBytes(d.received)}${d.bytes ? ` / ${formatBytes(d.bytes)}` : ''}${pct}` : 'Cihaza aktarılıyor'
    }
    case 'done':
      return d.note ?? 'İndirilenlere kaydedildi'
    case 'failed':
      return d.problem ?? 'İndirilemedi'
  }
}

/** The level a track's cover stands at: undefined when it is simply a cover. */
export function levelOf(d: Download | undefined, asking = false): number | undefined {
  if (!d) return asking ? 0 : undefined
  switch (d.stage) {
    case 'queued':
      return 0.05
    case 'preparing':
      return 0.08 + 0.56 * (d.progress ?? 0.12)
    case 'ready':
      return 0.68
    case 'receiving':
      return 0.68 + 0.32 * (d.progress ?? 0.35)
    default:
      return undefined
  }
}

/** What a track's button says and does at this moment. */
function useAction(wanted: Wanted | null) {
  const { start, collect, forTrack, asking, saved, exportSaved } = useDownloads()
  const d = wanted ? forTrack(wanted.trackId) : undefined
  const isAsking = wanted !== null && asking.has(wanted.trackId)
  const waiting = isAsking || d?.stage === 'queued' || d?.stage === 'preparing' || d?.stage === 'receiving'
  const copy = wanted ? saved(wanted) : undefined

  function press() {
    if (!wanted || waiting || d?.stage === 'done') return
    if (d?.stage === 'ready') void collect(d)
    else if (copy) void exportSaved(copy.key).then((ok) => (ok ? undefined : start(wanted)))
    else void start(wanted)
  }

  // Keep the button label stable per stage so GlassSwap plays its blur morph once on
  // stage transitions instead of continuously re-blurring on every percentage tick.
  let label = isAsking ? 'İsteniyor' : d ? LABEL[d.stage] : copy ? 'Cihazdan indir' : 'İndir'
  if (d?.stage === 'preparing') {
    label = d.progressStage === 'downloading' ? 'İndiriliyor' : 'Hazırlanıyor'
  }

  const icon = isAsking ? (
    <Ring />
  ) : d?.stage === 'receiving' && wanted ? (
    <LiveRing trackId={wanted.trackId} mode="receiving" />
  ) : d?.stage === 'preparing' && wanted && d.progress !== undefined && d.progress > 0 ? (
    <LiveRing trackId={wanted.trackId} mode="preparing" />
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
  const active = isAsking || (d !== undefined && (d.stage === 'queued' || d.stage === 'preparing' || d.stage === 'ready' || d.stage === 'receiving'))
  if (!active) return null

  const pctValue = d?.stage === 'preparing' || d?.stage === 'receiving' ? overallProgress(d) : d?.stage === 'ready' ? 0.74 : undefined
  const indeterminate = pctValue === undefined
  const pct = indeterminate ? 0 : Math.round(pctValue * 100)
  const badge = isAsking
    ? 'İsteniyor'
    : d?.stage === 'queued'
      ? 'Sırada'
      : d?.stage === 'preparing'
        ? stageText(d.progressStage)
        : d?.stage === 'ready'
          ? 'Hazır'
          : 'Cihaza aktarılıyor'

  return (
    <div className="glass-progress" role="progressbar" aria-label={badge} aria-valuemin={0} aria-valuemax={100} aria-valuenow={indeterminate ? undefined : pct}>
      <div className="glass-progress-meta">
        <span className="glass-progress-stage">
          <span className={`glass-progress-dot ${d?.stage === 'queued' || isAsking ? 'is-queued' : 'is-active'}`} aria-hidden="true" />
          {badge}
        </span>
        <span className="glass-progress-pct">{indeterminate ? '…' : `%${pct}`}</span>
      </div>
      <div className="glass-progress-track" data-glass-host="">
        <GlassLayer surface="hybrid" swell={false} optics={PROGRESS_OPTICS} />
        <div
          className={indeterminate ? 'glass-progress-fill is-indeterminate' : 'glass-progress-fill'}
          style={indeterminate ? undefined : ({ '--pct': `${pct}%` } as CSSProperties)}
        />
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
      {d && (d.stage === 'queued' || d.stage === 'preparing' || d.stage === 'receiving') && (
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
  const { d, waiting, press, label, icon } = useAction(wanted)
  return (
    <Button
      variant="ghost"
      iconOnly
      icon={icon}
      aria-label={`${wanted.title}: ${label}`}
      title={d ? progressLine(d) : label}
      aria-busy={waiting || undefined}
      onClick={press}
    />
  )
}
