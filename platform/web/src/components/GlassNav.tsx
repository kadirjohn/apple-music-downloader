import type { ReactNode } from 'react'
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
export function GlassNav({ items, label, className = '' }: { items: NavItem[]; label: string; className?: string }) {
  const { pathname } = useLocation()
  const current = items.find((i) => (i.end ? pathname === i.to : pathname === i.to || pathname.startsWith(`${i.to}/`)))
  return (
    <nav className={`capsule glass-nav ${className}`} aria-label={label} data-glass-host="">
      <GlassLayer surface="hybrid" swell={false} floating optics={TRACK} />
      <GlassLens value={current?.to ?? ''} orientation="horizontal" surface="hybrid" />
      {items.map((i) => (
        <Link key={i.to} to={i.to} data-glass-option="" draggable={false} aria-current={i === current ? 'page' : undefined}>
          {i === current && <span aria-hidden data-glass-highlight="" />}
          {i.icon}
          <span>{i.label}</span>
        </Link>
      ))}
    </nav>
  )
}
