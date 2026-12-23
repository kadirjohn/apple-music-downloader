import { useEffect, useState } from 'react'
import { api, ApiError, type RequestList } from '../../api/client'
import { Empty, ErrorBanner, Skeleton, StateBadge } from '../../components/ui'

export function AdminRequests() {
  const [data, setData] = useState<RequestList | null>(null)
  const [error, setError] = useState('')

  useEffect(() => {
    api
      .get<RequestList>('/admin/requests')
      .then(setData)
      .catch((err) => setError(err instanceof ApiError ? err.message : 'Talepler yüklenemedi.'))
  }, [])

  if (error) return <ErrorBanner message={error} />
  if (!data) return <Skeleton lines={5} />
  if (data.requests.length === 0) return <Empty title="Talep yok." />

  return (
    <div className="stack">
      <h1>Talepler</h1>
      <div className="card">
        <table>
          <thead>
            <tr>
              <th>Talep</th>
              <th>Parça</th>
              <th>Durum</th>
              <th>Çözüm</th>
              <th>Tercih</th>
              <th>Oluşturuldu</th>
            </tr>
          </thead>
          <tbody>
            {data.requests.map((r) => (
              <tr key={r.request_id}>
                <td className="mono small">{r.request_id}</td>
                <td>
                  <strong>{r.title ?? r.track_id}</strong>
                  <div className="muted small">{r.artist}</div>
                </td>
                <td>
                  <StateBadge state={r.state} />
                </td>
                <td className="small muted">{r.resolution_kind}</td>
                <td className="small muted">{r.delivery_preference}</td>
                <td className="small muted">{new Date(r.created_at).toLocaleString('tr-TR')}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </div>
  )
}
