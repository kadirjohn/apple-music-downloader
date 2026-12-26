import type { ReactNode } from 'react'
import { Button } from './Button'
import { IconAlert, IconClock, IconInfo, IconInbox } from './icons'

/**
 * Human labels for every backend enum the UI can receive.
 *
 * The backend deliberately speaks in stable codes; the UI must never show one to a
 * person. Every mapper takes an unknown string and always returns readable Turkish —
 * an unmapped value falls back to a de-underscored, capitalised form rather than
 * leaking `waiting_rate_limit` into a badge.
 */
function humanize(raw: string): string {
  if (!raw) return '—'
  const words = raw.replace(/[_-]+/g, ' ').trim()
  return words.charAt(0).toUpperCase() + words.slice(1)
}

const STATE_LABELS: Record<string, string> = {
  // request
  queued: 'Sırada',
  waiting: 'Bekliyor',
  processing: 'Hazırlanıyor',
  ready: 'Hazır',
  delivering: 'Gönderiliyor',
  fulfilled: 'Tamamlandı',
  needs_review: 'İnceleme gerekli',
  failed: 'Başarısız',
  cancelled: 'İptal edildi',
  denied: 'İzin verilmedi',
  // job
  running: 'Çalışıyor',
  verifying: 'Doğrulanıyor',
  publishing: 'Yayınlanıyor',
  paused: 'Duraklatıldı',
  waiting_rate_limit: 'Sağlayıcı bekleniyor',
  retry_wait: 'Yeniden deneme',
  // asset / location
  pending: 'Beklemede',
  unavailable: 'Kullanılamıyor',
  revoked: 'Yetki kaldırıldı',
  // rights policy status
  approved: 'Onaylı',
  healthy: 'Sağlıklı',
  suspect: 'Şüpheli',
  missing: 'Bulunamadı',
  blocked: 'Engelli',
  removed: 'Silindi',
  expired: 'Süresi doldu',
  active: 'Etkin',
  // delivery / operation
  succeeded: 'Başarılı',
  uncertain: 'Belirsiz',
  // profile availability
  needs_acquisition: 'Hazırlanacak',
  // misc
  unknown: 'Bilinmiyor',
  complete: 'Tam',
  partial: 'Kısmi',
  disabled: 'Kapalı',
  enabled: 'Açık',
  ok: 'Tamam',
}

/** A friendly label for any backend state code. */
export function stateLabel(state: string): string {
  return STATE_LABELS[state] ?? humanize(state)
}

const RESOLUTION_LABELS: Record<string, string> = {
  new_acquisition: 'Yeni hazırlama',
  fallback_acquisition: 'Web için hazırlama',
  joined_inflight: 'Mevcut işe eklendi',
  telegram_cache_hit: 'Telegram önbelleğinden',
  local_ephemeral_hit: 'Geçici kopyadan',
  local_library_hit: 'Yerel kütüphaneden',
  remote_hit: 'Uzak depodan',
}

/** How this request resolved, in words a user would use. */
export function resolutionLabel(kind: string): string {
  return RESOLUTION_LABELS[kind] ?? humanize(kind)
}

const MODE_LABELS: Record<string, string> = {
  telegram_native: 'Telegram',
  local_ephemeral: 'Web indirme',
  local_library: 'Yerel kütüphane',
  web_remote: 'Uzak depo',
}

/** Delivery/storage mode label. */
export function modeLabel(mode: string): string {
  return MODE_LABELS[mode] ?? humanize(mode)
}

const MAINTENANCE_LABELS: Record<string, string> = {
  normal: 'Normal',
  ingest_paused: 'Yeni hazırlama durduruldu',
  read_only: 'Salt okunur',
  full_maintenance: 'Tam bakım',
}

/** Maintenance mode label. */
export function maintenanceLabel(mode: string): string {
  return MAINTENANCE_LABELS[mode] ?? humanize(mode)
}

const ROLE_LABELS: Record<string, string> = {
  user: 'Kullanıcı',
  moderator: 'Moderatör',
  operator: 'Operatör',
  admin: 'Yönetici',
  owner: 'Sahip',
}

/** Account role label. */
export function roleLabel(role: string): string {
  return ROLE_LABELS[role] ?? humanize(role)
}

const PRESET_LABELS: Record<string, string> = {
  telegram_only: 'Yalnızca Telegram',
  telegram_first_web_fallback: 'Telegram öncelikli, web yedeği',
  download_only: 'Yalnızca indirme',
  local_library: 'Yerel kütüphane',
  remote_web_hybrid: 'Uzak depo + karma',
}

/** Storage preset label. */
export function presetLabel(preset: string): string {
  return PRESET_LABELS[preset] ?? humanize(preset)
}

