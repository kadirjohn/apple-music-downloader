import { useEffect, useLayoutEffect, useRef, useSyncExternalStore, type ReactNode } from 'react'
import { Link, useLocation } from 'react-router-dom'
import { GlassLayer, followGlass, lightGlass } from '@/components/liquid-glass/glass-layer'
import { GlassToaster } from '@/components/liquid-glass/glass-toast'
import { DownloadDock } from '../downloads/DownloadDock'
import { MiniPlayer, usePlayer } from '../player/player'
import { Button } from './Button'
import { AppleLogo, BrandThemeIcon } from './BrandMark'
import { finishSiteBrandSplit, useSiteBrandPhase } from './brandSession'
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

/** Damped spring curve: 0 → 1 with slight organic overshoot and clean settle. */
function springEase(t: number, omega = 8.5, zeta = 0.62): number {
  if (t <= 0) return 0
  if (t >= 1) return 1
  const wd = omega * Math.sqrt(1 - zeta * zeta)
  const decay = Math.exp(-zeta * omega * t)
  const raw = 1 - decay * (Math.cos(wd * t) + (zeta * omega / wd) * Math.sin(wd * t))
  // Normalize end so t=1 hits 1.0 seamlessly.
  const endDecay = Math.exp(-zeta * omega)
  const endRaw = 1 - endDecay * (Math.cos(wd) + (zeta * omega / wd) * Math.sin(wd))
  return raw / endRaw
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

  // Every page starts at its top, in its own light.
  useEffect(() => {
    window.scrollTo(0, 0)
    setAmbience(null)
  }, [pathname])

  // Drive both capsules on RAF while splitting so WebGL2 COHESION stretches a thick
  // liquid bridge between them, pinches it off, and recoils both bubbles elastically.
  useLayoutEffect(() => {
    if (brandPhase !== 'splitting') return
    const cluster = clusterRef.current
    const apple = appleRef.current
    const site = siteRef.current
    if (!cluster || !apple || !site) {
      finishSiteBrandSplit()
      return
    }

    const startOffset = -Math.max(96, Math.round(apple.offsetWidth * 0.92))
    let raf = 0
    let startAt = 0
    let flashed = false
    const DURATION = 980

    const setCohere = (px: number) => {
      const val = String(Math.round(px))
      apple.dataset.glassCohere = val
      site.dataset.glassCohere = val
    }

    // Initial state before first paint: site bubble tucked inside Apple Music's body, melted as one.
    setCohere(34)
    site.style.opacity = '0'
    site.style.transform = `translate3d(${startOffset}px, 0, 0) scale(0.76, 0.92)`
    site.style.setProperty('--brand-content-blur', '8px')
    site.style.setProperty('--brand-content-opacity', '0')
    apple.style.transform = 'translate3d(0px, 0, 0) scale(1, 1)'
    followGlass(cluster)

    const tick = (now: number) => {
      if (!startAt) startAt = now
      const elapsed = now - startAt
      const p = Math.min(1, elapsed / DURATION)

      if (!flashed && elapsed >= 60) {
        flashed = true
        lightGlass(apple)
      }

      // 1. Apple Music capsule motion: swells right slightly to push the bubble out (0..0.24),
      //    pulls left under surface tension (0.24..0.56), then recoils elastically back to 0 (0.56..1).
      let appleX = 0
      let appleSX = 1
      let appleSY = 1
      if (p < 0.24) {
        const u = p / 0.24
        const s = Math.sin(u * Math.PI * 0.5)
        appleX = 5 * s
        appleSX = 1 + 0.06 * s
        appleSY = 1 - 0.035 * s
      } else if (p < 0.56) {
        const u = (p - 0.24) / 0.32
        const s = Math.sin(u * Math.PI * 0.5)
        appleX = 5 - 14 * s // pulls back to -9px under bridge tension
        appleSX = 1.06 + 0.03 * Math.sin(u * Math.PI)
        appleSY = 0.965 - 0.025 * Math.sin(u * Math.PI)
      } else {
        const u = (p - 0.56) / 0.44
        const settle = springEase(u, 11, 0.52)
        appleX = -9 * (1 - settle)
        // Quick squash-and-stretch recoil as the neck snaps.
        const bounce = Math.exp(-5.5 * u) * Math.sin(u * Math.PI * 2.1)
        appleSX = 1 - 0.065 * bounce
        appleSY = 1 + 0.05 * bounce
      }
      apple.style.transform = `translate3d(${appleX.toFixed(2)}px, 0, 0) scale(${appleSX.toFixed(4)}, ${appleSY.toFixed(4)})`

      // 2. Site capsule motion: emerges from inside Apple Music, drags across the cohesion zone,
      //    pinches off around p=0.56, overshoots slightly right, and settles cleanly at 0.
      const travel = p < 0.12 ? 0 : springEase((p - 0.12) / 0.88, 7.6, 0.6)
      const siteX = startOffset * (1 - travel)
      const siteOp = Math.min(1, Math.max(0, (p - 0.08) / 0.18))
      const pinch = Math.exp(-Math.pow((p - 0.46) / 0.16, 2))
      const siteSX = 0.78 + 0.22 * Math.min(1.06, travel) + 0.07 * pinch
      const siteSY = 0.92 + 0.08 * Math.min(1, travel) - 0.055 * pinch
      site.style.opacity = siteOp.toFixed(3)
      site.style.transform = `translate3d(${siteX.toFixed(2)}px, 0, 0) scale(${siteSX.toFixed(4)}, ${siteSY.toFixed(4)})`

      // Content sharpens out of a liquid blur as the bubble separates.
      const reveal = Math.min(1, Math.max(0, (p - 0.34) / 0.38))
      site.style.setProperty('--brand-content-blur', `${((1 - reveal) * 7).toFixed(2)}px`)
      site.style.setProperty('--brand-content-opacity', reveal.toFixed(3))

      // 3. Real WebGL2 COHESION bridge softness: thick (36px) while stretching, pinches to 0 on snap!
      if (p < 0.52) {
        setCohere(36)
      } else if (p < 0.68) {
        const snap = 1 - (p - 0.52) / 0.16
        setCohere(36 * snap * snap)
      } else {
        setCohere(0)
      }

      // Keep the glass engine tracking both hosts every frame.
      followGlass(cluster)
      apple.dispatchEvent(new Event('glass-measure'))
      site.dispatchEvent(new Event('glass-measure'))

      if (p < 1) {
        raf = requestAnimationFrame(tick)
      } else {
        apple.style.transform = ''
        site.style.transform = ''
        site.style.opacity = ''
        site.style.removeProperty('--brand-content-blur')
        site.style.removeProperty('--brand-content-opacity')
        setCohere(0)
        apple.dispatchEvent(new Event('glass-measure'))
        site.dispatchEvent(new Event('glass-measure'))
        finishSiteBrandSplit()
      }
    }

    // Wait 2 frames so the newly mounted site GlassLayer paints its first frame before pulling away.
    raf = requestAnimationFrame(() => {
      raf = requestAnimationFrame(tick)
    })

    return () => {
      cancelAnimationFrame(raf)
      apple.style.transform = ''
      site.style.transform = ''
      site.style.opacity = ''
      site.style.removeProperty('--brand-content-blur')
      site.style.removeProperty('--brand-content-opacity')
      setCohere(0)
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
            className="brand capsule"
            aria-label="music.kadirca ana sayfa"
            data-glass-host=""
            data-glass-cohere="0"
            data-glass-cohere-max="36"
          >
            <GlassLayer surface="hybrid" pulse={brandPhase === 'splitting' ? 1 : 0} />
            <span className="brand-mark">
              <AppleLogo size={19} />
            </span>
            <span className="brand-wordmark" translate="no">Music</span>
          </Link>
          {showSite && (
            <Link
              ref={siteRef}
              to={home}
              className="capsule brand-site"
              aria-label="music.kadirca.com"
              data-glass-host=""
              data-glass-cohere="0"
              data-glass-cohere-max="36"
            >
              <GlassLayer surface="hybrid" />
              <BrandThemeIcon theme={theme} size={24} />
              <span className="brand-domain" translate="no">music.kadirca.com</span>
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
