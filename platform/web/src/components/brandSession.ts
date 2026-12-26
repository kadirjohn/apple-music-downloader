import { useSyncExternalStore } from 'react'

export type BrandSplitPhase = 'idle' | 'splitting' | 'done'

// In-memory only: resets to 'idle' on every page refresh; once revealed, stays 'done'
// permanently for the rest of the SPA session.
let phase: BrandSplitPhase = 'idle'
let splitWaiters: (() => void)[] = []
let safetyTimer: number | undefined
const listeners = new Set<() => void>()

function emit() {
  listeners.forEach((fn) => fn())
}

function resolveWaiters() {
  if (safetyTimer !== undefined) {
    window.clearTimeout(safetyTimer)
    safetyTimer = undefined
  }
  const pending = splitWaiters
  splitWaiters = []
  pending.forEach((fn) => fn())
}

/**
 * Triggers the top-left ` Music` → `music.kadirca.com` droplet split on the first search
 * of the session (wide screens only). Resolves once the split animation finishes so the
 * caller can reveal the music list right after the user's eye catches the split.
 */
export function revealSiteBrand(): Promise<void> {
  if (phase === 'done') return Promise.resolve()
  if (typeof window === 'undefined') {
    phase = 'done'
    return Promise.resolve()
  }
  const wide = window.matchMedia?.('(min-width: 1024px)').matches ?? false
  const reduced = window.matchMedia?.('(prefers-reduced-motion: reduce)').matches ?? false
  if (!wide || reduced) {
    phase = 'done'
    emit()
    return Promise.resolve()
  }
  if (phase === 'idle') {
    phase = 'splitting'
    emit()
    // Never let a missing Shell mount hang a search indefinitely.
    safetyTimer = window.setTimeout(() => finishSiteBrandSplit(), 1350)
  }
  return new Promise<void>((resolve) => {
    splitWaiters.push(resolve)
  })
}

/** Called by Shell when the dual-capsule liquid split animation finishes. */
export function finishSiteBrandSplit(): void {
  if (phase !== 'done') {
    phase = 'done'
    emit()
  }
  resolveWaiters()
}

export function useSiteBrandPhase(): BrandSplitPhase {
  return useSyncExternalStore(
    (fn) => {
      listeners.add(fn)
      return () => listeners.delete(fn)
    },
    () => phase,
  )
}

// Monotonic signal emitted when the user clicks the top-left logo to return to the clean
// landing hero (including when they are already on `/public` viewing search results).
let homeResetSeq = 0
const resetListeners = new Set<() => void>()

export function requestHomeReset(): void {
  homeResetSeq += 1
  resetListeners.forEach((fn) => fn())
}

export function useHomeResetSignal(): number {
  return useSyncExternalStore(
    (fn) => {
      resetListeners.add(fn)
      return () => resetListeners.delete(fn)
    },
    () => homeResetSeq,
  )
}
