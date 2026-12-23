import { useEffect, useState } from 'react'
import { NavLink, Outlet, useNavigate } from 'react-router-dom'
import { useAuth } from '../auth/AuthContext'
import { statusApi } from '../api/endpoints'
import type { StatusResponse } from '../api/client'

export function Layout() {
  const { user, logout } = useAuth()
  const nav = useNavigate()
  const [status, setStatus] = useState<StatusResponse | null>(null)

  useEffect(() => {
    statusApi.status().then(setStatus).catch(() => setStatus(null))
  }, [])

  return (
    <div className="app">
      <header className="header">
        <span className="brand">AMDL Platform</span>
        <nav className="nav">
          <NavLink to="/" end>
            Arama
          </NavLink>
          <NavLink to="/requests">Taleplerim</NavLink>
          <NavLink to="/account">Hesap</NavLink>
          {user?.is_admin && <NavLink to="/admin">Yönetim</NavLink>}
        </nav>
        <span className="spacer" />
        {user && (
          <div className="row">
            <span className="muted small">{user.username}</span>
            <button
              className="ghost"
              onClick={async () => {
                await logout()
                nav('/login')
              }}
            >
              Çıkış
            </button>
          </div>
        )}
      </header>
      <main className="main">
        {status && status.status !== 'normal' && (
          <div className={`banner ${status.status === 'maintenance' ? 'err' : 'warn'}`} role="status">
            {status.status === 'maintenance' ? 'Bakım modu' : 'Kısıtlı hizmet'}
            {status.reason ? ` — ${status.reason}` : ''}
          </div>
        )}
        <Outlet />
      </main>
    </div>
  )
}
