import { useEffect, useState } from 'react'
import { ApiError } from '../../api/client'
import { adminApi, type RightsPolicy } from '../../api/endpoints'
import { Empty, ErrorBanner, Skeleton } from '../../components/ui'

export function Rights() {
  const [policies, setPolicies] = useState<RightsPolicy[] | null>(null)
  const [error, setError] = useState('')
  const [notice, setNotice] = useState('')

  const load = () => adminApi.rights().then((r) => setPolicies(r.policies)).catch((e) => setError(e instanceof ApiError ? e.message : 'Haklar yüklenemedi.'))

  useEffect(() => {
    load()
  }, [])

  async function revoke(id: string) {
    try {
      await adminApi.revokePolicy(id)
      setNotice('Politika iptal edildi; yeni erişim ve gönderilmemiş teslimatlar kapatıldı.')
      load()
    } catch (err) {
      setError(err instanceof ApiError ? err.message : 'İptal edilemedi.')
    }
  }

  if (error && !policies) return <ErrorBanner message={error} />
  if (!policies) return <Skeleton lines={4} />
  if (policies.length === 0) return <Empty title="Hak politikası yok." />

  return (
    <div className="stack">
      <h1>Haklar</h1>
      {error && <ErrorBanner message={error} />}
      {notice && <div className="banner info">{notice}</div>}
      <div className="card">
        <div className="table-wrap"><table className="responsive">
          <thead>
            <tr>
              <th>Kapsam</th>
              <th>Sürüm</th>
              <th>Durum</th>
              <th>İzinler</th>
              <th />
            </tr>
          </thead>
          <tbody>
            {policies.map((p) => (
              <tr key={p.id}>
                <td className="mono small">{p.scope_key}</td>
                <td className="mono">v{p.version}</td>
                <td>
                  <span className={`badge ${p.status === 'approved' ? 'ok' : p.status === 'revoked' ? 'err' : 'warn'}`}>{p.status}</span>
                </td>
                <td className="small muted">
                  {[
                    p.allowed_web ? 'web' : null,
                    p.allowed_telegram ? 'telegram' : null,
                    p.allow_local_library_retention ? 'kütüphane' : null,
                  ]
                    .filter(Boolean)
                    .join(' · ') || '—'}
                </td>
                <td>
                  {p.status === 'approved' && (
                    <button className="danger" onClick={() => revoke(p.id)}>
                      İptal et
                    </button>
                  )}
                </td>
              </tr>
            ))}
          </tbody>
        </table></div>
      </div>
    </div>
  )
}
