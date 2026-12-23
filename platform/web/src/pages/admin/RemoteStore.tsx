import { useEffect, useState } from 'react'
import { ApiError } from '../../api/client'
import { adminApi, type RemoteStoreStatus } from '../../api/endpoints'
import { ErrorBanner, formatBytes, Skeleton } from '../../components/ui'

// Remote Web / Hybrid: media lives in an operator-approved private object bucket
// outside the VPS. This panel reports the configured readiness; credentials are
// mounted as secrets and never enter the browser.
export function RemoteStore() {
  const [status, setStatus] = useState<RemoteStoreStatus | null>(null)
  const [error, setError] = useState('')
  const [notice, setNotice] = useState('')
  const [busy, setBusy] = useState(false)

  useEffect(() => {
    adminApi
      .remoteStore()
      .then(setStatus)
      .catch((e) => setError(e instanceof ApiError ? e.message : 'Uzak depo durumu yüklenemedi.'))
  }, [])

  async function test() {
    setBusy(true)
    setError('')
    try {
      const res = await adminApi.testRemoteStore()
      setStatus(res)
      setNotice(res.reachable ? 'Uzak depoya erişim doğrulandı.' : 'Uzak depoya erişilemedi.')
    } catch (e) {
      setError(e instanceof ApiError ? e.message : 'Bağlantı testi başarısız.')
    } finally {
      setBusy(false)
    }
  }

  if (error && !status) return <ErrorBanner message={error} />
  if (!status) return <Skeleton lines={4} />

  return (
    <div className="stack">
      <h1>Uzak Depo</h1>
      {error && <ErrorBanner message={error} />}
      {notice && <div className="banner info">{notice}</div>}

      <div className="card stack">
        <div className="row">
          <span className={`badge ${status.enabled ? 'ok' : 'warn'}`}>{status.enabled ? 'Etkin' : 'Kapalı'}</span>
          {status.reachable !== undefined && (
            <span className={`badge ${status.reachable ? 'ok' : 'err'}`}>
              {status.reachable ? 'Erişilebilir' : 'Erişilemiyor'}
            </span>
          )}
        </div>
        {!status.enabled ? (
          <p className="small muted">
            Uzak depo etkin değil. Etkinleştirmek için <span className="mono">PLATFORM_REMOTE_STORE_ENABLED=true</span>,
            endpoint, bucket ve kimlik dosyası ayarlanmalı; ardından “Remote Web / Hybrid” preseti seçilmelidir.
          </p>
        ) : (
          <>
            <p className="small muted mono">endpoint: {status.endpoint}</p>
            <p className="small muted mono">bucket: {status.bucket} · region: {status.region}</p>
            {status.objects !== undefined && (
              <p className="small muted">
                {status.objects} nesne · {formatBytes(status.bytes ?? 0)}
              </p>
            )}
            <div className="row">
              <button className="primary" onClick={test} disabled={busy}>
                {busy ? 'Test ediliyor…' : 'Bağlantıyı test et'}
              </button>
            </div>
          </>
        )}
      </div>

      <div className="card">
        <h2>Nasıl çalışır</h2>
        <p className="small muted">
          Hazırlanan dosya doğrulandıktan sonra imzalı bir yazma isteğiyle (SigV4) özel kovaya konur, ardından
          boyut/bütünlük kontrol edilir. VPS’te medya tutulmaz. İndirme, oturum ve hak kontrolünden geçen kısa
          ömürlü grant ile yapılır.
        </p>
      </div>
    </div>
  )
}
