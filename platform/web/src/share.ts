import { notify, warn } from './components/notify'

/**
 * Share one track.
 *
 * With guest access open the link leads to a page about that song that needs no account;
 * otherwise to the member's own track page. A phone gets its share sheet, a computer gets
 * the link on the clipboard.
 */
export async function shareTrack(track: { trackId: string; title: string; artist: string }, opts: { guestOpen: boolean; publicUrl?: string }) {
  const path = `${opts.guestOpen ? '/public/t' : '/tracks'}/${encodeURIComponent(track.trackId)}`
  // The configured address, so a link copied on `localhost` still works for a friend.
  const url = new URL(path, opts.publicUrl || location.origin).href
  const touch = matchMedia('(pointer: coarse)').matches
  if (touch && navigator.share) {
    try {
      await navigator.share({ title: `${track.title} · ${track.artist}`, url })
      return
    } catch (err) {
      // Closing the sheet is a choice, not a failure.
      if (err instanceof DOMException && err.name === 'AbortError') return
    }
  }
  if (await copy(url)) notify('Bağlantı kopyalandı', { description: opts.guestOpen ? 'Açan kişi hesap olmadan indirebilir.' : 'Açmak için giriş yapmak gerekir.' })
  else warn('Bağlantı kopyalanamadı', { description: url })
}

export async function copy(text: string): Promise<boolean> {
  try {
    await navigator.clipboard.writeText(text)
    return true
  } catch {
    // The clipboard API needs HTTPS; a home server is often opened without it.
    const field = document.createElement('textarea')
    field.value = text
    field.style.cssText = 'position:fixed;opacity:0'
    document.body.append(field)
    field.select()
    const ok = document.execCommand('copy')
    field.remove()
    return ok
  }
}
