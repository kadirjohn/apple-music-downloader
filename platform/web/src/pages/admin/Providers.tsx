import { useEffect, useState } from 'react'
import { ApiError } from '../../api/client'
import { adminApi, type ProviderPolicy, type ProvidersResponse } from '../../api/endpoints'
import {
  Empty,
  ErrorBanner,
  formatDuration,
  Notice,
  relativeTime,
  Skeleton,
  Stat,
  stateLabel,
} from '../../components/ui'
import { IconGauge, IconRefresh } from '../../components/icons'

/** A percentage 0–100, never NaN and never outside the bar. */
function pct(part: number, whole: number): number {
  if (!whole || whole <= 0) return 0
  return Math.max(0, Math.min(100, (part / whole) * 100))
}

export function Providers() {
  const [data, setData] = useState<ProvidersResponse | null>(null)
  const [error, setError] = useState('')
  const [notice, setNotice] = useState('')
  const [busy, setBusy] = useState(false)

  const load = () =>
    adminApi
      .providers()
      .then((d) => {
        setData(d)
        setError('')
      })
      .catch((e) => setError(e instanceof ApiError ? e.message : 'Sağlayıcılar yüklenemedi.'))

  useEffect(() => {
    load()
    const t = window.setInterval(load, 10000)
    return () => window.clearInterval(t)
  }, [])

  async function act(fn: () => Promise<unknown>, msg: string) {
    setBusy(true)
    setError('')
    try {
      await fn()
      setNotice(msg)
      load()
    } catch (err) {
      setError(err instanceof ApiError ? err.message : 'İşlem başarısız oldu.')
    } finally {
      setBusy(false)
    }
  }

  if (error && !data) return <ErrorBanner message={error} onRetry={load} />
  if (!data) return <Skeleton lines={4} />

  return (
    <div className="stack">
      <div className="page-title">
        <h1>Sağlayıcılar</h1>
        <span className="sub">Kaynak hız limitleri, soğuma ve günlük bütçe</span>
        <span className="spacer" />
        <button className="ghost icon" onClick={load} aria-label="Yenile" title="Yenile">
          <IconRefresh size={16} />
        </button>
      </div>

      {error && <ErrorBanner message={error} onRetry={load} />}
      {notice && <Notice message={notice} />}

      {data.providers.length === 0 && (
        <Empty title="Sağlayıcı yok" hint="Sınır motoru bu süreçte yapılandırılmamış." icon="info" />
      )}

      {data.providers.map((p) => {
        const policy = p.policy ?? {}
        const paused = Boolean(p.paused_reason)
        const usedPct = pct(p.used_budget, p.configured_budget)
        const budgetCritical = usedPct >= 90
        const cooldownActive = p.cooldown_until && new Date(p.cooldown_until) > new Date()
        return (
          <div key={p.provider_id} className="card stack">
            <div className="row-between">
              <div className="row">
                <IconGauge size={18} />
                <h2>{p.provider_id}</h2>
                <span className="badge info">{policy.mode === 'adaptive' ? 'Uyarlanabilir' : 'Sabit'}</span>
                {paused ? (
                  <span className="badge warn">{stateLabel(p.paused_reason)}</span>
                ) : cooldownActive ? (
                  <span className="badge warn">Soğuma</span>
                ) : (
                  <span className="badge ok">
                    <span className="dot" />
                    Etkin
                  </span>
                )}
              </div>
              {paused ? (
                <button
                  disabled={busy}
                  onClick={() => act(() => adminApi.resumeProvider(p.provider_id), 'Sağlayıcı devam ettiriliyor.')}
                >
                  Devam ettir
                </button>
              ) : (
                <button
                  className="danger"
                  disabled={busy}
                  onClick={() => act(() => adminApi.pauseProvider(p.provider_id), 'Sağlayıcı duraklatıldı.')}
                >
                  Duraklat
                </button>
              )}
            </div>

            <div className="stat-grid">
              <Stat
                label="Günlük bütçe"
                value={`${p.used_budget} / ${p.configured_budget || '—'}`}
                hint={`Kalan ${p.remaining_budget}`}
              />
              <Stat label="Sabit soğuma" value={formatDuration(policy.fixed_cooldown_seconds ?? 0)} />
              <Stat label="En kısa aralık" value={formatDuration(policy.min_interval_seconds ?? 0)} />
              <Stat label="Eşzamanlılık" value={policy.max_concurrent ?? 1} />
            </div>

            <div>
              <div className="row-between small muted" style={{ marginBottom: 6 }}>
                <span>Bütçe kullanımı</span>
                <span>{Math.round(usedPct)}%</span>
              </div>
              <div className={`meter${budgetCritical ? ' err' : usedPct >= 70 ? ' warn' : ''}`}>
                <span style={{ width: `${usedPct}%` }} />
              </div>
            </div>

            <div className="row small muted" style={{ gap: 'var(--s-4)' }}>
              <span>
                Sonraki izin:{' '}
                {p.next_allowed_at && p.next_allowed_at !== '0001-01-01T00:00:00Z'
                  ? relativeTime(p.next_allowed_at)
                  : 'şimdi'}
              </span>
              {cooldownActive && <span>Soğuma bitişi: {relativeTime(p.cooldown_until)}</span>}
              <span>Telemetri: {p.telemetry_coverage || 'bilinmiyor'}</span>
            </div>

            <PolicyEditor
              providerId={p.provider_id}
              policy={policy}
              onSaved={(msg) => {
                setNotice(msg)
                load()
              }}
              onError={setError}
            />

            {(policy.transient_base_wait_seconds ?? 0) > 0 && (
              <details>
                <summary className="small muted" style={{ cursor: 'pointer' }}>
                  Geçici hata politikası
                </summary>
                <div className="small muted" style={{ marginTop: 'var(--s-2)' }}>
                  İlk bekleme {formatDuration(policy.transient_base_wait_seconds ?? 0)}, üst sınır{' '}
                  {formatDuration(policy.transient_max_wait_seconds ?? 0)}, başarı sonrası dinlenme{' '}
                  {formatDuration(policy.success_hold_down_seconds ?? 0)}, en fazla {policy.max_attempts ?? 3}{' '}
                  deneme.
                </div>
              </details>
            )}
          </div>
        )
      })}

      <div className="card">
        <div className="card-header">
          <h2>Son limit olayları</h2>
          <span className="card-sub">{data.events.length} kayıt</span>
        </div>
        {data.events.length === 0 ? (
          <p className="muted small">Henüz hız limiti olayı yok.</p>
        ) : (
          <div className="table-wrap">
            <table className="responsive">
              <thead>
                <tr>
                  <th>Olay</th>
                  <th>HTTP</th>
                  <th>Bekleme</th>
                  <th>Zaman</th>
                </tr>
              </thead>
              <tbody>
                {data.events.map((e, i) => (
                  <tr key={i}>
                    <td data-label="Olay" className="small">
                      {stateLabel(e.safe_error_code || e.outcome)}
                    </td>
                    <td data-label="HTTP" className="mono">
                      {e.http_status || '—'}
                    </td>
                    <td data-label="Bekleme" className="small muted">
                      {e.retry_after_ms ? formatDuration(e.retry_after_ms / 1000) : '—'}
                    </td>
                    <td data-label="Zaman" className="small faint">
                      {relativeTime(e.requested_at)}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </div>
    </div>
  )
}

/** The editable subset of a provider limit policy. */
interface PolicyForm {
  mode: string
  daily_budget: number
  min_interval_seconds: number
  fixed_cooldown_seconds: number
  transient_base_wait_seconds: number
  transient_max_wait_seconds: number
  success_hold_down_seconds: number
  max_concurrent: number
  max_attempts: number
}

function toForm(policy: ProviderPolicy): PolicyForm {
  return {
    mode: policy.mode || 'fixed',
    daily_budget: policy.daily_budget ?? 0,
    min_interval_seconds: policy.min_interval_seconds ?? 0,
    fixed_cooldown_seconds: policy.fixed_cooldown_seconds ?? 0,
    transient_base_wait_seconds: policy.transient_base_wait_seconds ?? 0,
    transient_max_wait_seconds: policy.transient_max_wait_seconds ?? 0,
    success_hold_down_seconds: policy.success_hold_down_seconds ?? 0,
    max_concurrent: policy.max_concurrent ?? 1,
    max_attempts: policy.max_attempts ?? 3,
  }
}

// The cooldown mode and the daily quota were read-only, so an operator could see the
// provider was throttled and could not loosen it. The form edits the stored policy and
// sends the version it read, so a concurrent change is rejected rather than silently
// overwritten.
function PolicyEditor({
  providerId,
  policy,
  onSaved,
  onError,
}: {
  providerId: string
  policy: ProviderPolicy
  onSaved: (msg: string) => void
  onError: (msg: string) => void
}) {
  const [open, setOpen] = useState(false)
  const [form, setForm] = useState<PolicyForm>(() => toForm(policy))
  const [baseline, setBaseline] = useState<PolicyForm>(() => toForm(policy))
  const [busy, setBusy] = useState(false)

  // The page polls every 10s and replaces `policy`. Comparing the form against that
  // live value made "dirty" flicker back to false, so Save disabled itself mid-edit and
  // no request was ever sent. The baseline is captured when the editor opens instead.
  useEffect(() => {
    if (!open) {
      const next = toForm(policy)
      setForm(next)
      setBaseline(next)
    }
  }, [policy, open])

  const dirty = JSON.stringify(form) !== JSON.stringify(baseline)

  function set<K extends keyof PolicyForm>(key: K, value: PolicyForm[K]) {
    setForm((f) => ({ ...f, [key]: value }))
  }

  function num(key: keyof PolicyForm) {
    return (e: React.ChangeEvent<HTMLInputElement>) => set(key, Number(e.target.value) as never)
  }

  async function save() {
    setBusy(true)
    onError('')
    try {
      // The displayed policy belongs to its own scope, which is not necessarily the
      // provider id: a provider with no dedicated row is governed by the shared default
      // policy. Saving under the provider id targeted a row that does not exist, and a
      // versioned write of a missing row is rejected as stale.
      await adminApi.putProviderLimits(policy.scope_id || providerId, {
        ...form,
        window_seconds: policy.window_seconds || 86400,
        expected_version: policy.version ?? 0,
      })
      setOpen(false)
      onSaved('Sağlayıcı limitleri güncellendi.')
    } catch (err) {
      onError(err instanceof ApiError ? err.message : 'Limitler kaydedilemedi.')
    } finally {
      setBusy(false)
    }
  }

  if (!open) {
    return (
      <div className="row">
        <button className="sm" onClick={() => setOpen(true)}>
          Limitleri düzenle
        </button>
        <span className="small faint">Sürüm {policy.version ?? 1}</span>
      </div>
    )
  }

  return (
    <div className="card stack" style={{ background: 'var(--surface-2)' }}>
      <div className="row-between">
        <h3 style={{ margin: 0 }}>Hız limitleri</h3>
        <span className="small faint">Sürüm {policy.version ?? 1}</span>
      </div>

      <div className="field-grid">
        <div>
          <label htmlFor={`${providerId}-mode`}>Soğuma modu</label>
          <select
            id={`${providerId}-mode`}
            className="compact"
            value={form.mode}
            onChange={(e) => set('mode', e.target.value)}
          >
            <option value="fixed">Sabit</option>
            <option value="adaptive">Uyarlanabilir</option>
          </select>
          <div className="small faint" style={{ marginTop: 'var(--s-1)' }}>
            {form.mode === 'adaptive'
              ? 'Bekleme süresi ardışık hatalara göre artar.'
              : 'Her istek arasında sabit bekleme uygulanır.'}
          </div>
        </div>
        <div>
          <label htmlFor={`${providerId}-budget`}>Günlük kota</label>
          <input
            id={`${providerId}-budget`}
            type="number"
            min={0}
            value={form.daily_budget}
            onChange={num('daily_budget')}
          />
        </div>
        <div>
          <label htmlFor={`${providerId}-interval`}>En kısa aralık (sn)</label>
          <input
            id={`${providerId}-interval`}
            type="number"
            min={0}
            value={form.min_interval_seconds}
            onChange={num('min_interval_seconds')}
          />
        </div>
        <div>
          <label htmlFor={`${providerId}-cooldown`}>Sabit soğuma (sn)</label>
          <input
            id={`${providerId}-cooldown`}
            type="number"
            min={0}
            value={form.fixed_cooldown_seconds}
            onChange={num('fixed_cooldown_seconds')}
          />
        </div>
        <div>
          <label htmlFor={`${providerId}-base`}>İlk geçici bekleme (sn)</label>
          <input
            id={`${providerId}-base`}
            type="number"
            min={0}
            value={form.transient_base_wait_seconds}
            onChange={num('transient_base_wait_seconds')}
          />
        </div>
        <div>
          <label htmlFor={`${providerId}-max`}>Geçici üst sınır (sn)</label>
          <input
            id={`${providerId}-max`}
            type="number"
            min={0}
            value={form.transient_max_wait_seconds}
            onChange={num('transient_max_wait_seconds')}
          />
        </div>
        <div>
          <label htmlFor={`${providerId}-hold`}>Başarı sonrası dinlenme (sn)</label>
          <input
            id={`${providerId}-hold`}
            type="number"
            min={0}
            value={form.success_hold_down_seconds}
            onChange={num('success_hold_down_seconds')}
          />
        </div>
        <div>
          <label htmlFor={`${providerId}-conc`}>Eşzamanlılık</label>
          <input
            id={`${providerId}-conc`}
            type="number"
            min={1}
            value={form.max_concurrent}
            onChange={num('max_concurrent')}
          />
        </div>
        <div>
          <label htmlFor={`${providerId}-attempts`}>En fazla deneme</label>
          <input
            id={`${providerId}-attempts`}
            type="number"
            min={1}
            value={form.max_attempts}
            onChange={num('max_attempts')}
          />
        </div>
      </div>

      <div className="row">
        <button className="primary" onClick={save} disabled={busy || !dirty}>
          {busy ? <span className="spinner" /> : null}
          Kaydet
        </button>
        <button
          className="ghost"
          onClick={() => {
            setForm(toForm(policy))
            setOpen(false)
          }}
          disabled={busy}
        >
          Vazgeç
        </button>
        {!dirty && <span className="small faint">Değişiklik yok.</span>}
      </div>
    </div>
  )
}
