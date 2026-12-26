import { useState } from 'react'
import { Button } from '../components/Button'
import { Cover } from '../components/Cover'
import { IconCheck, IconChevronRight, IconDownload, IconRefresh, IconX } from '../components/icons'
import { levelOf, progressLine } from './DownloadButton'
import { useDownloads, type Download } from './DownloadsProvider'

/** Everything on its way to this device, on every page, so leaving one never loses a file. */
export function DownloadDock() {
  const { items } = useDownloads()
  const [open, setOpen] = useState(true)
  if (items.length === 0) return null
  return (
    <section className="dock" aria-label="İndirmeler">
      <button type="button" className="dock-head" aria-expanded={open} onClick={() => setOpen((o) => !o)}>
        İndirmeler <span className="count">{items.length}</span>
        <IconChevronRight size={16} />
      </button>
      {open && (
        <div className="dock-list">
          {items.map((d) => (
            <Row key={d.id} d={d} />
          ))}
        </div>
      )}
    </section>
  )
}

function Row({ d }: { d: Download }) {
  const { cancel, collect, dismiss, start } = useDownloads()
  return (
    <div className="pub-item" data-stage={d.stage}>
      <Cover title={d.title} level={levelOf(d)} />
      <div className="meta">
        <span className="title">{d.title}</span>
        <span className={d.stage === 'failed' ? 'sub err' : 'sub'} role={d.stage === 'failed' ? 'alert' : undefined}>
          {progressLine(d)}
        </span>
      </div>
      <div className="actions">
        {d.stage === 'ready' && (
          <Button size="sm" icon={<IconDownload size={15} />} onClick={() => void collect(d)}>
            Al
          </Button>
        )}
        {d.stage === 'failed' && (
          <Button size="sm" variant="ghost" iconOnly icon={<IconRefresh size={15} />} aria-label={`${d.title}: yeniden dene`} onClick={() => void start(d)} />
        )}
        {d.stage === 'done' ? (
          <span className="on-device">
            <IconCheck size={18} />
          </span>
        ) : (
          <Button
            size="sm"
            variant="ghost"
            iconOnly
            icon={<IconX size={15} />}
            aria-label={d.stage === 'failed' ? `${d.title}: kapat` : `${d.title}: iptal`}
            onClick={() => (d.stage === 'failed' ? dismiss(d.id) : void cancel(d))}
          />
        )}
      </div>
    </div>
  )
}
