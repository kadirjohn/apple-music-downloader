import { useEffect, useState } from 'react'
import { Link, useNavigate } from 'react-router-dom'
import { useAuth } from '../auth/AuthContext'
import { ApiError } from '../api/client'
import { statusApi } from '../api/endpoints'
import { ErrorBanner } from '../components/ui'
import { IconMusic } from '../components/icons'

export function Login() {
  const { login, user } = useAuth()
  const nav = useNavigate()
  const [username, setUsername] = useState('')
  const [password, setPassword] = useState('')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  // Only offered when the server says the public catalog is open; a dead link to a
  // sign-in wall would be worse than no link.
  const [guestOpen, setGuestOpen] = useState(false)

  useEffect(() => {
    let cancelled = false
    statusApi
      .status()
      .then((s) => {
        if (!cancelled) setGuestOpen(!s.login_required)
      })
      .catch(() => undefined)
    return () => {
      cancelled = true
    }
  }, [])

  if (user) {
    nav('/', { replace: true })
  }

  async function submit(e: React.FormEvent) {
    e.preventDefault()
    setBusy(true)
    setError('')
    try {
      await login(username, password)
      nav('/', { replace: true })
    } catch (err) {
      setError(err instanceof ApiError ? err.message : 'Giriş yapılamadı.')
    } finally {
      setBusy(false)
    }
  }

  const canSubmit = Boolean(username.trim() && password) && !busy

  return (
    <div
      style={{
        minHeight: '100%',
        display: 'grid',
        placeItems: 'center',
        padding: 'var(--s-5)',
      }}
    >
      <div style={{ width: '100%', maxWidth: 380 }}>
        <div className="row" style={{ justifyContent: 'center', marginBottom: 'var(--s-5)' }}>
          <span className="brand" style={{ fontSize: 'var(--text-lg)' }}>
            <span className="brand-mark" style={{ width: 32, height: 32 }}>
              <IconMusic size={18} />
            </span>
            <span>AMDL Platform</span>
          </span>
        </div>

        <form className="card stack" onSubmit={submit}>
          <div>
            <h1 style={{ fontSize: 'var(--text-lg)' }}>Giriş yap</h1>
            <p className="muted small" style={{ marginTop: 'var(--s-1)' }}>
              Kataloğa erişmek için hesabınızla devam edin.
            </p>
          </div>

          {error && <ErrorBanner message={error} />}

          <div>
            <label htmlFor="username">Kullanıcı adı</label>
            <input
              id="username"
              autoComplete="username"
              autoFocus
              value={username}
              onChange={(e) => setUsername(e.target.value)}
              aria-invalid={Boolean(error)}
            />
          </div>
          <div>
            <label htmlFor="password">Parola</label>
            <input
              id="password"
              type="password"
              autoComplete="current-password"
              value={password}
              onChange={(e) => setPassword(e.target.value)}
              aria-invalid={Boolean(error)}
            />
          </div>

          <button className="primary" disabled={!canSubmit} style={{ width: '100%' }}>
            {busy ? <span className="spinner" /> : null}
            {busy ? 'Giriş yapılıyor…' : 'Giriş yap'}
          </button>
        </form>

        {/* When the operator has opened the catalog, sign-in is a choice rather than the
            only door. Without this, a visitor who followed a /login link had no way back
            to the public page short of editing the address bar. */}
        {guestOpen && (
          <p className="small" style={{ textAlign: 'center', marginTop: 'var(--s-4)' }}>
            <Link to="/public">Hesap açmadan devam et</Link>
          </p>
        )}

        <p className="small faint" style={{ textAlign: 'center', marginTop: 'var(--s-4)' }}>
          Davet bağlantınız varsa <Link to="/invite">hesabınızı oluşturabilirsiniz</Link>.
        </p>
      </div>
    </div>
  )
}
