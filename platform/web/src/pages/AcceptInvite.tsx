import { useEffect, useState } from 'react'
import { Link, useNavigate, useSearchParams } from 'react-router-dom'
import { useAuth } from '../auth/AuthContext'
import { ApiError, setCsrfToken } from '../api/client'
import { authApi, type InvitePreview } from '../api/endpoints'
import { ErrorBanner, roleLabel, Skeleton } from '../components/ui'
import { IconMusic } from '../components/icons'

// Invites are the only way a non-owner account comes into existence, so this screen is
// a first-class entry point: it is linked from the admin users page and reached by a
// URL a person copies out of it. It must therefore work with no session at all.

const MIN_PASSWORD = 10

export function AcceptInvite() {
  const [params] = useSearchParams()
  const token = params.get('token') ?? ''
  const { user, refresh } = useAuth()
  const nav = useNavigate()

  const [preview, setPreview] = useState<InvitePreview | null>(null)
  const [previewError, setPreviewError] = useState('')
  const [checking, setChecking] = useState(true)

  const [username, setUsername] = useState('')
  const [password, setPassword] = useState('')
  const [confirm, setConfirm] = useState('')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)

  useEffect(() => {
    if (!token) {
      setPreviewError('Davet bağlantısı geçersiz: bağlantıda kod bulunamadı.')
      setChecking(false)
      return
    }
    authApi
      .previewInvite(token)
      .then(setPreview)
      .catch((err) => setPreviewError(err instanceof ApiError ? err.message : 'Davet doğrulanamadı.'))
      .finally(() => setChecking(false))
  }, [token])

  const tooShort = password.length > 0 && password.length < MIN_PASSWORD
  const mismatch = confirm.length > 0 && confirm !== password
  const canSubmit =
    Boolean(username.trim()) && password.length >= MIN_PASSWORD && confirm === password && !busy

  async function submit(e: React.FormEvent) {
    e.preventDefault()
    if (!canSubmit) return
    setBusy(true)
    setError('')
    try {
      const res = await authApi.acceptInvite(token, username.trim(), password)
      setCsrfToken(res.csrf_token)
      await refresh()
      nav('/', { replace: true })
    } catch (err) {
      setError(err instanceof ApiError ? err.message : 'Hesap oluşturulamadı.')
    } finally {
      setBusy(false)
    }
  }

  return (
    <div style={{ minHeight: '100%', display: 'grid', placeItems: 'center', padding: 'var(--s-5)' }}>
      <div style={{ width: '100%', maxWidth: 420 }}>
        <div className="row" style={{ justifyContent: 'center', marginBottom: 'var(--s-5)' }}>
          <span className="brand" style={{ fontSize: 'var(--text-lg)' }}>
            <span className="brand-mark" style={{ width: 32, height: 32 }}>
              <IconMusic size={18} />
            </span>
            <span>AMDL Platform</span>
          </span>
        </div>

        {checking && (
          <div className="card">
            <Skeleton lines={3} />
          </div>
        )}

        {!checking && previewError && (
          <div className="card stack">
            <h1 style={{ fontSize: 'var(--text-lg)' }}>Davet geçersiz</h1>
            <ErrorBanner message={previewError} />
            <p className="muted small">
              Bağlantı tek kullanımlıktır ve 72 saat sonra geçersiz olur. Yöneticinizden yeni bir
              davet isteyin.
            </p>
            <Link to="/login" className="small">
              Giriş ekranına dön
            </Link>
          </div>
        )}

        {!checking && preview && (
          <>
            {user && (
              <div className="banner info" style={{ marginBottom: 'var(--s-3)' }}>
                Zaten <strong>{user.username}</strong> olarak giriş yapmış durumdasınız. Yeni hesap
                oluşturmak için önce çıkış yapın ya da bu sayfayı gizli pencerede açın.
              </div>
            )}
            <form className="card stack" onSubmit={submit}>
              <div>
                <h1 style={{ fontSize: 'var(--text-lg)' }}>Hesap oluştur</h1>
                <p className="muted small" style={{ marginTop: 'var(--s-1)' }}>
                  Davet size <strong>{roleLabel(preview.role)}</strong> yetkisi veriyor. Kullanıcı
                  adınızı ve parolanızı şimdi belirleyin.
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
                  autoComplete="new-password"
                  value={password}
                  onChange={(e) => setPassword(e.target.value)}
                  aria-invalid={tooShort}
                  aria-describedby="pw-hint"
                />
                <div id="pw-hint" className={tooShort ? 'small field-error' : 'small faint'}>
                  En az {MIN_PASSWORD} karakter.
                </div>
              </div>
              <div>
                <label htmlFor="confirm">Parola (tekrar)</label>
                <input
                  id="confirm"
                  type="password"
                  autoComplete="new-password"
                  value={confirm}
                  onChange={(e) => setConfirm(e.target.value)}
                  aria-invalid={mismatch}
                  aria-describedby={mismatch ? 'confirm-hint' : undefined}
                />
                {mismatch && (
                  <div id="confirm-hint" className="small field-error">
                    Parolalar eşleşmiyor.
                  </div>
                )}
              </div>

              <button className="primary" disabled={!canSubmit} style={{ width: '100%' }}>
                {busy ? <span className="spinner" /> : null}
                {busy ? 'Hesap oluşturuluyor…' : 'Hesabı oluştur'}
              </button>
            </form>
          </>
        )}

        <p className="small faint" style={{ textAlign: 'center', marginTop: 'var(--s-4)' }}>
          Hesabınız zaten varsa <Link to="/login">giriş yapın</Link>.
        </p>
      </div>
    </div>
  )
}
