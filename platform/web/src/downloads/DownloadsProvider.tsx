import { createContext, useCallback, useContext, useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { ApiError } from '../api/client'
import { GuestError } from '../api/guest'
import { notify, warn } from '../components/notify'
import { formatBytes } from '../components/ui'
import { explain, type Backend, type Remote, type Wanted } from './backends'
import {
  DeviceStorageError,
  MAX_DEVICE_BYTES,
  askToKeep,
  deviceKey,
  estimateFits,
  exportBlob,
  get as readFile,
  list as listFiles,
  onLibraryChanged,
  save,
  type DeviceFileMeta,
} from './deviceLibrary'
import { fetchFile, handToBrowser } from './transfer'

/** A request as this tab sees it: what the server says, plus the transfer happening here. */
export interface Download extends Omit<Remote, 'phase'> {
  /** `handed_off`: the browser's own download manager has it, out of this page's sight. */
  stage: 'queued' | 'preparing' | 'ready' | 'connecting' | 'receiving' | 'saving' | 'done' | 'handed_off' | 'failed'
  /** Bytes on this device so far; `bytes` is the whole, when known. */
  received?: number
  /** Why it failed. */
  problem?: string
  /** What else there is to know about a finished one. */
  note?: string
  /** Hand the file over once more: a browser can refuse a download no click started, silently. */
  again?: () => void
}

interface Downloads {
  items: Download[]
  /** Track ids whose request is on its way to the server. */
  asking: ReadonlySet<string>
  /** Guest access was closed, possibly while the page was open. */
  closed: boolean
  keep: boolean
  setKeep: (keep: boolean) => void
  /** Ask for a track. The file then comes down by itself when it is ready. */
  start: (wanted: Wanted) => Promise<void>
  /** Fetch a file that is already prepared. */
  collect: (item: Remote | Download) => Promise<void>
  cancel: (item: Pick<Download, 'id'>) => Promise<void>
  dismiss: (id: string) => void
  forTrack: (trackId: string) => Download | undefined
  /** The copy this browser holds of a file, if it is the same one. */
  saved: (wanted: Wanted) => DeviceFileMeta | undefined
  /** Tracks whose own button is on the page, so nothing else has to report on them. */
  shown: ReadonlySet<string>
  /** Announce such a button; the returned function takes it back. */
  show: (trackId: string) => () => void
  /** Hand a kept copy to the downloads folder, without the server. */
  exportSaved: (key: string) => Promise<boolean>
}

const Context = createContext<Downloads | null>(null)

export function useDownloads(): Downloads {
  const ctx = useContext(Context)
  if (!ctx) throw new Error('useDownloads must be used within DownloadsProvider')
  return ctx
}

/**
 * Up to this size a file passes through the page, so its progress can be shown and it can be
 * saved again if the browser swallowed the download: the server deletes its copy once it has
 * been fetched. A larger one that will not be kept here goes straight to the disk.
 */
const THROUGH_PAGE = 200 * 1024 * 1024

/** How often to look while everything left is held back: that can last for hours. */
const HELD_POLL = 10_000

const KEEP = 'amdl-guest-keep'
const MINE = 'amdl-collect'

function readKeep(): boolean {
  try {
    return localStorage.getItem(KEEP) === '1'
  } catch {
    return false
  }
}

// Which requests this tab started. Only these come down by themselves: opening the site in a
// second tab must not start a download nobody there asked for. Kept for the tab's life, so a
// reload while waiting does not lose the file.
function readMine(): Set<string> {
  try {
    return new Set(JSON.parse(sessionStorage.getItem(MINE) ?? '[]') as string[])
  } catch {
    return new Set()
  }
}

function writeMine(mine: Set<string>) {
  try {
    sessionStorage.setItem(MINE, JSON.stringify([...mine]))
  } catch {
    /* the set in memory still applies */
  }
}

/**
 * A key for one attempt. It must not derive from the track: once such a record expired,
 * every later request for that song would replay it and the song could never be had again.
 */
function newAttempt(): string {
  // randomUUID needs a secure context, and a home server is often opened over plain HTTP.
  const id = crypto.randomUUID?.() ?? `${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 12)}`
  return `web:${id}`
}

export function DownloadsProvider({ backend, children }: { backend: Backend; children: ReactNode }) {
  const [remote, setRemote] = useState<Remote[]>([])
  const [local, setLocal] = useState<ReadonlyMap<string, Download>>(new Map())
  const [asking, setAsking] = useState<ReadonlySet<string>>(new Set())
  const [files, setFiles] = useState<DeviceFileMeta[]>([])
  const [closed, setClosed] = useState(false)
  const [keep, setKeepState] = useState(readKeep)
  const [shown, setShown] = useState<ReadonlySet<string>>(new Set())

  const mine = useRef<Set<string>>(null as never)
  mine.current ??= readMine()
  const keepRef = useRef(keep)
  keepRef.current = keep
  const shownRef = useRef(shown)
  shownRef.current = shown
  const filesRef = useRef(files)
  filesRef.current = files
  const attempts = useRef(new Map<string, string>())
  const transfers = useRef(new Map<string, AbortController>())
  // Keep recently completed downloads in memory for this tab so flipping
  // "Bu tarayıcıda da sakla" ON *after* a download still saves them immediately
  // without asking the server again.
  const recentBlobs = useRef(new Map<string, { item: Remote | Download; blob: Blob; filename: string; saved: boolean }>())

  const patch = useCallback((id: string, next: Download | null) => {
    setLocal((prev) => {
      const map = new Map(prev)
      if (next) map.set(id, next)
      else map.delete(id)
      return map
    })
  }, [])

  const forget = useCallback((id: string) => {
    mine.current.delete(id)
    writeMine(mine.current)
  }, [])

  const rememberBlob = useCallback((item: Remote | Download, blob: Blob, filename: string, saved: boolean) => {
    const map = recentBlobs.current
    map.delete(item.trackId)
    map.set(item.trackId, { item, blob, filename, saved })
    // Bound in-memory audio blobs to the 5 most recent downloads in this tab.
    while (map.size > 5) {
      const oldest = map.keys().next().value
      if (oldest === undefined) break
      map.delete(oldest)
    }
  }, [])

  const setKeep = useCallback(
    (next: boolean) => {
      keepRef.current = next
      setKeepState(next)
      try {
        localStorage.setItem(KEEP, next ? '1' : '0')
      } catch {
        /* the choice still applies for this visit */
      }
      if (!next) return
      void askToKeep()
      // Retroactively save any recently downloaded track from this tab that is not in IndexedDB yet.
      const candidates = [...recentBlobs.current.values()].filter((entry) => {
        if (entry.saved && filesRef.current.some((f) => f.trackId === entry.item.trackId && f.profileId === entry.item.profileId)) {
          return false
        }
        // Prefer tracks currently on screen when present; otherwise save all unsaved recent downloads.
        return shownRef.current.size === 0 || shownRef.current.has(entry.item.trackId) || !entry.saved
      })
      for (const entry of candidates) {
        entry.saved = true
        void store(entry.item, entry.blob, entry.filename).then((note) => {
          if (note) {
            entry.saved = false
            warn(`${entry.item.title} kaydedilemedi`, { description: note })
          } else {
            notify(`${entry.item.title} bu tarayıcıya kaydedildi`)
          }
        })
      }
    },
    [],
  )

  const show = useCallback((trackId: string) => {
    setShown((prev) => new Set(prev).add(trackId))
    return () =>
      setShown((prev) => {
        const next = new Set(prev)
        next.delete(trackId)
        return next
      })
  }, [])

  // -- what this browser holds ------------------------------------------------

  useEffect(() => {
    const read = () => void listFiles().then(setFiles, () => setFiles([]))
    read()
    return onLibraryChanged(read)
  }, [])

  const exportSaved = useCallback(async (key: string) => {
    const file = await readFile(key).catch(() => null)
    return file !== null && exportBlob(file.blob, file.filename)
  }, [])

  // -- what the server is preparing --------------------------------------------

  const looking = useRef(false)
  const refresh = useCallback(async () => {
    if (looking.current) return
    looking.current = true
    try {
      setRemote(await backend.list())
    } catch (err) {
      // A dropped connection keeps the last list rather than blanking it.
      if (err instanceof GuestError && err.code === 'guest_disabled') setClosed(true)
    } finally {
      looking.current = false
    }
  }, [backend])

  // Depends on a boolean, not on the list: a new list must not re-arm the timer, or every
  // answer would cause the next question.
  const pending = remote.filter((r) => r.phase === 'queued' || r.phase === 'preparing')
  const waiting = pending.length > 0
  const pace = pending.every((r) => r.held) ? HELD_POLL : backend.pollMs
  useEffect(() => {
    if (closed) return
    void refresh()
    const stop = backend.watch?.(() => void refresh())
    const onVisible = () => {
      if (!document.hidden) void refresh()
    }
    document.addEventListener('visibilitychange', onVisible)
    return () => {
      stop?.()
      document.removeEventListener('visibilitychange', onVisible)
    }
  }, [backend, closed, refresh])

  useEffect(() => {
    if (!waiting || closed) return
    let timer = 0
    const arm = () => {
      // A phone in a pocket asks far less often.
      timer = window.setTimeout(() => void refresh().then(arm), document.hidden ? 20_000 : pace)
    }
    arm()
    return () => window.clearTimeout(timer)
  }, [waiting, closed, pace, refresh])

  // -- getting the file --------------------------------------------------------

  const collect = useCallback(
    async (item: Remote | Download) => {
      if (transfers.current.has(item.id)) return
      const abort = new AbortController()
      transfers.current.set(item.id, abort)
      const { id } = item
      // Nothing of an earlier attempt, or of the server's own progress, belongs to this one.
      const base: Download = {
        ...item,
        stage: 'connecting',
        progress: undefined,
        received: undefined,
        problem: undefined,
        note: undefined,
        again: undefined,
      }
      patch(id, base)
      try {
        const size = item.bytes ?? 0
        const { url } = await backend.grant(id)
        // Cancelled while the grant was on its way.
        if (abort.signal.aborted) {
          patch(id, null)
          return
        }

        if (size > THROUGH_PAGE && (!keepRef.current || size > MAX_DEVICE_BYTES)) {
          handToBrowser(url)
          forget(id)
          patch(id, { ...base, stage: 'handed_off' })
          return
        }

        let shown = 0
        const { blob, filename } = await fetchFile(
          url,
          (received, total) => {
            // Ten steps a second is as smooth as the eye needs; every chunk would redraw the page.
            const now = performance.now()
            if (now - shown < 100 && received !== total) return
            shown = now
            patch(id, { ...base, stage: 'receiving', received, bytes: total || size || undefined })
          },
          abort.signal,
        )

        // The person's copy first: keeping one here as well must not hold it back.
        exportBlob(blob, filename)
        forget(id)
        const again = () => void exportBlob(blob, filename)
        const whole: Download = { ...base, stage: 'done', received: blob.size, bytes: blob.size, again }
        const wantsKeep = keepRef.current
        if (wantsKeep) patch(id, { ...whole, stage: 'saving' })
        const note = wantsKeep ? await store(item, blob, filename) : undefined
        rememberBlob(item, blob, filename, wantsKeep && !note)
        patch(id, { ...whole, note })
      } catch (err) {
        forget(id)
        if (abort.signal.aborted) {
          patch(id, null)
          return
        }
        patch(id, { ...base, stage: 'failed', problem: explain(err) })
      } finally {
        transfers.current.delete(id)
        void refresh()
      }
    },
    [backend, forget, patch, refresh, rememberBlob],
  )

  // The file comes down by itself, in the tab that asked for it.
  useEffect(() => {
    for (const r of remote) {
      if (!mine.current.has(r.id)) continue
      if (r.phase === 'ready') void collect(r)
      else if (r.phase === 'failed') {
        forget(r.id)
        patch(r.id, { ...r, stage: 'failed', problem: 'Dosya hazırlanamadı. Yeniden deneyebilirsiniz.' })
      }
    }
  }, [remote, collect, forget, patch])

  // A finished row stays long enough to save the file again, and has then said it all.
  useEffect(() => {
    const done = [...local.values()].filter((d) => d.stage === 'done' || d.stage === 'handed_off')
    if (done.length === 0) return
    const timer = window.setTimeout(() => done.forEach((d) => patch(d.id, null)), 12_000)
    return () => window.clearTimeout(timer)
  }, [local, patch])

  const start = useCallback(
    async (wanted: Wanted) => {
      const ident = `${wanted.trackId}:${wanted.profileId}`
      // A double click, or a retry after a dropped connection, is the same attempt.
      const attempt = attempts.current.get(ident) ?? newAttempt()
      attempts.current.set(ident, attempt)
      if (keepRef.current) void askToKeep()
      setAsking((prev) => new Set(prev).add(wanted.trackId))
      try {
        const made = await backend.create(wanted, attempt)
        attempts.current.delete(ident)
        mine.current.add(made.id)
        writeMine(mine.current)
        setLocal((prev) => {
          // An earlier failure of the same track is over.
          const map = new Map(prev)
          for (const d of prev.values()) if (d.trackId === wanted.trackId) map.delete(d.id)
          return map
        })
        setRemote((prev) => [{ ...wanted, ...made }, ...prev.filter((r) => r.id !== made.id)])
      } catch (err) {
        if (err instanceof GuestError && err.code === 'guest_disabled') setClosed(true)
        // The server answered, so the next press is a new attempt.
        if (err instanceof GuestError || err instanceof ApiError) attempts.current.delete(ident)
        warn(`${wanted.title} istenemedi`, { description: explain(err) })
      } finally {
        setAsking((prev) => {
          const next = new Set(prev)
          next.delete(wanted.trackId)
          return next
        })
      }
    },
    [backend],
  )

  const cancel = useCallback(
    async ({ id }: Pick<Download, 'id'>) => {
      forget(id)
      transfers.current.get(id)?.abort()
      setRemote((prev) => prev.filter((r) => r.id !== id))
      await backend.cancel(id).catch((err: unknown) => warn('İptal edilemedi', { description: explain(err) }))
      void refresh()
    },
    [backend, forget, refresh],
  )

  const dismiss = useCallback((id: string) => patch(id, null), [patch])

  const items = useMemo(() => {
    const list: Download[] = [...local.values()]
    for (const r of remote) {
      if (local.has(r.id) || r.phase === 'gone' || r.phase === 'failed') continue
      // A member's prepared files are on their own page; here is what this tab is doing.
      if (r.phase === 'ready' && backend.kind === 'member' && !mine.current.has(r.id)) continue
      // One this tab is about to fetch is already connecting: no frame in between.
      list.push({ ...r, stage: r.phase === 'ready' && mine.current.has(r.id) ? 'connecting' : r.phase })
    }
    return list
  }, [local, remote, backend])

  const value = useMemo<Downloads>(
    () => ({
      items,
      asking,
      closed,
      keep,
      setKeep,
      start,
      collect,
      cancel,
      dismiss,
      exportSaved,
      forTrack: (trackId) => items.find((d) => d.trackId === trackId),
      saved: (wanted) =>
        files.find((f) => {
          if (f.trackId !== wanted.trackId || f.profileId !== wanted.profileId) return false
          // A visitor is told the exact version. A member is not, so the size decides, where
          // the server still has the file to compare with.
          if (backend.kind === 'guest') return wanted.revision !== undefined && f.revision === wanted.revision
          return wanted.bytes === undefined || f.bytes === wanted.bytes
        }),
      shown,
      show,
    }),
    [backend, items, asking, closed, keep, setKeep, start, collect, cancel, dismiss, exportSaved, files, shown, show],
  )

  return <Context.Provider value={value}>{children}</Context.Provider>
}

/** Fetch same-origin cover artwork once as a data URL so "Bu cihazda" shows art offline. */
async function fetchArtworkDataUrl(url?: string): Promise<string | undefined> {
  if (!url || !url.startsWith('/')) return undefined
  try {
    const res = await fetch(url, { credentials: 'same-origin' })
    if (!res.ok) return undefined
    const img = await res.blob()
    if (!img.size || img.size > 1_000_000 || !img.type.startsWith('image/')) return undefined
    return await new Promise<string | undefined>((resolve) => {
      const reader = new FileReader()
      reader.onload = () => resolve(typeof reader.result === 'string' ? reader.result : undefined)
      reader.onerror = () => resolve(undefined)
      reader.readAsDataURL(img)
    })
  } catch {
    return undefined
  }
}

/** Keep a copy in this browser. A failure is a sentence to show, never a lost download. */
async function store(item: Remote | Download, blob: Blob, filename: string): Promise<string | undefined> {
  const revision = item.revision || 'member'
  try {
    if (!(await estimateFits(blob.size))) {
      return `Tarayıcıda ${formatBytes(blob.size)} yer kalmadı; dosya yalnızca indirildi.`
    }
    const artworkDataUrl = await fetchArtworkDataUrl(item.artworkUrl)
    await save(
      {
        key: deviceKey(item.trackId, item.profileId, revision),
        trackId: item.trackId,
        profileId: item.profileId,
        revision,
        title: item.title,
        artist: item.artist,
        album: item.album,
        format: item.format ?? filename.split('.').pop()?.toUpperCase(),
        artworkDataUrl,
        artworkUrl: item.artworkUrl,
        mime: blob.type,
        filename,
        bytes: blob.size,
        sha256: item.sha256,
        savedAt: new Date().toISOString(),
      },
      blob,
    )
    return undefined
  } catch (err) {
    const why = err instanceof DeviceStorageError ? err.message : 'Dosya tarayıcıda saklanamadı.'
    return `${why} Dosya yalnızca indirildi.`
  }
}
