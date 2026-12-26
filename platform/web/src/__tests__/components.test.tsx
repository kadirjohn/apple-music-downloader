import { fireEvent, render, screen } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import {
  Empty,
  ErrorBanner,
  formatBytes,
  formatDuration,
  maintenanceLabel,
  resolutionLabel,
  roleLabel,
  Skeleton,
  StateBadge,
  tagLabel,
} from '../components/ui'
import { Cover } from '../components/Cover'

describe('Cover', () => {
  it('renders same-origin artwork and restores initials after an image error', () => {
    const { container } = render(<Cover title="Irresistable" src="/api/platform/v1/guest/tracks/trk_1/artwork" />)
    const image = container.querySelector('img.cover-image')
    expect(image).toHaveAttribute('src', '/api/platform/v1/guest/tracks/trk_1/artwork')
    expect(container.querySelector('.cover-ink')).toBeNull()

    fireEvent.error(image!)
    expect(container.querySelector('img.cover-image')).toBeNull()
    expect(container.querySelector('.cover-ink')).toHaveTextContent('IR')
  })
})

describe('StateBadge', () => {
  it('renders localized labels for known states', () => {
    render(<StateBadge state="ready" />)
    expect(screen.getByText('Hazır')).toBeInTheDocument()
  })

  it('never shows a raw enum to the user', () => {
    // An unmapped backend code must still read as words, not as `weird_state`.
    render(<StateBadge state="weird_state" />)
    expect(screen.getByText('Weird state')).toBeInTheDocument()
    expect(screen.queryByText('weird_state')).toBeNull()
  })

  it('labels resolution kinds in words', () => {
    expect(resolutionLabel('telegram_cache_hit')).toBe('Telegram önbelleğinden')
    expect(resolutionLabel('new_acquisition')).toBe('Yeni hazırlama')
  })

  it('renders a tag with exactly one hash', () => {
    // The API may return slugs bare or prefixed; both must print one '#'.
    expect(tagLabel('ambient')).toBe('#ambient')
    expect(tagLabel('#ambient')).toBe('#ambient')
    expect(tagLabel('##ambient')).toBe('#ambient')
  })

  it('labels maintenance modes and roles in words', () => {
    expect(maintenanceLabel('ingest_paused')).toBe('Yeni hazırlama durduruldu')
    expect(roleLabel('owner')).toBe('Sahip')
    expect(roleLabel('moderator')).toBe('Moderatör')
  })

  it('uses a danger tone for failures', () => {
    const { container } = render(<StateBadge state="failed" />)
    expect(container.querySelector('.badge.err')).not.toBeNull()
  })
})

describe('ErrorBanner', () => {
  it('is announced as an alert', () => {
    render(<ErrorBanner message="Bir hata oluştu" />)
    expect(screen.getByRole('alert')).toHaveTextContent('Bir hata oluştu')
  })
})

describe('Skeleton', () => {
  it('marks itself busy for assistive tech', () => {
    const { container } = render(<Skeleton lines={2} />)
    expect(container.querySelector('[aria-busy="true"]')).not.toBeNull()
  })
})

describe('Empty', () => {
  it('shows the title and optional hint', () => {
    render(<Empty title="Kayıt yok" hint="Farklı bir arama deneyin" />)
    expect(screen.getByText('Kayıt yok')).toBeInTheDocument()
    expect(screen.getByText('Farklı bir arama deneyin')).toBeInTheDocument()
  })
})

describe('formatters', () => {
  it('renders byte sizes readably', () => {
    expect(formatBytes(0)).toBe('0 B')
    expect(formatBytes(1024)).toBe('1.0 KB')
    expect(formatBytes(176444)).toBe('172 KB')
  })

  it('renders durations in seconds and minutes', () => {
    expect(formatDuration(30)).toBe('30 sn')
    expect(formatDuration(125)).toBe('2 dk 5 sn')
  })
})
