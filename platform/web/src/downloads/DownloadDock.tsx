import { useState } from 'react'
import { Button } from '../components/Button'
import { Cover, Equalizer } from '../components/Cover'
import { IconCheck, IconChevronRight, IconDownload, IconRefresh, IconX } from '../components/icons'
import { levelOf, progressLine } from './DownloadButton'
import { useDownloads, type Download } from './DownloadsProvider'

/**
 * Everything on its way to this device, on every page, so leaving one never loses a file.
 * One file is one small capsule; several fold into a line that opens. A track whose own button
 * is on the page is left out: that button already says all of this.
 */
export function DownloadDock() {
  const { items, shown } = useDownloads()
  const [open, setOpen] = useState(false)
  const rows = items.filter((d) => !shown.has(d.trackId))
  const several = rows.length > 1
  const done = rows.filter((d) => d.stage === 'done').length
  const running = rows.some((d) => d.stage !== 'done' && d.stage !== 'handed_off')
  return (
    <>
      {/* Said once, at the end. Announcing every step of the progress would never stop. */}
      <div className="visually-hidden" role="status">
        {items.map((d) => (d.stage === 'done' ? `${d.title} indirildi. ` : d.stage === 'failed' ? `${d.title} indirilemedi. ` : ''))}
      </div>
      {rows.length > 0 && (
        <section className="dock" aria-label="İndirmeler">
          {several && (
            <button type="button" className="dock-head" aria-expanded={open} onClick={() => setOpen((o) => !o)}>
              {running ? <Equalizer /> : <IconCheck size={16} />}
              {rows.length} indirme
              {done > 0 && <span className="count">{done} tamam</span>}
              <IconChevronRight size={16} />
            </button>
          )}
          {(open || !several) && (
            <div className="dock-list">
              {rows.map((d) => (
                <Row key={d.id} d={d} />
              ))}
            </div>
          )}
        </section>
      )}
    </>
  )
}

function Row({ d }: { d: Download }) {
  const { cancel, collect, dismiss, start } = useDownloads()
  const over = d.stage === 'done' || d.stage === 'handed_off' || d.stage === 'failed'
  return (
    <div className="pub-item" data-stage={d.stage}>
      <Cover title={d.title} level={levelOf(d)} settled={d.stage === 'done'} />
      <div className="meta">
        <span className="title">{d.title}</span>
        <span className={d.stage === 'failed' ? 'sub err' : 'sub'}>{progressLine(d)}</span>
      </div>
      <div className="actions">
        {d.stage === 'ready' && (
          <Button size="sm" icon={<IconDownload size={15} />} onClick={() => void collect(d)}>
            Al
          </Button>
        )}
        {d.stage === 'failed' && (
          <Button size="sm" variant="ghost" iconOnly icon={<IconRefresh size={15} />} aria-label={`${d.title}: yeniden dene`} title="Yeniden dene" onClick={() => void start(d)} />
        )}
        {d.again && (
          <Button size="sm" variant="ghost" iconOnly icon={<IconDownload size={15} />} aria-label={`${d.title}: yeniden kaydet`} title="Yeniden kaydet" onClick={d.again} />
        )}
        <Button
          size="sm"
          variant="ghost"
          iconOnly
          disabled={d.stage === 'saving'}
          icon={<IconX size={15} />}
          aria-label={over ? `${d.title}: kapat` : `${d.title}: iptal`}
          onClick={() => (over ? dismiss(d.id) : void cancel(d))}
        />
      </div>
    </div>
  )
}
