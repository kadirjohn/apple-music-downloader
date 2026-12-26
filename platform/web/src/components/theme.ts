import { useSyncExternalStore } from 'react'

export type Theme = 'dark' | 'light'

const KEY = 'amdl-theme'

// Storage can be blocked, and a page that crashes because it could not remember a colour
// would be a poor first impression: every access falls back to the system's preference.
function stored(): Theme | null {
  try {
    const saved = localStorage.getItem(KEY)
    return saved === 'dark' || saved === 'light' ? saved : null
  } catch {
    return null
  }
}

const systemLight = typeof matchMedia === 'function' ? matchMedia('(prefers-color-scheme: light)') : null
const read = (): Theme => stored() ?? (systemLight?.matches ? 'light' : 'dark')

let theme = read()
const listeners = new Set<() => void>()

function apply(next: Theme) {
  theme = next
  document.documentElement.dataset.theme = next
  document.querySelector('meta[name="theme-color"]')?.setAttribute('content', next === 'dark' ? '#0c0a0c' : '#faf7f7')
  listeners.forEach((fn) => fn())
}

// Before the first render, so the page never flashes in the other theme.
apply(theme)
// Until a visitor chooses, the page follows the system as it changes in the evening.
systemLight?.addEventListener('change', () => {
  if (!stored()) apply(read())
})

export function toggleTheme() {
  const next = theme === 'dark' ? 'light' : 'dark'
  try {
    localStorage.setItem(KEY, next)
  } catch {
    /* the choice still applies for this visit */
  }
  transition(() => apply(next))
}

export function useTheme(): Theme {
  return useSyncExternalStore(
    (fn) => {
      listeners.add(fn)
      return () => listeners.delete(fn)
    },
    () => theme,
  )
}

/**
 * Run a change as a view transition where the browser has them and motion is welcome;
 * otherwise just run it. The callback must leave the DOM in its new state when it returns.
 */
export function transition(change: () => void) {
  const still = typeof matchMedia !== 'function' || matchMedia('(prefers-reduced-motion: reduce)').matches
  if (still || document.hidden || !('startViewTransition' in document)) {
    change()
    return
  }
  // A transition that is skipped (another one started) has still made the change.
  document.startViewTransition(change).finished.catch(() => undefined)
}
