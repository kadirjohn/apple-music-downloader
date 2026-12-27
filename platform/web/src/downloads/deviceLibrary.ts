// The browser's own copy of what a person downloaded, signed in or not.
//
// The database keeps its first name, `amdl-guest-v1`, because it holds files people already
// saved: renaming it would silently empty their shelf.
//
// This is a real archive, not a cache of URLs: the media bytes live as a Blob in
// IndexedDB, so "Bu cihazda" can hand the file back with the network unplugged and no
// server round trip. The rules that keep it honest:
//
//   - A record is only ever listed after its write transaction committed. A half-written
//     or aborted entry must never look like a saved file.
//   - Metadata and Blob are written in *one* transaction, so a record can never point at
//     a missing blob.
//   - Nothing here holds a URL, a token, a grant or a pasted link. The identity key is
//     track + profile + the server's opaque revision.
//   - Only files under a size cap are stored. A larger file is downloaded normally; the
//     cap never blocks a download.

const DB_NAME = 'amdl-guest-v1'
const DB_VERSION = 1
const META = 'files'
const BLOBS = 'blobs'

/** Per-file ceiling for the browser copy. Bigger files still download to the device. */
export const MAX_DEVICE_BYTES = 512 * 1024 * 1024

const CACHE_LIMIT_KEY = 'amdl-device-cache-limit'

/** User-selectable browser cache limits (0 = follow the browser's own quota). */
export const CACHE_LIMIT_PRESETS = [
  { bytes: 256 * 1024 * 1024, label: '256 MB' },
  { bytes: 512 * 1024 * 1024, label: '512 MB' },
  { bytes: 1024 * 1024 * 1024, label: '1 GB' },
  { bytes: 2 * 1024 * 1024 * 1024, label: '2 GB' },
  { bytes: 0, label: 'Otomatik' },
] as const

export function getCacheLimit(): number {
  try {
    const raw = localStorage.getItem(CACHE_LIMIT_KEY)
    if (!raw) return 0
    const n = Number(raw)
    return Number.isFinite(n) && n >= 0 ? n : 0
  } catch {
    return 0
  }
}

export function setCacheLimit(bytes: number): void {
  try {
    if (bytes <= 0) localStorage.removeItem(CACHE_LIMIT_KEY)
    else localStorage.setItem(CACHE_LIMIT_KEY, String(bytes))
  } catch {
    /* ignore restricted storage */
  }
  broadcast()
}

export interface DeviceFileMeta {
  /** `trackId:profileId:revision` — the only identity a local copy has. */
  key: string
  trackId: string
  profileId: string
  revision: string
  title: string
  artist: string
  album?: string
  format?: string
  /** Inline cover stored at download time so "Bu cihazda" shows album art offline too. */
  artworkDataUrl?: string
  /** Same-origin artwork endpoint fallback when online. */
  artworkUrl?: string
  mime: string
  filename: string
  bytes: number
  /** Server-provided hash, when reported, so a re-download can be verified. */
  sha256?: string
  savedAt: string
}

export interface DeviceFile extends DeviceFileMeta {
  blob: Blob
}

/** Why storage could not be used; the page turns this into a visible explanation. */
export type StorageProblem =
  | 'unavailable' | 'denied' | 'quota' | 'too_large'
  | 'blocked' | 'unknown'

export class DeviceStorageError extends Error {
  readonly problem: StorageProblem
  constructor(problem: StorageProblem, message: string) {
    super(message)
    this.problem = problem
  }
}

export function deviceKey(trackId: string, profileId: string, revision: string): string {
  return `${trackId}:${profileId}:${revision}`
}

let dbPromise: Promise<IDBDatabase> | null = null

function openDb(): Promise<IDBDatabase> {
  if (dbPromise) return dbPromise
  dbPromise = new Promise((resolve, reject) => {
    if (typeof indexedDB === 'undefined') {
      reject(new DeviceStorageError('unavailable', 'Tarayıcı bu sitede yerel depolamaya izin vermiyor.'))
      return
    }
    let req: IDBOpenDBRequest
    try {
      req = indexedDB.open(DB_NAME, DB_VERSION)
    } catch (err) {
      reject(new DeviceStorageError('denied', String(err)))
      return
    }
    req.onupgradeneeded = () => {
      const db = req.result
      if (!db.objectStoreNames.contains(META)) {
        const store = db.createObjectStore(META, { keyPath: 'key' })
        store.createIndex('savedAt', 'savedAt')
      }
      if (!db.objectStoreNames.contains(BLOBS)) {
        db.createObjectStore(BLOBS)
      }
    }
    req.onsuccess = () => {
      const db = req.result
      // An upgrade in another tab blocks this one; surface it instead of hanging.
      db.onversionchange = () => {
        db.close()
        dbPromise = null
      }
      resolve(db)
    }
    req.onerror = () => reject(mapError(req.error))
    // A second tab holding an older version blocks the open indefinitely; report it.
    req.onblocked = () => reject(new DeviceStorageError('blocked', 'Başka bir sekmede açık olan sayfayı kapatın.'))
  })
  return dbPromise
}

