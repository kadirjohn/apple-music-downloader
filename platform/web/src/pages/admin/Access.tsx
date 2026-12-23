import { useEffect, useState } from 'react'
import { Link } from 'react-router-dom'
import { ApiError } from '../../api/client'
import { adminApi } from '../../api/endpoints'
import { ErrorBanner, Skeleton } from '../../components/ui'
import { IconAlert, IconCheck, IconExternal } from '../../components/icons'

/**
 * Access — the one switch that decides who may download.
 *
 * The page answers three questions at a glance: who can download, what link to share,
 * and where a visitor's files live. Everything else (budgets, how long a prepared file
 * waits) is in an advanced section, because those are tuning, not the decision.
 *
 * Draft and saved state are separate. A form that writes on every keystroke would make
 * opening public access a side effect of a typo; here nothing is stored until Save, and
 * Save is disabled unless something changed.
 */
interface AccessSettings {
  login_required: boolean
  guest_max_active: number
  guest_daily_limit: number
  guest_ready_ttl_seconds: number
  version: number
  eligible_track_count: number
  share_url: string
  local_only: boolean
}

const ADVANCED_DEFAULTS = { guest_max_active: 2, guest_daily_limit: 20, guest_ready_ttl_seconds: 600 }
const ADVANCED_LIMITS = {
  guest_max_active: { min: 1, max: 10 },
  guest_daily_limit: { min: 1, max: 500 },
  guest_ready_ttl_seconds: { min: 60, max: 3600 },
}

