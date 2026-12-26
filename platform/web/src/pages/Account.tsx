import { useEffect, useState, type FormEvent } from 'react'
import { ApiError } from '../api/client'
import { authApi, requestsApi } from '../api/endpoints'
import { useAuth } from '../auth/AuthContext'
import { Button } from '../components/Button'
import { notify } from '../components/notify'
import { Toggle } from '../components/Toggle'
import { ErrorBanner, Stat, modeLabel, roleLabel } from '../components/ui'
import { useDownloads } from '../downloads/DownloadsProvider'

type Limits = Awaited<ReturnType<typeof requestsApi.myLimits>>

export function Account() {
  const { user } = useAuth()
  const { keep, setKeep } = useDownloads()
  const [limits, setLimits] = useState<Limits | null>(null)
  const [current, setCurrent] = useState('')
  const [next, setNext] = useState('')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)

  useEffect(() => {
    requestsApi.myLimits().then(setLimits).catch(() => setLimits(null))
  }, [])

  async function changePassword(e: FormEvent) {
    e.preventDefault()
    setError('')
    setBusy(true)
    try {
      await authApi.changePassword(current, next)
      notify('Parola güncellendi', { description: 'Diğer cihazlardaki oturumlar kapatıldı.' })
      setCurrent('')
      setNext('')
    } catch (err) {
      setError(err instanceof ApiError ? err.message : 'Parola değiştirilemedi.')
    } finally {
      setBusy(false)
    }
  }

  if (!user) return null
  return (
    <>
      <div className="page-title">
        <h1>{user.username}</h1>
        <span className="badge">{roleLabel(user.role)}</span>
      </div>
      <div className="stack">
        {limits && (
          <div className="stat-grid">
            <Stat label="Açık talep" value={`${limits.active_requests} / ${limits.max_active_requests}`} />
            <Stat label="Günlük talep hakkı" value={limits.daily_request_limit} />
            <Stat label="Teslim yöntemleri" value={user.allowed_modes.length} hint={user.allowed_modes.map(modeLabel).join(', ') || 'Tanımlı yöntem yok'} />
          </div>
        )}

        <div className="card toggle-row">
          <Toggle
            label="İndirdiklerimi bu tarayıcıda da sakla"
            description="Kopyalar “Bu cihazda” sayfasında durur. Bu tarayıcıyı kullanan herkes görebilir."
            checked={keep}
            onChange={setKeep}
          />
        </div>

        <form className="card stack" onSubmit={(e) => void changePassword(e)} style={{ maxWidth: 460 }}>
          <h2>Parola değiştir</h2>
          {error && <ErrorBanner message={error} />}
          <input type="text" autoComplete="username" value={user.username} readOnly hidden />
          <div>
            <label htmlFor="c">Mevcut parola</label>
            <input id="c" type="password" autoComplete="current-password" value={current} onChange={(e) => setCurrent(e.target.value)} />
          </div>
          <div>
            <label htmlFor="n">Yeni parola</label>
            <input id="n" type="password" autoComplete="new-password" value={next} onChange={(e) => setNext(e.target.value)} aria-describedby="n-hint" />
            <div id="n-hint" className="xs faint" style={{ marginTop: 'var(--s-1)' }}>
              En az 8 karakter.
            </div>
          </div>
          <Button variant="primary" type="submit" busy={busy} disabled={busy || !current || next.length < 8}>
            Güncelle
          </Button>
        </form>
      </div>
    </>
  )
}
