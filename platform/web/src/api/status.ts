import { useSyncExternalStore } from 'react'
import type { StatusResponse } from './client'
import { statusApi } from './endpoints'

// The site's public status is asked by the router, both shells and the sign-in page. They
// share one request and one answer.

/** `undefined` while it is being asked, `null` when it could not be read. */
let status: StatusResponse | null | undefined
let asking = false
const listeners = new Set<() => void>()

function set(next: StatusResponse | null) {
  status = next
  listeners.forEach((fn) => fn())
}

export function refreshStatus() {
  if (asking) return
  asking = true
  statusApi
    .status()
    .then(set, () => set(null))
    .finally(() => {
      asking = false
    })
}

export function useStatus(): StatusResponse | null | undefined {
  return useSyncExternalStore(
    (fn) => {
      listeners.add(fn)
      if (status === undefined) refreshStatus()
      return () => listeners.delete(fn)
    },
    () => status,
  )
}

/** Whether a visitor without an account may use the catalogue. Unknown reads as "no". */
export function useGuestOpen(): boolean | undefined {
  const s = useStatus()
  return s === undefined ? undefined : s !== null && !s.login_required
}
