import { useEffect, useSyncExternalStore, type ReactNode } from 'react'
import { Link, useLocation } from 'react-router-dom'
import { GlassLayer } from '@/components/liquid-glass/glass-layer'
import { GlassToaster } from '@/components/liquid-glass/glass-toast'
import { DownloadDock } from '../downloads/DownloadDock'
import { MiniPlayer, usePlayer } from '../player/player'
import { Button } from './Button'
import { AppleLogo } from './BrandMark'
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

/** What every page stands in: the light, the bar, the shelf, the player and the messages. */
export function Shell({ home, bar, tabbar, children }: { home: string; bar: ReactNode; tabbar?: ReactNode; children: ReactNode }) {
  const { pathname } = useLocation()
  const { current } = usePlayer()

  // Every page starts at its top, in its own light.
  useEffect(() => {
    window.scrollTo(0, 0)
    setAmbience(null)
  }, [pathname])

  return (
    <div className={`app ${tabbar ? 'has-tabbar' : ''} ${current ? 'has-player' : ''}`}>
      <a className="skip-link" href="#main">
        İçeriğe geç
      </a>
      <div className="ambience" aria-hidden="true" />
      <header className="topbar pub-header">
        <Link to={home} className="brand capsule" aria-label="Music ana sayfa" data-glass-host="">
          <GlassLayer surface="hybrid" />
          <span className="brand-mark">
            <AppleLogo size={19} />
          </span>
          <span className="brand-wordmark" translate="no">Music</span>
        </Link>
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
