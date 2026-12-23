import { useEffect, useRef, useState } from 'react'
import { Link, useNavigate, useSearchParams } from 'react-router-dom'
import { catalogApi, requestsApi } from '../api/endpoints'
import type { RequestSnapshot, SearchResult } from '../api/client'
import { ApiError } from '../api/client'
import {
  Art,
  clockDuration,
  tagLabel,
  Empty,
  ErrorBanner,
  formatDuration,
  StateBadge,
  TrackListSkeleton,
} from '../components/ui'
import { IconChevronRight, IconDownload, IconSearch } from '../components/icons'

const SUGGESTIONS = ['Gece', 'İstanbul', '#demo', 'Night']

export function Search() {
  const [params, setParams] = useSearchParams()
  const navigate = useNavigate()
  const initial = params.get('q') ?? ''
  const [query, setQuery] = useState(initial)
  const [results, setResults] = useState<SearchResult[] | null>(null)
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState('')
  const [recent, setRecent] = useState<RequestSnapshot[]>([])
  const inputRef = useRef<HTMLInputElement>(null)

  useEffect(() => {
    inputRef.current?.focus()
  }, [])

  // The landing page doubles as "continue where you left off": the most recent active
  // requests with live position and ETA, so the home screen is useful before searching.
  useEffect(() => {
    requestsApi
      .list('queued,waiting,processing,ready,delivering')
      .then((r) => setRecent(r.requests.slice(0, 4)))
      .catch(() => setRecent([]))
  }, [])

  useEffect(() => {
    const q = params.get('q') ?? ''
    if (!q.trim()) {
      setResults(null)
      return
    }
    let cancelled = false
    setLoading(true)
    setError('')
    catalogApi
      .search(q)
      .then((res) => {
        if (!cancelled) setResults(res.results)
      })
      .catch((err) => {
        if (!cancelled) setError(err instanceof ApiError ? err.message : 'Arama başarısız oldu.')
      })
      .finally(() => {
        if (!cancelled) setLoading(false)
      })
    return () => {
      cancelled = true
    }
  }, [params])

  function submit(e: React.FormEvent) {
    e.preventDefault()
    const trimmed = query.trim()
    if (!trimmed) return
    if (/^(https?:\/\/|trk_)/.test(trimmed)) {
      catalogApi
        .resolve(trimmed)
        .then((res) => {
          if (res.track_id) navigate(`/tracks/${res.track_id}`)
          else setError(res.message ?? 'Bu bağlantı yönetilen bir kayda eşlenmemiş.')
        })
        .catch(() => setError('Bağlantı çözümlenemedi.'))
      return
    }
    setParams({ q: trimmed })
  }

  const hasQuery = Boolean(params.get('q'))

  return (
    <div className="stack">
      <div className="page-title">
        <h1>Ara</h1>
        <span className="sub">Katalogdaki kayıtlı parçalar arasında arayın</span>
      </div>

      <form onSubmit={submit} role="search">
        <div className="search-bar">
          <div className="search-field">
            <span className="icon-left">
              <IconSearch size={18} />
            </span>
            <input
              ref={inputRef}
              type="search"
              placeholder="Parça, sanatçı, Apple Music bağlantısı, ISRC veya #etiket"
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              aria-label="Arama"
              autoComplete="off"
            />
          </div>
          <button className="primary" disabled={!query.trim() || loading}>
            {loading ? <span className="spinner" /> : 'Ara'}
          </button>
        </div>
      </form>

      {error && <ErrorBanner message={error} />}

      {!hasQuery && !loading && (
        <div className="stack">
          <div>
            <div className="section-title">Örnek aramalar</div>
            <div className="row">
              {SUGGESTIONS.map((s) => (
                <button
                  key={s}
                  className="sm"
                  onClick={() => {
                    setQuery(s)
                    setParams({ q: s })
                  }}
                >
                  {s}
                </button>
              ))}
            </div>
          </div>

          {recent.length > 0 && (
            <div className="card">
              <div className="card-header">
                <h2>Devam eden talepler</h2>
                <Link to="/requests" className="small">
                  Tümünü gör
                </Link>
              </div>
              <div className="list">
                {recent.map((r) => (
                  <Link key={r.request_id} to={`/requests`} className="track-row">
                    <Art text={r.title ?? '?'} />
                    <div className="meta">
                      <div className="title">{r.title ?? r.track_id}</div>
                      <div className="who">{r.artist}</div>
                    </div>
                    {typeof r.queue_position === 'number' && r.queue_position > 0 && (
                      <span className="small muted">
                        Sıra {r.queue_position}
                        {r.eta ? ` · ~${formatDuration(r.eta.high_seconds)}` : ''}
                      </span>
                    )}
                    <StateBadge state={r.state} />
                    <IconChevronRight size={16} />
                  </Link>
                ))}
              </div>
            </div>
          )}
        </div>
      )}

      {loading && <TrackListSkeleton rows={5} />}

      {!loading && results && results.length === 0 && (
        <Empty
          title="Sonuç bulunamadı"
          hint="Farklı bir terim deneyin ya da doğrudan bir Apple Music bağlantısı yapıştırın."
        />
      )}

      {!loading && results && results.length > 0 && (
        <div className="card card-tight">
          <div className="card-header" style={{ padding: '0 var(--s-2)' }}>
            <h2>
              {results.length} sonuç
              {params.get('q') ? <span className="card-sub"> · “{params.get('q')}”</span> : null}
            </h2>
          </div>
          <div className="list">
            {results.map((r) => {
              const ready = r.available_profiles.some((p) => p.availability === 'ready')
              const availability = !r.source_mapped
                ? 'needs_review'
                : ready
                  ? 'ready'
                  : 'needs_acquisition'
              return (
                <Link key={r.track_id} to={`/tracks/${r.track_id}`} className="track-row">
                  <Art text={r.title} />
                  <div className="meta">
                    <div className="title">{r.title}</div>
                    <div className="who">
                      {r.artist}
                      {r.album ? ` · ${r.album}` : ''}
                      {r.duration_ms ? ` · ${clockDuration(r.duration_ms)}` : ''}
                    </div>
                  </div>
                  {r.tags.length > 0 && (
                    <span className="small faint truncate" style={{ maxWidth: 160 }}>
                      {r.tags.map(tagLabel).join(' ')}
                    </span>
                  )}
                  <StateBadge state={availability} />
                  <IconDownload size={16} />
                </Link>
              )
            })}
          </div>
        </div>
      )}

      {hasQuery && results && results.length > 0 && (
        <p className="small faint">Parçaya dokunarak kalite ve teslimat seçeneklerini görün.</p>
      )}
    </div>
  )
}
