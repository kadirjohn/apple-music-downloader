import { useEffect, useState } from 'react'
import { api, ApiError, type RequestList } from '../../api/client'
import { Cover } from '../../components/Cover'
import { Empty, ErrorBanner, relativeTime, resolutionLabel, Skeleton, StateBadge } from '../../components/ui'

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
  return (
    <div className="stack">
      <h1>Talepler</h1>
      {data.requests.length === 0 && <Empty title="Talep yok" hint="Üyelerin talepleri burada görünür." />}
      {data.requests.length > 0 && (
      <div className="card">
        <div className="table-wrap"><table className="responsive">
          <thead>
            <tr>
              <th>Parça</th>
              <th>Durum</th>
              <th>Nasıl karşılandı</th>
              <th>Teslim</th>
              <th>Oluşturuldu</th>
              <th>Kimlik</th>
            </tr>
          </thead>
          <tbody>
            {data.requests.map((r) => (
              <tr key={r.request_id}>
                <td>
                  <div className="row" style={{ flexWrap: 'nowrap' }}>
                    <Cover title={r.title ?? '?'} />
                    <div>
                      <strong>{r.title ?? r.track_id}</strong>
                      <div className="muted small">{r.artist}</div>
                    </div>
                  </div>
                </td>
                <td data-label="Durum">
                  <StateBadge state={r.state} />
                </td>
                <td data-label="Nasıl karşılandı" className="small muted">
                  {resolutionLabel(r.resolution_kind)}
                </td>
                <td data-label="Teslim" className="small muted">
                  {r.delivery_preference === 'telegram_first' ? 'Telegram' : 'Web'}
                </td>
                <td data-label="Oluşturuldu" className="small muted">
                  {relativeTime(r.created_at)}
                </td>
                <td data-label="Kimlik" className="mono faint">
                  {r.request_id}
                </td>
              </tr>
            ))}
          </tbody>
        </table></div>
      </div>
      )}
    </div>
  )
}
