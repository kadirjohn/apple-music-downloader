import { useEffect, useState } from 'react'
import { adminApi, type DashboardResponse } from '../../api/endpoints'
import { ApiError } from '../../api/client'
import {
  Empty,
  ErrorBanner,
  formatBytes,
  maintenanceLabel,
  Skeleton,
  Stat,
  stateLabel,
} from '../../components/ui'
import { IconAlert, IconGauge, IconRefresh } from '../../components/icons'

export function Dashboard() {
  const [data, setData] = useState<DashboardResponse | null>(null)
  const [raw, setRaw] = useState('')
  const [days, setDays] = useState(30)
  const [error, setError] = useState('')
  const [loading, setLoading] = useState(true)

  useEffect(() => {
    setLoading(true)
    setError('')
    adminApi
      .dashboard(days)
      .then((d) => {
        setData(d)
        setRaw(JSON.stringify(d))
      })
      .catch((err) => {
        // If the shape is not what this page expects, keep the payload so the failure
        // is diagnosable instead of showing a blank "panel yüklenemedi".
        setError(err instanceof ApiError ? err.message : 'Panel yüklenemedi.')
        setData(null)
      })
      .finally(() => setLoading(false))
  }, [days])

  if (loading && !data) return <Skeleton lines={6} />
  if (error) return <ErrorBanner message={error} />

  if (!data) {
    return (
      <Empty
        title="Panel verisi okunamadı"
        hint={raw ? 'Sunucu yanıtı beklenen biçimde değil.' : 'Yeniden deneyin.'}
      />
    )
  }

  const s = data.summary
  const maxDaily = Math.max(1, ...s.daily.map((d) => d.requests))
  const totalErrors = s.error_events + s.rate_limit_events

  // Values of a `Record<string, number>` are not guaranteed to be present for every
  // key a table might ask for; never render `undefined` as a metric.
  const num = (v: unknown) => (typeof v === 'number' && Number.isFinite(v) ? v : 0)

  return (
    <div className="stack">
      <div className="page-title">
        <h1>Genel bakış</h1>
        <span className="sub">Son {days} gün</span>
        <span className="spacer" />
        <select
          value={days}
          onChange={(e) => setDays(Number(e.target.value))}
          aria-label="Dönem"
          style={{ width: 'auto' }}
        >
          <option value={7}>7 gün</option>
          <option value={30}>30 gün</option>
          <option value={90}>90 gün</option>
        </select>
        <button className="ghost icon" onClick={() => setDays(days)} aria-label="Yenile" title="Yenile">
          <IconRefresh size={16} />
        </button>
      </div>

      <div className="stat-grid">
        <Stat label="Toplam talep" value={num(s.total_requests)} accent />
        <Stat label="Yeni hazırlama" value={num(s.unique_acquisitions)} hint="Tekil kaynak erişimi" />
        <Stat label="Ortak işe katılan" value={num(s.joined_requests)} hint="Aynı dosya için birleşen" />
        <Stat label="Önbellek isabeti" value={num(s.cache_hits)} hint="Kaynak harcamadan" />
        <Stat label="Web yedeği" value={num(s.delivery_fallbacks)} hint="Telegram'dan dönen" />
        <Stat
          label="Hız limiti olayı"
          value={num(s.rate_limit_events)}
          hint="429 yanıtları"
        />
        <Stat
          label="İndirilen veri"
          value={formatBytes(num(s.bytes_delivered))}
          hint="Tamamlanan indirmeler"
        />
        <Stat
          label="Geçici alan"
          value={formatBytes(num(data.staging_bytes))}
          hint={`${num(data.staging_locations)} dosya`}
        />
        <Stat
          label="Yerel kütüphane"
          value={formatBytes(num(data.library_bytes))}
          hint={`${num(data.library_locations)} dosya`}
        />
      </div>

      <div className="card">
        <div className="card-header">
          <h2>Günlük talepler</h2>
          <span className="card-sub">
            {s.daily.length} gün · toplam {s.daily.reduce((a, d) => a + d.requests, 0)}
          </span>
        </div>
        {s.daily.length === 0 ? (
          <Empty title="Bu aralıkta talep yok" icon="clock" />
        ) : (
          <>
            <div className="chart" role="img" aria-label="Günlük talep grafiği">
              {s.daily.map((d) => (
                <div
                  key={d.day}
                  className="bar"
                  style={{
                    height: `${Math.max(3, (d.requests / maxDaily) * 100)}%`,
                    maxWidth: s.daily.length === 1 ? 48 : undefined,
                  }}
                  title={`${d.day}: ${d.requests} talep, ${d.acquisitions} hazırlama`}
                />
              ))}
            </div>
            <div className="chart-legend">
              <span>{s.daily[0]?.day}</span>
              <span className="spacer" />
              <span>{s.daily[s.daily.length - 1]?.day}</span>
            </div>
          </>
        )}
        <p className="small faint" style={{ marginTop: 'var(--s-3)' }}>
          Telemetri kapsamı: {s.telemetry_coverage || 'bilinmiyor'}
        </p>
      </div>

      <div className="grid-2">
        <div className="card">
          <div className="card-header">
            <h2>Kuyruk durumu</h2>
            <IconGauge size={16} />
          </div>
          {Object.keys(data.queue_depth ?? {}).length === 0 ? (
            <p className="muted small">Kuyruk boş.</p>
          ) : (
            <div className="list">
              {Object.entries(data.queue_depth ?? {}).map(([state, n]) => (
                <div key={state} className="list-item">
                  <span className="small">{stateLabel(state)}</span>
                  <span className="mono">{n}</span>
                </div>
              ))}
            </div>
          )}
        </div>

        <div className="card">
          <div className="card-header">
            <h2>Bakım ve sağlık</h2>
            {totalErrors > 0 && <IconAlert size={16} />}
          </div>
          <div className="list">
            <div className="list-item">
              <span className="small muted">Mod</span>
              <span className="badge">{maintenanceLabel(data.maintenance?.mode ?? 'normal')}</span>
            </div>
            {data.maintenance?.reason_public && (
              <div className="list-item">
                <span className="small muted">Açıklama</span>
                <span className="small">{data.maintenance.reason_public}</span>
              </div>
            )}
            <div className="list-item">
              <span className="small muted">Hata olayı</span>
              <span className="mono">{num(s.error_events)}</span>
            </div>
            <div className="list-item">
              <span className="small muted">Hız limiti</span>
              <span className="mono">{num(s.rate_limit_events)}</span>
            </div>
          </div>
        </div>
      </div>
    </div>
  )
}