function mapError(err: DOMException | null): DeviceStorageError {
  if (!err) return new DeviceStorageError('unknown', 'Bilinmeyen depolama hatası.')
  if (err.name === 'QuotaExceededError') {
    return new DeviceStorageError('quota', 'Tarayıcıda yer kalmadı.')
  }
  if (err.name === 'SecurityError') {
    return new DeviceStorageError('denied', 'Tarayıcı depolamaya izin vermedi.')
  }
  if (err.name === 'InvalidStateError' || err.name === 'VersionError') {
    return new DeviceStorageError('blocked', 'Depolama şu anda açılamıyor.')
  }
  return new DeviceStorageError('unknown', err.message || 'Depolama hatası.')
}

/**
 * Estimate whether a file will fit, without consuming anything. This is a hint only: the
 * server's byte count is authoritative and a write can still fail, so the caller must
 * handle `quota` from `save` too.
 */
export async function estimateFits(bytes: number): Promise<boolean> {
  const customLimit = getCacheLimit()
  if (customLimit > 0) {
    try {
      const existing = await list()
      const used = existing.reduce((sum, f) => sum + (f.bytes || 0), 0)
      if (used + bytes > customLimit) return false
    } catch {
      /* fall through to browser estimate */
    }
  }
  if (typeof navigator === 'undefined' || !navigator.storage?.estimate) return true
  try {
    const { quota, usage } = await navigator.storage.estimate()
    if (!quota || usage === undefined) return true
    // Leave headroom: the estimate is coarse and a browser needs room for its own work.
    return bytes < quota - usage - 8 * 1024 * 1024
  } catch {
    return true
  }
}

/** How full this site's share of the disk is, when the browser says. */
export async function space(): Promise<{ used: number; quota: number } | null> {
  try {
    const { quota, usage } = await navigator.storage.estimate()
    return quota && usage !== undefined ? { used: usage, quota } : null
  } catch {
    return null
  }
}

/**
 * Ask the browser not to clear this site's files when the disk runs low. Without it a saved
 * song can disappear on its own. A refusal changes nothing else, so it is not reported.
 */
export async function askToKeep(): Promise<boolean> {
  try {
    return (await navigator.storage.persisted()) || (await navigator.storage.persist())
  } catch {
    return false
  }
}

/**
 * Save metadata and bytes atomically. Resolves only after the transaction committed.
 *
 * An older revision of the same track and quality is replaced in the same transaction: the
 * server would no longer hand it out, and two rows for one song read as a mistake.
 */
export async function save(meta: DeviceFileMeta, blob: Blob): Promise<void> {
  if (meta.bytes > MAX_DEVICE_BYTES) {
    throw new DeviceStorageError('too_large', 'Dosya tarayıcıda saklanamayacak kadar büyük.')
  }
  const db = await openDb()
  await new Promise<void>((resolve, reject) => {
    let tx: IDBTransaction
    try {
      tx = db.transaction([META, BLOBS], 'readwrite')
    } catch (err) {
      reject(mapError(err as DOMException))
      return
    }
    tx.oncomplete = () => resolve()
    tx.onerror = () => reject(mapError(tx.error))
    tx.onabort = () => {
      // An abort means the record was not written: the previous copy is untouched.
      reject(mapError(tx.error))
    }
    const files = tx.objectStore(META)
    const blobs = tx.objectStore(BLOBS)
    files.put(meta)
    blobs.put(blob, meta.key)
    files.getAll().onsuccess = (e) => {
      for (const old of (e.target as IDBRequest<DeviceFileMeta[]>).result) {
        if (old.key !== meta.key && old.trackId === meta.trackId && old.profileId === meta.profileId) {
          files.delete(old.key)
          blobs.delete(old.key)
        }
      }
    }
  })
  broadcast()
}

