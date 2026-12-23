import { useEffect, useState } from 'react'
import { ApiError } from '../../api/client'
import { adminApi, type ProvidersResponse } from '../../api/endpoints'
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
