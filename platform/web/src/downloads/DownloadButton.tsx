import type { CSSProperties } from 'react'
import { Button } from '../components/Button'
import { Equalizer } from '../components/Cover'
import { IconCheck, IconDownload, IconX } from '../components/icons'
import { formatBytes, formatDuration } from '../components/ui'
import type { Wanted } from './backends'
import { useDownloads, type Download } from './DownloadsProvider'

/** A ring that closes as the file arrives. The amount is a style, so the glass label around
 *  it does not animate its text on every step. */
export function Ring({ progress }: { progress?: number }) {
  return (
    <svg className={progress === undefined ? 'ring is-unknown' : 'ring'} viewBox="0 0 20 20" aria-hidden="true" style={{ '--p': progress ?? 0.25 } as CSSProperties}>
      <circle cx="10" cy="10" r="8" />
      <circle cx="10" cy="10" r="8" pathLength="1" />
    </svg>
  )
}

const LABEL: Record<Download['stage'], string> = {
  queued: 'Sırada',
  preparing: 'Hazırlanıyor',
  ready: 'Dosyayı al',
  receiving: 'İniyor',
  done: 'İndirildi',
  failed: 'Yeniden dene',
}

/** What stands under the button while something is happening, or nothing. */
export function progressLine(d: Download | undefined): string {
  if (!d) return ''
  switch (d.stage) {
    case 'queued':
    case 'preparing': {
      const place = d.position && d.position > 1 ? `Sırada ${d.position}.` : 'Hazırlanıyor'
      return d.etaSeconds ? `${place} · yaklaşık ${formatDuration(d.etaSeconds)}` : `${place}, hazır olunca kendiliğinden iner`
    }
    case 'ready':
      return d.expiresInSeconds ? `Hazır · ${formatDuration(d.expiresInSeconds)} içinde alınmalı` : 'Hazır'
    case 'receiving':
      return d.received ? `${formatBytes(d.received)}${d.bytes ? ` / ${formatBytes(d.bytes)}` : ''}` : 'Başlıyor'
    case 'done':
      return 'İndirilenler klasörüne kaydedildi'
    case 'failed':
      return d.problem ?? 'İndirilemedi'
  }
}

/** The level a track's cover stands at: undefined when it is simply a cover. */
export function levelOf(d: Download | undefined, asking = false): number | undefined {
  if (!d) return asking ? 0 : undefined
  switch (d.stage) {
    case 'queued':
      return 0.06
    case 'preparing':
      return 0.14
    case 'ready':
      return 0.2
    case 'receiving':
      return 0.2 + 0.8 * (d.progress ?? 0.3)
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
  // Only an exact revision counts as the same file; a member has none to compare.
  const copy = wanted?.revision ? saved(wanted.trackId, wanted.profileId, wanted.revision) : undefined

  function press() {
    if (!wanted || waiting || d?.stage === 'done') return
    if (d?.stage === 'ready') void collect(d)
    else if (copy) void exportSaved(copy.key).then((ok) => (ok ? undefined : start(wanted)))
    else void start(wanted)
  }

  const label = isAsking ? 'İsteniyor' : d ? LABEL[d.stage] : copy ? 'Cihazdan indir' : 'İndir'
  const icon = isAsking ? (
    <Ring />
  ) : d?.stage === 'receiving' ? (
    <Ring progress={d.progress} />
  ) : waiting ? (
    <Equalizer />
  ) : d?.stage === 'done' ? (
    <IconCheck />
  ) : (
    <IconDownload />
  )
  return { d, waiting, press, label, icon }
}

/**
 * The page's one action for a track, saying what it really is at every moment: ask, wait,
 * receive, done; or, with a copy already here, save that copy without the server.
 */
export function DownloadButton({ wanted, disabled }: { wanted: Wanted | null; disabled?: boolean }) {
  const { cancel } = useDownloads()
  const { d, waiting, press, label, icon } = useAction(wanted)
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
