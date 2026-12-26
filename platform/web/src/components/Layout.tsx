import { useEffect, useMemo } from 'react'
import { Link, Outlet, useLocation, useNavigate } from 'react-router-dom'
import { useStatus } from '../api/status'
import { useAuth } from '../auth/AuthContext'
import { memberBackend } from '../downloads/backends'
import { DownloadsProvider } from '../downloads/DownloadsProvider'
import { PlayerProvider } from '../player/player'
import { Button } from './Button'
import { GlassNav, type NavItem } from './GlassNav'
import { IconAlert, IconDevice, IconDownload, IconLogout, IconSearch, IconSliders, IconTelegram } from './icons'
import { PHONE, Shell, ThemeButton, useMedia } from './Shell'

const TITLES: [prefix: string, title: string][] = [
  ['/requests', 'Taleplerim'],
  ['/device', 'Bu cihazda'],
  ['/telegram', 'Telegram'],
  ['/admin', 'Yönetim'],
  ['/account', 'Hesap'],
]

/** The shell for members. On a phone the sections move from the bar to the thumb. */
export function Layout() {
  const { user, logout } = useAuth()
  const navigate = useNavigate()
  const { pathname } = useLocation()
  const status = useStatus()
  const phone = useMedia(PHONE)
  const icon = phone ? 21 : 17
  const isAdmin = Boolean(user?.is_admin)

  useEffect(() => {
    document.title = `${TITLES.find(([p]) => pathname.startsWith(p))?.[1] ?? 'Ara'} · Music`
  }, [pathname])

  const items = useMemo<NavItem[]>(
    () => [
      { to: '/', label: 'Ara', icon: <IconSearch size={icon} />, end: true },
      { to: '/requests', label: 'Taleplerim', icon: <IconDownload size={icon} /> },
      { to: '/device', label: phone ? 'Cihazda' : 'Bu cihazda', icon: <IconDevice size={icon} /> },
      { to: '/telegram', label: 'Telegram', icon: <IconTelegram size={icon} /> },
      ...(isAdmin ? [{ to: '/admin', label: 'Yönetim', icon: <IconSliders size={icon} /> }] : []),
    ],
    [icon, isAdmin, phone],
  )

  // Without an account this frame shows only for the moment before the redirect.
  if (!user) return <Outlet />

  return (
    <DownloadsProvider backend={memberBackend}>
      <PlayerProvider>
        <Shell
          home="/"
          bar={
            <>
              {!phone && <GlassNav items={items} label="Ana gezinme" />}
              <ThemeButton />
              <Button variant="glass" size="lg" iconOnly asChild aria-label={`Hesap: ${user.username}`} title={user.username}>
                <Link to="/account">{user.username.slice(0, 1).toLocaleUpperCase('tr')}</Link>
              </Button>
              <Button
                variant="glass"
                size="lg"
                iconOnly
                icon={<IconLogout />}
                aria-label="Çıkış yap"
                title="Çıkış yap"
                onClick={() => void logout().then(() => navigate('/login'))}
              />
            </>
          }
          tabbar={phone ? <GlassNav items={items} label="Ana gezinme" className="tabbar" /> : undefined}
        >
          {status && status.status !== 'normal' && (
            <div className={`banner ${status.status === 'maintenance' ? 'err' : 'warn'}`} role="status" style={{ marginBottom: 'var(--s-4)' }}>
              <IconAlert size={18} />
              <span>
                {status.status === 'maintenance' ? 'Bakım modu: yeni talepler alınmıyor.' : 'Kısıtlı hizmet: bazı işlemler gecikebilir.'}
                {status.reason ? ` ${status.reason}` : ''}
              </span>
            </div>
          )}
          {/* The admin's own frame stays while its pages change, so it is one page here. */}
          <div className="page" key={pathname.startsWith('/admin') ? '/admin' : pathname}>
            <Outlet />
          </div>
        </Shell>
      </PlayerProvider>
    </DownloadsProvider>
  )
}
