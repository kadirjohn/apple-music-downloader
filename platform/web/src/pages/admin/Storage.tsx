import { useEffect, useState } from 'react'
import { ApiError } from '../../api/client'
import { adminApi, type StoragePolicy, type StorageUsage } from '../../api/endpoints'
import { ErrorBanner, formatBytes, Skeleton, presetLabel } from '../../components/ui'

const PRESETS = [
  { key: 'telegram_only', desc: 'Native bot/kanal üzerinden teslim.', caps: ['telegram_native'], fallback: false, library: false },
  { key: 'telegram_first_web_fallback', desc: 'Telegram teslimi; kullanılamazsa geçici web dosyası, transfer sonrası silinir.', caps: ['telegram_native', 'local_ephemeral'], fallback: true, library: false },
  { key: 'download_only', desc: 'Kullanıcı web’de indirir; sunucuda kalıcı medya tutulmaz.', caps: ['local_ephemeral'], fallback: false, library: false },
  { key: 'local_library', desc: 'Yetkili dosyalar özel yerel kütüphanede saklanır; kota ve saklama yönetilir.', caps: ['local_library', 'local_ephemeral'], fallback: true, library: true },
]

export function Storage() {
  const [policy, setPolicy] = useState<StoragePolicy | null>(null)
  const [usage, setUsage] = useState<StorageUsage | null>(null)
  const [selected, setSelected] = useState('')
  const [error, setError] = useState('')
  const [notice, setNotice] = useState('')

  useEffect(() => {
    Promise.all([adminApi.storage(), adminApi.storageUsage()])
      .then(([p, u]) => {
        setPolicy(p)
        setUsage(u)
        setSelected(p.preset)
      })
      .catch((e) => setError(e instanceof ApiError ? e.message : 'Depolama ayarları yüklenemedi.'))
  }, [])

  async function save() {
    if (!policy) return
    const preset = PRESETS.find((p) => p.key === selected)
    if (!preset) return
    setError('')
    try {
      await adminApi.putStorage({
        preset: preset.key,
        capabilities: preset.caps,
        allow_fallback: preset.fallback,
        fallback_consent_required: true,
        ephemeral_ttl_seconds: policy.ephemeral_ttl_seconds,
        grant_ttl_seconds: policy.grant_ttl_seconds,
        library_enabled: preset.library,
        library_retention_days: policy.library_retention_days,
        expected_version: policy.version,
      })
      setNotice('Depolama politikası güncellendi. Yeni talepler bu preseti kullanır.')
      const fresh = await adminApi.storage()
      setPolicy(fresh)
      setSelected(fresh.preset)
    } catch (err) {
      setError(err instanceof ApiError ? (err.code === 'stale_version' ? 'Ayar başka bir oturumda değişti; yeniden yükleyin.' : err.message) : 'Kaydedilemedi.')
    }
  }

  if (error && !policy) return <ErrorBanner message={error} />
  if (!policy) return <Skeleton lines={5} />

  return (
    <div className="stack">
      <h1>Depolama ve Teslimat</h1>
      {error && <ErrorBanner message={error} />}
      {notice && <div className="banner info">{notice}</div>}
      {/* Titles come from the shared preset labels so the cards and the header never
          disagree, and never show a raw backend enum. */}
      <div className="radio-cards" role="radiogroup" aria-label="Depolama preseti">
        {PRESETS.map((p) => (
          <div
            key={p.key}
            className={`radio-card ${selected === p.key ? 'selected' : ''}`}
            role="radio"
            aria-checked={selected === p.key}
            tabIndex={0}
            onClick={() => setSelected(p.key)}
            onKeyDown={(e) => {
              if (e.key === 'Enter' || e.key === ' ') {
                e.preventDefault()
                setSelected(p.key)
              }
            }}
          >
            <div className="title">{presetLabel(p.key)}</div>
            <div className="small muted">{p.desc}</div>
          </div>
        ))}
      </div>
      <div className="row">
        <button className="primary" onClick={save} disabled={selected === policy.preset}>
          Kaydet
        </button>
        <span className="small muted">
          Aktif: {presetLabel(policy.preset)} · sürüm {policy.version}
        </span>
      </div>
      {usage && (
        <div className="card">
          <h2>Kullanım</h2>
          <p className="small muted">Geçici alan: {usage.ephemeral.count} dosya · {formatBytes(usage.ephemeral.bytes)}</p>
          <p className="small muted">Yerel kütüphane: {usage.library.count} dosya · {formatBytes(usage.library.bytes)}</p>
          <p className="small muted">Ayrılmış staging: {formatBytes(usage.staging_reserved_bytes)}</p>
        </div>
      )}
    </div>
  )
}
