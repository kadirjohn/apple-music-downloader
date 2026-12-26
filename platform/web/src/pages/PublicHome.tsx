import { useCallback, useEffect, useRef, useState, type FormEvent } from 'react'
import { flushSync } from 'react-dom'
import { Link, useSearchParams } from 'react-router-dom'
import { GuestError, guestApi, guestMessage, type GuestTrack } from '../api/guest'
import { Button } from '../components/Button'
import { BrandEmblem } from '../components/BrandMark'
import { Cover, Equalizer, setAmbience } from '../components/Cover'
import { IconAlert, IconCheck, IconPaste, IconSearch } from '../components/icons'
import { PHONE, useMedia } from '../components/Shell'
import { transition } from '../components/theme'
import { Empty, TrackListSkeleton, clockDuration } from '../components/ui'
import { levelOf } from '../downloads/DownloadButton'
import { useDownloads } from '../downloads/DownloadsProvider'
import { GuestClosed, TrackPanel, wantedOf } from './TrackPanel'

export function PublicHome() {
  const [params, setParams] = useSearchParams()
  const [query, setQuery] = useState(params.get('q') ?? '')
  const [results, setResults] = useState<GuestTrack[] | null>(null)
  const [searching, setSearching] = useState(false)
  const [error, setError] = useState('')
  const [selected, setSelected] = useState<string | null>(null)
  const [closed, setClosed] = useState(false)
  const inputRef = useRef<HTMLInputElement>(null)
  const abortRef = useRef<AbortController | null>(null)
  const downloads = useDownloads()

  const runSearch = useCallback(async (raw: string) => {
    const q = raw.trim()
    if (!q) return
    abortRef.current?.abort()
    const controller = new AbortController()
    abortRef.current = controller
    setSearching(true)
    setError('')
    try {
      const res = await guestApi.search(q, controller.signal)
      if (controller.signal.aborted) return
      setResults(res.results)
      // A pasted link already says which song it is; asking for another press would be a
      // wasted step.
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
    // The search stays out of the address: it is this tab's business, not the history's.
    void runSearch(query)
  }

  async function paste() {
    // Only ever on this press. A page that reads the clipboard by itself is rude and blocked.
    const text = await navigator.clipboard?.readText().catch(() => '')
    if (text?.trim()) {
      setQuery(text.trim())
      void runSearch(text)
    } else inputRef.current?.focus()
  }

  if (closed || downloads.closed) return <GuestClosed />

  const isLink = /^https?:\/\//i.test(query.trim())
  const searched = searching || results !== null || error !== ''

  return (
    <>
      <div className={`hero ${searched ? 'is-searching' : ''}`}>
        <div>
          {/* The heading stays while results are shown: a page that loses its title reads
              like another site. */}
          <h1>Parçanı bul.</h1>
          {!searched && (
            <p className="lede">Adıyla ara ya da Apple Music bağlantısını yapıştır. Dosya hazır olunca kendiliğinden iner.</p>
          )}
          <form className={`search-bar ${isLink ? 'is-link' : ''}`} role="search" onSubmit={submit}>
            <span className="glyph">{searching ? <Equalizer /> : <IconSearch size={20} />}</span>
            <input
              ref={inputRef}
              type="search"
              enterKeyHint="search"
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              placeholder="Parça ya da bağlantı"
              aria-label="Parça ara"
              autoComplete="off"
              autoCapitalize="none"
              spellCheck={false}
            />
            {/* Only while the field is empty: on a phone its place belongs to what was typed. */}
            {!query && (
              <Button variant="ghost" iconOnly icon={<IconPaste size={18} />} aria-label="Panodan yapıştır" title="Panodan yapıştır" onClick={() => void paste()} />
            )}
            <Button variant="primary" size="lg" type="submit" disabled={!query.trim() || searching}>
              Ara
            </Button>
          </form>
        </div>
        {!searched && <Sleeve />}
      </div>

      {error && (
        <div className="banner err" role="alert" style={{ marginTop: 'var(--s-3)' }}>
          <IconAlert size={18} />
          <span>{error}</span>
        </div>
      )}

      {!searched && (
        <>
          <ol className="steps">
            <li>
              <strong>Ara</strong>
              <span>Parça adı, sanatçı ya da tek bir Apple Music bağlantısı.</span>
            </li>
            <li>
              <strong>İndir</strong>
              <span>Bir kez bas. Hazırlanınca dosya kendiliğinden iner.</span>
            </li>
            <li>
              <strong>Bu cihazda kalsın</strong>
              <span>Bir kopya bu tarayıcıda saklanır; internetsiz dinler, yeniden indirirsin.</span>
            </li>
          </ol>
          <p>Hesap gerekmez. Yalnızca paylaşıma açılmış parçalar listelenir.</p>
        </>
      )}

      {searching && !results && <TrackListSkeleton rows={5} />}

      {results && results.length > 0 && (
        <div className={`pub-results ${track ? 'has-selection' : ''}`}>
          <div className="pub-list arrive" role="listbox" aria-label="Arama sonuçları" aria-busy={searching}>
            {results.map((r) => {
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
          </div>
          {track && (
            <>
              <div className="pub-sheet-backdrop" onClick={() => select(null)} aria-hidden="true" />
              <TrackPanel key={track.track_id} track={track} onClose={() => select(null)} coverName={leaving ? undefined : 'active-cover'} />
            </>
          )}
        </div>
      )}

      {results && results.length === 0 && !searching && !error && (
        <Empty title="Parça bulunamadı" hint="Başka bir ad dene ya da parçanın Apple Music bağlantısını yapıştır." />
      )}
    </>
  )
}

/**
 * What the page does, shown once: a sleeve that fills with colour as a file does, then rests.
 * It is not drawn on phones, where the search field is the whole first screen.
 */
function Sleeve() {
  const [level, setLevel] = useState<number | undefined>(0)
  const narrow = useMedia('(max-width: 900px)') || useMedia(PHONE)
  useEffect(() => {
    const fill = window.setTimeout(() => setLevel(1), 350)
    const rest = window.setTimeout(() => setLevel(undefined), 2600)
    return () => {
      window.clearTimeout(fill)
      window.clearTimeout(rest)
    }
  }, [])
  if (narrow) return null
  return (
    <div className="hero-sleeves" aria-hidden="true">
      <span />
      <span />
      <Cover title="" ink={<BrandEmblem size={204} animated />} level={level} className="hero-sleeve" />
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
