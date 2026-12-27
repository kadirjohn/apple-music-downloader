import { useCallback, useEffect, useRef, useState, type FormEvent, type KeyboardEvent } from 'react'
import { flushSync } from 'react-dom'
import { Link, useSearchParams } from 'react-router-dom'
import { GuestError, guestApi, guestMessage, type GuestTrack, type LiveCatalogSong } from '../api/guest'
import { Button } from '../components/Button'
import { BrandEmblem } from '../components/BrandMark'
import { revealSiteBrand, useHomeResetSignal } from '../components/brandSession'
import { Cover, Equalizer, setAmbience } from '../components/Cover'
import { IconAlert, IconCheck, IconPaste, IconSearch, IconShazam } from '../components/icons'
import { RecognizePanel, traitBadges } from '../components/RecognizePanel'
import { CatalogExplorer, CatalogShelves, hasShelves, parseCatalogLink, shelvesOf, type CatalogShelfData, type ExplorerTarget } from '../components/CatalogExplorer'
import { SearchSuggestions, SUGGESTION_LIMIT } from '../components/SearchSuggestions'
import { transition } from '../components/theme'
import { Empty, TrackListSkeleton, clockDuration } from '../components/ui'
import { levelOf } from '../downloads/DownloadButton'
import { useDownloads } from '../downloads/DownloadsProvider'
import { GuestClosed, TrackPanel, wantedOf } from './TrackPanel'

