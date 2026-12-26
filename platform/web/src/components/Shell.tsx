import { useEffect, useLayoutEffect, useRef, useSyncExternalStore, type DragEvent, type MouseEvent, type PointerEvent as ReactPointerEvent, type ReactNode } from 'react'
import { Link, useLocation } from 'react-router-dom'
import { GlassLayer, followGlass } from '@/components/liquid-glass/glass-layer'
import { GlassToaster } from '@/components/liquid-glass/glass-toast'
import { DownloadDock } from '../downloads/DownloadDock'
import { MiniPlayer, usePlayer } from '../player/player'
import { Button } from './Button'
import { AppleLogo, BrandThemeIcon } from './BrandMark'
import { finishSiteBrandSplit, requestHomeReset, useSiteBrandPhase } from './brandSession'
import { ConfirmHost } from './confirm'
import { setAmbience } from './Cover'
import { IconMoon, IconSun } from './icons'
import { toggleTheme, useTheme } from './theme'

export function useMedia(query: string): boolean {
  return useSyncExternalStore(
    (fn) => {
      const list = matchMedia(query)
      list.addEventListener('change', fn)
      return () => list.removeEventListener('change', fn)
    },
    () => matchMedia(query).matches,
  )
}

export const PHONE = '(max-width: 760px)'

/** Calm, Apple-like nearly critically damped spring (0 → 1) with a very gentle settle. */
function calmSpring(t: number, omega = 6.6, zeta = 0.82): number {
  if (t <= 0) return 0
  if (t >= 1) return 1
  const wd = omega * Math.sqrt(1 - zeta * zeta)
  const raw = 1 - Math.exp(-zeta * omega * t) * (Math.cos(wd * t) + ((zeta * omega) / wd) * Math.sin(wd * t))
  const end = 1 - Math.exp(-zeta * omega) * (Math.cos(wd) + ((zeta * omega) / wd) * Math.sin(wd))
  return raw / end
}

