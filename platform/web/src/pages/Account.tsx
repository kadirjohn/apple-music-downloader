import { useEffect, useState } from 'react'
import { ApiError } from '../api/client'
import { authApi, requestsApi } from '../api/endpoints'
import { useAuth } from '../auth/AuthContext'
import { ErrorBanner, modeLabel } from '../components/ui'

export function Account() {
  const { user } = useAuth()
  const [limits, setLimits] = useState<{ daily_request_limit: number; max_active_requests: number; max_batch_tracks: number; active_requests: number } | null>(null)
  const [current, setCurrent] = useState('')
  const [next, setNext] = useState('')
  const [notice, setNotice] = useState('')
  const [error, setError] = useState('')

  useEffect(() => {
    requestsApi.myLimits().then(setLimits).catch(() => setLimits(null))
  }, [])

  async function changePassword(e: React.FormEvent) {
    e.preventDefault()
    setError('')
    setNotice('')
    try {
      await authApi.changePassword(current, next)
      setNotice('Parola güncellendi; diğer oturumlar kapatıldı.')
      setCurrent('')
      setNext('')
    } catch (err) {
      setError(err instanceof ApiError ? err.message : 'Parola değiştirilemedi.')
    }
  }

  return (
    <div className="stack">
      <h1>Hesap</h1>
      <div className="card">
        <p>
          <strong>{user?.username}</strong> · <span className="muted">{user?.role}</span>
        </p>
        <p className="small muted">Kullanılabilir teslim yöntemleri: {user?.allowed_modes.map(modeLabel).join(', ') || '—'}</p>
        {limits && (
          <p className="small muted">
            Günlük talep limiti: {limits.daily_request_limit} · Eşzamanlı: {limits.max_active_requests} · Aktif:{' '}
            {limits.active_requests}
          </p>
        )}
      </div>
      <form className="card stack" onSubmit={changePassword}>
        <h2>Parola değiştir</h2>
        {error && <ErrorBanner message={error} />}
        {notice && <div className="banner info">{notice}</div>}
        <div>
          <label htmlFor="c">Mevcut parola</label>
          <input id="c" type="password" value={current} onChange={(e) => setCurrent(e.target.value)} style={{ width: '100%' }} />
        </div>
        <div>
          <label htmlFor="n">Yeni parola</label>
          <input id="n" type="password" value={next} onChange={(e) => setNext(e.target.value)} style={{ width: '100%' }} />
        </div>
        <button className="primary" disabled={current.length < 1 || next.length < 8}>
          Güncelle
        </button>
      </form>
    </div>
  )
}
