import { render, screen } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { Empty, ErrorBanner, formatBytes, formatDuration, Skeleton, StateBadge } from '../components/ui'

describe('StateBadge', () => {
  it('renders localized labels for known states', () => {
    render(<StateBadge state="ready" />)
    expect(screen.getByText('Hazır')).toBeInTheDocument()
  })

  it('falls back to the raw state for unknown values', () => {
    render(<StateBadge state="weird_state" />)
    expect(screen.getByText('weird_state')).toBeInTheDocument()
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
