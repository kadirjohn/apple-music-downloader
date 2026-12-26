import { useSyncExternalStore } from 'react'

// In-memory only: resets to 0 on page refresh, stays 1 for the rest of the SPA session
// once the user presses "Ara" for the first time.
let splitCount = 0
const listeners = new Set<() => void>()

export function revealSiteBrand(): void {
  if (splitCount > 0) return
  splitCount = 1
  listeners.forEach((fn) => fn())
}

export function useSiteBrandSplit(): number {
  return useSyncExternalStore(
    (fn) => {
      listeners.add(fn)
      return () => listeners.delete(fn)
    },
    () => splitCount,
  )
}
