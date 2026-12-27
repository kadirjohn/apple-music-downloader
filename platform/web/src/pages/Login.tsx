import { useEffect, useState, type FormEvent } from 'react'
import { Link, Navigate, useSearchParams } from 'react-router-dom'
import { ApiError } from '../api/client'
import { authApi, type AuthProviders } from '../api/endpoints'
import { useGuestOpen } from '../api/status'
import { useAuth } from '../auth/AuthContext'
import { Button } from '../components/Button'
import { Gate } from '../components/Gate'
import { IconChevronRight, IconGoogle, IconShield } from '../components/icons'
import { ErrorBanner } from '../components/ui'

/** Where to go after signing in. Only a path on this site: `//host` and `/\host` leave it. */
export function safeNext(next: string | null): string {
  return next && /^\/(?![/\\])/.test(next) ? next : '/'
}

function oidcErrorMessage(code: string | null): string {
  switch (code) {
    case 'access_denied':
      return 'Bu uygulamaya erişim izniniz bulunmuyor.'
    case 'account_suspended':
      return 'Hesabınız askıya alınmış.'
    case 'oidc_unavailable':
      return 'Tek oturum açma şu anda kullanılamıyor. Yerel hesap ile giriş yapabilirsiniz.'
    case 'oidc_failed':
      return 'Kimlik doğrulama tamamlanamadı. Lütfen tekrar deneyin.'
    default:
      return ''
  }
}

export function Login() {
  const { login, user } = useAuth()
  const [params] = useSearchParams()
  const nextPath = safeNext(params.get('next'))
  const queryErrorCode = params.get('error')
  const queryError = oidcErrorMessage(queryErrorCode)

  const [providers, setProviders] = useState<AuthProviders | null>(null)
  const [showLocal, setShowLocal] = useState(queryErrorCode === 'oidc_unavailable')
  const [username, setUsername] = useState('')
  const [password, setPassword] = useState('')
  const [localError, setLocalError] = useState('')
  const [busy, setBusy] = useState(false)
  // Offered only when the server says so; a link that leads back here would be worse than none.
  const guestOpen = useGuestOpen()

  useEffect(() => {
    let active = true
    authApi
      .providers()
      .then((res) => {
        if (active) setProviders(res)
      })
      .catch(() => {
        if (active) setProviders({ oidcEnabled: false, oidcLabel: '' })
      })
    return () => {
      active = false
    }
  }, [])

  if (user) return <Navigate to={nextPath} replace />

  const oidcEnabled = Boolean(providers?.oidcEnabled)
  const oidcLabel = providers?.oidcLabel?.trim() || 'id.kadirca.com'
  const oidcStartHref =
    nextPath === '/'
      ? '/api/platform/v1/auth/oidc/start'
      : `/api/platform/v1/auth/oidc/start?next=${encodeURIComponent(nextPath)}`
  const googleStartHref =
    nextPath === '/'
      ? '/api/platform/v1/auth/oidc/start?provider=google'
      : `/api/platform/v1/auth/oidc/start?provider=google&next=${encodeURIComponent(nextPath)}`
  const visibleError = localError || queryError

  async function submit(e: FormEvent) {
    e.preventDefault()
    setBusy(true)
    setLocalError('')
    try {
      await login(username, password)
    } catch (err) {
      setLocalError(err instanceof ApiError ? err.message : 'Giriş yapılamadı.')
      setBusy(false)
    }
  }

  return (
    <Gate title="Giriş yap">
      <div className="card stack">
        {visibleError && <ErrorBanner message={visibleError} />}

        {oidcEnabled && (
          <>
            <div className="gate-oidc-actions">
              <Button variant="primary" size="lg" asChild icon={<IconShield size={18} />}>
                <a href={oidcStartHref}>{oidcLabel} ile giriş yap</a>
              </Button>

              <Button variant="glass" size="lg" asChild icon={<IconGoogle size={18} />}>
                <a href={googleStartHref}>Google ile giriş yap</a>
              </Button>

              <p className="gate-oidc-note">
                Google ile giriş için önce id.kadirca.com hesabından Google'ı bağlamış olmalısın.
              </p>
            </div>

            <div className="gate-divider" role="separator">
              <span>veya</span>
            </div>

            <button
              type="button"
              className="gate-local-toggle"
              aria-expanded={showLocal}
              onClick={() => setShowLocal((prev) => !prev)}
            >
              <span>Yerel hesap ile giriş</span>
              <IconChevronRight size={15} className={showLocal ? 'is-open' : ''} />
            </button>
          </>
        )}

        {(!oidcEnabled || showLocal) && (
          <form className="stack" onSubmit={(e) => void submit(e)}>
            <div>
              <label htmlFor="username">Kullanıcı adı</label>
              <input
                id="username"
                autoComplete="username"
                autoCapitalize="none"
                spellCheck={false}
                autoFocus={!oidcEnabled}
                value={username}
                onChange={(e) => setUsername(e.target.value)}
                aria-invalid={Boolean(localError)}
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
                aria-invalid={Boolean(localError)}
              />
            </div>
            <Button
              variant={oidcEnabled ? 'glass' : 'primary'}
              size="lg"
              type="submit"
              busy={busy}
              disabled={busy || !username.trim() || !password}
              className="w-full"
            >
              Giriş yap
            </Button>
          </form>
        )}
      </div>
      <p className="aside">
        {guestOpen ? <Link to="/public">Hesap açmadan devam et</Link> : 'Hesabın yoksa yöneticiden davet bağlantısı iste.'}
      </p>
    </Gate>
  )
}
