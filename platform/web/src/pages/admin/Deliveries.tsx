import { useEffect, useState } from 'react'
import { ApiError } from '../../api/client'
import { adminApi, type AdminDelivery } from '../../api/endpoints'
import { Empty, ErrorBanner, Skeleton, StateBadge } from '../../components/ui'

export function Deliveries() {
  const [items, setItems] = useState<AdminDelivery[] | null>(null)
  const [uncertain, setUncertain] = useState(0)
  const [error, setError] = useState('')

  useEffect(() => {
    adminApi
      .deliveries()
      .then((r) => {
        setItems(r.deliveries)
        setUncertain(r.uncertain_operations)
      })
      .catch((e) => setError(e instanceof ApiError ? e.message : 'Teslimatlar yüklenemedi.'))
  }, [])

  if (error) return <ErrorBanner message={error} />
  if (!items) return <Skeleton lines={4} />
  if (items.length === 0) return <Empty title="Teslimat kaydı yok." />

  return (
    <div className="stack">
      <h1>Teslimatlar</h1>
      {uncertain > 0 && <div className="banner warn">{uncertain} belirsiz dış işlem mutabakat bekliyor.</div>}
      <div className="card">
        <div className="table-wrap"><table className="responsive">
          <thead>
            <tr>
              <th>Teslimat</th>
              <th>Tür</th>
              <th>Durum</th>
              <th>Deneme</th>
              <th>Hata</th>
            </tr>
          </thead>
          <tbody>
            {items.map((d) => (
              <tr key={d.delivery_id}>
                <td className="mono small">{d.delivery_id}</td>
                <td className="small">{d.kind}</td>
                <td>
                  <StateBadge state={d.state} />
                </td>
                <td className="mono small">{d.attempt_count}</td>
                <td className="small muted">{d.last_error_code || '—'}</td>
              </tr>
            ))}
          </tbody>
        </table></div>
      </div>
    </div>
  )
}
