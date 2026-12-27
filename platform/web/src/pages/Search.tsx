import { useEffect, useRef, useState, type FormEvent, type KeyboardEvent } from 'react'
import { Link, useLocation, useNavigate, useSearchParams } from 'react-router-dom'
import { ApiError, type RequestSnapshot, type SearchResult } from '../api/client'
import { catalogApi, requestsApi } from '../api/endpoints'
import type { LiveCatalogSong } from '../api/guest'
import { useRequestsChanged } from '../api/live'
import { Button } from '../components/Button'
import { BrandEmblem } from '../components/BrandMark'
import { revealSiteBrand, useHomeResetSignal } from '../components/brandSession'
import { Cover, Equalizer } from '../components/Cover'
import { IconPaste, IconSearch, IconShazam } from '../components/icons'
import { RecognizePanel, traitBadges } from '../components/RecognizePanel'
import { CatalogExplorer, CatalogShelves, hasShelves, parseCatalogLink, shelvesOf, type CatalogShelfData, type ExplorerTarget } from '../components/CatalogExplorer'
import { SearchSuggestions, SUGGESTION_LIMIT } from '../components/SearchSuggestions'
import { Empty, ErrorBanner, StateBadge, TrackListSkeleton, clockDuration, roughly, tagLabel } from '../components/ui'
import type { Wanted } from '../downloads/backends'
import { QuickDownload, levelOf } from '../downloads/DownloadButton'
import { PHONE, useMedia } from '../components/Shell'
import { useDownloads } from '../downloads/DownloadsProvider'

const SUGGESTIONS = ['Gece', 'İstanbul', '#demo', 'Night']
const ACTIVE = 'queued,waiting,processing,ready,delivering'

/** The file to fetch for a track: the first quality that can reach a browser, ready ones first. */
export function webChoice(track: SearchResult, profileId?: string): Wanted | null {
  const usable = track.available_profiles.filter(
    (p) =>
      (p.availability === 'ready' || p.availability === 'needs_acquisition') &&
      // The server lists ways to deliver only for a file it already has. Before that the
      // answer is unknown, not "none", and asking is how it is found out.
      (p.delivery_modes.length === 0 || p.delivery_modes.some((m) => m !== 'telegram_native')) &&
      (!profileId || p.profile_id === profileId),
  )
  const profile = usable.find((p) => p.availability === 'ready') ?? usable[0]
  if (!profile) return null
  return {
    trackId: track.track_id,
    profileId: profile.profile_id,
    title: track.title,
    artist: track.artist,
    album: track.album,
    format: profile.actual_container?.toUpperCase(),
    artworkUrl: track.artwork_url,
    bytes: profile.bytes || undefined,
  }
}

