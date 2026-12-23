import { useEffect, useState } from 'react'
import { ApiError } from '../api/client'
import { myTelegramApi, type TelegramLinkState, type TelegramLinkToken } from '../api/endpoints'
import { ErrorBanner, Skeleton } from '../components/ui'

// TelegramLink is the authenticated half of the account-link flow. The token is minted
// here, in a session, and redeemed in the bot with /link <kod>; the bot never mints one.
export function TelegramLink() {
  const [state, setState] = useState<TelegramLinkState | null>(null)
  const [token, setToken] = useState<TelegramLinkToken | null>(null)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)

  async function refresh() {
    try {
      setState(await myTelegramApi.state())
    } catch (e) {
      setError(e instanceof ApiError ? e.message : 'Bağlantı durumu okunamadı.')
    }
  }

  useEffect(() => {
    void refresh()
  }, [])

  async function link(botId: string) {
    setBusy(true)
    setError('')
    try {
      setToken(await myTelegramApi.link(botId))
      await refresh()
    } catch (e) {
      setError(e instanceof ApiError ? e.message : 'Bağlantı kodu üretilemedi.')
    } finally {
      setBusy(false)
    }
  }

  async function unlink(botId: string) {
    setBusy(true)
    setError('')
    try {
      await myTelegramApi.unlink(botId)
      setToken(null)
      await refresh()
    } catch (e) {
      setError(e instanceof ApiError ? e.message : 'Bağlantı kaldırılamadı.')
    } finally {
      setBusy(false)
    }
  }

  if (!state && !error) return <Skeleton lines={4} />

  return (
    <div className="stack">
      <h1>Telegram bağlantısı</h1>
      <p className="muted">
        Bağlandığında bot yalnızca sizin taleplerinizi gösterir. Kimliğiniz ham olarak saklanmaz.
      </p>
      {error && <ErrorBanner message={error} />}

      {state && !state.vault_configured && (
        <div className="banner warn">Sunucuda şifreleme anahtarı yapılandırılmadığı için bağlantı kurulamaz.</div>
      )}

      <div className="card stack">
        <h2>Aktif bağlantılar</h2>
        {state && state.links.length === 0 && <p className="muted">Henüz bağlı bir hesap yok.</p>}
        {state?.links.map((l) => (
          <div key={l.link_id} className="list-item">
            <div>
              <strong>{state.bots.find((b) => b.bot_id === l.bot_id)?.username ?? l.bot_id}</strong>
              <div className="muted small">Bağlandı: {new Date(l.consented_at).toLocaleString()}</div>
            </div>
            <button className="danger" disabled={busy} onClick={() => unlink(l.bot_id)}>
              Bağlantıyı kaldır
            </button>
          </div>
        ))}
      </div>

      {state && state.bots.length === 0 && (
        <div className="card">
          <p className="muted">Yönetici henüz bir bot eklemedi.</p>
        </div>
      )}

      {state && state.bots.length > 0 && state.vault_configured && (
        <div className="card stack">
          <h2>Hesap bağla</h2>
          {state.bots.map((b) => {
            const linked = state.links.some((l) => l.bot_id === b.bot_id)
            return (
              <div key={b.bot_id} className="list-item">
                <div>
                  <strong>@{b.username}</strong>
                  {b.display_name && <div className="muted small">{b.display_name}</div>}
                </div>
                <button disabled={busy || linked} onClick={() => link(b.bot_id)}>
                  {linked ? 'Bağlı' : 'Kod üret'}
                </button>
              </div>
            )
          })}
        </div>
      )}

      {token && (
        <div className="card stack">
          <h2>Kodu Telegram'a girin</h2>
          <p>
            <a href={token.deep_link} target="_blank" rel="noreferrer">
              Botu aç
            </a>{' '}
            ve şu komutu gönderin:
          </p>
          <div className="mono" style={{ padding: 12, background: 'var(--surface-2)', borderRadius: 8 }}>
            {token.command}
          </div>
          <p className="muted small">
            Kod tek kullanımlıktır ve {new Date(token.expires_at).toLocaleTimeString()} itibarıyla geçersiz olur.
          </p>
        </div>
      )}
    </div>
  )
}
