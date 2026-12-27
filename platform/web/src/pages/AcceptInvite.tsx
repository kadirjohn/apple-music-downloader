import { useEffect, useState } from 'react'
import { Link, useNavigate, useSearchParams } from 'react-router-dom'
import { useAuth } from '../auth/AuthContext'
import { ApiError, setCsrfToken } from '../api/client'
import { authApi, type InvitePreview } from '../api/endpoints'
import { Button } from '../components/Button'
import { Gate } from '../components/Gate'
import { ErrorBanner, roleLabel, Skeleton } from '../components/ui'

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

  if (checking) {
    return (
      <Gate title="Davet açılıyor">
        <div className="card">
          <Skeleton lines={3} />
        </div>
      </Gate>
    )
  }

  if (!preview) {
    return (
      <Gate title="Davet geçersiz">
        <ErrorBanner message={previewError} />
        <p className="aside">
          Bağlantı bir kez kullanılır ve 72 saat geçerlidir. Yöneticiden yeni bir davet isteyin ya da{' '}
          <Link to="/login">giriş yapın</Link>.
        </p>
      </Gate>
    )
  }

  return (
    <Gate
      title="Hesap oluştur"
      lede={
        <>
          Davet size <strong>{roleLabel(preview.role)}</strong> yetkisi veriyor.
        </>
      }
    >
      {user && (
        <div className="banner info" style={{ marginBottom: 'var(--s-3)' }}>
          <span>
            Şu anda <strong>{user.username}</strong> olarak giriş yapmış durumdasınız. Yeni hesap için önce çıkış yapın ya da
            bağlantıyı gizli pencerede açın.
          </span>
        </div>
      )}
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
            autoComplete="new-password"
            value={password}
            onChange={(e) => setPassword(e.target.value)}
            aria-invalid={tooShort}
            aria-describedby="pw-hint"
          />
          <div id="pw-hint" className={tooShort ? 'field-error' : 'xs faint'} style={{ marginTop: 'var(--s-1)' }}>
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
            <div id="confirm-hint" className="field-error">
              Parolalar eşleşmiyor.
            </div>
          )}
        </div>
        <Button variant="primary" size="lg" type="submit" busy={busy} disabled={!canSubmit}>
          Hesabı oluştur
        </Button>
      </form>
      <p className="aside">
        Hesabınız varsa <Link to="/login">giriş yapın</Link>.
      </p>
    </Gate>
  )
}