export function Search() {
  const [params, setParams] = useSearchParams()
  const navigate = useNavigate()
  const location = useLocation()
  // Kept in the history entry, so coming back from a track returns to its album.
  const [stack, setStack] = useState<ExplorerTarget[]>(() => (location.state as { explorer?: ExplorerTarget[] } | null)?.explorer ?? [])
  const q = params.get('q')?.trim() ?? ''
  const lastQ = useRef(q)
  // Set when a pasted link drops `q`: that change must not clear what the link opened.
  const keepExplorer = useRef(false)
  const [query, setQuery] = useState(q)
  const homeReset = useHomeResetSignal()
  const initialResetRef = useRef(homeReset)

  useEffect(() => {
    if (homeReset === initialResetRef.current) return
    initialResetRef.current = homeReset
    setQuery('')
    setResults(null)
    setLiveResults([])
    setShelves(null)
    setStack([])
    setSuggestions([])
    setSuggestIdx(-1)
    setRecognizeOpen(false)
    setError('')
    setSearching(false)
    setParams({}, { replace: true })
  }, [homeReset, setParams])
  const [results, setResults] = useState<SearchResult[] | null>(null)
  const [liveResults, setLiveResults] = useState<LiveCatalogSong[]>([])
  const [suggestions, setSuggestions] = useState<string[]>([])
  const [suggestIdx, setSuggestIdx] = useState(-1)
  const [focused, setFocused] = useState(false)
  const [composing, setComposing] = useState(false)
  const [shelves, setShelves] = useState<CatalogShelfData | null>(null)
  const [recognizeOpen, setRecognizeOpen] = useState(false)
  const [importingUrl, setImportingUrl] = useState<string | null>(null)
  const [searching, setSearching] = useState(false)
  const [error, setError] = useState('')
  const inputRef = useRef<HTMLInputElement>(null)
  const phone = useMedia(PHONE)

  // A keyboard that opens by itself covers half a phone, so only a mouse gets the focus.
  useEffect(() => {
    if (matchMedia('(pointer: fine)').matches) inputRef.current?.focus()
  }, [])

  useEffect(() => {
    const trimmed = query.trim()
    // A term already searched for needs no completing: the menu would cover its results.
    if (!focused || trimmed.length < 2 || trimmed === q || /^(https?:\/\/|trk_)/.test(trimmed)) {
      // Mid-composition the text can be shorter than what is being typed.
      if (composing && focused) return
      setSuggestions([])
      setSuggestIdx(-1)
      return
    }
    let cancelled = false
    const timer = window.setTimeout(() => {
      catalogApi
        .suggestions(trimmed)
        .then((items) => {
          if (!cancelled && (items.length > 0 || !composing)) {
            setSuggestions(items.slice(0, SUGGESTION_LIMIT))
            setSuggestIdx(-1)
          }
        })
        .catch(() => {
          if (!cancelled && !composing) setSuggestions([])
        })
    }, 180)
    return () => {
      cancelled = true
      window.clearTimeout(timer)
    }
  }, [query, q, focused, composing])

  useEffect(() => {
    if (lastQ.current !== q) {
      lastQ.current = q
      if (keepExplorer.current) {
        keepExplorer.current = false
        return
      }
      setStack([])
    }
    setQuery(q)
    setError('')
    setSuggestions([])
    if (!q) {
      setResults(null)
      setLiveResults([])
      setShelves(null)
      return
    }
    const link = parseCatalogLink(q)
    if (link) {
      setResults(null)
      setLiveResults([])
      setShelves(null)
      // A stack restored from the history entry may already be deeper than the link.
      setStack((s) => (s.length > 0 ? s : [link]))
      return
    }
    let left = false
    setSearching(true)
    Promise.all([
      catalogApi.search(q),
      catalogApi.liveSearch(q).catch(() => null),
    ])
      .then(([res, live]) => {
        if (left) return
        setResults(res.results)
        setShelves(shelvesOf(live))
        const localKeys = new Set(res.results.map((r) => `${r.title.toLowerCase()}|${r.artist.toLowerCase()}`))
        setLiveResults((live?.results ?? []).filter((s) => !localKeys.has(`${s.title.toLowerCase()}|${s.artist.toLowerCase()}`)))
      })
      .catch((err: unknown) => {
        if (!left) setError(err instanceof ApiError ? err.message : 'Arama başarısız oldu.')
      })
      .finally(() => {
        if (!left) setSearching(false)
      })
    return () => {
      left = true
      setSearching(false)
    }
  }, [q])

  // A closed explorer must not come back with the next track's Back.
  useEffect(() => {
    if (stack.length === 0 && (location.state as { explorer?: unknown } | null)?.explorer) {
      navigate(location.pathname + location.search, { replace: true, state: null })
    }
  }, [stack, location, navigate])

  async function openCatalogSong(song: LiveCatalogSong) {
    setImportingUrl(song.url)
    setError('')
    try {
      const res = await catalogApi.resolve(song.url)
      if (res.track_id) {
        if (stack.length > 0) navigate(location.pathname + location.search, { replace: true, state: { explorer: stack } })
        navigate(`/tracks/${res.track_id}`)
      } else setError(res.message ?? 'Bu parça açılamadı.')
    } catch {
      setError('Parça çözümlenemedi.')
    } finally {
      setImportingUrl(null)
    }
  }

  function searchFor(term: string) {
    setStack([])
    setParams({ q: term })
  }

  function openLink(link: ExplorerTarget) {
    setError('')
    setResults(null)
    setLiveResults([])
    setShelves(null)
    setSuggestions([])
    setStack([link])
    if (q) {
      keepExplorer.current = true
      setParams({})
    }
  }

  function pickSuggestion(term: string) {
    setQuery(term)
    setSuggestions([])
    setSuggestIdx(-1)
    void revealSiteBrand().then(() => searchFor(term))
  }

  function onInputKeyDown(e: KeyboardEvent<HTMLInputElement>) {
    // Enter, Escape and the arrows belong to the input method while it composes.
    // Safari ends the composition before its Enter arrives, and marks that key 229.
    if (e.nativeEvent.isComposing || e.keyCode === 229 || suggestions.length === 0) return
    if (e.key === 'ArrowDown') {
      e.preventDefault()
      setSuggestIdx((i) => (i + 1) % suggestions.length)
    } else if (e.key === 'ArrowUp') {
      e.preventDefault()
      setSuggestIdx((i) => (i <= 0 ? suggestions.length - 1 : i - 1))
    } else if (e.key === 'Enter' && suggestIdx >= 0 && suggestions[suggestIdx]) {
      e.preventDefault()
      pickSuggestion(suggestions[suggestIdx])
    } else if (e.key === 'Escape') {
      setSuggestions([])
      setSuggestIdx(-1)
    }
  }

  async function submit(e: FormEvent) {
    e.preventDefault()
    const text = query.trim()
    if (!text) return
    const wait = revealSiteBrand()
    const link = parseCatalogLink(text)
    if (link) {
      await wait
      openLink(link)
      return
    }
    if (!/^(https?:\/\/|trk_)/.test(text)) {
      await wait
      searchFor(text)
      return
    }
    const pending = catalogApi.resolve(text)
    pending.catch(() => undefined)
    await wait
    setSearching(true)
    setError('')
    try {
      const res = await pending
      if (res.track_id) navigate(`/tracks/${res.track_id}`)
      else setError(res.message ?? 'Bu bağlantı katalogdaki bir parçayla eşleşmiyor.')
    } catch {
      setError('Bağlantı çözümlenemedi.')
    } finally {
      setSearching(false)
    }
  }

  async function paste() {
    const text = await navigator.clipboard?.readText().catch(() => '')
    const trimmed = text?.trim()
    if (!trimmed) {
      inputRef.current?.focus()
      return
    }
    setQuery(trimmed)
    const wait = revealSiteBrand()
    const link = parseCatalogLink(trimmed)
    if (link) {
      await wait
      openLink(link)
      return
    }
    if (!/^(https?:\/\/|trk_)/.test(trimmed)) {
      await wait
      searchFor(trimmed)
      return
    }
    const pending = catalogApi.resolve(trimmed)
    pending.catch(() => undefined)
    await wait
    setSearching(true)
    setError('')
    try {
      const res = await pending
      if (res.track_id) navigate(`/tracks/${res.track_id}`)
      else setError(res.message ?? 'Bu bağlantı katalogdaki bir parçayla eşleşmiyor.')
    } catch {
      setError('Bağlantı çözümlenemedi.')
    } finally {
      setSearching(false)
    }
  }

  const isLink = /^(https?:\/\/|trk_)/i.test(query.trim())
  const exploring = stack.length > 0
  const shelved = hasShelves(shelves)
  const searched = Boolean(q) || searching || results !== null || liveResults.length > 0 || exploring || recognizeOpen || error !== ''

  return (
    <>
      <div className={`hero ${searched ? 'is-searching' : ''}`}>
        <div className="hero-copy">
          <h1>Keep it offline</h1>
          {!searched && (
            <p className="lede">Apple Music'te ara, bağlantı yapıştır ya da şarkı dinlet</p>
          )}
          <div className="search-wrap">
            <form className={`search-bar ${isLink ? 'is-link' : ''}`} role="search" onSubmit={(e) => void submit(e)}>
              <span className="glyph">{searching ? <Equalizer /> : <IconSearch size={20} />}</span>
              <input
                ref={inputRef}
                type="search"
                enterKeyHint="search"
                placeholder={phone ? 'Parça ya da bağlantı' : 'Parça, sanatçı, söz, bağlantı, ISRC ya da #etiket'}
                value={query}
                onChange={(e) => setQuery(e.target.value)}
                onFocus={() => setFocused(true)}
                onBlur={() => setFocused(false)}
                onKeyDown={onInputKeyDown}
                onCompositionStart={() => setComposing(true)}
                onCompositionEnd={() => setComposing(false)}
                aria-label="Arama"
                autoComplete="off"
                autoCapitalize="none"
                spellCheck={false}
              />
              {!query && (
                <Button variant="ghost" iconOnly icon={<IconPaste size={18} />} aria-label="Panodan yapıştır" title="Panodan yapıştır" onClick={() => void paste()} />
              )}
              <Button
                variant="ghost"
                icon={<IconShazam size={17} />}
                className="search-shazam-btn"
                aria-label="Şarkı tanı (Shazam)"
                aria-pressed={recognizeOpen}
                title="Şarkı tanı (Shazam)"
                onClick={() => {
                  void revealSiteBrand()
                  setRecognizeOpen((v) => !v)
                }}
              >
                <span className="search-shazam-label" translate="no">Shazam</span>
              </Button>
              <Button variant="primary" size="lg" type="submit" disabled={!query.trim() || searching}>
                Ara
              </Button>
            </form>
            {focused && <SearchSuggestions items={suggestions} activeIndex={suggestIdx} onPick={pickSuggestion} />}
          </div>
          {!searched && (
            <div className="chips member-hero-chips" role="group" aria-label="Öneriler">
              {SUGGESTIONS.map((s) => (
                <Button
                  key={s}
                  size="sm"
                  onClick={() => {
                    void revealSiteBrand().then(() => searchFor(s))
                  }}
                >
                  {s}
                </Button>
              ))}
            </div>
          )}
        </div>
        {!searched && (
          <div className="hero-sleeves" aria-hidden="true">
            <Cover title="" ink={<BrandEmblem size={204} animated />} className="hero-sleeve" />
          </div>
        )}
      </div>

      {recognizeOpen && (
        <RecognizePanel
          recognize={(pcm) => catalogApi.recognize(pcm)}
          onSelectSong={(song) => void openCatalogSong(song)}
          onClose={() => setRecognizeOpen(false)}
        />
      )}

      {error && (
        <div className="search-col">
          <ErrorBanner message={error} />
        </div>
      )}

      {!searched && (
        <div className="member-below-hero">
          <InProgress />
        </div>
      )}

      {exploring && (
        <div className="search-col">
          <CatalogExplorer
            api={catalogApi}
            stack={stack}
            busyUrl={importingUrl}
            onOpen={(target) => setStack((s) => [...s, target])}
            onBack={() => setStack((s) => s.slice(0, -1))}
            onSelectSong={(song) => void openCatalogSong(song)}
          />
        </div>
      )}

      {!exploring && q && searching && !results && liveResults.length === 0 && (
        <div className="search-col">
          <TrackListSkeleton rows={5} />
        </div>
      )}

      {!exploring && q && results && results.length === 0 && liveResults.length === 0 && !shelved && !searching && !error && (
        <div className="search-col">
          <Empty title="Sonuç bulunamadı" hint="Farklı bir ad deneyin, şarkı dinletin ya da parçanın Apple Music bağlantısını yapıştırın." />
        </div>
      )}

      {!exploring && q && results && (results.length > 0 || liveResults.length > 0 || shelved) && (
        <section className="search-col" aria-busy={searching}>
          {shelves && <CatalogShelves data={shelves} onOpen={(target) => setStack([target])} />}
          <p className="section-title">
            “{q}” için {results.length + liveResults.length} sonuç
          </p>
          <div className="arrive">
            {results.map((r) => (
              <Result key={r.track_id} track={r} />
            ))}
            {liveResults.map((s) => {
              const traits = traitBadges(s)
              const busy = importingUrl === s.url
              return (
                <button
                  key={`am-${s.apple_id}`}
                  type="button"
                  className="pub-result"
                  disabled={busy}
                  onClick={() => void openCatalogSong(s)}
                >
                  <Cover title={s.title} src={s.artwork_url} />
                  <span className="meta">
                    <span className="title">{s.title}</span>
                    <span className="sub">
                      {s.artist}
                      {s.album ? ` · ${s.album}` : ''}
                    </span>
                    {s.lyric_snippet && <span className="lyric-hint">♪ “{s.lyric_snippet}”</span>}
                    {traits.length > 0 && (
                      <span className="live-traits">
                        {traits.map((b) => (
                          <span key={b} className="trait-pill">{b}</span>
                        ))}
                      </span>
                    )}
                  </span>
                  <span className="tail">
                    {busy ? <span className="small muted">Hazırlanıyor…</span> : s.duration_ms ? <span>{clockDuration(s.duration_ms)}</span> : null}
                  </span>
                </button>
              )
            })}
          </div>
        </section>
      )}
    </>
  )
}