/** All saved file metadata, newest first. Never loads blobs. */
export async function list(): Promise<DeviceFileMeta[]> {
  const db = await openDb()
  return await new Promise((resolve, reject) => {
    const tx = db.transaction(META, 'readonly')
    const req = tx.objectStore(META).getAll()
    req.onsuccess = () => {
      const rows = (req.result ?? []) as DeviceFileMeta[]
      rows.sort((a, b) => b.savedAt.localeCompare(a.savedAt))
      resolve(rows)
    }
    req.onerror = () => reject(mapError(req.error))
  })
}

/** Load one file's bytes, or null when the row or blob is missing. */
export async function get(key: string): Promise<DeviceFile | null> {
  const db = await openDb()
  return await new Promise((resolve, reject) => {
    const tx = db.transaction([META, BLOBS], 'readonly')
    let meta: DeviceFileMeta | undefined
    let blob: Blob | undefined
    tx.objectStore(META).get(key).onsuccess = (e) => {
      meta = (e.target as IDBRequest).result as DeviceFileMeta | undefined
    }
    tx.objectStore(BLOBS).get(key).onsuccess = (e) => {
      blob = (e.target as IDBRequest).result as Blob | undefined
    }
    tx.oncomplete = () => {
      // A row without bytes is a broken record: report it as absent rather than handing
      // back an empty file.
      if (!meta || !blob) {
        resolve(null)
        return
      }
      resolve({ ...meta, blob })
    }
    tx.onerror = () => reject(mapError(tx.error))
  })
}

/** Remove one file. Both stores are deleted in the same transaction. */
export async function remove(key: string): Promise<void> {
  const db = await openDb()
  await new Promise<void>((resolve, reject) => {
    const tx = db.transaction([META, BLOBS], 'readwrite')
    tx.oncomplete = () => resolve()
    tx.onerror = () => reject(mapError(tx.error))
    tx.objectStore(META).delete(key)
    tx.objectStore(BLOBS).delete(key)
  })
  broadcast()
}

/** Remove everything this app stored. Nothing outside it is touched. */
export async function clear(): Promise<void> {
  const db = await openDb()
  await new Promise<void>((resolve, reject) => {
    const tx = db.transaction([META, BLOBS], 'readwrite')
    tx.oncomplete = () => resolve()
    tx.onerror = () => reject(mapError(tx.error))
    tx.objectStore(META).clear()
    tx.objectStore(BLOBS).clear()
  })
  broadcast()
}

/**
 * Hand a Blob to the browser's download machinery. The object URL is released as soon as
 * the click has been dispatched, so a long session does not accumulate them.
 *
 * Returning false means the browser refused to start the download (no user activation,
 * or a blocked download); the caller should offer a visible button rather than assume
 * the file arrived.
 */
export function exportBlob(blob: Blob, filename: string): boolean {
  const url = URL.createObjectURL(blob)
  try {
    const a = document.createElement('a')
    a.href = url
    a.download = filename
    a.rel = 'noopener'
    document.body.appendChild(a)
    a.click()
    a.remove()
    return true
  } catch {
    return false
  } finally {
    // Revoking immediately can cancel the download in some browsers; a short delay is
    // enough for the navigation to start while still bounding the number of live URLs.
    setTimeout(() => URL.revokeObjectURL(url), 30_000)
  }
}

const CHANNEL = 'amdl-guest-library'

/**
 * Notify every list of these files, in this tab and in others, that the library changed.
 * (A channel does not hear itself, but the subscribers below listen on channels of their own.)
 */
function broadcast(): void {
  try {
    const bc = new BroadcastChannel(CHANNEL)
    bc.postMessage({ type: 'changed' })
    bc.close()
  } catch {
    /* BroadcastChannel is unavailable; focus-based refresh still applies */
  }
}

/** Subscribe to library changes from any tab. Returns an unsubscribe function. */
export function onLibraryChanged(fn: () => void): () => void {
  let bc: BroadcastChannel | null = null
  try {
    bc = new BroadcastChannel(CHANNEL)
    bc.onmessage = () => fn()
  } catch {
    bc = null
  }
  const onFocus = () => fn()
  window.addEventListener('focus', onFocus)
  return () => {
    window.removeEventListener('focus', onFocus)
    bc?.close()
  }
}
