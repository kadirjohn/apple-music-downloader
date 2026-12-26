import { useEffect, useState } from 'react'
import { ApiError } from '../../api/client'
import { adminApi, type AdminAsset } from '../../api/endpoints'
import { Button } from '../../components/Button'
import { notify } from '../../components/notify'
import { Empty, ErrorBanner, Skeleton, StateBadge, formatBytes, stateLabel } from '../../components/ui'

// Assets is the answer to "which file do we actually have, in which mode, and can we get
// it back". A Telegram copy alone does not make a web fallback possible, so the page
// shows recoverability next to the per-mode locations.
export function Assets() {
  const [assets, setAssets] = useState<AdminAsset[] | null>(null)
  const [error, setError] = useState('')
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
    try {
      if (action === 'health') {
        const r = await adminApi.checkAssetHealth(id)
        notify(`${r.checked} konum kontrol edildi`)
      } else if (action === 'reconcile') {
        const r = await adminApi.reconcileAsset(id)
        notify('Kayıt konumlarla eşitlendi', { description: `Durum: ${stateLabel(r.state)}` })
      } else {
        await adminApi.restoreAsset(id)
        notify('Yeniden hazırlama kuyruğa alındı')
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
      {assets && assets.length === 0 && (
        <Empty title="Varlık yok" hint="Bir dosya yükleyin veya bir talep oluşturun." />
      )}
      {assets && assets.length > 0 && (
        <div className="card">
          <div className="table-wrap"><table className="responsive">
            <thead>
              <tr>
                <th>Parça</th>
                <th>Biçim</th>
                <th>Durum</th>
                <th>Geri getirme</th>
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
                  <td data-label="Biçim" className="small">
                    {a.container?.toUpperCase() || '—'}
                    {a.bytes ? <span className="muted"> · {formatBytes(a.bytes)}</span> : null}
                  </td>
                  <td data-label="Durum">
                    <StateBadge state={a.state} />
                  </td>
                  <td data-label="Geri getirme">
                    {a.recoverability === 'source_available' ? (
                      <span className="badge ok">Kaynaktan</span>
                    ) : (
                      <span className="badge warn">Yalnızca konumdan</span>
                    )}
                  </td>
                  <td data-label="">
                    <div className="row">
                      <Button size="sm" disabled={busy === a.asset_id + 'health'} onClick={() => void act(a.asset_id, 'health')}>
                        Kontrol et
                      </Button>
                      <Button size="sm" disabled={busy === a.asset_id + 'reconcile'} onClick={() => void act(a.asset_id, 'reconcile')}>
                        Eşitle
                      </Button>
                      <Button
                        size="sm"
                        variant="ghost"
                        disabled={busy === a.asset_id + 'restore' || a.recoverability !== 'source_available'}
                        onClick={() => void act(a.asset_id, 'restore')}
                      >
                        Yeniden üret
                      </Button>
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