/** What every page stands in: the light, the bar, the shelf, the player and the messages. */
export function Shell({ home, bar, tabbar, children }: { home: string; bar: ReactNode; tabbar?: ReactNode; children: ReactNode }) {
  const { pathname } = useLocation()
  const { current } = usePlayer()
  const theme = useTheme()
  const brandPhase = useSiteBrandPhase()
  const showSite = brandPhase !== 'idle'
  const clusterRef = useRef<HTMLDivElement>(null)
  const appleRef = useRef<HTMLAnchorElement>(null)
  const siteRef = useRef<HTMLAnchorElement>(null)
  const brandDragRef = useRef<{ dragged: boolean; cleanup?: () => void }>({ dragged: false })

  useEffect(() => () => brandDragRef.current.cleanup?.(), [])

  const onBrandPointerDown = (e: ReactPointerEvent<HTMLAnchorElement>) => {
    if (e.button !== 0) return
    brandDragRef.current.cleanup?.()
    const startX = e.clientX
    const startY = e.clientY
    const pointerId = e.pointerId
    brandDragRef.current.dragged = false
    const onMove = (ev: PointerEvent) => {
      if (ev.pointerId !== pointerId) return
      if (Math.hypot(ev.clientX - startX, ev.clientY - startY) > 6) {
        brandDragRef.current.dragged = true
      }
    }
    const onEnd = (ev: PointerEvent) => {
      if (ev.pointerId !== pointerId) return
      cleanup()
    }
    const cleanup = () => {
      window.removeEventListener('pointermove', onMove, true)
      window.removeEventListener('pointerup', onEnd, true)
      window.removeEventListener('pointercancel', onEnd, true)
      brandDragRef.current.cleanup = undefined
    }
    brandDragRef.current.cleanup = cleanup
    window.addEventListener('pointermove', onMove, { passive: true, capture: true })
    window.addEventListener('pointerup', onEnd, { passive: true, capture: true })
    window.addEventListener('pointercancel', onEnd, { passive: true, capture: true })
  }

  const onBrandClick = (e: MouseEvent<HTMLAnchorElement>) => {
    if (brandDragRef.current.dragged) {
      e.preventDefault()
      brandDragRef.current.dragged = false
      return
    }
    requestHomeReset()
  }

  const preventNativeDrag = (e: DragEvent<HTMLAnchorElement>) => {
    e.preventDefault()
  }

  // Every page starts at its top, in its own light.
  useEffect(() => {
    window.scrollTo(0, 0)
    setAmbience(null)
  }, [pathname])

  // Seamless liquid-glass droplet separation:
  // - Pure translate3d + width (no CSS scale, no host opacity fade, no lightGlass flash)
  //   so both WebGL2 canvases stay pixel-aligned across the COHESION midline with zero seam.
  // - Starts as a 48x48 circle tucked flush inside Apple Music's right semicircle, then
  //   buds cleanly out to the right while expanding into the `music.kadirca.com` pill.
  useLayoutEffect(() => {
    if (brandPhase !== 'splitting') return
    const cluster = clusterRef.current
    const apple = appleRef.current
    const site = siteRef.current
    if (!cluster || !apple || !site) {
      finishSiteBrandSplit()
      return
    }

    const barH = Math.round(apple.offsetHeight || 48)
    const gap = 10
    const targetW = Math.max(barH, Math.ceil(site.getBoundingClientRect().width))
    const tuckedX = -(barH + gap) // right edge of 48x48 circle sits flush with Apple Music's right edge
    let raf = 0
    let startAt = 0
    const DURATION = 860

    const setCohere = (px: number | null) => {
      if (px === null) {
        delete apple.dataset.glassCohere
        delete site.dataset.glassCohere
        return
      }
      const val = String(Math.round(px))
      apple.dataset.glassCohere = val
      site.dataset.glassCohere = val
    }

    // Tuck completely behind Apple Music before first paint: zero premature overhang.
    setCohere(14)
    site.style.width = `${barH}px`
    site.style.transform = `translate3d(${tuckedX}px, 0, 0)`
    site.style.setProperty('--brand-content-blur', '5px')
    site.style.setProperty('--brand-content-opacity', '0')
    apple.style.transform = 'translate3d(0px, 0, 0)'
    followGlass(cluster)

    const tick = (now: number) => {
      if (!startAt) startAt = now
      const p = Math.min(1, (now - startAt) / DURATION)

      // Subtle counterbalance shift on Apple Music (pure translate3d, no glow/flash, no scale).
      const appleX = -3.5 * Math.sin(Math.min(1, p / 0.72) * Math.PI) * (1 - p * 0.35)
      apple.style.transform = `translate3d(${appleX.toFixed(2)}px, 0, 0)`

      // Site pill emerges from Apple Music's right curve and opens smoothly into full width.
      const travel = calmSpring(p, 6.4, 0.82)
      const x = tuckedX * (1 - travel)
      const growT = Math.min(1, Math.max(0, (p - 0.14) / 0.72))
      const widthEase = 1 - Math.pow(1 - growT, 3)
      const curW = barH + (targetW - barH) * widthEase
      site.style.width = `${curW.toFixed(1)}px`
      site.style.transform = `translate3d(${x.toFixed(2)}px, 0, 0)`

      // Icon and domain emerge cleanly out of a soft blur once the pill has cleared Apple Music.
      const reveal = Math.min(1, Math.max(0, (p - 0.36) / 0.42))
      site.style.setProperty('--brand-content-blur', `${((1 - reveal) * 5).toFixed(2)}px`)
      site.style.setProperty('--brand-content-opacity', reveal.toFixed(3))

      // Subtle native-grade COHESION meniscus (14px max) that thins down to native cohesion as the gap opens.
      if (p < 0.48) {
        setCohere(14)
      } else if (p < 0.72) {
        const k = 1 - (p - 0.48) / 0.24
        setCohere(14 * k * k)
      } else {
        setCohere(null)
      }

      followGlass(cluster)
      apple.dispatchEvent(new Event('glass-measure'))
      site.dispatchEvent(new Event('glass-measure'))

      if (p < 1) {
        raf = requestAnimationFrame(tick)
      } else {
        apple.style.transform = ''
        site.style.transform = ''
        site.style.width = ''
        site.style.removeProperty('--brand-content-blur')
        site.style.removeProperty('--brand-content-opacity')
        setCohere(null)
        apple.dispatchEvent(new Event('glass-measure'))
        site.dispatchEvent(new Event('glass-measure'))
        finishSiteBrandSplit()
      }
    }

    raf = requestAnimationFrame(() => {
      raf = requestAnimationFrame(tick)
    })

    return () => {
      cancelAnimationFrame(raf)
      apple.style.transform = ''
      site.style.transform = ''
      site.style.width = ''
      site.style.removeProperty('--brand-content-blur')
      site.style.removeProperty('--brand-content-opacity')
      setCohere(null)
    }
  }, [brandPhase])

  return (
    <div className={`app ${tabbar ? 'has-tabbar' : ''} ${current ? 'has-player' : ''}`}>
      <a className="skip-link" href="#main">
        İçeriğe geç
      </a>
      <div className="ambience" aria-hidden="true" />
      <header className="topbar pub-header">
        <div className="brand-cluster" ref={clusterRef}>
          <Link
            ref={appleRef}
            to={home}
            draggable={false}
            onPointerDown={onBrandPointerDown}
            onClick={onBrandClick}
            onDragStart={preventNativeDrag}
            className="brand capsule"
            aria-label="music.kadirca ana sayfa"
            data-glass-host=""
            data-glass-cohere-max="16"
          >
            <GlassLayer surface="hybrid" />
            <span className="brand-mark">
              <AppleLogo size={19} />
            </span>
            <span className="brand-wordmark" translate="no">Music</span>
          </Link>
          {showSite && (
            <Link
              ref={siteRef}
              to={home}
              draggable={false}
              onPointerDown={onBrandPointerDown}
              onClick={onBrandClick}
              onDragStart={preventNativeDrag}
              className="capsule brand-site"
              aria-label="music.kadirca.com"
              data-glass-host=""
              data-glass-cohere-max="16"
            >
              <GlassLayer surface="hybrid" slack={{ x: 160, y: 0 }} />
              <span className="brand-site-inner">
                <BrandThemeIcon theme={theme} size={24} />
                <span className="brand-domain" translate="no">music.kadirca.com</span>
              </span>
            </Link>
          )}
        </div>
        {bar}
      </header>
      <main className="main" id="main" tabIndex={-1}>
        {children}
      </main>
      <DownloadDock />
      <MiniPlayer />
      {tabbar}
      <ConfirmHost />
      {/* The page stays still when a message arrives: the kit's ripple would pull at the text. */}
      <GlassToaster gather={false} className="toasts" title="Bildirimler" labels={{ less: 'Topla', clear: 'Temizle' }} aria-label="Bildirimler" />
    </div>
  )
}

export function ThemeButton() {
  const theme = useTheme()
  const label = theme === 'dark' ? 'Açık temaya geç' : 'Koyu temaya geç'
  return (
    <Button
      variant="glass"
      size="lg"
      iconOnly
      icon={theme === 'dark' ? <IconSun /> : <IconMoon />}
      onClick={toggleTheme}
      aria-label={label}
      title={label}
    />
  )
}
