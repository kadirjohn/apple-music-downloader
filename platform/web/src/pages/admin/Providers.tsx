import { useEffect, useState } from 'react'
import { ApiError } from '../../api/client'
import { adminApi, type ProvidersResponse } from '../../api/endpoints'
import { ErrorBanner, Skeleton } from '../../components/ui'

export function Providers() {
  const [data, setData] = useState<ProvidersResponse | null>(null)
  const [error, setError] = useState('')
  const [notice, setNotice] = useState('')

  const load = () => adminApi.providers().then(setData).catch((e) => setError(e instanceof ApiError ? e.message : 'Sağlayıcılar yüklenemedi.'))

  useEffect(() => {
    load()
  }, [])

  async function act(fn: () => Promise<unknown>, msg: string) {
    try {
      await fn()
      setNotice(msg)
      load()
    } catch (err) {
      setError(err instanceof ApiError ? err.message : 'İşlem başarısız.')
    }
  }

  if (error && !data) return <ErrorBanner message={error} />
  if (!data) return <Skeleton lines={4} />

  return (
    <div className="stack">
      <h1>Sağlayıcılar</h1>
      {error && <ErrorBanner message={error} />}
      {notice && <div className="banner info">{notice}</div>}
      {data.providers.map((p) => {
        const policy = p.policy as {
          Mode?: string
          FixedCooldownSeconds?: number
          MinIntervalSeconds?: number
          DailyBudget?: number
          Version?: number
        }
        return (
          <div key={p.provider_id} className="card stack">
            <div className="row">
              <h2>{p.provider_id}</h2>
              <span className="badge info">{String(policy.Mode ?? 'fixed')}</span>
              {p.paused_reason ? <span className="badge warn">{p.paused_reason}</span> : <span className="badge ok">Aktif</span>}
              <span className="spacer" />
              {p.paused_reason ? (
                <button onClick={() => act(() => adminApi.resumeProvider(p.provider_id), 'Sağlayıcı devam ettirildi.')}>Devam</button>
              ) : (
                <button className="danger" onClick={() => act(() => adminApi.pauseProvider(p.provider_id), 'Sağlayıcı duraklatıldı.')}>
                  Duraklat
                </button>
              )}
            </div>
            <p className="small muted">
              Cooldown: {policy.FixedCooldownSeconds ?? 0}s · Min aralık: {policy.MinIntervalSeconds ?? 0}s · Günlük bütçe:{' '}
              {p.configured_budget} · Kullanılan: {p.used_budget} · Kalan: {p.remaining_budget}
            </p>
            <p className="small muted">Telemetri kapsamı: {p.telemetry_coverage}</p>
            <p className="small muted">
              Son izin zamanı: {p.next_allowed_at && p.next_allowed_at !== '0001-01-01T00:00:00Z' ? new Date(p.next_allowed_at).toLocaleString('tr-TR') : '—'}
            </p>
          </div>
        )
      })}
      <div className="card">
        <h2>Son limit olayları</h2>
        {data.events.length === 0 && <p className="muted small">Olay yok.</p>}
        <table>
          <tbody>
            {data.events.map((e, i) => (
              <tr key={i}>
                <td className="mono small">{e.safe_error_code || e.outcome}</td>
                <td className="mono small">{e.http_status}</td>
                <td className="small muted">{new Date(e.requested_at).toLocaleString('tr-TR')}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </div>
  )
}
