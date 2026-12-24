import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Link, useSearchParams } from 'react-router-dom'
import { GuestError, guestApi, guestMessage, type GuestRequest, type GuestTrack } from '../api/guest'
import { useGuestQueue } from '../guest/useGuestQueue'
import { downloadToDevice, exportLocalFile, type DownloadOutcome } from '../guest/download'
import { deviceKey, get as getDeviceFile, list as listDeviceFiles, onLibraryChanged } from '../guest/deviceLibrary'
import { Cover } from '../guest/Cover'
import { IconAlert, IconDownload, IconInbox, IconPaste, IconSearch } from '../components/icons'
import { clockDuration, formatBytes, formatDuration } from '../components/ui'

/** What the last download attempt produced, so the page can be honest about where the file went. */
type Notice = { tone: 'ok' | 'warn' | 'err'; text: string }

export function PublicHome() {
  const [params, setParams] = useSearchParams()
  const [query, setQuery] = useState(params.get('q') ?? '')
  const [results, setResults] = useState<GuestTrack[] | null>(null)
  const [searching, setSearching] = useState(false)
  const [searchError, setSearchError] = useState('')
  const [selected, setSelected] = useState<string | null>(null)
  const [keepInBrowser, setKeepInBrowser] = useState(readKeepPreference)
  const [notice, setNotice] = useState<Notice | null>(null)
  const [busyId, setBusyId] = useState<string | null>(null)
  const [accessDenied, setAccessDenied] = useState(false)
  const [savedKeys, setSavedKeys] = useState<Set<string>>(new Set())
  const inputRef = useRef<HTMLInputElement>(null)
  const abortRef = useRef<AbortController | null>(null)
  // One idempotency key per download attempt, keyed by what the visitor chose. It is
  // cleared only when the attempt reaches a terminal state, so a double click reuses it.
  const intentRef = useRef<Map<string, string>>(new Map())

  const queue = useGuestQueue(!accessDenied)

  // Which results already have a complete copy in this browser, so the primary action
  // reads "Cihazdan indir" instead of starting a needless server request.
  const refreshSaved = useCallback(async () => {
    try {
      const rows = await listDeviceFiles()
      setSavedKeys(new Set(rows.map((r) => `${r.trackId}:${r.profileId}:${r.revision}`)))
    } catch {
      setSavedKeys(new Set())
    }
  }, [])

  useEffect(() => {
    void refreshSaved()
    return onLibraryChanged(() => void refreshSaved())
  }, [refreshSaved])

  // A returned visitor keeps the "also keep in this browser" choice; it is the only
  // preference this page stores, and it is not sensitive.
  useEffect(() => {
    try {
      localStorage.setItem('amdl-guest-keep', keepInBrowser ? '1' : '0')
    } catch {
      /* storage may be blocked; the in-memory value still applies */
    }
  }, [keepInBrowser])

  const isLink = /^https?:\/\//i.test(query.trim())
  // "Has this visitor searched yet", tracked in state rather than inferred from the URL.
  // The URL is deliberately cleared after a legacy `?q=` link is honoured, so reading it
  // here would flip the page back to its start state the moment a search ran.
  const [searched, setSearched] = useState(false)
  const hasQuery = searched

  const runSearch = useCallback(
    async (raw: string) => {
      const q = raw.trim()
      if (!q) return
      abortRef.current?.abort()
      const controller = new AbortController()
      abortRef.current = controller
      setSearched(true)
      setSearching(true)
      setSearchError('')
      setNotice(null)
      try {
        const res = await guestApi.search(q, controller.signal)
        if (controller.signal.aborted) return
        setResults(res.results)
        // A resolved link goes straight to its detail: the visitor already told us which
        // song they want, so making them click it again would be a wasted step.
        if (res.query_kind === 'url' && res.results.length === 1) {
          setSelected(res.results[0].track_id)
        } else if (res.results.length === 1 && res.query_kind !== 'text') {
          setSelected(res.results[0].track_id)
        } else {
          setSelected((prev) => (res.results.some((r) => r.track_id === prev) ? prev : null))
        }
        if (res.message) setSearchError(messageForCode(res.message))
      } catch (err) {
        if (controller.signal.aborted) return
        if (err instanceof GuestError) {
          if (err.code === 'guest_disabled') {
            setAccessDenied(true)
            return
          }
          setSearchError(guestMessage(err.code))
        } else {
          setSearchError('Sunucuya ulaşılamadı. Bağlantınızı kontrol edin.')
        }
      } finally {
        if (!controller.signal.aborted) setSearching(false)
      }
    },
    [],
  )

  // A legacy `?q=` link still works, but it is read once and then removed from the
  // address bar. A visitor who pastes an Apple Music URL was otherwise leaving that URL —
  // which can name an artist's private list — in browser history and in any synced
  // profile, purely by pressing Enter. The query now lives in component state, and is
  // sent only in the request body.
  useEffect(() => {
    const q = params.get('q')
    if (!q) return
    void runSearch(q)
    // Clearing the URL re-runs this effect with no `q`. The search it already started must
    // survive that: aborting here would cancel the very request the link asked for.
    setParams({}, { replace: true })
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [params])

  // Abort an in-flight search when the page unmounts, independent of the URL handling
  // above, so clearing the address bar cannot cancel a request.
  useEffect(() => () => abortRef.current?.abort(), [])

  // The gate can close under an open tab. The queue reports the stable code, so this
  // branches on `guest_disabled` rather than on the wording of a message.
  useEffect(() => {
    if (queue.errorCode === 'guest_disabled') setAccessDenied(true)
  }, [queue.errorCode])

  // A first load against a closed gate never reaches the queue's active path, so the
  // session is established explicitly here and its refusal is what shows the gate.
  useEffect(() => {
    let cancelled = false
    guestApi
      .ensureSession()
      .catch((err) => {
        if (!cancelled && err instanceof GuestError && err.code === 'guest_disabled') {
          setAccessDenied(true)
        }
      })
    return () => {
      cancelled = true
    }
  }, [])

  function submit(e: React.FormEvent) {
    e.preventDefault()
    const q = query.trim()
    if (!q) return
    // Never written to the URL: the search is this tab's business, not the browser's
    // history.
    void runSearch(q)
  }

  async function paste() {
    // Clipboard access is attempted only on this explicit action, never on mount — a page
    // that reads the clipboard unprompted is both blocked and rude.
    try {
      const text = await navigator.clipboard.readText()
      if (text) {
        setQuery(text.trim())
        inputRef.current?.focus()
      }
    } catch {
      // Permission denied: leave the field alone so the OS paste still works.
      inputRef.current?.focus()
    }
  }

  const selectedTrack = useMemo(
    () => results?.find((r) => r.track_id === selected) ?? null,
    [results, selected],
  )

  const activeRequests = queue.requests.filter((r) => r.state === 'queued')
  const readyRequests = queue.requests.filter((r) => r.state === 'ready')

  /**
   * The selected track's current download, if it has one.
   *
   * The sheet's button must reflect reality: a prepared file has to be collected, not
   * requested again. Re-POSTing a ready request returns the same id, so the visitor got
   * nothing and the only working button was the one behind the panel's backdrop.
   */
  const selectedRequest = useMemo(() => {
    if (!selectedTrack) return null
    const mine = queue.requests.filter((r) => r.track_id === selectedTrack.track_id)
    // A ready file is the most useful thing to offer; otherwise the newest active one.
    return mine.find((r) => r.state === 'ready') ?? mine.find((r) => r.state === 'queued') ?? null
  }, [queue.requests, selectedTrack])

  const selectedLocalKey = useMemo(() => {
    const profile = selectedTrack?.profiles[0]
    if (!selectedTrack || !profile) return ''
    return deviceKey(selectedTrack.track_id, profile.profile_id, selectedTrack.revision)
  }, [selectedTrack])

  const selectedSaved = selectedLocalKey !== '' && savedKeys.has(selectedLocalKey)

  /** Start a download for a track: local copy first, otherwise one guest request. */
  async function startDownload(track: GuestTrack) {
    const profile = track.profiles[0]
    if (!profile) return
    const key = deviceKey(track.track_id, profile.profile_id, track.revision)
    setNotice(null)
    setBusyId(track.track_id)

    // 1. A complete local copy is the whole job; asking the server again would be waste.
    if (savedKeys.has(key)) {
      try {
        const file = await getDeviceFile(key)
        if (file) {
          exportLocalFile(file.blob, file.filename)
          setNotice({ tone: 'ok', text: 'Cihazdaki kopya indirildi.' })
          setBusyId(null)
          return
        }
        // The row outlived its bytes (the browser can evict either): treat as absent and
        // fall through to a real request rather than handing back an empty file.
        setSavedKeys((prev) => {
          const next = new Set(prev)
          next.delete(key)
          return next
        })
      } catch {
        /* fall through to a fresh request */
      }
    }

    // 2. Otherwise admit one request.
    //
    // The idempotency key identifies *this attempt*, not the track. A key derived from
    // the track alone looked deterministic and caused a real failure: once the first
    // request expired, every later click replayed its dead record and the visitor could
    // never download that song again. Holding the key in a ref keeps a double click or a
    // retried fetch on one request, while a new deliberate action gets a new key.
    try {
      const ident = `${track.track_id}:${profile.profile_id}:${track.revision}`
      let idem = intentRef.current.get(ident)
      if (!idem) {
        idem = `web:${newIntentID()}`
        intentRef.current.set(ident, idem)
      }
      const created = await guestApi.create(track.track_id, profile.profile_id, idem)
      // The attempt now exists on the server. Releasing the key here means a *later*
      // deliberate download (after the file expired, was cancelled or was removed) asks
      // for a new one instead of replaying this record forever.
      intentRef.current.delete(ident)
      queue.add(created)
    } catch (err) {
      if (err instanceof GuestError && err.code === 'guest_disabled') {
        setAccessDenied(true)
      } else if (err instanceof GuestError) {
        setNotice({ tone: 'err', text: guestMessage(err.code) })
      } else {
        setNotice({ tone: 'err', text: 'İndirme başlatılamadı.' })
      }
    } finally {
      setBusyId(null)
    }
  }

  /** Fetch a ready request and hand it to the device. */
  async function collect(req: GuestRequest) {
    setBusyId(req.request_id)
    setNotice(null)
    const track = results?.find((r) => r.track_id === req.track_id)
    try {
      const outcome: DownloadOutcome = await downloadToDevice(req, track, { keepInBrowser })
      setNotice(noticeFor(outcome))
      if (outcome.kind === 'saved') {
        setSavedKeys((prev) => new Set(prev).add(outcome.key))
        void refreshSaved()
      }
      if (outcome.kind === 'needs_action') {
        // The browser refused to start the download from this gesture. Keep the blob and
        // show a button rather than silently dropping it.
        setNeedsSave({ blob: outcome.blob, filename: outcome.filename })
      }
      void queue.refresh()
    } catch (err) {
      setNotice({
        tone: 'err',
        text: err instanceof GuestError ? guestMessage(err.code) : 'Dosya alınamadı.',
      })
    } finally {
      setBusyId(null)
    }
  }

  const [needsSave, setNeedsSave] = useState<{ blob: Blob; filename: string } | null>(null)

  if (accessDenied) {
    return (
      <div className="pub-main">
        <div className="pub-empty" role="status">
          <strong>Misafir erişimi kapatıldı</strong>
          <p className="small">Devam etmek için giriş yapın.</p>
          <Link className="pub-btn solid" to="/login">
            Giriş yap
          </Link>
        </div>
      </div>
    )
  }

  return (
    <div className="pub-main">
      <div className={`pub-hero${hasQuery ? ' is-searching' : ''}`}>
        {/* The heading stays in both states: a search result page that is suddenly
            untitled reads like a different site. It only gets smaller. */}
        <h1 className="pub-title">Parçanı bul.</h1>
        {!hasQuery && (
          <p className="pub-lede">
            Adıyla arayın ya da bir Apple Music parça bağlantısı yapıştırın. Dosya
            doğrudan bu cihaza iner.
          </p>
        )}
        <form
          className={`pub-search${isLink ? ' is-link' : ''}`}
          role="search"
          onSubmit={submit}
        >
          <span className="search-glyph" aria-hidden="true">
            <IconSearch size={19} />
          </span>
          <input
            ref={inputRef}
            type="search"
            // enterKeyHint gives phone keyboards a search key; no autoFocus, so opening
            // the page does not throw up the keyboard over the result they came for.
            enterKeyHint="search"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            placeholder="Parça, sanatçı veya Apple Music bağlantısı"
            aria-label="Parça ara"
            autoComplete="off"
            autoCapitalize="none"
            spellCheck={false}
          />
          {/* On narrow screens the label collapses but the glyph stays, so the control
              is never an unlabelled empty box. The accessible name is explicit. */}
          <button type="button" className="pub-paste" onClick={paste} aria-label="Panodan yapıştır">
            <IconPaste size={16} />
            <span aria-hidden="true">Yapıştır</span>
          </button>
          <button className="pub-submit" disabled={!query.trim() || searching}>
            {searching ? 'Aranıyor…' : isLink ? 'Parçayı bul' : 'Ara'}
          </button>
        </form>
        {searchError && (
          <div className="pub-error" role="alert">
            <IconAlert size={16} />
            <span>{searchError}</span>
          </div>
        )}
        {notice && (
          <div
            className={`pub-error${notice.tone === 'ok' ? ' is-ok' : ''}`}
            role={notice.tone === 'err' ? 'alert' : 'status'}
            style={
              notice.tone === 'ok'
                ? { background: 'var(--ok-soft)', borderColor: 'color-mix(in srgb, var(--ok) 30%, transparent)' }
                : notice.tone === 'warn'
                  ? { background: 'var(--warn-soft)', borderColor: 'color-mix(in srgb, var(--warn) 30%, transparent)' }
                  : undefined
            }
          >
            <span>{notice.text}</span>
          </div>
        )}
        {needsSave && (
          <div className="pub-error" role="status">
            <span>Tarayıcı indirmeyi kendiliğinden başlatmadı.</span>
            <button
              className="pub-btn solid"
              onClick={() => {
                exportLocalFile(needsSave.blob, needsSave.filename)
                setNeedsSave(null)
              }}
            >
              Dosyayı kaydet
            </button>
          </div>
        )}
      </div>

      {results && results.length > 0 && (
        <div className={`pub-results${selectedTrack ? ' has-selection' : ''}`}>
          <div className="pub-list" role="listbox" aria-label="Arama sonuçları">
            {results.map((r) => {
              const profile = r.profiles[0]
              const key = profile ? deviceKey(r.track_id, profile.profile_id, r.revision) : ''
              return (
                <button
                  key={r.track_id}
                  className="pub-result"
                  role="option"
                  aria-selected={selected === r.track_id}
                  onClick={() => setSelected(r.track_id)}
                >
                  <Cover title={r.title} />
                  <span className="meta">
                    <span className="title">{r.title}</span>
                    <span className="sub">
                      {r.artist}
                      {r.album ? ` · ${r.album}` : ''}
                    </span>
                  </span>
                  <span className="tail">
                    {savedKeys.has(key) && <span className="pub-format">cihazda</span>}
                    {profile?.format && <span className="pub-format">{profile.format}</span>}
                    {r.duration_ms ? (
                      <span className="duration">{clockDuration(r.duration_ms)}</span>
                    ) : null}
                  </span>
                </button>
              )
            })}
          </div>

          {selectedTrack && (
            <>
              <div className="pub-sheet-backdrop" onClick={() => setSelected(null)} aria-hidden="true" />
            <aside
              className="pub-detail"
              aria-label="Seçilen parça"
              aria-modal="true"
              role="dialog"
              onKeyDown={(e) => {
                if (e.key === 'Escape') setSelected(null)
              }}
            >
              <Cover title={selectedTrack.title} />
              <div>
                <h2>{selectedTrack.title}</h2>
                <div className="who">
                  {selectedTrack.artist}
                  {selectedTrack.album ? ` · ${selectedTrack.album}` : ''}
                </div>
              </div>
              <div className="specs">
                {selectedTrack.profiles[0]?.format && (
                  <span>{selectedTrack.profiles[0].format}</span>
                )}
                {selectedTrack.profiles[0]?.bytes ? (
                  <span>{formatBytes(selectedTrack.profiles[0].bytes)}</span>
                ) : null}
                {selectedTrack.duration_ms ? (
                  <span>{clockDuration(selectedTrack.duration_ms)}</span>
                ) : null}
              </div>
              <label className="pub-keep">
                <input
                  type="checkbox"
                  checked={keepInBrowser}
                  onChange={(e) => setKeepInBrowser(e.target.checked)}
                />
                <span>
                  Bu tarayıcıda da sakla
                  <span className="visually-hidden">
                    {' '}
                    — aynı tarayıcıyı kullananlar bu dosyaları görebilir
                  </span>
                </span>
              </label>
              {/* One action, reflecting the track's real state. The previous version always
                  called startDownload, so with a file already prepared the sheet's only
                  button re-requested it and the working collector sat behind the backdrop. */}
              {(() => {
                const busy = busyId !== null
                const clear = (): { label: string; run: () => void; quiet?: boolean } => {
                  if (selectedRequest?.state === 'ready') {
                    return { label: 'Dosyayı al', run: () => void collect(selectedRequest) }
                  }
                  if (selectedRequest?.state === 'queued') {
                    return {
                      label: 'İptal',
                      run: () => void queue.cancel(selectedRequest.request_id),
                      quiet: true,
                    }
                  }
                  if (selectedSaved) {
                    return {
                      label: 'Cihazdan indir',
                      run: () => void startDownload(selectedTrack),
                    }
                  }
                  return { label: 'İndir', run: () => void startDownload(selectedTrack) }
                }
                const action = clear()
                return (
                  <button
                    className={action.quiet ? 'pub-btn quiet sheet-action' : 'primary sheet-action'}
                    disabled={busy}
                    onClick={action.run}
                  >
                    <IconDownload size={16} />
                    {busyId === selectedTrack.track_id ? 'Hazırlanıyor…' : action.label}
                  </button>
                )
              })()}
              {/* A prepared file has a deadline; silence would make an expiring download
                  look like a broken one. */}
              {selectedRequest?.state === 'ready' && selectedRequest.expires_in_seconds ? (
                <p className="small faint sheet-note">
                  Dosya {formatDuration(selectedRequest.expires_in_seconds)} içinde alınmalı.
                </p>
              ) : null}
              {selectedRequest?.state === 'queued' ? (
                <p className="small faint sheet-note">
                  {selectedRequest.queue_position && selectedRequest.queue_position > 0
                    ? `Sırada ${selectedRequest.queue_position}.`
                    : 'Sırada.'}{' '}
                  {selectedRequest.eta_seconds
                    ? `Tahmini ${formatDuration(selectedRequest.eta_seconds)}.`
                    : ''}
                </p>
              ) : null}
              {/* Closing the sheet only dismisses the panel: the download it started keeps
                  running, which is why this is a separate, quiet action. */}
              <button className="pub-btn quiet sheet-close" onClick={() => setSelected(null)}>
                Kapat
              </button>
            </aside>
            </>
          )}
        </div>
      )}

      {/* Before the first search the page has nothing to list, so it says what it does
          instead. This is the product's only chance to explain itself to a visitor who
          arrived from a shared link and has never seen it. Hidden once a search starts:
          the results are more important than the explanation. */}
      {!hasQuery && !results && (
        <div className="pub-start">
          <ol className="pub-steps">
            <li>
              <span className="pub-step-glyph" aria-hidden="true">
                <IconSearch size={17} />
              </span>
              <span>
                <strong>Arayın</strong>
                <span className="small">Parça adı, sanatçı ya da bir Apple Music bağlantısı.</span>
              </span>
            </li>
            <li>
              <span className="pub-step-glyph" aria-hidden="true">
                <IconDownload size={17} />
              </span>
              <span>
                <strong>İndirin</strong>
                <span className="small">Dosya hazır olunca tarayıcınıza iner.</span>
              </span>
            </li>
            <li>
              <span className="pub-step-glyph" aria-hidden="true">
                <IconInbox size={17} />
              </span>
              <span>
                <strong>Bu cihazda kalsın</strong>
                <span className="small">
                  İsterseniz bir kopya bu tarayıcıda saklanır; sonraki indirme sunucuya
                  gitmez.
                </span>
              </span>
            </li>
          </ol>
          <p className="pub-start-note">
            Hesap gerekmez. Yalnızca paylaşıma açılmış parçalar listelenir.
          </p>
        </div>
      )}

      {results && results.length === 0 && !searching && !searchError && (
        <div className="pub-empty" role="status">
          <strong>Parça bulunamadı.</strong>
          <p className="small">Farklı bir terim deneyin ya da bir Apple Music bağlantısı yapıştırın.</p>
        </div>
      )}

      {(activeRequests.length > 0 || readyRequests.length > 0) && (
        <section className="pub-queue" aria-label="İndirmeler">
          <div className="pub-section-head">
            <h2>İndirmeler</h2>
            <Link to="/public/device">Bu cihazda</Link>
          </div>
          {activeRequests.map((req) => (
            <QueueRow
              key={req.request_id}
              req={req}
              busy={busyId === req.request_id}
              onCancel={() => void queue.cancel(req.request_id)}
              onCollect={() => void collect(req)}
            />
          ))}
          {readyRequests.map((req) => (
            <QueueRow
              key={req.request_id}
              req={req}
              busy={busyId === req.request_id}
              onCancel={() => void queue.cancel(req.request_id)}
              onCollect={() => void collect(req)}
            />
          ))}
        </section>
      )}
    </div>
  )
}

function QueueRow({
  req,
  busy,
  onCancel,
  onCollect,
}: {
  req: GuestRequest
  busy: boolean
  onCancel: () => void
  onCollect: () => void
}) {
  const ready = req.state === 'ready'
  const position = req.queue_position
  const eta = req.eta_seconds
  return (
    <div className="pub-item">
      <Cover title={req.title ?? '…'} />
      <div className="meta">
        <span className="title">{req.title ?? 'Hazırlanıyor'}</span>
        <span className="sub">
          {ready
            ? `${req.profile ?? ''}${req.file ? ` · ${formatBytes(req.file.bytes)}` : ''}`
            : position && position > 1
              ? `Sıran ${position}${eta ? ` · ${formatDuration(eta)}` : ''}`
              : eta
                ? `Hazırlanıyor · ${formatDuration(eta)}`
                : 'Hazırlanıyor…'}
        </span>
        {ready && req.expires_in_seconds !== undefined && req.expires_in_seconds > 0 && (
          <span className="sub">
            {formatDuration(req.expires_in_seconds)} içinde alınmalı
          </span>
        )}
      </div>
      <div className="actions">
        {ready ? (
          <button className="pub-btn solid" onClick={onCollect} disabled={busy}>
            {busy ? 'İndiriliyor…' : 'İndir'}
          </button>
        ) : (
          <button className="pub-btn quiet" onClick={onCancel}>
            İptal
          </button>
        )}
      </div>
    </div>
  )
}

function noticeFor(outcome: DownloadOutcome): Notice {
  switch (outcome.kind) {
    case 'saved':
      return { tone: 'ok', text: 'Dosya indirildi ve bu cihazda saklandı.' }
    case 'downloaded_not_saved':
      return { tone: 'warn', text: outcome.message }
    case 'queued':
      return { tone: 'ok', text: 'İndirme sıraya alındı.' }
    case 'needs_action':
      return { tone: 'warn', text: 'Dosya hazır. Kaydetmek için düğmeye basın.' }
    case 'error':
      return { tone: 'err', text: outcome.message }
  }
}

/**
 * A fresh idempotency key for one download attempt.
 *
 * It must not derive from the track: a track-derived key tied every future download of
 * that song to the first request's record, so once that record expired the visitor could
 * never obtain the file again. Randomness per attempt keeps retries of *this* attempt on
 * one request without freezing the track forever.
 */
function newIntentID(): string {
  try {
    return crypto.randomUUID()
  } catch {
    // Secure context is required for randomUUID; fall back rather than throw in a click.
    return `${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 10)}`
  }
}

function messageForCode(code: string): string {
  switch (code) {
    case 'link_not_available':
      return 'Bu bağlantı için indirilebilir bir parça bulunamadı.'
    case 'single_track_link_required':
      return 'Tek bir Apple Music parça bağlantısı yapıştırın.'
    default:
      return guestMessage(code)
  }
}

function readKeepPreference(): boolean {
  try {
    return localStorage.getItem('amdl-guest-keep') !== '0'
  } catch {
    return true
  }
}
