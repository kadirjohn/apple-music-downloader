import { useEffect, useState } from 'react'
import { ApiError } from '../../api/client'
import { adminApi, type BackupRun, type RestoreReport } from '../../api/endpoints'
import { Button } from '../../components/Button'
import { notify } from '../../components/notify'
import { Empty, ErrorBanner, formatBytes, Skeleton, StateBadge } from '../../components/ui'

export function Backups() {
  const [runs, setRuns] = useState<BackupRun[] | null>(null)
  const [report, setReport] = useState<RestoreReport | null>(null)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)

  const load = () => adminApi.backups().then((r) => setRuns(r.backups)).catch((e) => setError(e instanceof ApiError ? e.message : 'Yedekler yüklenemedi.'))

  useEffect(() => {
    load()
  }, [])

  async function create() {
    setBusy(true)
    setError('')
    try {
      await adminApi.createBackup()
      notify('Yedek alındı')
      load()
    } catch (err) {
      setError(err instanceof ApiError ? err.message : 'Yedek alınamadı.')
    } finally {
      setBusy(false)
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
      <div className="page-title">
        <h1>Yedekler</h1>
        <span className="spacer" />
        <Button variant="primary" busy={busy} disabled={busy} onClick={() => void create()}>
          Yedek al
        </Button>
      </div>
      {error && <ErrorBanner message={error} />}
      {runs.length === 0 && <Empty title="Henüz yedek yok" />}
      {runs.length > 0 && (
        <div className="card">
          <div className="table-wrap"><table className="responsive">
            <thead>
              <tr>
                <th>Oluşturuldu</th>
                <th>Durum</th>
                <th>Boyut</th>
                <th>Kimlik</th>
                <th />
              </tr>
            </thead>
            <tbody>
              {runs.map((r) => (
                <tr key={r.backup_id}>
                  <td>{new Date(r.created_at).toLocaleString('tr-TR', { dateStyle: 'medium', timeStyle: 'short' })}</td>
                  <td data-label="Durum">
                    <StateBadge state={r.state === 'succeeded' ? 'succeeded' : r.state === 'failed' ? 'failed' : 'pending'} />
                  </td>
                  <td data-label="Boyut" className="small">
                    {formatBytes(r.bytes)}
                  </td>
                  <td data-label="Kimlik" className="mono faint">
                    {r.backup_id}
                  </td>
                  <td data-label="">
                    <Button size="sm" onClick={() => void check(r.backup_id)}>
                      Doğrula
                    </Button>
                  </td>
                </tr>
              ))}
            </tbody>
          </table></div>
        </div>
      )}
      {report && (
        <div className="card stack" role="status">
          <div className="row">
            <h2>Geri yükleme doğrulaması</h2>
            <span className={`badge ${report.ok ? 'ok' : 'err'}`}>{report.ok ? 'Başarılı' : 'Başarısız'}</span>
          </div>
          <div className="list">
            <Check label="Dosya özeti (checksum)" ok={report.checksum_match} />
            <Check label="Veritabanı bütünlüğü" ok={report.integrity_ok} />
            <Check label="Kayıtlar arası bağlar" ok={report.foreign_keys_ok} />
          </div>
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

function Check({ label, ok }: { label: string; ok: boolean }) {
  return (
    <div className="list-item">
      <span>{label}</span>
      <span className={`badge ${ok ? 'ok' : 'err'}`}>{ok ? 'Sorunsuz' : 'Hatalı'}</span>
    </div>
  )
}
