import { useEffect, useState } from 'react'
import { Link } from 'react-router-dom'
import { ApiError } from '../../api/client'
import { adminApi, type AccessSettings } from '../../api/endpoints'
import { refreshStatus } from '../../api/status'
import { Button } from '../../components/Button'
import { ErrorBanner, Skeleton } from '../../components/ui'
import { IconAlert, IconChevronRight, IconExternal, IconShare } from '../../components/icons'
import { notify, warn } from '../../components/notify'
import { Toggle } from '../../components/Toggle'
import { copy } from '../../share'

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
const ADVANCED_LIMITS = {
  guest_max_active: { min: 1, max: 10 },
  guest_daily_limit: { min: 1, max: 500 },
  guest_ready_ttl_seconds: { min: 60, max: 3600 },
}

const DAY = 86_400
const OPEN_FOR = [
  { seconds: 3_600, label: '1 saat' },
  { seconds: 6 * 3_600, label: '6 saat' },
  { seconds: DAY, label: '24 saat' },
  { seconds: 7 * DAY, label: '7 gün' },
  { seconds: 0, label: 'Ben kapatana kadar' },
]

const closing = new Intl.DateTimeFormat('tr-TR', { day: 'numeric', month: 'long', hour: '2-digit', minute: '2-digit' })

export function Access() {
  const [saved, setSaved] = useState<AccessSettings | null>(null)
  const [draft, setDraft] = useState<AccessSettings | null>(null)
  // A duration counted from Save; null keeps the deadline that is already stored.
  const [openFor, setOpenFor] = useState<number | null>(null)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const [showAdvanced, setShowAdvanced] = useState(false)

  async function load() {
    try {
      const res = await adminApi.access()
      setSaved(res)
      setDraft(res)
      setOpenFor(null)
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
        (!draft.login_required && openFor !== null) ||
        saved.guest_max_active !== draft.guest_max_active ||
        saved.guest_daily_limit !== draft.guest_daily_limit ||
        saved.guest_ready_ttl_seconds !== draft.guest_ready_ttl_seconds),
  )

  function patch(part: Partial<AccessSettings>) {
    setDraft((d) => (d ? { ...d, ...part } : d))
  }

  function setOpen(open: boolean) {
    patch({ login_required: !open })
    setOpenFor(open && saved?.login_required ? DAY : null)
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
    try {
      const next = await adminApi.putAccess({
        login_required: draft.login_required,
        guest_max_active: draft.guest_max_active,
        guest_daily_limit: draft.guest_daily_limit,
        guest_ready_ttl_seconds: draft.guest_ready_ttl_seconds,
        ...(!draft.login_required && openFor !== null ? { guest_open_seconds: openFor } : {}),
        version: saved.version,
      })
      // Confirm only after the server reported the persisted version.
      setSaved({ ...saved, ...next })
      setDraft({ ...saved, ...next })
      setOpenFor(null)
      notify('Erişim ayarı kaydedildi')
      refreshStatus()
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
    if (await copy(draft.share_url)) notify('Bağlantı kopyalandı')
    else warn('Kopyalanamadı', { description: 'Bağlantıyı seçip elle kopyalayabilirsiniz.' })
  }

  if (error && !saved) return <ErrorBanner message={error} onRetry={() => void load()} />
  if (!saved || !draft) return <Skeleton lines={5} />

  const guestMode = !draft.login_required
  const shareable = guestMode && (draft.guest_links || draft.eligible_track_count > 0)

  return (
    <div className="stack">
      <div className="page-title">
        <h1>Erişim</h1>
      </div>

      {error && <ErrorBanner message={error} onRetry={() => void load()} />}
      {/* 1. The primary decision. */}
      <div className="card stack">
        <div className="toggle-row">
          <Toggle
            label="Girişsiz indirme"
            description={guestMode ? 'Siteyi açan herkes hesap açmadan indirebilir.' : 'Yalnızca giriş yapanlar indirebilir.'}
            checked={guestMode}
            onChange={setOpen}
          />
        </div>

        {guestMode && (
          <div className="field-grid">
            <label>
              Açık kalma süresi
              <select
                value={openFor ?? 'keep'}
                onChange={(e) => setOpenFor(e.target.value === 'keep' ? null : Number(e.target.value))}
              >
                {!saved.login_required && (
                  <option value="keep">
                    {saved.guest_open_until ? `${closing.format(new Date(saved.guest_open_until))} kapanır` : 'Ben kapatana kadar'}
                  </option>
                )}
                {OPEN_FOR.filter((o) => o.seconds > 0 || saved.login_required || saved.guest_open_until).map((o) => (
                  <option key={o.seconds} value={o.seconds}>
                    {o.label}
                  </option>
                ))}
              </select>
            </label>
          </div>
        )}

        {guestMode && (
          <div className="banner info" role="status">
            <span>
              {draft.guest_links
                ? `Apple Music şarkı bağlantısı yapıştıran herkes indirebilir. Aramada ${draft.eligible_track_count} parça misafirlere açık.`
                : draft.eligible_track_count > 0
                  ? `${draft.eligible_track_count} parça misafirlere açık. Diğer parçalar görünmez.`
                  : 'Şu anda hiçbir parça misafirlere açık değil. Haklar sayfasından en az bir parçaya izin verin.'}
            </span>
            {!draft.guest_links && draft.eligible_track_count === 0 && (
              <Link to="/admin/rights">Haklar sayfasına git</Link>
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
          <Button icon={<IconShare size={16} />} onClick={() => void copyLink()} disabled={!shareable}>
            Bağlantıyı kopyala
          </Button>
          {shareable ? (
            <a className="btn" href={draft.share_url} target="_blank" rel="noreferrer">
              <IconExternal size={14} />
              Misafir görünümünü aç
            </a>
          ) : (
            <Button disabled>Misafir görünümünü aç</Button>
          )}
        </div>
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
        <Button
          variant="ghost"
          size="sm"
          className="disclosure"
          icon={<IconChevronRight size={16} />}
          onClick={() => setShowAdvanced((v) => !v)}
          aria-expanded={showAdvanced}
        >
          Gelişmiş
        </Button>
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
        <Button variant="primary" onClick={() => void save()} busy={busy} disabled={!dirty || busy}>
          Kaydet
        </Button>
        {dirty && (
          <Button variant="ghost" onClick={() => { setDraft(saved); setOpenFor(null) }} disabled={busy}>
            Vazgeç
          </Button>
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
