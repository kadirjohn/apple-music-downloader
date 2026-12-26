import { useEffect, useRef, type ReactNode } from 'react'
import { Link, useLocation } from 'react-router-dom'
import { GlassLayer } from '@/components/liquid-glass/glass-layer'
import { GlassLens } from '@/components/liquid-glass/glass-lens'

export type NavItem = { to: string; label: string; icon: ReactNode; end?: boolean }

// The lens takes the light of a press, not the track under it (as in the kit's own tabs).
const TRACK = { pointerLight: false }

/**
 * The site's sections as one glass capsule whose selection travels as a lens.
 *
 * These are links, not the kit's tabs: they change the address, can be opened in a new tab
 * and are announced as navigation. The lens is the kit's own and only needs to know where
 * the highlight is.
 */
export function GlassNav({
  items,
  label,
  className = '',
  iconOnly = false,
}: {
  items: NavItem[]
  label: string
  className?: string
  /** Remove label text from the DOM on narrow viewports so GlassLens never paints clipped text. */
  iconOnly?: boolean
}) {
  const { pathname } = useLocation()
  const navRef = useRef<HTMLElement>(null)
  const current = items.find((i) => (i.end ? pathname === i.to : pathname === i.to || pathname.startsWith(`${i.to}/`)))

  useEffect(() => {
    navRef.current?.dispatchEvent(new Event('glass-measure'))
  }, [iconOnly, items.length])

  return (
    <nav
      ref={navRef}
      className={`capsule glass-nav ${iconOnly ? 'is-icon-only' : ''} ${className}`.trim()}
      aria-label={label}
      data-glass-host=""
    >
      <GlassLayer surface="hybrid" swell={false} floating optics={TRACK} />
      <GlassLens value={current?.to ?? ''} orientation="horizontal" surface="hybrid" />
      {items.map((i) => (
        <Link
          key={i.to}
          to={i.to}
          data-glass-option=""
          draggable={false}
          aria-label={iconOnly ? i.label : undefined}
          title={iconOnly ? i.label : undefined}
          aria-current={i === current ? 'page' : undefined}
        >
          {i === current && <span aria-hidden data-glass-highlight="" />}
          {i.icon}
          {!iconOnly && <span>{i.label}</span>}
        </Link>
      ))}
    </nav>
  )
}
