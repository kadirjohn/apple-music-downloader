import { useEffect, useState } from 'react'
import { ApiError } from '../api/client'
import { myTelegramApi, type TelegramLinkState, type TelegramLinkToken } from '../api/endpoints'
import { Button } from '../components/Button'
import { IconCheck, IconTelegram } from '../components/icons'
import { notify, warn } from '../components/notify'
import { Empty, ErrorBanner, InfoBanner, relativeTime, Skeleton } from '../components/ui'
import { copy } from '../share'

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
      setError('')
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
      notify('Bağlantı kaldırıldı')
      await refresh()
    } catch (e) {
      setError(e instanceof ApiError ? e.message : 'Bağlantı kaldırılamadı.')
    } finally {
      setBusy(false)
    }
  }

  async function copyCommand(text: string) {
    if (await copy(text)) notify('Komut kopyalandı')
    else warn('Kopyalanamadı', { description: 'Komutu seçip elle kopyalayabilirsiniz.' })
  }

  if (!state && !error) return <Skeleton lines={4} />

  const linkedBots = new Set(state?.links.map((l) => l.bot_id) ?? [])

  return (
    <div className="stack">
      <div className="page-title">
        <h1>Telegram bağlantısı</h1>
      </div>

      <p className="muted" style={{ maxWidth: '62ch' }}>
        Bağlandığında dosyalarınız Telegram’a gelir ve bot yalnızca sizin taleplerinizi gösterir. Telegram kimliğiniz açık
        hâliyle saklanmaz.
      </p>

      {error && <ErrorBanner message={error} onRetry={refresh} />}

      {state && !state.vault_configured && (
        <InfoBanner message="Hesap bağlama henüz kullanılamıyor: sunucuda şifreleme anahtarı tanımlı değil. Yöneticiye haber verin." />
      )}

      <div className="card">
        <div className="card-header">
          <h2>Aktif bağlantılar</h2>
          <span className="card-sub">{state?.links.length ?? 0} hesap</span>
        </div>
        {state && state.links.length === 0 ? (
          <Empty
            title="Henüz bağlı hesap yok"
            hint="Aşağıdan bir bot seçip tek kullanımlık kod üretin, sonra kodu Telegram'da bota gönderin."
          />
        ) : (
          <div className="list">
            {state?.links.map((l) => {
              const bot = state.bots.find((b) => b.bot_id === l.bot_id)
              return (
                <div key={l.link_id} className="list-item">
                  <div className="grow row" style={{ gap: 'var(--s-3)' }}>
                    <span className="badge ok">
                      <IconCheck size={13} />
                    </span>
                    <div style={{ minWidth: 0 }}>
                      <div style={{ fontWeight: 600 }}>{bot?.username ? `@${bot.username}` : l.bot_id}</div>
                      <div className="small muted">Bağlandı {relativeTime(l.consented_at)}</div>
                    </div>
                  </div>
                  <Button variant="danger" size="sm" disabled={busy} onClick={() => void unlink(l.bot_id)}>
                    Bağlantıyı kaldır
                  </Button>
                </div>
              )
            })}
          </div>
        )}
      </div>

      {state && state.bots.length === 0 && (
        <div className="card">
          <p className="muted small">
            Yönetici henüz bir bot eklemedi. Bot eklendiğinde burada listelenecek.
          </p>
        </div>
      )}

      {state && state.bots.length > 0 && state.vault_configured && (
        <div className="card">
          <div className="card-header">
            <h2>Hesap bağla</h2>
            <span className="card-sub">Tek kullanımlık kod</span>
          </div>
          <div className="list">
            {state.bots.map((b) => {
              const linked = linkedBots.has(b.bot_id)
              return (
                <div key={b.bot_id} className="list-item">
                  <div className="grow row" style={{ gap: 'var(--s-3)' }}>
                    <IconTelegram size={18} />
                    <div style={{ minWidth: 0 }}>
                      <div style={{ fontWeight: 600 }}>@{b.username}</div>
                      {b.display_name && <div className="small muted">{b.display_name}</div>}
                    </div>
                  </div>
                  <Button icon={linked ? <IconCheck size={14} /> : undefined} disabled={busy || linked} onClick={() => void link(b.bot_id)}>
                    {linked ? 'Bağlı' : 'Kod üret'}
                  </Button>
                </div>
              )
            })}
          </div>
        </div>
      )}

      {token && (
        <div className="card stack">
          <div>
            <h2>Kodu Telegram'a gönderin</h2>
            <p className="muted small" style={{ marginTop: 'var(--s-1)' }}>
              Aşağıdaki komutu bota gönderin. Kod tek kullanımlıktır ve{' '}
              {new Date(token.expires_at).toLocaleTimeString('tr-TR')} itibarıyla geçersiz olur.
            </p>
          </div>
          <div
            className="mono"
            style={{
              padding: 'var(--s-3) var(--s-4)',
              background: 'var(--surface-2)',
              borderRadius: 'var(--radius)',
              fontSize: 'var(--text-sm)',
              wordBreak: 'break-all',
            }}
          >
            {token.command}
          </div>
          <div className="row">
            <Button variant="primary" asChild>
              <a href={token.deep_link} target="_blank" rel="noreferrer">
                Botu aç
              </a>
            </Button>
            <Button onClick={() => void copyCommand(token.command)}>Komutu kopyala</Button>
          </div>
          <p className="small faint">
            Bağlantı tamamlandığında bu sayfayı yenileyin; hesap "Aktif bağlantılar" altında
            görünecek.
          </p>
        </div>
      )}
    </div>
  )
}
