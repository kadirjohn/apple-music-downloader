/** A failure with a code the page can turn into words. */
export class TransferError extends Error {
  readonly code: string
  constructor(code: string) {
    super(code)
    this.code = code
  }
}

/**
 * Read a granted file once, counting bytes as they arrive.
 *
 * The chunks go straight into one Blob: no second copy in memory, no base64 round trip.
 */
export async function fetchFile(
  url: string,
  onProgress: (received: number, total: number) => void,
  signal?: AbortSignal,
): Promise<{ blob: Blob; filename: string }> {
  const res = await fetch(url, { credentials: 'same-origin', signal })
  const type = res.headers.get('Content-Type') ?? ''
  // A JSON body is an error envelope, whatever its status: it must never become a file.
  if (!res.ok || type.includes('application/json')) {
    const body = (await res.json().catch(() => null)) as { error?: { code?: string } } | null
    throw new TransferError(body?.error?.code ?? 'download_failed')
  }
  const filename = filenameFrom(res.headers.get('Content-Disposition') ?? '') ?? 'amdl-download.bin'
  const total = Number(res.headers.get('Content-Length') ?? 0)
  if (!res.body) return { blob: await res.blob(), filename }

  const reader = res.body.getReader()
  const parts: BlobPart[] = []
  let received = 0
  for (;;) {
    const { done, value } = await reader.read()
    if (done) break
    parts.push(value as BlobPart)
    received += value.length
    onProgress(received, total)
  }
  if (total && received !== total) throw new TransferError('incomplete')
  return { blob: new Blob(parts, { type: type || 'application/octet-stream' }), filename }
}

export function filenameFrom(disposition: string): string | null {
  const star = /filename\*=UTF-8''([^;]+)/i.exec(disposition)
  if (star) {
    try {
      return decodeURIComponent(star[1])
    } catch {
      /* fall through to the plain form */
    }
  }
  return /filename="?([^";]+)"?/i.exec(disposition)?.[1] ?? null
}

/** Let the browser's own download manager take a file too large to pass through the page. */
export function handToBrowser(url: string) {
  const a = document.createElement('a')
  a.href = url
  // No `download` attribute: the server names the file.
  a.rel = 'noopener'
  document.body.appendChild(a)
  a.click()
  a.remove()
}
