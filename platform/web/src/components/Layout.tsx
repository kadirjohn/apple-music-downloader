import { useEffect, useState } from 'react'
import { NavLink, Outlet, useNavigate } from 'react-router-dom'
import { useAuth } from '../auth/AuthContext'
import { statusApi } from '../api/endpoints'
import type { StatusResponse } from '../api/client'
import {
  IconAlbum,
  IconDownload,
  IconLogout,
  IconMoon,
  IconMusic,
  IconSearch,
  IconSliders,
  IconSun,
  IconTelegram,
  IconUsers,
} from './icons'

type Theme = 'dark' | 'light'

function initialTheme(): Theme {
  const saved = localStorage.getItem('amdl-theme')
  if (saved === 'dark' || saved === 'light') return saved
  // Dark is the product default; only an explicit light preference overrides it.
  return window.matchMedia('(prefers-color-scheme: light)').matches ? 'light' : 'dark'
}

/** Theme state, applied to <html data-theme> so every token switches at once. */
function useTheme() {
  const [theme, setTheme] = useState<Theme>(initialTheme)
  useEffect(() => {
    document.documentElement.setAttribute('data-theme', theme)
    localStorage.setItem('amdl-theme', theme)
  }, [theme])
  return { theme, toggle: () => setTheme((t) => (t === 'dark' ? 'light' : 'dark')) }
}

export function Layout() {
  const { user, logout } = useAuth()
  const nav = useNavigate()
  const [status, setStatus] = useState<StatusResponse | null>(null)
  const { theme, toggle } = useTheme()

  useEffect(() => {
    statusApi.status().then(setStatus).catch(() => setStatus(null))
  }, [])

  const impaired = status && status.status !== 'normal'

  return (
    <div className="app">
      <a className="skip-link" href="#main">
        İçeriğe geç
      </a>
      <header className="header">
        <NavLink to="/" className="brand" aria-label="AMDL Platform, ana sayfa">
          <span className="brand-mark">
            <IconMusic size={16} />
          </span>
          <span>AMDL</span>
        </NavLink>
        <nav className="nav" aria-label="Ana gezinme">
          <NavLink to="/" end>
            <IconSearch size={16} />
            Ara
          </NavLink>
          <NavLink to="/requests">
            <IconDownload size={16} />
            Taleplerim
          </NavLink>
          <NavLink to="/telegram">
            <IconTelegram size={16} />
            Telegram
          </NavLink>
          {user?.is_admin && (
            <NavLink to="/admin">
              <IconSliders size={16} />
              Yönetim
            </NavLink>
          )}
        </nav>
        <span className="spacer" />
        <div className="row" style={{ gap: 'var(--s-2)' }}>
          <button
            className="ghost icon"
            onClick={toggle}
            aria-label={theme === 'dark' ? 'Açık temaya geç' : 'Koyu temaya geç'}
            title={theme === 'dark' ? 'Açık tema' : 'Koyu tema'}
          >
            {theme === 'dark' ? <IconSun size={18} /> : <IconMoon size={18} />}
          </button>
          {user && (
            <NavLink to="/account" className="row" style={{ gap: 'var(--s-2)', color: 'var(--text)' }}>
              <span className="badge">
                <IconUsers size={13} />
                {user.username}
              </span>
            </NavLink>
          )}
          {user && (
            <button
              className="ghost icon"
              aria-label="Çıkış yap"
              title="Çıkış"
              onClick={async () => {
                await logout()
                nav('/login')
              }}
            >
              <IconLogout size={18} />
            </button>
          )}
        </div>
      </header>
      <main className="main" id="main" tabIndex={-1}>
        {impaired && (
          <div
            className={`banner ${status?.status === 'maintenance' ? 'err' : 'warn'}`}
            role="status"
            style={{ marginBottom: 'var(--s-4)' }}
          >
            <IconAlbum size={18} />
            <span>
              {status?.status === 'maintenance'
                ? 'Bakım modu — yeni talepler alınmıyor.'
                : 'Kısıtlı hizmet — bazı işlemler gecikebilir.'}
              {status?.reason ? ` ${status.reason}` : ''}
            </span>
          </div>
        )}
        <Outlet />
      </main>
    </div>
  )
}
