import { useEffect, useState } from 'react'
import { ApiError } from '../../api/client'
import { adminApi, type MaintenanceState } from '../../api/endpoints'
import { ErrorBanner, Skeleton } from '../../components/ui'

const MODES = [
  { key: 'normal', label: 'Normal', desc: 'Tüm işlemler açık.' },
  { key: 'ingest_paused', label: 'Ingest duraklatıldı', desc: 'Yeni edinme bekler; hazır dosyalar teslim edilir.' },
  { key: 'read_only', label: 'Salt okunur', desc: 'Yeni talep kapalı; mevcut hazır teslim açık.' },
  { key: 'full_maintenance', label: 'Tam bakım', desc: 'Talep ve teslimat durur; durum ve admin erişimi açık.' },
]

export function Maintenance() {
  const [state, setState] = useState<MaintenanceState | null>(null)
  const [mode, setMode] = useState('normal')
  const [reason, setReason] = useState('')
  const [error, setError] = useState('')
  const [notice, setNotice] = useState('')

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
      setNotice('Bakım modu güncellendi.')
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
      {notice && <div className="banner info">{notice}</div>}
      <div className="radio-cards" role="radiogroup" aria-label="Bakım modu">
        {MODES.map((m) => (
          <div
            key={m.key}
            className={`radio-card ${mode === m.key ? 'selected' : ''}`}
            role="radio"
            aria-checked={mode === m.key}
            tabIndex={0}
            onClick={() => setMode(m.key)}
            onKeyDown={(e) => {
              if (e.key === 'Enter' || e.key === ' ') {
                e.preventDefault()
                setMode(m.key)
              }
            }}
          >
            <div className="title">{m.label}</div>
            <div className="small muted">{m.desc}</div>
          </div>
        ))}
      </div>
      <div>
        <label htmlFor="reason">Genel görünen gerekçe</label>
        <input id="reason" value={reason} onChange={(e) => setReason(e.target.value)} style={{ width: '100%' }} placeholder={state.reason_public || 'Örneğin: planlı bakım'} />
      </div>
      <div className="row">
        <button className="primary" onClick={save}>
          Kaydet
        </button>
        <span className="small muted">Sürüm {state.version} · ayarlayan: {state.set_by || '—'}</span>
      </div>
    </div>
  )
}
