import { useEffect, useState } from 'react'
import { ApiError } from '../../api/client'
import { adminApi, type MaintenanceState } from '../../api/endpoints'
import { refreshStatus } from '../../api/status'
import { Button } from '../../components/Button'
import { notify } from '../../components/notify'
import { ErrorBanner, RadioCards, Skeleton } from '../../components/ui'

const MODES = [
  { value: 'normal', title: 'Normal', hint: 'Tüm işlemler açık.' },
  { value: 'ingest_paused', title: 'Yeni hazırlama durduruldu', hint: 'Yeni dosyalar bekler; hazır dosyalar teslim edilir.' },
  { value: 'read_only', title: 'Salt okunur', hint: 'Yeni talep alınmaz; hazır dosyalar teslim edilir.' },
  { value: 'full_maintenance', title: 'Tam bakım', hint: 'Talep ve teslimat durur; yalnızca yönetim açık kalır.' },
]

export function Maintenance() {
  const [state, setState] = useState<MaintenanceState | null>(null)
  const [mode, setMode] = useState('normal')
  const [reason, setReason] = useState('')
  const [error, setError] = useState('')

  useEffect(() => {
    adminApi
      .maintenance()
      .then((s) => {
        setState(s)
        setMode(s.mode)
        setReason(s.reason_public ?? '')
      })
      .catch((e) => setError(e instanceof ApiError ? e.message : 'Bakım durumu yüklenemedi.'))
  }, [])

  async function save() {
    if (!state) return
    setError('')
    try {
      // Send exactly what the operator typed: falling back to the previous reason made
      // it impossible to clear one, and the field never showed the current text.
      const next = await adminApi.putMaintenance({
        mode,
        reason_public: reason,
        reason_private: '',
        expected_version: state.version,
      })
      setState(next)
      notify('Bakım modu güncellendi')
      refreshStatus()
    } catch (err) {
      setError(err instanceof ApiError ? err.message : 'Kaydedilemedi.')
    }
  }

  if (error && !state) return <ErrorBanner message={error} />
  if (!state) return <Skeleton lines={4} />

  return (
    <div className="stack">
      <h1>Bakım</h1>
      {error && <ErrorBanner message={error} />}
      <RadioCards label="Bakım modu" options={MODES} value={mode} onChange={setMode} />
      <div>
        <label htmlFor="reason">Ziyaretçilere gösterilecek açıklama</label>
        <input id="reason" value={reason} onChange={(e) => setReason(e.target.value)} placeholder={state.reason_public || 'Örneğin: planlı bakım'} />
      </div>
      <div className="row">
        <Button variant="primary" onClick={() => void save()}>
          Kaydet
        </Button>
        <span className="small muted">Sürüm {state.version} · ayarlayan: {state.set_by || '—'}</span>
      </div>
    </div>
  )
}
