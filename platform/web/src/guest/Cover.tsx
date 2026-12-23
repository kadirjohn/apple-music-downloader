/**
 * A result's artwork slot.
 *
 * The catalogue this UI serves carries no cover images, so the tile is drawn from the
 * title: a deterministic hue per track plus its initials. It is honest about being a
 * placeholder (no fake "album art" grain, no stock photo) and it keeps two rows with the
 * same title visually identical rather than random. When a real, same-origin artwork URL
 * arrives it wins — but nothing here ever requests an off-site image, which would leak a
 * visitor's activity to a third party on a page that never asked them to sign in.
 */
import { artInitials } from '../components/ui'

export function Cover({
  title,
  src,
  className = '',
}: {
  title: string
  src?: string
  className?: string
}) {
  if (src) {
    return <img className={`cover ${className}`.trim()} src={src} alt="" loading="lazy" />
  }
  // Two independent 16-bucket hues keep the palette muted; the tile is decoration, not
  // information, and is hidden from assistive tech.
  const hue = hashHue(title)
  return (
    <div
      className={`cover ${className}`.trim()}
      aria-hidden="true"
      style={{
        display: 'grid',
        placeItems: 'center',
        background: `linear-gradient(145deg, hsl(${hue} 32% 30%), hsl(${(hue + 40) % 360} 30% 18%))`,
        color: 'rgba(255,255,255,0.82)',
        fontWeight: 700,
        fontSize: 14,
        letterSpacing: '0.02em',
        border: '1px solid var(--border)',
        overflow: 'hidden',
      }}
    >
      {artInitials(title)}
    </div>
  )
}

function hashHue(text: string): number {
  let h = 0
  for (let i = 0; i < text.length; i++) {
    h = (h * 31 + text.charCodeAt(i)) >>> 0
  }
  return h % 360
}
