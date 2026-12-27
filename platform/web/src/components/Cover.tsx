import { useEffect, useState, type CSSProperties, type ReactNode } from 'react'

/**
 * A track's picture. Authoritative artwork uses a same-origin URL, so the visitor's
 * browser never contacts Apple's CDN. Without artwork, or after an image error, the
 * tile falls back to the same hue and initials as before.
 *
 * With a `level` (0–1) the tile is a gauge: it stands dry and fills with its own colour as
 * the file arrives.
 */
export function Cover({
  title,
  src,
  level,
  settled = false,
  className = '',
  name,
  ink,
}: {
  title: string
  /** Same-origin artwork endpoint; remote artwork URLs are never accepted here. */
  src?: string
  level?: number
  /** The file is all here: the water holds for a moment, then fades off the artwork. */
  settled?: boolean
  className?: string
  /** A view-transition name, for the cover that travels between a row and its panel. */
  name?: string
  /** What is drawn on it in place of the initials. */
  ink?: ReactNode
}) {
  const [failed, setFailed] = useState(false)
  useEffect(() => setFailed(false), [src])
  const filling = level !== undefined
  const showImage = Boolean(src && !failed)
  return (
    <div
      className={`cover ${showImage ? 'has-artwork' : ''} ${filling ? 'is-filling' : ''} ${settled ? 'is-settled' : ''} ${className}`}
      aria-hidden="true"
      style={{ '--h': hueOf(title), '--level': level, viewTransitionName: name } as CSSProperties}
    >
      {filling && <span className="cover-dry" />}
      <span className="cover-wet" />
      {showImage ? (
        <img className="cover-image" src={src} alt="" loading="lazy" decoding="async" onError={() => setFailed(true)} />
      ) : (
        <span className="cover-ink">{ink ?? artInitials(title)}</span>
      )}
    </div>
  )
}

export function hueOf(text: string): number {
  let h = 0
  for (let i = 0; i < text.length; i++) {
    h = (h * 31 + text.charCodeAt(i)) >>> 0
  }
  return h % 360
}

/** Up to two letters: presentation, not metadata, and it never claims to be artwork. */
export function artInitials(text: string): string {
  const words = text.trim().split(/\s+/).filter(Boolean)
  if (words.length === 0) return '♪'
  if (words.length === 1) return words[0].slice(0, 2).toLocaleUpperCase('tr')
  return (words[0][0] + words[1][0]).toLocaleUpperCase('tr')
}

/** The light behind the page takes the colour of the track being looked at. */
export function setAmbience(title: string | null) {
  const root = document.documentElement.style
  if (title === null) root.removeProperty('--track-hue')
  else root.setProperty('--track-hue', String(hueOf(title)))
}

/** Four moving bars: something is being prepared, or is playing. */
export function Equalizer({ paused = false }: { paused?: boolean }) {
  return (
    <span className={`eq ${paused ? 'paused' : ''}`} aria-hidden="true">
      <i />
      <i />
      <i />
      <i />
    </span>
  )
}
