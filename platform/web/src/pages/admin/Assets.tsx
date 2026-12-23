import { useEffect, useState } from 'react'
import { ApiError } from '../../api/client'
import { adminApi, type AdminAsset } from '../../api/endpoints'
import { Empty, ErrorBanner, Skeleton } from '../../components/ui'

// Assets is the answer to "which file do we actually have, in which mode, and can we get
// it back". A Telegram copy alone does not make a web fallback possible, so the page
// shows recoverability next to the per-mode locations.
export function Assets() {
  const [assets, setAssets] = useState<AdminAsset[] | null>(null)
  const [error, setError] = useState('')
  const [notice, setNotice] = useState('')
  const [busy, setBusy] = useState('')

  async function load() {
    try {
      const r = await adminApi.assets()
      setAssets(r.assets)
    } catch (e) {
      setError(e instanceof ApiError ? e.message : 'Varlıklar yüklenemedi.')
    }
  }

  useEffect(() => {
    void load()
  }, [])

  async function act(id: string, action: 'health' | 'reconcile' | 'restore') {
    setBusy(id + action)
    setError('')
    setNotice('')
    try {
      if (action === 'health') {
        const r = await adminApi.checkAssetHealth(id)
        setNotice(`${r.checked} konum kontrol edildi.`)
      } else if (action === 'reconcile') {
        const r = await adminApi.reconcileAsset(id)
        setNotice(`Durum ${r.state} / ${r.recoverability} olarak güncellendi.`)
      } else {
        await adminApi.restoreAsset(id)
        setNotice('Yeniden hazırlama işi kuyruğa alındı.')
      }
      await load()
    } catch (e) {
      setError(e instanceof ApiError ? e.message : 'İşlem başarısız.')
    } finally {
      setBusy('')
    }
  }

  if (!assets && !error) return <Skeleton lines={5} />
  if (error && !assets) return <ErrorBanner message={error} />

  return (
    <div className="stack">
      <h1>Varlıklar</h1>
      {error && <ErrorBanner message={error} />}
      {notice && <div className="banner info">{notice}</div>}
      {assets && assets.length === 0 && (
        <Empty title="Varlık yok." hint="Bir dosya yükleyin veya bir talep oluşturun." />
      )}
      {assets && assets.length > 0 && (
        <div className="card">
          <div className="table-wrap"><table className="responsive">
            <thead>
              <tr>
                <th>Parça</th>
                <th>Biçim</th>
                <th>Durum</th>
                <th>Geri getirilebilir</th>
                <th />
              </tr>
            </thead>
            <tbody>
              {assets.map((a) => (
                <tr key={a.asset_id}>
                  <td>
                    <strong>{a.title || '—'}</strong>
                    <div className="muted small">{a.artist}</div>
                  </td>
                  <td className="small">
                    {a.container || '—'}
                    {a.bytes ? <div className="muted">{formatBytes(a.bytes)}</div> : null}
                  </td>
                  <td>
                    <StateBadge state={a.state} />
                  </td>
                  <td>
                    {a.recoverability === 'source_available' ? (
                      <span className="badge ok">Kaynaktan</span>
                    ) : (
                      <span className="badge warn">Yalnızca konumdan</span>
                    )}
                  </td>
                  <td>
                    <div className="row">
                      <button disabled={busy === a.asset_id + 'health'} onClick={() => act(a.asset_id, 'health')}>
                        Sağlık
                      </button>
                      <button disabled={busy === a.asset_id + 'reconcile'} onClick={() => act(a.asset_id, 'reconcile')}>
                        Uzlaştır
                      </button>
                      <button
                        className="ghost"
                        disabled={busy === a.asset_id + 'restore' || a.recoverability !== 'source_available'}
                        onClick={() => act(a.asset_id, 'restore')}
                      >
                        Yeniden üret
                      </button>
                    </div>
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

function StateBadge({ state }: { state: string }) {
  const cls = state === 'ready' ? 'ok' : state === 'pending' ? 'warn' : 'err'
  return <span className={`badge ${cls}`}>{state}</span>
}

function formatBytes(n: number): string {
  if (n < 1024) return `${n} B`
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`
  return `${(n / (1024 * 1024)).toFixed(1)} MB`
}