export function Access() {
  const [saved, setSaved] = useState<AccessSettings | null>(null)
  const [draft, setDraft] = useState<AccessSettings | null>(null)
  const [error, setError] = useState('')
  const [notice, setNotice] = useState('')
  const [busy, setBusy] = useState(false)
  const [showAdvanced, setShowAdvanced] = useState(false)
  const [copied, setCopied] = useState<'ok' | 'failed' | null>(null)

  async function load() {
    try {
      const res = await adminApi.access()
      setSaved(res)
      setDraft(res)
      setError('')
    } catch (err) {
      setError(err instanceof ApiError ? err.message : 'Erişim ayarı yüklenemedi.')
    }
  }

  useEffect(() => {
    void load()
  }, [])

  const dirty = Boolean(
    saved &&
      draft &&
      (saved.login_required !== draft.login_required ||
        saved.guest_max_active !== draft.guest_max_active ||
        saved.guest_daily_limit !== draft.guest_daily_limit ||
        saved.guest_ready_ttl_seconds !== draft.guest_ready_ttl_seconds),
  )

  function patch(part: Partial<AccessSettings>) {
    setDraft((d) => (d ? { ...d, ...part } : d))
    setNotice('')
  }

  async function save() {
    if (!draft || !saved) return
    // Validate here too: a number input can hold an out-of-range value that would only
    // be rejected by the server after a round trip.
    const invalid = validate(draft)
    if (invalid) {
      setError(invalid)
      return
    }
    setBusy(true)
    setError('')
    setNotice('')
    try {
      const next = await adminApi.putAccess({
        login_required: draft.login_required,
        guest_max_active: draft.guest_max_active,
        guest_daily_limit: draft.guest_daily_limit,
        guest_ready_ttl_seconds: draft.guest_ready_ttl_seconds,
        version: saved.version,
      })
      // Confirm only after the server reported the persisted version.
      setSaved({ ...saved, ...next })
      setDraft({ ...saved, ...next })
      setNotice('Erişim ayarı kaydedildi.')
    } catch (err) {
      if (err instanceof ApiError && err.status === 409) {
        // Nothing is lost: the draft stays, and the operator can reload the current value.
        setError('Ayar başka bir yerde değiştirildi. Güncel değeri yükleyip tekrar deneyin.')
      } else if (err instanceof ApiError) {
        setError(err.message)
      } else {
        setError('Kaydedilemedi.')
      }
    } finally {
      setBusy(false)
    }
  }

  async function copyLink() {
    if (!draft) return
    try {
      await navigator.clipboard.writeText(draft.share_url)
      setCopied('ok')
      setTimeout(() => setCopied(null), 2000)
    } catch {
      setCopied('failed')
    }
  }

  if (error && !saved) return <ErrorBanner message={error} onRetry={() => void load()} />
  if (!saved || !draft) return <Skeleton lines={5} />

  const guestMode = !draft.login_required
  const shareable = guestMode && draft.eligible_track_count > 0

  return (
    <div className="stack">
      <div className="page-title">
        <h1>Erişim</h1>
        <span className="sub">Kimler arayıp indirebilir?</span>
      </div>

      {error && <ErrorBanner message={error} onRetry={() => void load()} />}
      {notice && (
        <div className="banner ok" role="status">
          <IconCheck size={16} />
          <span>{notice}</span>
        </div>
      )}

      {/* 1. The primary decision. */}
      <div className="card stack">
        <div className="row-between">
          <div>
            <h2>Giriş zorunlu</h2>
            <p className="muted small" style={{ marginTop: 'var(--s-1)', maxWidth: '58ch' }}>
              {draft.login_required
                ? 'Yalnızca giriş yapanlar arayıp indirebilir.'
                : 'Bağlantıyı açan herkes izinli parçaları hesap açmadan indirebilir.'}
            </p>
          </div>
          <label className="switch">
            <input
              type="checkbox"
              checked={draft.login_required}
              onChange={(e) => patch({ login_required: e.target.checked })}
              aria-label="Giriş zorunlu"
            />
            <span className="switch-track" aria-hidden="true">
              <span className="switch-thumb" />
            </span>
            <span className="switch-label">{draft.login_required ? 'Açık' : 'Kapalı'}</span>
          </label>
        </div>

        {!draft.login_required && (
          <div className="banner info" role="status">
            <span>
              {draft.eligible_track_count > 0
                ? `${draft.eligible_track_count} parça misafirlere açık. Diğer parçalar görünmez.`
                : 'Şu anda hiçbir parça misafirlere açık değil. Haklar ekranından en az bir parçaya izin verin.'}
            </span>
            {draft.eligible_track_count === 0 && (
              <Link to="/admin/rights" className="small">
                Haklar ekranına git
              </Link>
            )}
          </div>
        )}
      </div>

      {/* 2. The link to share. */}
      <div className="card stack">
        <h2>Paylaşılacak bağlantı</h2>
        <div className="row" style={{ gap: 'var(--s-2)', flexWrap: 'wrap' }}>
          <input
            readOnly
            value={draft.share_url}
            aria-label="Paylaşılacak bağlantı"
            onFocus={(e) => e.currentTarget.select()}
            style={{ flex: '1 1 320px', minWidth: 0, fontFamily: 'var(--font-mono)', fontSize: 'var(--text-sm)' }}
          />
          {/* Disabled while guest mode is off: a button that looks live and copies a link
              that leads to a sign-in wall is worse than no button. */}
          <button className="sm" onClick={() => void copyLink()} disabled={!shareable}>
            {copied === 'ok' ? 'Kopyalandı' : 'Bağlantıyı kopyala'}
          </button>
          {shareable ? (
            <a className="button sm" href={draft.share_url} target="_blank" rel="noreferrer">
              <IconExternal size={14} />
              Misafir görünümünü aç
            </a>
          ) : (
            <button className="sm" disabled>
              Misafir görünümünü aç
            </button>
          )}
        </div>
        {copied === 'failed' && (
          <p className="small faint">Pano izni verilmedi; bağlantıyı seçip kopyalayabilirsiniz.</p>
        )}
        {draft.local_only && (
          <div className="banner warn" role="status">
            <IconAlert size={16} />
            <span>Bu bağlantı yalnızca bu bilgisayarda çalışır.</span>
          </div>
        )}
        {!guestMode && (
          <p className="small faint">
            Misafir erişimi kapalıyken bu bağlantı giriş ekranına yönlendirir.
          </p>
        )}
      </div>

      {/* 3. Where a visitor's file goes — the question operators actually ask next. */}
      <div className="card stack">
        <h2>Misafir dosyaları</h2>
        <p className="muted small" style={{ maxWidth: '62ch' }}>
          Dosya tarayıcıya aktarılır. Geçici sunucu kopyası aktarım bitince silinir.
          Misafirler için Telegram hedefi veya uzak depo kullanılmaz.
        </p>
      </div>

      {/* 4. Budgets, collapsed: tuning, not the decision. */}
      <div className="card stack">
        <button
          className="ghost"
          onClick={() => setShowAdvanced((v) => !v)}
          aria-expanded={showAdvanced}
          style={{ justifySelf: 'start', padding: 0 }}
        >
          {showAdvanced ? '▾' : '▸'} Gelişmiş
        </button>
        {showAdvanced && (
          <div className="field-grid">
            <label>
              Eşzamanlı misafir talebi
              <input
                type="number"
                min={ADVANCED_LIMITS.guest_max_active.min}
                max={ADVANCED_LIMITS.guest_max_active.max}
                value={draft.guest_max_active}
                onChange={(e) => patch({ guest_max_active: Number(e.target.value) })}
              />
            </label>
            <label>
              Günlük misafir kotası
              <input
                type="number"
                min={ADVANCED_LIMITS.guest_daily_limit.min}
                max={ADVANCED_LIMITS.guest_daily_limit.max}
                value={draft.guest_daily_limit}
                onChange={(e) => patch({ guest_daily_limit: Number(e.target.value) })}
              />
            </label>
            <label>
              Hazır dosya süresi (saniye)
              <input
                type="number"
                min={ADVANCED_LIMITS.guest_ready_ttl_seconds.min}
                max={ADVANCED_LIMITS.guest_ready_ttl_seconds.max}
                step={30}
                value={draft.guest_ready_ttl_seconds}
                onChange={(e) => patch({ guest_ready_ttl_seconds: Number(e.target.value) })}
              />
            </label>
          </div>
        )}
        {showAdvanced && (
          <p className="small faint">
            Bunlar bu kurulumun ayarlarıdır. Önerilen: 2 eşzamanlı, 20 günlük, 10 dakika.
          </p>
        )}
      </div>

      <div className="row" style={{ gap: 'var(--s-2)' }}>
        <button className="primary" onClick={() => void save()} disabled={!dirty || busy}>
          {busy ? 'Kaydediliyor…' : 'Kaydet'}
        </button>
        {dirty && (
          <button className="sm" onClick={() => setDraft(saved)} disabled={busy}>
            Vazgeç
          </button>
        )}
        <span className="small faint">
          {dirty ? 'Kaydedilmemiş değişiklik var.' : `Sürüm ${saved.version}`}
        </span>
      </div>
    </div>
  )
}

function validate(d: AccessSettings): string {
  for (const [key, limit] of Object.entries(ADVANCED_LIMITS)) {
    const value = d[key as keyof typeof ADVANCED_LIMITS]
    if (!Number.isInteger(value) || value < limit.min || value > limit.max) {
      return `Değer ${limit.min}–${limit.max} arasında olmalı.`
    }
  }
  return ''
}

export { ADVANCED_DEFAULTS }
