import { useEffect, useState } from 'react'
import { adminApi, type DashboardResponse } from '../../api/endpoints'
import { ApiError } from '../../api/client'
import { ErrorBanner, formatBytes, Skeleton, Stat, StateBadge } from '../../components/ui'

export function Dashboard() {
  const [data, setData] = useState<DashboardResponse | null>(null)
  const [days, setDays] = useState(30)
  const [error, setError] = useState('')

  useEffect(() => {
    setData(null)
    adminApi
      .dashboard(days)
      .then(setData)
      .catch((err) => setError(err instanceof ApiError ? err.message : 'Panel yüklenemedi.'))
  }, [days])

  if (error) return <ErrorBanner message={error} />
  if (!data) return <Skeleton lines={6} />
  const s = data.summary
  const maxDaily = Math.max(1, ...s.daily.map((d) => d.requests))

  return (
    <div className="stack">
      <div className="row">
        <h1>Genel bakış</h1>
        <span className="spacer" />
        <select value={days} onChange={(e) => setDays(Number(e.target.value))} aria-label="Dönem">
          <option value={7}>7 gün</option>
          <option value={30}>30 gün</option>
          <option value={90}>90 gün</option>
        </select>
      </div>

      <div className="stat-grid">
        <Stat label="Toplam talep" value={s.total_requests} />
        <Stat label="Yeni edinme" value={s.unique_acquisitions} />
        <Stat label="Ortak işe katılan" value={s.joined_requests} />
        <Stat label="Cache isabeti" value={s.cache_hits} />
        <Stat label="Web fallback" value={s.delivery_fallbacks} />
        <Stat label="429 olayı" value={s.rate_limit_events} />
        <Stat label="Aktarılan veri" value={formatBytes(s.bytes_delivered)} />
        <Stat label="Geçici alan" value={formatBytes(data.staging_bytes)} hint={`${data.staging_locations} dosya`} />
        <Stat label="Yerel kütüphane" value={formatBytes(data.library_bytes)} hint={`${data.library_locations} dosya`} />
      </div>

      <div className="card">
        <h2>Günlük talepler</h2>
        {s.daily.length === 0 ? (
          <p className="muted small">Bu aralıkta talep yok.</p>
        ) : (
          <div className="chart" role="img" aria-label="Günlük talep grafiği">
            {s.daily.map((d) => (
              <div
                key={d.day}
                className="bar"
                style={{ height: `${Math.max(4, (d.requests / maxDaily) * 100)}%`, maxWidth: s.daily.length === 1 ? 48 : undefined }}
                title={`${d.day}: ${d.requests}`}
              />
            ))}
          </div>
        )}
        <p className="small muted">
          {s.daily.map((d) => `${d.day}: ${d.requests}`).join('  ·  ')}
        </p>
        <p className="small muted">Telemetri kapsamı: {s.telemetry_coverage}</p>
      </div>

      <div className="row">
        <div className="card" style={{ flex: 1 }}>
          <h2>Kuyruk</h2>
          {Object.keys(data.queue_depth).length === 0 && <p className="muted small">Boş</p>}
          {Object.entries(data.queue_depth).map(([state, n]) => (
            <div key={state} className="list-item">
              <StateBadge state={state} />
              <span className="mono">{n}</span>
            </div>
          ))}
        </div>
        <div className="card" style={{ flex: 1 }}>
          <h2>Bakım</h2>
          <p>
            Mod: <strong>{data.maintenance.mode}</strong>
          </p>
          {data.maintenance.reason_public && <p className="small muted">{data.maintenance.reason_public}</p>}
        </div>
      </div>
    </div>
  )
}
