import { useEffect, useState } from 'react'
import { ApiError } from '../../api/client'
import { adminApi, type StoragePolicy, type StorageUsage } from '../../api/endpoints'
import { Button } from '../../components/Button'
import { notify } from '../../components/notify'
import { ErrorBanner, RadioCards, Skeleton, Stat, formatBytes, presetLabel } from '../../components/ui'

const PRESETS = [
  { key: 'telegram_only', desc: 'Dosyalar yalnızca Telegram botu ya da kanalı üzerinden gider.', caps: ['telegram_native'], fallback: false, library: false },
  { key: 'telegram_first_web_fallback', desc: 'Önce Telegram; ulaşmazsa web’den indirilir ve dosya aktarımdan sonra silinir.', caps: ['telegram_native', 'local_ephemeral'], fallback: true, library: false },
  { key: 'download_only', desc: 'Dosyalar web’den iner; sunucuda kalıcı kopya tutulmaz.', caps: ['local_ephemeral'], fallback: false, library: false },
  { key: 'local_library', desc: 'İzinli dosyalar sunucuda saklanır ve yeniden hazırlanmadan verilir.', caps: ['local_library', 'local_ephemeral'], fallback: true, library: true },
]

export function Storage() {
  const [policy, setPolicy] = useState<StoragePolicy | null>(null)
  const [usage, setUsage] = useState<StorageUsage | null>(null)
  const [selected, setSelected] = useState('')
  const [error, setError] = useState('')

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
      notify('Depolama yöntemi güncellendi', { description: 'Yeni talepler bu yöntemi kullanır.' })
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
      {/* Titles come from the shared preset labels so the cards and the header never
          disagree, and never show a raw backend enum. */}
      <RadioCards
        label="Depolama yöntemi"
        value={selected}
        onChange={setSelected}
        options={PRESETS.map((p) => ({ value: p.key, title: presetLabel(p.key), hint: p.desc }))}
      />
      <div className="row">
        <Button variant="primary" onClick={() => void save()} disabled={selected === policy.preset}>
          Kaydet
        </Button>
        <span className="small muted">
          Aktif: {presetLabel(policy.preset)} · sürüm {policy.version}
        </span>
      </div>
      {usage && (
        <div className="stat-grid">
          <Stat label="Geçici alan" value={formatBytes(usage.ephemeral.bytes)} hint={`${usage.ephemeral.count} dosya`} />
          <Stat label="Yerel kütüphane" value={formatBytes(usage.library.bytes)} hint={`${usage.library.count} dosya`} />
          <Stat label="Hazırlık için ayrılan" value={formatBytes(usage.staging_reserved_bytes)} />
        </div>
      )}
    </div>
  )
}