const TONE: Record<string, 'ok' | 'warn' | 'err' | 'info'> = {
  ready: 'ok',
  fulfilled: 'ok',
  succeeded: 'ok',
  healthy: 'ok',
  active: 'ok',
  enabled: 'ok',
  failed: 'err',
  denied: 'err',
  cancelled: 'err',
  missing: 'err',
  revoked: 'err',
  blocked: 'err',
  needs_review: 'warn',
  waiting: 'warn',
  retry_wait: 'warn',
  waiting_rate_limit: 'warn',
  uncertain: 'warn',
  suspect: 'warn',
  pending: 'warn',
  paused: 'warn',
}

/** The badge tone for a state, so colour is consistent across every screen. */
export function stateTone(state: string): 'ok' | 'warn' | 'err' | 'info' {
  return TONE[state] ?? 'info'
}

/** A coloured status pill that always shows human text. */
export function StateBadge({ state }: { state: string }) {
  return (
    <span className={`badge ${stateTone(state)}`}>
      <span className="dot" />
      {stateLabel(state)}
    </span>
  )
}

/** A generic labelled pill for non-state values (roles, modes, presets). */
export function Pill({ children, tone = 'info' }: { children: ReactNode; tone?: 'ok' | 'warn' | 'err' | 'info' }) {
  return <span className={`badge ${tone}`}>{children}</span>
}

/** Placeholder rows while data loads; width tapers so it reads as content, not blocks. */
export function Skeleton({ lines = 3 }: { lines?: number }) {
  return (
    <div className="stack" aria-busy="true" aria-live="polite" aria-label="Yükleniyor">
      {Array.from({ length: lines }).map((_, i) => (
        <div key={i} className="skeleton" style={{ width: `${92 - i * 11}%` }} />
      ))}
    </div>
  )
}

/** Skeleton shaped like a list of tracks, so loading does not jump to a different layout. */
export function TrackListSkeleton({ rows = 5 }: { rows?: number }) {
  return (
    <div className="pub-list" aria-busy="true" aria-label="Yükleniyor">
      {Array.from({ length: rows }).map((_, i) => (
        <div key={i} className="track-row" style={{ pointerEvents: 'none' }}>
          <div className="skeleton" style={{ width: 52, height: 52, borderRadius: 12 }} />
          <div className="stack-sm">
            <div className="skeleton" style={{ width: `${45 + (i % 3) * 10}%` }} />
            <div className="skeleton" style={{ width: `${25 + (i % 2) * 8}%`, height: 10 }} />
          </div>
        </div>
      ))}
    </div>
  )
}

/** An empty state that says what would appear here and, when useful, what to do. */
export function Empty({
  title,
  hint,
  action,
  icon = 'inbox',
}: {
  title: string
  hint?: string
  action?: ReactNode
  icon?: 'inbox' | 'info' | 'clock'
}) {
  const Icon = icon === 'clock' ? IconClock : icon === 'info' ? IconInfo : IconInbox
  return (
    <div className="empty" role="status">
      <span className="icon">
        <Icon size={28} />
      </span>
      <strong>{title}</strong>
      {hint && <div style={{ maxWidth: 420 }}>{hint}</div>}
      {action && <div className="action">{action}</div>}
    </div>
  )
}

/** Errors are announced immediately and never swallowed into a silent blank page. */
export function ErrorBanner({ message, onRetry }: { message: string; onRetry?: () => void }) {
  return (
    <div className="banner err" role="alert" aria-live="assertive">
      <IconAlert size={18} />
      <span>{message}</span>
      {onRetry && (
        <Button size="sm" onClick={onRetry}>
          Yeniden dene
        </Button>
      )}
    </div>
  )
}

/** A neutral informational banner. */
export function InfoBanner({ message, action }: { message: string; action?: ReactNode }) {
  return (
    <div className="banner info" role="status">
      <IconInfo size={18} />
      <span>{message}</span>
      {action}
    </div>
  )
}

export interface Choice<T extends string> {
  value: T
  title: string
  hint?: ReactNode
  /** Stands at the right of the title: a badge or an icon. */
  mark?: ReactNode
}

