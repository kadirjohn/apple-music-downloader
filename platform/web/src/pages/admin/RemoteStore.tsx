import { useEffect, useState } from 'react'
import { ApiError } from '../../api/client'
import { adminApi, type RemoteStoreStatus } from '../../api/endpoints'
import { Button } from '../../components/Button'
import { notify, warn } from '../../components/notify'
import { ErrorBanner, formatBytes, Skeleton } from '../../components/ui'

// Remote Web / Hybrid: media lives in an operator-approved private object bucket
// outside the VPS. This panel reports the configured readiness; credentials are
// mounted as secrets and never enter the browser.
export function RemoteStore() {
  const [status, setStatus] = useState<RemoteStoreStatus | null>(null)
  const [error, setError] = useState('')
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
      if (res.reachable) notify('Uzak depoya erişim doğrulandı')
      else warn('Uzak depoya erişilemedi')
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
            Etkinleştirmek için sunucuda <span className="mono">PLATFORM_REMOTE_STORE_ENABLED=true</span> ile adres, kova ve kimlik
            dosyası ayarlarını tanımlayın; ardından Depolama sayfasında uzak depo kullanan yöntemi seçin.
          </p>
        ) : (
          <>
            <p className="small muted">
              Adres: <span className="mono">{status.endpoint}</span>
            </p>
            <p className="small muted">
              Kova: <span className="mono">{status.bucket}</span> · Bölge: <span className="mono">{status.region}</span>
            </p>
            {status.objects !== undefined && (
              <p className="small muted">
                {status.objects} nesne · {formatBytes(status.bytes ?? 0)}
              </p>
            )}
            <div className="row">
              <Button variant="primary" onClick={() => void test()} busy={busy} disabled={busy}>
                Bağlantıyı test et
              </Button>
            </div>
          </>
        )}
      </div>

      <div className="card">
        <h2>Nasıl çalışır</h2>
        <p className="small muted">
          Hazırlanan dosya özel kovaya imzalı bir istekle yazılır, ardından boyutu ve bütünlüğü kontrol edilir. Bu sunucuda
          kopya kalmaz. İndirme, oturum ve izin kontrolünden geçen kısa ömürlü bir adresle yapılır.
        </p>
      </div>
    </div>
  )
}
