import { useEffect, useRef, useSyncExternalStore } from 'react'
import { connect } from './events'

// One event stream for the whole tab. Browsers allow about six connections to a host over
// HTTP/1.1, and a stream holds one for as long as it lives, so pages share it.

const listeners = new Set<() => void>()
const watchers = new Set<() => void>()
let close: (() => void) | null = null
let open = false

function setOpen(next: boolean) {
  open = next
  watchers.forEach((fn) => fn())
}

const RELEVANT = new Set(['request_updated', 'request_created', 'fallback_ready', 'delivery_updated', 'queue_position_changed'])

/** Called when one of this account's requests changed, or may have while we were away. */
export function onRequestsChanged(fn: () => void): () => void {
  listeners.add(fn)
  const all = () => listeners.forEach((l) => l())
  close ??= connect({
    onEvent: (ev) => {
      if (RELEVANT.has(ev.type)) all()
    },
    onResync: all,
    fallback: all,
    onOpen: setOpen,
  })
  return () => {
    listeners.delete(fn)
    if (listeners.size === 0) {
      close?.()
      close = null
      setOpen(false)
    }
  }
}

/** Runs `fn` on every change while the component is mounted; says whether the stream is open. */
export function useRequestsChanged(fn: () => void): boolean {
  const latest = useRef(fn)
  latest.current = fn
  useEffect(() => onRequestsChanged(() => latest.current()), [])
  return useSyncExternalStore(
    (notify) => {
      watchers.add(notify)
      return () => watchers.delete(notify)
    },
    () => open,
  )
}
