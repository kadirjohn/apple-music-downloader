import { useEffect, useRef, useState } from 'react'
import { Link, useNavigate, useSearchParams } from 'react-router-dom'
import { catalogApi } from '../api/endpoints'
import type { SearchResult } from '../api/client'
import { ApiError } from '../api/client'
import { Empty, ErrorBanner, Skeleton } from '../components/ui'

export function Search() {
  const [params, setParams] = useSearchParams()
  const navigate = useNavigate()
  const initial = params.get('q') ?? ''
  const [query, setQuery] = useState(initial)
  const [results, setResults] = useState<SearchResult[] | null>(null)
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState('')
  const inputRef = useRef<HTMLInputElement>(null)

  useEffect(() => {
    inputRef.current?.focus()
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
        if (!cancelled) setError(err instanceof ApiError ? err.message : 'Arama başarısız.')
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
    // A pasted identifier resolves directly; otherwise search.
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

  return (
    <div className="stack">
      <h1>Ara</h1>
      <form className="row" onSubmit={submit}>
        <input
          ref={inputRef}
          type="search"
          placeholder="Şarkı, sanatçı, Apple Music bağlantısı, ISRC veya #etiket"
          value={query}
          onChange={(e) => setQuery(e.target.value)}
          aria-label="Arama"
        />
        <button className="primary" disabled={!query.trim()}>
          Ara
        </button>
      </form>
      {error && <ErrorBanner message={error} />}
      {loading && <Skeleton lines={4} />}
      {!loading && results && results.length === 0 && (
        <Empty title="Sonuç bulunamadı." hint="Farklı bir arama terimi veya bağlantı deneyin." />
      )}
      {!loading && results && results.length > 0 && (
        <div className="card">
          <table>
            <thead>
              <tr>
                <th>Parça</th>
                <th>Albüm</th>
                <th>Durum</th>
                <th>Etiketler</th>
              </tr>
            </thead>
            <tbody>
              {results.map((r) => (
                <tr key={r.track_id}>
                  <td>
                    <Link to={`/tracks/${r.track_id}`}>
                      <strong>{r.title}</strong>
                    </Link>
                    <div className="muted small">{r.artist}</div>
                  </td>
                  <td className="muted small">{r.album || '—'}</td>
                  <td>
                    {!r.source_mapped ? (
                      <span className="badge warn">İnceleme gerekli</span>
                    ) : r.available_profiles.some((p) => p.availability === 'ready') ? (
                      <span className="badge ok">Hazır</span>
                    ) : (
                      <span className="badge info">Hazırlanacak</span>
                    )}
                  </td>
                  <td className="small muted">{r.tags.join(' ') || '—'}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </div>
  )
}