function Result({ track }: { track: SearchResult }) {
  const downloads = useDownloads()
  const wanted = webChoice(track)
  const state = !track.source_mapped
    ? 'needs_review'
    : track.available_profiles.some((p) => p.availability === 'ready')
      ? 'ready'
      : 'needs_acquisition'
  return (
    <div className="track-item">
      <Link to={`/tracks/${track.track_id}`} className="track-row">
        <Cover title={track.title} src={track.artwork_url} level={levelOf(downloads.forTrack(track.track_id), downloads.asking.has(track.track_id))} settled={downloads.forTrack(track.track_id)?.stage === 'done'} />
        <div className="meta">
          <div className="title">{track.title}</div>
          <div className="who">
            {track.artist}
            {track.album ? ` · ${track.album}` : ''}
          </div>
        </div>
        <div className="tail">
          {track.tags.length > 0 && <span className="tags faint">{track.tags.slice(0, 3).map(tagLabel).join(' ')}</span>}
          {track.duration_ms ? <span>{clockDuration(track.duration_ms)}</span> : null}
          <StateBadge state={state} />
        </div>
      </Link>
      {wanted && <QuickDownload wanted={wanted} />}
    </div>
  )
}

/** "Where was I?": requests still in hand, on the page a member opens first. */
function InProgress() {
  const [recent, setRecent] = useState<RequestSnapshot[]>([])
  const load = () =>
    requestsApi
      .list(ACTIVE)
      .then((r) => setRecent(r.requests.slice(0, 4)))
      .catch(() => undefined)
  useEffect(() => void load(), [])
  useRequestsChanged(() => void load())
  if (recent.length === 0) return null
  return (
    <section>
      <div className="row-between">
        <h2>Devam eden talepler</h2>
        <Link to="/requests" className="small">
          Tümünü gör
        </Link>
      </div>
      <div className="arrive" style={{ marginTop: 'var(--s-3)' }}>
        {recent.map((r) => (
          <Link key={r.request_id} to="/requests" className="track-row">
            <Cover title={r.title ?? '?'} />
            <div className="meta">
              <div className="title">{r.title ?? r.track_id}</div>
              <div className="who">{r.artist}</div>
            </div>
            <div className="tail">
              {r.queue_position ? (
                <span>
                  Sırada {r.queue_position}.{r.eta ? ` · yaklaşık ${roughly(r.eta.high_seconds)}` : ''}
                </span>
              ) : null}
              <StateBadge state={r.state} />
            </div>
          </Link>
        ))}
      </div>
    </section>
  )
}
