import { useEffect, useState } from 'react'
import { ApiError } from '../../api/client'
import { telegramApi, type TelegramBot, type TelegramTarget } from '../../api/endpoints'
import { Button } from '../../components/Button'
import { notify } from '../../components/notify'
import { Toggle } from '../../components/Toggle'
import { Empty, ErrorBanner, Skeleton, stateLabel } from '../../components/ui'

export function Telegram() {
  const [bots, setBots] = useState<TelegramBot[] | null>(null)
  const [targets, setTargets] = useState<TelegramTarget[]>([])
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const [token, setToken] = useState('')
  const [botName, setBotName] = useState('')
  const [chatID, setChatID] = useState('')
  const [scope, setScope] = useState('')
  const [route, setRoute] = useState(true)

  const load = () => {
    telegramApi
      .bots()
      .then((r) => setBots(r.bots))
      .catch((e) => {
        // Without a master key the Telegram routes are not mounted at all, so the
        // browser sees a bare 404. Say what is actually missing instead of surfacing
        // "page not found" from a generic handler.
        if (e instanceof ApiError && (e.status === 404 || e.status === 503)) {
          setBots([])
          setError('Telegram yapılandırılmamış: sunucuda PLATFORM_MASTER_KEY_FILE tanımlı değil.')
          return
        }
        setError(e instanceof ApiError ? e.message : 'Botlar yüklenemedi.')
      })
  }
  const loadTargets = () =>
    telegramApi.targets().then((r) => setTargets(r.targets)).catch(() => setTargets([]))

  useEffect(() => {
    load()
    loadTargets()
  }, [])

  async function addBot() {
    setError('')
    setBusy(true)
    try {
      await telegramApi.createBot(token, botName || 'Bot')
      setToken('')
      setBotName('')
      notify('Bot eklendi', { description: 'Token şifreli olarak saklandı.' })
      load()
    } catch (err) {
      setError(err instanceof ApiError ? err.message : 'Bot eklenemedi.')
    } finally {
      setBusy(false)
    }
  }

  async function addTarget() {
    if (!bots || bots.length === 0) return
    setError('')
    try {
      await telegramApi.createTarget(bots[0].bot_id, chatID, scope, route)
      setChatID('')
      notify('Hedef doğrulandı ve kaydedildi')
      loadTargets()
    } catch (err) {
      setError(err instanceof ApiError ? err.message : 'Hedef eklenemedi.')
    }
  }

  async function toggle(b: TelegramBot) {
    try {
      await telegramApi.patchBot(b.bot_id, { enabled: !b.enabled })
      load()
    } catch (err) {
      setError(err instanceof ApiError ? err.message : 'Güncellenemedi.')
    }
  }

  if (error && !bots) return <ErrorBanner message={error} />
  if (!bots) return <Skeleton lines={4} />

  return (
    <div className="stack">
      <h1>Telegram</h1>
      {error && <ErrorBanner message={error} />}

      <div className="card stack">
        <h2>Bot ekle</h2>
        <p className="small muted">
          Token’ı Telegram’da BotFather verir. Şifreli saklanır ve bir daha gösterilmez.
        </p>
        <div className="field-grid">
          <div>
            <label htmlFor="bot-token">Bot token</label>
            <input id="bot-token" type="password" autoComplete="off" value={token} onChange={(e) => setToken(e.target.value)} />
          </div>
          <div>
            <label htmlFor="bot-name">Görünen ad (isteğe bağlı)</label>
            <input id="bot-name" value={botName} onChange={(e) => setBotName(e.target.value)} />
          </div>
        </div>
        <Button variant="primary" onClick={() => void addBot()} busy={busy} disabled={busy || !token.trim()}>
          Bot ekle
        </Button>
      </div>

      <div className="card">
        <h2>Botlar</h2>
        {bots.length === 0 && <Empty title="Kayıtlı bot yok" />}
        {bots.map((b) => (
          <div key={b.bot_id} className="list-item">
            <div>
              <strong>@{b.username}</strong>
              <div className="small muted mono">id {b.telegram_bot_user_id} · {b.api_mode} · {b.update_mode}</div>
            </div>
            <div className="row">
              <span className={`badge ${b.enabled ? 'ok' : 'warn'}`}>{b.enabled ? 'Etkin' : 'Kapalı'}</span>
              <Toggle bare label={`@${b.username} etkin`} checked={b.enabled} onChange={() => void toggle(b)} />
            </div>
          </div>
        ))}
      </div>

      <div className="card stack">
        <h2>Hedef ekle</h2>
        <p className="small muted">Botun o kanal ya da grupta mesaj gönderme yetkisi olmalı. Kimlik kaydedilmeden önce doğrulanır.</p>
        <div className="field-grid">
          <div>
            <label htmlFor="chat-id">Sohbet kimliği</label>
            <input id="chat-id" placeholder="-1001234567890" value={chatID} onChange={(e) => setChatID(e.target.value)} />
          </div>
          <div>
            <label htmlFor="chat-scope">Hak kapsamı (isteğe bağlı)</label>
            <input id="chat-scope" value={scope} onChange={(e) => setScope(e.target.value)} />
          </div>
        </div>
        <label className="check-row">
          <input type="checkbox" checked={route} onChange={(e) => setRoute(e.target.checked)} />
          Dosyalar hemen bu hedefe gitsin
        </label>
        <Button variant="primary" onClick={() => void addTarget()} disabled={!chatID.trim() || bots.length === 0}>
          Hedef ekle
        </Button>
      </div>

      <div className="card">
        <h2>Hedefler</h2>
        {targets.length === 0 && <Empty title="Kayıtlı hedef yok" />}
        {targets.map((t) => (
          <div key={t.target_id} className="list-item">
            <div>
              <strong>{t.display_name || t.chat_id}</strong>
              <div className="small muted mono">
                {t.chat_id} · {t.chat_type} · {t.purpose}
              </div>
            </div>
            <span className={`badge ${t.last_error_code ? 'err' : 'ok'}`}>
              {t.last_error_code ? stateLabel(t.last_error_code) : 'Doğrulandı'}
            </span>
          </div>
        ))}
      </div>
    </div>
  )
}