/** One choice out of a few that each need a sentence. One tab stop; the arrows move it. */
export function RadioCards<T extends string>({
  label,
  options,
  value,
  onChange,
}: {
  label: string
  options: readonly Choice<T>[]
  value: string
  onChange: (value: T) => void
}) {
  const at = options.findIndex((o) => o.value === value)
  return (
    <div className="radio-cards" role="radiogroup" aria-label={label}>
      {options.map((o, i) => (
        <div
          key={o.value}
          className={`radio-card ${i === at ? 'selected' : ''}`}
          role="radio"
          aria-checked={i === at}
          tabIndex={i === Math.max(at, 0) ? 0 : -1}
          onClick={() => onChange(o.value)}
          onKeyDown={(e) => {
            const step = { ArrowDown: 1, ArrowRight: 1, ArrowUp: -1, ArrowLeft: -1 }[e.key]
            if (step === undefined && e.key !== 'Enter' && e.key !== ' ') return
            e.preventDefault()
            const next = (i + (step ?? 0) + options.length) % options.length
            onChange(options[next].value)
            ;(e.currentTarget.parentElement?.children[next] as HTMLElement | undefined)?.focus()
          }}
        >
          <div className="row-between">
            <div className="title">{o.title}</div>
            {o.mark}
          </div>
          {o.hint && <div className="hint">{o.hint}</div>}
        </div>
      ))}
    </div>
  )
}

/** A single dashboard number. */
export function Stat({
  label,
  value,
  hint,
  accent,
}: {
  label: string
  value: ReactNode
  hint?: string
  accent?: boolean
}) {
  return (
    <div className={`stat${accent ? ' accent' : ''}`}>
      <div className="v">{value}</div>
      <div className="l">{label}</div>
      {hint && <div className="l xs">{hint}</div>}
    </div>
  )
}

/** Bytes in the largest sensible unit. */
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

/** A wait in seconds, phrased as a wait. */
export function formatDuration(seconds: number): string {
  if (!seconds || seconds < 1) return '<1 sn'
  if (seconds < 60) return `${Math.round(seconds)} sn`
  const m = Math.floor(seconds / 60)
  const s = Math.round(seconds % 60)
  if (m < 60) return s ? `${m} dk ${s} sn` : `${m} dk`
  const h = Math.floor(m / 60)
  return `${h} sa ${m % 60} dk`
}

/** An estimate or a deadline: "2 dk", never "1 dk 57 sn". Nobody plans by the second. */
export function roughly(seconds: number): string {
  if (seconds < 50) return `${Math.max(5, Math.ceil(seconds / 5) * 5)} sn`
  if (seconds < 3570) return `${Math.round(seconds / 60)} dk`
  if (seconds < 129_600) return `${Math.round(seconds / 3600)} sa`
  return `${Math.round(seconds / 86_400)} gün`
}

/**
 * Time left until an instant, for deadlines that are still ahead. relativeTime answers
 * "when did this happen" and reads as past tense; a deadline needs the opposite, and
 * "9 dk önce geçersiz olacak" says the opposite of what is meant.
 */
export function expiresIn(iso: string | undefined, now: Date = new Date()): string {
  if (!iso) return '—'
  const left = (new Date(iso).getTime() - now.getTime()) / 1000
  if (Number.isNaN(left)) return '—'
  if (left <= 0) return 'süresi doldu'
  return roughly(left)
}

/** Relative time, so a request age reads as "3 dk önce" rather than a timestamp. */
export function relativeTime(iso: string | undefined, now: Date = new Date()): string {
  if (!iso) return '—'
  const then = new Date(iso)
  const diff = (now.getTime() - then.getTime()) / 1000
  if (Number.isNaN(diff)) return '—'
  if (diff < 0) return formatDuration(-diff) + ' sonra'
  if (diff < 45) return 'az önce'
  if (diff < 3600) return `${Math.round(diff / 60)} dk önce`
  if (diff < 86400) return `${Math.round(diff / 3600)} sa önce`
  if (diff < 604800) return `${Math.round(diff / 86400)} gün önce`
  return then.toLocaleDateString('tr-TR')
}

/** A short duration like 3:42 for track length. */
export function clockDuration(ms: number | undefined): string {
  if (!ms) return '—'
  const total = Math.round(ms / 1000)
  const m = Math.floor(total / 60)
  const s = total % 60
  return `${m}:${s.toString().padStart(2, '0')}`
}

/**
 * A tag rendered with exactly one leading '#', whatever form the API used. Slugs may
 * arrive bare from the database or already prefixed from the catalog projection, and a
 * UI that assumes one of them prints '##tag'.
 */
export function tagLabel(tag: string): string {
  const trimmed = tag.trim().replace(/^#+/, '')
  return trimmed ? `#${trimmed}` : ''
}

/** A list of hashtag pills with single hashes. */
export function TagList({ tags, max }: { tags: string[]; max?: number }) {
  const shown = max ? tags.slice(0, max) : tags
  if (shown.length === 0) return null
  return (
    <div className="row" style={{ gap: 'var(--s-2)' }}>
      {shown.map((t) => (
        <span key={t} className="badge info">
          {tagLabel(t)}
        </span>
      ))}
      {max && tags.length > max ? <span className="small faint">+{tags.length - max}</span> : null}
    </div>
  )
}
