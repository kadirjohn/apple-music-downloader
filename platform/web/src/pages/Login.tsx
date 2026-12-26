import { useState, type FormEvent } from 'react'
import { Link, Navigate, useSearchParams } from 'react-router-dom'
import { ApiError } from '../api/client'
import { useGuestOpen } from '../api/status'
import { useAuth } from '../auth/AuthContext'
import { Button } from '../components/Button'
import { Gate } from '../components/Gate'
import { ErrorBanner } from '../components/ui'

/** Where to go after signing in. Only a path on this site: `//host` and `/\host` leave it. */
export function safeNext(next: string | null): string {
  return next && /^\/(?![/\\])/.test(next) ? next : '/'
}

export function Login() {
  const { login, user } = useAuth()
  const [params] = useSearchParams()
  const [username, setUsername] = useState('')
  const [password, setPassword] = useState('')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  // Offered only when the server says so; a link that leads back here would be worse than none.
  const guestOpen = useGuestOpen()

  if (user) return <Navigate to={safeNext(params.get('next'))} replace />

  async function submit(e: FormEvent) {
    e.preventDefault()
    setBusy(true)
    setError('')
    try {
      await login(username, password)
    } catch (err) {
      setError(err instanceof ApiError ? err.message : 'Giriş yapılamadı.')
      setBusy(false)
    }
  }

  return (
    <Gate title="Giriş yap">
      <form className="card stack" onSubmit={(e) => void submit(e)}>
        {error && <ErrorBanner message={error} />}
        <div>
          <label htmlFor="username">Kullanıcı adı</label>
          <input
            id="username"
            autoComplete="username"
            autoCapitalize="none"
            spellCheck={false}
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
        <Button variant="primary" size="lg" type="submit" busy={busy} disabled={busy || !username.trim() || !password}>
          Giriş yap
        </Button>
      </form>
      <p className="aside">
        {guestOpen ? <Link to="/public">Hesap açmadan devam et</Link> : 'Hesabın yoksa yöneticiden davet bağlantısı iste.'}
      </p>
    </Gate>
  )
}