export function PublicHome() {
  const [params, setParams] = useSearchParams()
  const [query, setQuery] = useState(params.get('q') ?? '')
  const [results, setResults] = useState<GuestTrack[] | null>(null)
  const [liveResults, setLiveResults] = useState<LiveCatalogSong[]>([])
  const [importingUrl, setImportingUrl] = useState<string | null>(null)
  const [suggestions, setSuggestions] = useState<string[]>([])
  const [suggestIdx, setSuggestIdx] = useState(-1)
  const [focused, setFocused] = useState(false)
  const [composing, setComposing] = useState(false)
  const [submitted, setSubmitted] = useState('')
  const [shelves, setShelves] = useState<CatalogShelfData | null>(null)
  const [recognizeOpen, setRecognizeOpen] = useState(false)
  const [searching, setSearching] = useState(false)
  const [error, setError] = useState('')
  const [selected, setSelected] = useState<string | null>(null)
  const [closed, setClosed] = useState(false)
  const [stack, setStack] = useState<ExplorerTarget[]>([])
  const inputRef = useRef<HTMLInputElement>(null)
  const abortRef = useRef<AbortController | null>(null)
  const downloads = useDownloads()
  const homeReset = useHomeResetSignal()
  const initialResetRef = useRef(homeReset)

  // Clicking the top-left logo returns to the clean big-logo landing hero even when already on /public.
  useEffect(() => {
    if (homeReset === initialResetRef.current) return
    initialResetRef.current = homeReset
    abortRef.current?.abort()
    setQuery('')
    setSubmitted('')
    setResults(null)
    setLiveResults([])
    setShelves(null)
    setStack([])
    setSuggestions([])
    setRecognizeOpen(false)
    setSelected(null)
    setError('')
    setSearching(false)
    setAmbience(null)
  }, [homeReset])

  // Debounced Apple Music catalog autocomplete suggestions while typing non-URL queries.
  useEffect(() => {
    const trimmed = query.trim()
    // A term already searched for needs no completing: the menu would cover its results.
    if (!focused || trimmed.length < 2 || trimmed === submitted || /^https?:\/\//i.test(trimmed)) {
      // Mid-composition the text can be shorter than what is being typed.
      if (composing && focused) return
      setSuggestions([])
      setSuggestIdx(-1)
      return
    }
    const controller = new AbortController()
    const timer = window.setTimeout(() => {
      guestApi
        .suggestions(trimmed, controller.signal)
        .then((items) => {
          if (!controller.signal.aborted && (items.length > 0 || !composing)) {
            setSuggestions(items.slice(0, SUGGESTION_LIMIT))
            setSuggestIdx(-1)
          }
        })
        .catch(() => {
          if (!controller.signal.aborted && !composing) setSuggestions([])
        })
    }, 180)
    return () => {
      window.clearTimeout(timer)
      controller.abort()
    }
  }, [query, submitted, focused, composing])

  const runSearch = useCallback(async (raw: string, waitForBrand?: Promise<void>) => {
    const q = raw.trim()
    if (!q) return
    setSubmitted(q)
    setSuggestions([])
    setSuggestIdx(-1)
    abortRef.current?.abort()
    const controller = new AbortController()
    abortRef.current = controller
    const link = parseCatalogLink(q)
    if (link) {
      await waitForBrand
      if (controller.signal.aborted) return
      setResults(null)
      setLiveResults([])
      setShelves(null)
      setSelected(null)
      setError('')
      setSearching(false)
      setStack([link])
      return
    }
    const isUrl = /^https?:\/\//i.test(q)
    // Start local search + live Apple Music catalog search in parallel; let first-search
    // bubble-split finish before collapsing the hero and revealing results.
    const pending = guestApi.search(q, controller.signal)
    pending.catch(() => undefined)
    const pendingLive = !isUrl ? guestApi.liveSearch(q, controller.signal).catch(() => null) : Promise.resolve(null)
    if (waitForBrand) {
      await waitForBrand
      if (controller.signal.aborted) return
    }
    setStack([])
    setSearching(true)
    setError('')
    try {
      const [res, live] = await Promise.all([pending, pendingLive])
      if (controller.signal.aborted) return
      setResults(res.results)
      const localKeys = new Set(res.results.map((r) => `${r.title.toLowerCase()}|${r.artist.toLowerCase()}`))
      const filteredLive = (live?.results ?? []).filter(
        (s) => !localKeys.has(`${s.title.toLowerCase()}|${s.artist.toLowerCase()}`),
      )
      setLiveResults(filteredLive)
      setShelves(shelvesOf(live))
      const only = res.query_kind !== 'text' && res.results.length === 1 ? res.results[0].track_id : null
      setSelected((prev) => only ?? (res.results.some((r) => r.track_id === prev) ? prev : null))
      if (res.message) setError(guestMessage(res.message))
    } catch (err) {
      if (controller.signal.aborted) return
      if (err instanceof GuestError && err.code === 'guest_disabled') setClosed(true)
      else setError(guestMessage(err instanceof GuestError ? err.code : 'network_error'))
    } finally {
      if (!controller.signal.aborted) setSearching(false)
    }
  }, [])

  const openCatalogSong = useCallback(async (song: LiveCatalogSong) => {
    setImportingUrl(song.url)
    setError('')
    try {
      const res = await guestApi.search(song.url)
      if (res.results.length > 0) {
        const imported = res.results[0]
        setResults((prev) => {
          const list = prev ?? []
          return list.some((t) => t.track_id === imported.track_id) ? list : [imported, ...list]
        })
        setLiveResults((prev) => prev.filter((s) => s.apple_id !== song.apple_id))
        setRecognizeOpen(false)
        setSelected(imported.track_id)
      } else if (res.message) {
        setError(guestMessage(res.message))
      }
    } catch (err) {
      if (err instanceof GuestError && err.code === 'guest_disabled') setClosed(true)
      else setError(guestMessage(err instanceof GuestError ? err.code : 'network_error'))
    } finally {
      setImportingUrl(null)
    }
  }, [])

  // An old `?q=` link still works, but it is read once and taken out of the address bar: a
  // pasted Apple Music link can name someone's private list, and must not stay in history.
  useEffect(() => {
    const q = params.get('q')
    if (!q) return
    void runSearch(q)
    // This runs the effect again without `q`. The search it started must survive that, so
    // nothing is aborted here.
    setParams({}, { replace: true })
  }, [params, runSearch, setParams])

  useEffect(() => () => abortRef.current?.abort(), [])

  const track = results?.find((r) => r.track_id === selected) ?? null
  useEffect(() => setAmbience(track?.title ?? null), [track])

  // The row's cover travels to the panel and back. The name moves with the selection, so the
  // change has to be in the DOM when the callback returns.
  const [leaving, setLeaving] = useState<string | null>(null)
  function select(id: string | null) {
    flushSync(() => setLeaving(id))
    transition(() =>
      flushSync(() => {
        setLeaving(null)
        setSelected(id)
      }),
    )
  }

  function submit(e: FormEvent) {
    e.preventDefault()
    if (!query.trim()) return
    const wait = revealSiteBrand()
    // The search stays out of the address: it is this tab's business, not the history's.
    void runSearch(query, wait)
  }

  async function paste() {
    // Only ever on this press. A page that reads the clipboard by itself is rude and blocked.
    const text = await navigator.clipboard?.readText().catch(() => '')
    if (text?.trim()) {
      setQuery(text.trim())
      const wait = revealSiteBrand()
      void runSearch(text, wait)
    } else inputRef.current?.focus()
  }

  function pickSuggestion(term: string) {
    setQuery(term)
    setSuggestions([])
    setSuggestIdx(-1)
    const wait = revealSiteBrand()
    void runSearch(term, wait)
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

  if (closed || downloads.closed) return <GuestClosed />

  const isLink = /^https?:\/\//i.test(query.trim())
  const totalCount = (results?.length ?? 0) + liveResults.length
  const exploring = stack.length > 0
  const shelved = hasShelves(shelves)
  const searched = searching || results !== null || liveResults.length > 0 || shelved || exploring || recognizeOpen || error !== ''

  return (
    <>
      <div className={`hero ${searched ? 'is-searching' : ''}`}>
        <div className="hero-copy">
          <h1>Keep it offline</h1>
          {!searched && (
            <p className="lede">Apple Music'te ara, bağlantı yapıştır ya da şarkı dinlet</p>
          )}
          <div className="search-wrap">
            <form className={`search-bar ${isLink ? 'is-link' : ''}`} role="search" onSubmit={submit}>
              <span className="glyph">{searching ? <Equalizer /> : <IconSearch size={20} />}</span>
              <input
                ref={inputRef}
                type="search"
                enterKeyHint="search"
                value={query}
                onChange={(e) => setQuery(e.target.value)}
                onFocus={() => setFocused(true)}
                onBlur={() => setFocused(false)}
                onKeyDown={onInputKeyDown}
                onCompositionStart={() => setComposing(true)}
                onCompositionEnd={() => setComposing(false)}
                placeholder="Parça, sanatçı, söz ya da bağlantı"
                aria-label="Parça ara"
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
        </div>
        {!searched && <Sleeve />}
      </div>

      {recognizeOpen && (
        <RecognizePanel
          recognize={(pcm, sig) => guestApi.recognize(pcm, sig)}
          onSelectSong={(song) => void openCatalogSong(song)}
          onClose={() => setRecognizeOpen(false)}
        />
      )}

      {error && (
        <div className="search-col">
          <div className="banner err" role="alert">
            <IconAlert size={18} />
            <span>{error}</span>
          </div>
        </div>
      )}

      {searching && !results && liveResults.length === 0 && (
        <div className="search-col">
          <TrackListSkeleton rows={5} />
        </div>
      )}

      {(totalCount > 0 || shelved || exploring) && (
        <div className={`pub-results ${track ? 'has-selection' : ''}`}>
          <div className="pub-main">
            {exploring ? (
              <CatalogExplorer
                api={guestApi}
                stack={stack}
                busyUrl={importingUrl}
                onOpen={(target) => setStack((s) => [...s, target])}
                onBack={() => setStack((s) => s.slice(0, -1))}
                onSelectSong={(song) => void openCatalogSong(song)}
              />
            ) : (
              <>
              {shelves && <CatalogShelves data={shelves} onOpen={(target) => setStack([target])} />}
              <div className="pub-list arrive" role="listbox" aria-label="Arama sonuçları" aria-busy={searching}>
                {(results ?? []).map((r) => {
                  const wanted = wantedOf(r)
                  const kept = wanted && downloads.saved(wanted)
                  return (
                    <button
                      key={r.track_id}
                      type="button"
                      className="pub-result"
                      role="option"
                      aria-selected={selected === r.track_id}
                      onClick={() => (selected === r.track_id ? undefined : select(r.track_id))}
                    >
                      <Cover
                        title={r.title}
                        src={r.artwork_url}
                        level={levelOf(downloads.forTrack(r.track_id), downloads.asking.has(r.track_id))}
                        settled={downloads.forTrack(r.track_id)?.stage === 'done'}
                        name={leaving === r.track_id ? 'active-cover' : undefined}
                      />
                      <span className="meta">
                        <span className="title">{r.title}</span>
                        <span className="sub">
                          {r.artist}
                          {r.album ? ` · ${r.album}` : ''}
                        </span>
                      </span>
                      <span className="tail">
                        {kept && (
                          <span className="on-device" title="Bu cihazda">
                            <IconCheck size={18} />
                            <span className="visually-hidden">Bu cihazda</span>
                          </span>
                        )}
                        {r.duration_ms ? <span>{clockDuration(r.duration_ms)}</span> : null}
                      </span>
                    </button>
                  )
                })}
                {liveResults.map((s) => {
                  const traits = traitBadges(s)
                  const busy = importingUrl === s.url
                  return (
                    <button
                      key={`am-${s.apple_id}`}
                      type="button"
                      className="pub-result"
                      role="option"
                      aria-selected={false}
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
              </>
            )}
          </div>
          {track && (
            <>
              <div className="pub-sheet-backdrop" onClick={() => select(null)} aria-hidden="true" />
              <TrackPanel key={track.track_id} track={track} onClose={() => select(null)} coverName={leaving ? undefined : 'active-cover'} />
            </>
          )}
        </div>
      )}

      {results && totalCount === 0 && !shelved && !exploring && !searching && !error && !recognizeOpen && (
        <div className="search-col">
          <Empty title="Parça bulunamadı" hint="Başka bir ad dene, şarkı dinlet ya da parçanın Apple Music bağlantısını yapıştır." />
        </div>
      )}
    </>
  )
}

/**
 * Landing emblem card: clean solid crimson without a water-fill animation on load.
 * Water-fill progress stays reserved for active track downloads.
 */
function Sleeve() {
  return (
    <div className="hero-sleeves" aria-hidden="true">
      <Cover title="" ink={<BrandEmblem size={204} animated />} className="hero-sleeve" />
    </div>
  )
}

/** The page a shared link opens: one song and nothing to look for. */
export function SharedTrack({ trackId }: { trackId: string }) {
  const [track, setTrack] = useState<GuestTrack | null>(null)
  const [problem, setProblem] = useState('')
  const downloads = useDownloads()

  useEffect(() => {
    let left = false
    guestApi.track(trackId).then(
      (t) => {
        if (left) return
        setTrack(t)
        setAmbience(t.title)
        document.title = `${t.title} · ${t.artist}`
      },
      (err: unknown) => {
        if (!left) setProblem(err instanceof GuestError ? err.code : 'network_error')
      },
    )
    return () => {
      left = true
    }
  }, [trackId])

  if (problem === 'guest_disabled' || downloads.closed) return <GuestClosed trackId={trackId} />
  if (problem) {
    return (
      <Empty
        title={problem === 'not_available' ? 'Bu parça paylaşıma açık değil' : 'Parça açılamadı'}
        hint={problem === 'not_available' ? 'Bağlantı eskimiş olabilir. Hesabın varsa giriş yapıp yeniden dene.' : guestMessage(problem)}
        action={
          <div className="row" style={{ justifyContent: 'center' }}>
            <Button variant="primary" asChild>
              <Link to="/public">Başka parça ara</Link>
            </Button>
            <Button variant="glass" asChild>
              <Link to={`/login?next=${encodeURIComponent(`/tracks/${trackId}`)}`}>Giriş yap</Link>
            </Button>
          </div>
        }
      />
    )
  }
  return (
    <div className="shared">
      {track ? <TrackPanel track={track} heading="h1" /> : <PanelSkeleton />}
      <Link to="/public">Başka parça ara</Link>
    </div>
  )
}

function PanelSkeleton() {
  return (
    <div className="pub-detail" aria-busy="true" aria-label="Yükleniyor">
      <div className="skeleton" style={{ height: 'auto', aspectRatio: 1, borderRadius: 24 }} />
      <div className="skeleton" style={{ width: '70%', height: 22 }} />
      <div className="skeleton" style={{ width: '40%' }} />
      <div className="skeleton" style={{ height: 48, borderRadius: 24 }} />
    </div>
  )
}
