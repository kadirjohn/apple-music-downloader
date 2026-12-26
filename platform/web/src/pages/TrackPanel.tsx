import { useEffect, useRef } from 'react'
import { Link } from 'react-router-dom'
import type { GuestTrack } from '../api/guest'
import { useGuestOpen, useStatus } from '../api/status'
import { Button } from '../components/Button'
import { Cover } from '../components/Cover'
import { IconShare, IconX } from '../components/icons'
import { Toggle } from '../components/Toggle'
import { Empty, clockDuration, formatBytes } from '../components/ui'
import type { Wanted } from '../downloads/backends'
import { DownloadButton, levelOf, progressLine } from '../downloads/DownloadButton'
import { useDownloads } from '../downloads/DownloadsProvider'
import { shareTrack } from '../share'

export function wantedOf(track: GuestTrack): Wanted | null {
  const profile = track.profiles[0]
  if (!profile) return null
  return {
    trackId: track.track_id,
    profileId: profile.profile_id,
    revision: track.revision,
    title: track.title,
    artist: track.artist,
    album: track.album,
    format: profile.format ?? profile.display_name,
  }
}

/** One song and what can be done with it: beside the results, as a phone's sheet, or alone. */
export function TrackPanel({
  track,
  onClose,
  coverName,
  heading: Heading = 'h2',
}: {
  track: GuestTrack
  onClose?: () => void
  coverName?: string
  heading?: 'h1' | 'h2'
}) {
  const downloads = useDownloads()
  const status = useStatus()
  const guestOpen = useGuestOpen()
  const panel = useRef<HTMLElement>(null)
  const wanted = wantedOf(track)
  const item = downloads.forTrack(track.track_id)
  const kept = wanted && downloads.saved(wanted.trackId, wanted.profileId, wanted.revision)
  const note = item ? progressLine(item) : kept ? 'Bu tarayıcıda bir kopyası var; sunucuya gitmeden iner' : ''
  const profile = track.profiles[0]

  // Focus follows the panel in, so Escape closes it and a screen reader is taken to it. The
  // page must not jump for that.
  const closable = onClose !== undefined
  useEffect(() => {
    if (closable) panel.current?.focus({ preventScroll: true })
  }, [closable])

  return (
    <aside
      ref={panel}
      className="pub-detail"
      aria-label="Seçilen parça"
      tabIndex={-1}
      style={{ outline: 'none' }}
      onKeyDown={(e) => {
        if (e.key === 'Escape') onClose?.()
      }}
    >
      <Cover title={track.title} level={levelOf(item, downloads.asking.has(track.track_id))} name={coverName} />
      <div style={{ minWidth: 0 }}>
        <Heading>{track.title}</Heading>
        <div className="who">{track.artist}</div>
        <div className="specs">
          {track.album && <span>{track.album}</span>}
          {track.duration_ms ? <span>{clockDuration(track.duration_ms)}</span> : null}
          {profile?.format && <span>{profile.format}</span>}
          {profile?.bytes ? <span>{formatBytes(profile.bytes)}</span> : null}
        </div>
      </div>
      <div className="panel-actions">
        <DownloadButton wanted={wanted} />
        <Button
          variant="glass"
          size="lg"
          iconOnly
          icon={<IconShare />}
          aria-label="Paylaş"
          title="Paylaş"
          onClick={() =>
            void shareTrack({ trackId: track.track_id, title: track.title, artist: track.artist }, { guestOpen: guestOpen !== false, publicUrl: status?.public_url })
          }
        />
      </div>
      <p className="sheet-note" aria-live="polite">
        {note}
      </p>
      <div className="toggle-row">
        <Toggle
          label="Bu tarayıcıda da sakla"
          description="Bu tarayıcıyı kullanan herkes görebilir."
          checked={downloads.keep}
          onChange={downloads.setKeep}
        />
      </div>
      {onClose && (
        <Button variant="plain" size="sm" iconOnly icon={<IconX size={16} />} className="sheet-close" aria-label="Kapat" onClick={onClose} />
      )}
    </aside>
  )
}

export function GuestClosed({ trackId }: { trackId?: string }) {
  return (
    <Empty
      title="Misafir erişimi kapatıldı"
      hint="Devam etmek için hesabınla giriş yap."
      action={
        <Button variant="primary" asChild>
          <Link to={trackId ? `/login?next=${encodeURIComponent(`/tracks/${trackId}`)}` : '/login'}>Giriş yap</Link>
        </Button>
      }
    />
  )
}
