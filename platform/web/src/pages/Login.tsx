import { useState } from 'react'
import { useNavigate } from 'react-router-dom'
import { useAuth } from '../auth/AuthContext'
import { ApiError } from '../api/client'

export function Login() {
  const { login, user } = useAuth()
  const nav = useNavigate()
  const [username, setUsername] = useState('')
  const [password, setPassword] = useState('')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)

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
      setError(err instanceof ApiError ? err.message : 'Giriş başarısız.')
    } finally {
      setBusy(false)
    }
  }

  return (
    <div className="main" style={{ maxWidth: 420 }}>
      <h1>AMDL Platform</h1>
      <p className="muted">Devam etmek için giriş yapın.</p>
      <form className="card stack" onSubmit={submit}>
        {error && <div className="banner err">{error}</div>}
        <div>
          <label htmlFor="u">Kullanıcı adı</label>
          <input id="u" autoComplete="username" value={username} onChange={(e) => setUsername(e.target.value)} style={{ width: '100%' }} />
        </div>
        <div>
          <label htmlFor="p">Parola</label>
          <input id="p" type="password" autoComplete="current-password" value={password} onChange={(e) => setPassword(e.target.value)} style={{ width: '100%' }} />
        </div>
        <button className="primary" disabled={busy || !username || !password}>
          {busy ? 'Giriş yapılıyor…' : 'Giriş yap'}
        </button>
      </form>
    </div>
  )
}
