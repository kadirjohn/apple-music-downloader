import { useEffect, useState } from 'react'
import { ApiError } from '../../api/client'
import { telegramApi, type TelegramBot, type TelegramTarget } from '../../api/endpoints'
import { Empty, ErrorBanner, Skeleton } from '../../components/ui'

export function Telegram() {
  const [bots, setBots] = useState<TelegramBot[] | null>(null)
  const [targets, setTargets] = useState<TelegramTarget[]>([])
  const [error, setError] = useState('')
  const [notice, setNotice] = useState('')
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
    try {
      await telegramApi.createBot(token, botName || 'Bot')
      setToken('')
      setBotName('')
      setNotice('Bot eklendi ve doğrulandı. Token şifreli olarak saklandı.')
      load()
    } catch (err) {
      setError(err instanceof ApiError ? err.message : 'Bot eklenemedi.')
    }
  }

  async function addTarget() {
    if (!bots || bots.length === 0) return
    setError('')
    try {
      await telegramApi.createTarget(bots[0].bot_id, chatID, scope, route)
      setChatID('')
      setNotice('Hedef doğrulandı ve kaydedildi.')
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
      {notice && <div className="banner info">{notice}</div>}

      <div className="card stack">
        <h2>Bot ekle</h2>
        <p className="small muted">
          Token BotFather'dan alınır, getMe ile doğrulanır ve yalnızca şifreli saklanır; bir daha gösterilmez.
        </p>
        <div className="row">
          <input type="password" placeholder="Bot token" value={token} onChange={(e) => setToken(e.target.value)} style={{ flex: 1 }} aria-label="Bot token" />
          <input placeholder="Görünen ad (isteğe bağlı)" value={botName} onChange={(e) => setBotName(e.target.value)} aria-label="Görünen ad" />
          <button className="primary" onClick={addBot} disabled={!token.trim()} aria-label="Bot ekle">
            Ekle
          </button>
        </div>
      </div>

      <div className="card">
        <h2>Botlar</h2>
        {bots.length === 0 && <Empty title="Kayıtlı bot yok." />}
        {bots.map((b) => (
          <div key={b.bot_id} className="list-item">
            <div>
              <strong>@{b.username}</strong>
              <div className="small muted mono">id {b.telegram_bot_user_id} · {b.api_mode} · {b.update_mode}</div>
            </div>
            <div className="row">
              <span className={`badge ${b.enabled ? 'ok' : 'warn'}`}>{b.enabled ? 'Etkin' : 'Kapalı'}</span>
              <button onClick={() => toggle(b)}>{b.enabled ? 'Devre dışı' : 'Etkinleştir'}</button>
            </div>
          </div>
        ))}
      </div>

      <div className="card stack">
        <h2>Hedef ekle</h2>
        <p className="small muted">Botun kanal/grupta gönderim yetkisi olmalı. Sohbet kimliği getChat ile doğrulanır.</p>
        <div className="row">
          <input placeholder="Sohbet kimliği (örn. -1001234567890)" value={chatID} onChange={(e) => setChatID(e.target.value)} style={{ flex: 1 }} aria-label="Sohbet kimliği" />
          <input placeholder="Hak kapsamı (isteğe bağlı)" value={scope} onChange={(e) => setScope(e.target.value)} aria-label="Hak kapsamı" />
          <label className="row small" style={{ margin: 0 }}>
            <input type="checkbox" checked={route} onChange={(e) => setRoute(e.target.checked)} style={{ height: 'auto' }} />
            Rotayı etkinleştir
          </label>
          <button className="primary" onClick={addTarget} disabled={!chatID.trim() || bots.length === 0} aria-label="Hedef ekle">
            Ekle
          </button>
        </div>
      </div>

      <div className="card">
        <h2>Hedefler</h2>
        {targets.length === 0 && <Empty title="Kayıtlı hedef yok." />}
        {targets.map((t) => (
          <div key={t.target_id} className="list-item">
            <div>
              <strong>{t.display_name || t.chat_id}</strong>
              <div className="small muted mono">
                {t.chat_id} · {t.chat_type} · {t.purpose}
              </div>
            </div>
            <span className={`badge ${t.last_error_code ? 'err' : 'ok'}`}>
              {t.last_error_code || 'doğrulandı'}
            </span>
          </div>
        ))}
      </div>
    </div>
  )
}
