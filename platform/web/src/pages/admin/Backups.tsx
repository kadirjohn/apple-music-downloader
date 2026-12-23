import { useEffect, useState } from 'react'
import { ApiError } from '../../api/client'
import { adminApi, type BackupRun, type RestoreReport } from '../../api/endpoints'
import { Empty, ErrorBanner, formatBytes, Skeleton, StateBadge } from '../../components/ui'

export function Backups() {
  const [runs, setRuns] = useState<BackupRun[] | null>(null)
  const [report, setReport] = useState<RestoreReport | null>(null)
  const [error, setError] = useState('')
  const [notice, setNotice] = useState('')

  const load = () => adminApi.backups().then((r) => setRuns(r.backups)).catch((e) => setError(e instanceof ApiError ? e.message : 'Yedekler yüklenemedi.'))

  useEffect(() => {
    load()
  }, [])

  async function create() {
    try {
      await adminApi.createBackup()
      setNotice('Yedek alındı.')
      load()
    } catch (err) {
      setError(err instanceof ApiError ? err.message : 'Yedek alınamadı.')
    }
  }

  async function check(id: string) {
    try {
      const rep = await adminApi.restoreCheck(id)
      setReport(rep)
    } catch (err) {
      setError(err instanceof ApiError ? err.message : 'Geri yükleme doğrulanamadı.')
    }
  }

  if (error && !runs) return <ErrorBanner message={error} />
  if (!runs) return <Skeleton lines={4} />

  return (
    <div className="stack">
      <div className="row">
        <h1>Yedekler</h1>
        <span className="spacer" />
        <button className="primary" onClick={create}>
          Yedek al
        </button>
      </div>
      {error && <ErrorBanner message={error} />}
      {notice && <div className="banner info">{notice}</div>}
      {runs.length === 0 && <Empty title="Henüz yedek yok." />}
      {runs.length > 0 && (
        <div className="card">
          <div className="table-wrap"><table className="responsive">
            <thead>
              <tr>
                <th>ID</th>
                <th>Durum</th>
                <th>Boyut</th>
                <th>Oluşturuldu</th>
                <th />
              </tr>
            </thead>
            <tbody>
              {runs.map((r) => (
                <tr key={r.backup_id}>
                  <td className="mono small">{r.backup_id}</td>
                  <td>
                    <StateBadge state={r.state === 'succeeded' ? 'succeeded' : r.state === 'failed' ? 'failed' : 'pending'} />
                  </td>
                  <td className="small">{formatBytes(r.bytes)}</td>
                  <td className="small muted">{new Date(r.created_at).toLocaleString('tr-TR')}</td>
                  <td>
                    <button onClick={() => check(r.backup_id)}>Doğrula</button>
                  </td>
                </tr>
              ))}
            </tbody>
          </table></div>
        </div>
      )}
      {report && (
        <div className={`card ${report.ok ? '' : 'banner err'}`}>
          <h2>Geri yükleme doğrulaması</h2>
          <p className="small">
            Sonuç: <strong>{report.ok ? 'Başarılı' : 'Başarısız'}</strong> · checksum {report.checksum_match ? 'eşleşti' : 'eşleşmedi'} · integrity{' '}
            {report.integrity_ok ? 'ok' : 'hata'} · foreign keys {report.foreign_keys_ok ? 'ok' : 'hata'}
          </p>
          <p className="small muted">Şema sürümü: {report.schema_version}</p>
          {report.warnings && report.warnings.length > 0 && (
            <ul className="small">
              {report.warnings.map((w, i) => (
                <li key={i}>{w}</li>
              ))}
            </ul>
          )}
        </div>
      )}
    </div>
  )
}
