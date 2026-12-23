import type { ReactNode } from 'react'

export function StateBadge({ state }: { state: string }) {
  const tone =
    state === 'ready' || state === 'fulfilled' || state === 'succeeded' || state === 'ready_ok'
      ? 'ok'
      : state === 'failed' || state === 'denied' || state === 'cancelled' || state === 'error'
        ? 'err'
        : state === 'needs_review' || state === 'waiting' || state === 'retry_wait' ||
          state === 'uncertain' || state === 'needs_acquisition'
        ? 'warn'
        : 'info'
  const labels: Record<string, string> = {
    queued: 'Sırada',
    waiting: 'Bekliyor',
    processing: 'İşleniyor',
    ready: 'Hazır',
    delivering: 'Gönderiliyor',
    fulfilled: 'Tamamlandı',
    needs_review: 'İnceleme gerekli',
    failed: 'Hata',
    cancelled: 'İptal',
    denied: 'İzin yok',
    running: 'Çalışıyor',
    paused: 'Duraklatıldı',
    waiting_rate_limit: 'Sağlayıcı beklemede',
    retry_wait: 'Yeniden deneme bekliyor',
    succeeded: 'Başarılı',
    uncertain: 'Belirsiz',
    pending: 'Beklemede',
    // Profile availability (catalog detail). Without these the page would show raw
    // enum values, which is what the Track screen did before this was added.
    needs_acquisition: 'Hazırlanacak',
    unavailable: 'Şu anda erişilemiyor',
    unknown: 'Bilinmiyor',
  }
  return <span className={`badge ${tone}`}>{labels[state] ?? state}</span>
}

export function Skeleton({ lines = 3 }: { lines?: number }) {
  return (
    <div className="stack" aria-busy="true" aria-live="polite">
      {Array.from({ length: lines }).map((_, i) => (
        <div key={i} className="skeleton" style={{ width: `${90 - i * 12}%` }} />
      ))}
    </div>
  )
}

export function Empty({ title, hint }: { title: string; hint?: string }) {
  return (
    <div className="card muted" role="status">
      <strong>{title}</strong>
      {hint && <div className="small">{hint}</div>}
    </div>
  )
}

export function ErrorBanner({ message }: { message: string }) {
  // role="alert" makes the failure announced to assistive tech the moment it appears,
  // and gives tests a stable hook that does not depend on copy.
  return (
    <div className="banner err" role="alert" aria-live="assertive">
      {message}
    </div>
  )
}

export function Stat({ label, value, hint }: { label: string; value: ReactNode; hint?: string }) {
  return (
    <div className="stat">
      <div className="v">{value}</div>
      <div className="l">{label}</div>
      {hint && <div className="l small">{hint}</div>}
    </div>
  )
}

export function formatBytes(n: number): string {
  if (!n) return '0 B'
  const units = ['B', 'KB', 'MB', 'GB', 'TB']
  let i = 0
  let v = n
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024
    i++
  }
  return `${v.toFixed(v < 10 && i > 0 ? 1 : 0)} ${units[i]}`
}

export function formatDuration(seconds: number): string {
  if (seconds < 60) return `${Math.round(seconds)} sn`
  const m = Math.floor(seconds / 60)
  const s = Math.round(seconds % 60)
  return `${m} dk ${s} sn`
}
