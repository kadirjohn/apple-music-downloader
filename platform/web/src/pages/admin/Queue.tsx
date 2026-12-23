import { useCallback, useEffect, useState } from 'react'
import { ApiError } from '../../api/client'
import { adminApi, type AdminJob } from '../../api/endpoints'
import { Empty, ErrorBanner, Skeleton, StateBadge } from '../../components/ui'

export function Queue() {
  const [jobs, setJobs] = useState<AdminJob[] | null>(null)
  const [error, setError] = useState('')
  const [notice, setNotice] = useState('')

  const load = useCallback(() => {
    adminApi
      .queue()
      .then((r) => setJobs(r.jobs))
      .catch((err) => setError(err instanceof ApiError ? err.message : 'Kuyruk yüklenemedi.'))
  }, [])

  useEffect(() => {
    load()
    const t = window.setInterval(load, 4000)
    return () => window.clearInterval(t)
  }, [load])

  async function act(fn: () => Promise<unknown>, message: string) {
    setError('')
    try {
      await fn()
      setNotice(message)
      load()
    } catch (err) {
      setError(err instanceof ApiError ? err.message : 'İşlem başarısız.')
    }
  }

  if (error && !jobs) return <ErrorBanner message={error} />
  if (!jobs) return <Skeleton lines={5} />

  return (
    <div className="stack">
      <h1>Kuyruk</h1>
      {error && <ErrorBanner message={error} />}
      {notice && <div className="banner info">{notice}</div>}
      {jobs.length === 0 && <Empty title="Kuyrukta iş yok." />}
      {jobs.length > 0 && (
        <div className="card">
          <table>
            <thead>
              <tr>
                <th>Parça</th>
                <th>Durum</th>
                <th>Sponsor</th>
                <th>Bekleyen</th>
                <th>Deneme</th>
                <th>Hata</th>
                <th />
              </tr>
            </thead>
            <tbody>
              {jobs.map((j) => (
                <tr key={j.job_id}>
                  <td>
                    <strong>{j.title}</strong>
                    <div className="muted small">{j.artist}</div>
                  </td>
                  <td>
                    <StateBadge state={j.state} />
                  </td>
                  <td className="small">{j.sponsor}</td>
                  <td className="mono">{j.watchers}</td>
                  <td className="mono">
                    {j.attempt_count}/{j.max_attempts}
                  </td>
                  <td className="small muted">{j.last_error_code || '—'}</td>
                  <td className="row">
                    {j.state === 'paused' ? (
                      <button onClick={() => act(() => adminApi.resumeJob(j.job_id), 'İş devam ettirildi.')}>Devam</button>
                    ) : (
                      !['ready', 'failed', 'cancelled'].includes(j.state) && (
                        <button onClick={() => act(() => adminApi.pauseJob(j.job_id), 'İş duraklatıldı.')}>Duraklat</button>
                      )
                    )}
                    {!['ready', 'failed', 'cancelled'].includes(j.state) && (
                      <button className="danger" onClick={() => act(() => adminApi.cancelJob(j.job_id), 'İş iptal edildi.')}>
                        İptal
                      </button>
                    )}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </div>
  )
}
