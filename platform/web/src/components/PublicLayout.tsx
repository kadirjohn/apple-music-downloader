import { useEffect, useState } from 'react'
import { Link, NavLink, Outlet, useLocation } from 'react-router-dom'
import { useAuth } from '../auth/AuthContext'
import { IconDownload, IconMoon, IconMusic, IconSun } from './icons'

type Theme = 'dark' | 'light'

/**
 * Theme for the public shell.
 *
 * Reads and writes are wrapped: a browser with storage disabled throws on `localStorage`,
 * and a public page that crashes because it could not remember a colour preference would
 * be a poor first impression. The failure mode is "start in the system theme".
 */
function readTheme(): Theme {
  try {
    const saved = localStorage.getItem('amdl-theme')
    if (saved === 'dark' || saved === 'light') return saved
  } catch {
    /* storage blocked: fall through to the system preference */
  }
  try {
    return window.matchMedia('(prefers-color-scheme: light)').matches ? 'light' : 'dark'
  } catch {
    return 'dark'
  }
}

function usePublicTheme() {
  const [theme, setTheme] = useState<Theme>(readTheme)
  useEffect(() => {
    document.documentElement.setAttribute('data-theme', theme)
    try {
      localStorage.setItem('amdl-theme', theme)
    } catch {
      /* the choice still applies for this visit */
    }
  }, [theme])
  return { theme, toggle: () => setTheme((t) => (t === 'dark' ? 'light' : 'dark')) }
}

/** The shell every visitor-facing page sits in: brand, device archive, theme, sign-in. */
export function PublicLayout() {
  const { theme, toggle } = usePublicTheme()
  const { user } = useAuth()
  const location = useLocation()

  // The public pages are separate documents from the member app; announcing the change
  // keeps a screen reader from reading a stale title after a client-side navigation.
  useEffect(() => {
    const titles: Record<string, string> = {
      '/public': 'AMDL · Parçanı bul',
      '/public/device': 'AMDL · Bu cihazda',
    }
    document.title = titles[location.pathname] ?? 'AMDL'
  }, [location.pathname])

  return (
    <div className="public-shell">
      <a className="skip-link" href="#pub-main">
        İçeriğe geç
      </a>
      <header className="pub-header">
        <Link to="/public" className="brand" aria-label="AMDL ana sayfa">
          <span className="brand-mark">
            <IconMusic size={15} />
          </span>
          <span>AMDL</span>
        </Link>
        <nav className="pub-nav" aria-label="Site">
          <NavLink to="/public/device" aria-label="Bu cihazda">
            <IconDownload size={16} />
            <span>Bu cihazda</span>
          </NavLink>
          <button
            type="button"
            className="pub-icon-btn"
            onClick={toggle}
            aria-label={theme === 'dark' ? 'Açık temaya geç' : 'Koyu temaya geç'}
            title={theme === 'dark' ? 'Açık tema' : 'Koyu tema'}
          >
            {theme === 'dark' ? <IconSun size={17} /> : <IconMoon size={17} />}
          </button>
          {/* Sign-in is always reachable: it is the exit from the guest surface, and a
              visitor who wants their own library should never have to hunt for it. */}
          {user ? (
            <NavLink to="/">Hesabıma dön</NavLink>
          ) : (
            <NavLink to="/login">Giriş yap</NavLink>
          )}
        </nav>
      </header>
      <main id="pub-main">
        <Outlet />
      </main>
    </div>
  )
}
