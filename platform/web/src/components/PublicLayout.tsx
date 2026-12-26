import { useEffect } from 'react'
import { Link, Outlet, useLocation } from 'react-router-dom'
import { useAuth } from '../auth/AuthContext'
import { guestBackend } from '../downloads/backends'
import { DownloadsProvider } from '../downloads/DownloadsProvider'
import { PlayerProvider } from '../player/player'
import { Button } from './Button'
import { GlassNav, type NavItem } from './GlassNav'
import { IconDevice, IconSearch } from './icons'
import { PHONE, Shell, ThemeButton, useMedia } from './Shell'

const NAV: NavItem[] = [
  { to: '/public', label: 'Ara', icon: <IconSearch size={17} />, end: true },
  { to: '/public/device', label: 'Bu cihazda', icon: <IconDevice size={17} /> },
]

/** The shell for visitors: no account, nothing of the member's side. */
export function PublicLayout() {
  const { user } = useAuth()
  const { pathname } = useLocation()
  const phone = useMedia(PHONE)

  useEffect(() => {
    document.title = 'music.kadirca'
  }, [pathname])

  return (
    <DownloadsProvider backend={guestBackend}>
      <PlayerProvider>
        <Shell
          home="/public"
          bar={
            <div className="pub-nav">
              <GlassNav items={NAV} label="Site" iconOnly={phone} />
              <ThemeButton />
              {/* Always in reach: it is the way out of the visitor's side. */}
              <Button variant="glass" size="lg" asChild>
                {user ? <Link to="/">Hesabım</Link> : <Link to="/login">Giriş yap</Link>}
              </Button>
            </div>
          }
        >
          <div className="page" key={pathname}>
            <Outlet />
          </div>
        </Shell>
      </PlayerProvider>
    </DownloadsProvider>
  )
}
