import { useCallback, useEffect, useState } from 'react'
import { ApiError } from '../../api/client'
import { adminApi, type AdminJob } from '../../api/endpoints'
import {
  Art,
  Empty,
  ErrorBanner,
  Notice,
  relativeTime,
  Skeleton,
  StateBadge,
  stateLabel,
} from '../../components/ui'
import { IconRefresh } from '../../components/icons'

const TERMINAL = ['ready', 'failed', 'cancelled']

export function Queue() {
  const [jobs, setJobs] = useState<AdminJob[] | null>(null)
  const [error, setError] = useState('')
  const [notice, setNotice] = useState('')
  const [busyId, setBusyId] = useState('')
  const [filter, setFilter] = useState('')

  const load = useCallback(() => {
    adminApi
      .queue(filter || undefined)
      .then((r) => setJobs(r.jobs))
      .catch((err) => setError(err instanceof ApiError ? err.message : 'Kuyruk yüklenemedi.'))
  }, [filter])

  useEffect(() => {
    load()
    const t = window.setInterval(load, 4000)
    return () => window.clearInterval(t)
  }, [load])

  async function act(id: string, fn: () => Promise<unknown>, message: string) {
    setBusyId(id)
    setError('')
    try {
      await fn()
      setNotice(message)
      load()
    } catch (err) {
      setError(err instanceof ApiError ? err.message : 'İşlem başarısız oldu.')
    } finally {
      setBusyId('')
    }
  }

  if (error && !jobs) return <ErrorBanner message={error} onRetry={load} />
  if (!jobs) return <Skeleton lines={5} />

  // "Etkin" means work still in flight; a ready job is finished work, not backlog.
  const active = jobs.filter((j) => !TERMINAL.includes(j.state))
  const queued = jobs.filter((j) => j.state === 'queued' || j.state === 'retry_wait' || j.state === 'waiting_rate_limit')
  const usersWaiting = queued.reduce((a, j) => a + (j.watchers || 0), 0)

  return (
    <div className="stack">
      <div className="page-title">
        <h1>Kuyruk</h1>
        <span className="sub">
          {active.length} etkin iş
          {usersWaiting > 0 ? ` · ${usersWaiting} bekleyen kullanıcı` : ''}
        </span>
        <span className="spacer" />
        <select
          value={filter}
          onChange={(e) => setFilter(e.target.value)}
          aria-label="Durum filtresi"
          style={{ width: 'auto' }}
        >
          <option value="">Tümü</option>
          <option value="queued">Sırada</option>
          <option value="running">Çalışıyor</option>
          <option value="paused">Duraklatıldı</option>
          <option value="waiting_rate_limit">Sağlayıcı bekleniyor</option>
          <option value="retry_wait">Yeniden deneme</option>
          <option value="failed">Başarısız</option>
        </select>
        <button className="ghost icon" onClick={load} aria-label="Yenile" title="Yenile">
          <IconRefresh size={16} />
        </button>
      </div>

      {error && <ErrorBanner message={error} onRetry={load} />}
      {notice && <Notice message={notice} />}

      {jobs.length === 0 && (
        <Empty
          title="Kuyrukta iş yok"
          hint="Kullanıcı talepleri burada hazırlama işi olarak görünür."
          icon="clock"
        />
      )}

      {jobs.length > 0 && (
        <div className="card card-tight">
          <div className="table-wrap">
            <table className="responsive">
              <thead>
                <tr>
                  <th>Parça</th>
                  <th>Durum</th>
                  <th>Sponsor</th>
                  <th>Bekleyen</th>
                  <th>Deneme</th>
                  <th>Son hata</th>
                  <th>Sıradaki</th>
                  <th />
                </tr>
              </thead>
              <tbody>
                {jobs.map((j) => {
                  const busy = busyId === j.job_id
                  const done = TERMINAL.includes(j.state)
                  return (
                    <tr key={j.job_id}>
                      <td data-label="Parça">
                        <div className="row" style={{ gap: 'var(--s-2)' }}>
                          <Art text={j.title || '?'} />
                          <div style={{ minWidth: 0 }}>
                            <div className="truncate" style={{ fontWeight: 600 }}>
                              {j.title || '—'}
                            </div>
                            <div className="small muted truncate">{j.artist}</div>
                          </div>
                        </div>
                      </td>
                      <td data-label="Durum">
                        <StateBadge state={j.state} />
                      </td>
                      <td data-label="Sponsor" className="small">
                        {j.sponsor || '—'}
                      </td>
                      <td data-label="Bekleyen" className="mono">
                        {j.watchers}
                      </td>
                      <td data-label="Deneme" className="mono">
                        {j.attempt_count}/{j.max_attempts}
                      </td>
                      <td data-label="Son hata" className="small muted">
                        {j.last_error_code ? stateLabel(j.last_error_code) : '—'}
                      </td>
                      <td data-label="Sıradaki" className="small faint">
                        {relativeTime(j.next_attempt_at)}
                      </td>
                      <td data-label="">
                        <div className="row" style={{ gap: 'var(--s-2)' }}>
                          {j.state === 'paused' ? (
                            <button
                              className="sm"
                              disabled={busy}
                              onClick={() => act(j.job_id, () => adminApi.resumeJob(j.job_id), 'İş devam ettirildi.')}
                            >
                              Devam
                            </button>
                          ) : (
                            !done && (
                              <button
                                className="sm"
                                disabled={busy}
                                onClick={() => act(j.job_id, () => adminApi.pauseJob(j.job_id), 'İş duraklatıldı.')}
                              >
                                Duraklat
                              </button>
                            )
                          )}
                          {['failed', 'retry_wait', 'waiting_rate_limit', 'queued', 'paused'].includes(j.state) && (
                            <button
                              className="sm"
                              disabled={busy}
                              onClick={() => act(j.job_id, () => adminApi.retryJob(j.job_id), 'İş yeniden kuyruğa alındı.')}
                            >
                              Yeniden dene
                            </button>
                          )}
                          {!done && (
                            <button
                              className="danger sm"
                              disabled={busy}
                              onClick={() => act(j.job_id, () => adminApi.cancelJob(j.job_id), 'İş iptal edildi.')}
                            >
                              İptal
                            </button>
                          )}
                        </div>
                      </td>
                    </tr>
                  )
                })}
              </tbody>
            </table>
          </div>
        </div>
      )}
    </div>
  )
}
