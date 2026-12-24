import { GuestError, guestApi, guestMessage, type GuestRequest, type GuestTrack } from '../api/guest'
import {
  DeviceStorageError,
  MAX_DEVICE_BYTES,
  deviceKey,
  estimateFits,
  exportBlob,
  save,
  type DeviceFileMeta,
  type StorageProblem,
} from './deviceLibrary'

/** What the page should tell the visitor after it asked for a file. */
export type DownloadOutcome =
  | { kind: 'saved'; key: string; bytes: number }
  | { kind: 'downloaded_not_saved'; reason: StorageProblem; message: string }
  | { kind: 'queued'; requestId: string }
  | { kind: 'needs_action'; blob: Blob; filename: string }
  | { kind: 'error'; code: string; message: string }

export interface DownloadOptions {
  /** The visitor's "also keep a copy in this browser" switch. */
  keepInBrowser: boolean
  /** Progress in bytes, when the browser reports a length. */
  onProgress?: (received: number, total: number) => void
  signal?: AbortSignal
}

/**
 * Decide *before* spending the file whether this browser can keep a copy.
 *
 * The one authoritative GET is what we get either way, so the decision is not "download
 * twice"; it is "do we have somewhere to put it". If we do not, the blob goes straight to
 * the browser's download machinery instead of into IndexedDB.
 */
export async function downloadToDevice(
  req: GuestRequest,
  track: GuestTrack | undefined,
  opts: DownloadOptions,
): Promise<DownloadOutcome> {
  const bytes = req.file?.bytes ?? 0
  const profile = track?.profiles.find((p) => p.profile_id === req.profile_id)
  const revision = req.revision ?? track?.revision ?? ''
  const key = revision && req.profile_id
    ? deviceKey(req.track_id, req.profile_id, revision)
    : ''

  let storageReason: { problem: StorageProblem; message: string } | null = null
  if (opts.keepInBrowser) {
    if (!key) {
      storageReason = { problem: 'unknown', message: 'Bu dosya için tarayıcı kaydı oluşturulamadı.' }
    } else if (bytes > MAX_DEVICE_BYTES) {
      storageReason = { problem: 'too_large', message: 'Dosya tarayıcıda saklanamayacak kadar büyük.' }
    } else if (!(await estimateFits(bytes))) {
      storageReason = { problem: 'quota', message: 'Tarayıcıda yer kalmadı.' }
    }
  }

  // A file this browser will not keep should not be held in memory either. Fetching it
  // into a Blob and then handing the Blob to the download manager meant a large track was
  // streamed twice and occupied a second copy in RAM for no benefit. In that case the
  // browser is pointed at the download URL and streams it straight to disk.
  //
  // Only when there is nothing to store: a file that *is* kept still needs one read, so it
  // stays a single GET producing a single Blob.
  if (storageReason || !opts.keepInBrowser) {
    const direct = await guestApi.downloadDirect(req.request_id, opts.onProgress, opts.signal)
    switch (direct.kind) {
      case 'started':
        return {
          kind: 'downloaded_not_saved',
          reason: storageReason?.problem ?? 'unavailable',
          message: storageReason?.message ?? 'Dosya cihazınıza indirildi.',
        }
      case 'too_large':
        // The browser refused a direct download (very large file or a blocked gesture):
        // fall back to the buffered path below, which still delivers the bytes.
        break
      case 'error':
        return { kind: 'error', code: direct.code, message: guestMessage(direct.code) }
    }
  }

  let blob: Blob
  let filename: string
  try {
    const got = await guestApi.download(req.request_id, opts.onProgress, opts.signal)
    blob = got.blob
    filename = req.file?.filename || got.filename
  } catch (err) {
    if (err instanceof GuestError) {
      return { kind: 'error', code: err.code, message: guestMessage(err.code) }
    }
    return { kind: 'error', code: 'network_error', message: guestMessage('network_error') }
  }

  if (opts.keepInBrowser && key && !storageReason) {
    const meta: DeviceFileMeta = {
      key,
      trackId: req.track_id,
      profileId: req.profile_id ?? '',
      revision,
      title: req.title ?? track?.title ?? 'Adsız parça',
      artist: req.artist ?? track?.artist ?? '',
      album: req.album ?? track?.album,
      format: profile?.format ?? req.profile,
      mime: req.file?.mime ?? blob.type ?? 'application/octet-stream',
      filename,
      bytes: blob.size,
      sha256: req.file?.sha256,
      savedAt: new Date().toISOString(),
    }
    try {
      // The transaction must commit before we say "saved"; a listed-but-broken record is
      // worse than no record at all.
      await save(meta, blob)
      const ok = exportBlob(blob, filename)
      return ok
        ? { kind: 'saved', key, bytes: blob.size }
        : // Saved locally, but the browser refused to start the download from this gesture.
          { kind: 'needs_action', blob, filename }
    } catch (err) {
      // Space ran out mid-write, or storage was refused. The bytes are still in hand, so
      // hand them to the browser rather than throwing the file away.
      const problem = err instanceof DeviceStorageError ? err.problem : 'unknown'
      const message =
        err instanceof DeviceStorageError ? err.message : 'Dosya tarayıcıya kaydedilemedi.'
      const ok = exportBlob(blob, filename)
      return ok
        ? { kind: 'downloaded_not_saved', reason: problem, message }
        : { kind: 'needs_action', blob, filename }
    }
  }

  const ok = exportBlob(blob, filename)
  if (!ok) return { kind: 'needs_action', blob, filename }
  return {
    kind: 'downloaded_not_saved',
    reason: storageReason?.problem ?? 'unavailable',
    message: storageReason?.message ?? 'Dosya cihazınıza indirildi.',
  }
}

/**
 * Re-export a file this browser already holds, with no network access at all. This is the
 * path that makes "Bu cihazda" meaningful: no search, no grant, no server call.
 */
export function exportLocalFile(blob: Blob, filename: string): boolean {
  return exportBlob(blob, filename)
}
