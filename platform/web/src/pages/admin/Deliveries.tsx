import { useEffect, useState } from 'react'
import { ApiError } from '../../api/client'
import { adminApi, type AdminDelivery } from '../../api/endpoints'
import { Empty, ErrorBanner, Skeleton, StateBadge, modeLabel, stateLabel } from '../../components/ui'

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
  return (
    <div className="stack">
      <h1>Teslimatlar</h1>
      {uncertain > 0 && <div className="banner warn">{uncertain} işlemin sonucu henüz kesinleşmedi.</div>}
      {items.length === 0 && <Empty title="Teslimat kaydı yok" hint="Gönderilen ve indirilen dosyalar burada görünür." />}
      {items.length > 0 && (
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
                <td data-label="Tür" className="small">{modeLabel(d.kind)}</td>
                <td data-label="Durum">
                  <StateBadge state={d.state} />
                </td>
                <td data-label="Deneme" className="mono small">{d.attempt_count}</td>
                <td data-label="Hata" className="small muted">{d.last_error_code ? stateLabel(d.last_error_code) : '—'}</td>
              </tr>
            ))}
          </tbody>
        </table></div>
      </div>
      )}
    </div>
  )
}
