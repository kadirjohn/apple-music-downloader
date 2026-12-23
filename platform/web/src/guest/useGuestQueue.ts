import { useCallback, useEffect, useRef, useState } from 'react'
import { GuestError, guestApi, type GuestRequest } from '../api/guest'

/**
 * The visitor's live queue.
 *
 * Polling rules, which exist so a phone left open in a pocket does not hammer the server:
 *   - 2–4 s while something is active, only one request in flight at a time;
 *   - much slower while the tab is hidden, and an immediate poll on focus;
 *   - stop entirely when nothing is active.
 *
 * Readiness is the server's decision and the hook never starts a download by itself: a
 * background tab or a reload must not open a save dialog without a person asking.
 */
export function useGuestQueue(enabled: boolean) {
  const [requests, setRequests] = useState<GuestRequest[]>([])
  const [error, setError] = useState('')
  // The stable server code behind `error`. Callers must branch on this, never on the
  // message text: copy is presentation, the code is the contract.
  const [errorCode, setErrorCode] = useState('')
  const [loading, setLoading] = useState(false)
  const inFlight = useRef(false)
  const timer = useRef<number | null>(null)
  const mounted = useRef(true)

  const refresh = useCallback(async () => {
    if (!enabled || inFlight.current) return
    inFlight.current = true
    try {
      const list = await guestApi.list()
      if (mounted.current) {
        setRequests(list)
        setError('')
        setErrorCode('')
      }
    } catch (err) {
      if (mounted.current) {
        // A transport failure keeps the previous list rather than blanking the queue.
        if (err instanceof GuestError) {
          setError(err.message)
          setErrorCode(err.code)
        } else {
          setError('Sunucuya ulaşılamadı.')
          setErrorCode('network_error')
        }
      }
    } finally {
      inFlight.current = false
    }
  }, [enabled])

  const track = useCallback(async (requestId: string) => {
    setLoading(true)
    try {
      const updated = await guestApi.get(requestId)
      if (!mounted.current) return
      setRequests((prev) => {
        const idx = prev.findIndex((r) => r.request_id === updated.request_id)
        if (idx === -1) return [updated, ...prev]
        const next = prev.slice()
        next[idx] = updated
        return next
      })
    } catch {
      /* a single failed poll is not worth an error banner */
    } finally {
      if (mounted.current) setLoading(false)
    }
  }, [])

  const cancel = useCallback(async (requestId: string) => {
    const updated = await guestApi.cancel(requestId)
    setRequests((prev) => prev.map((r) => (r.request_id === updated.request_id ? updated : r)))
    return updated
  }, [])

  const add = useCallback((req: GuestRequest) => {
    setRequests((prev) => {
      const idx = prev.findIndex((r) => r.request_id === req.request_id)
      if (idx === -1) return [req, ...prev]
      const next = prev.slice()
      next[idx] = req
      return next
    })
  }, [])

  // Poll while anything is active.
  //
  // This effect must NOT depend on `requests`: refresh -> setRequests -> new array ->
  // effect re-runs -> refresh is a loop that hammers the server (and trips the 429 that
  // guards session minting). It depends on a *derived boolean* instead, so a changed list
  // does not re-arm the timer and only a genuine active/idle transition does.
  const hasActive = requests.some((r) => r.state === 'queued')

  useEffect(() => {
    mounted.current = true
    if (!enabled) {
      return () => {
        mounted.current = false
      }
    }
    // Always fetch once on mount so a reload restores the queue.
    void refresh()

    let cancelled = false
    const tick = async () => {
      if (cancelled) return
      if (!document.hidden) {
        await refresh()
      }
      if (cancelled) return
      if (hasActive) {
        timer.current = window.setTimeout(tick, document.hidden ? 20_000 : 3_000)
      }
    }
    if (hasActive) {
      timer.current = window.setTimeout(tick, document.hidden ? 20_000 : 3_000)
    }

    const onVisible = () => {
      if (!document.hidden) void refresh()
    }
    document.addEventListener('visibilitychange', onVisible)
    window.addEventListener('focus', onVisible)
    return () => {
      cancelled = true
      mounted.current = false
      if (timer.current) window.clearTimeout(timer.current)
      document.removeEventListener('visibilitychange', onVisible)
      window.removeEventListener('focus', onVisible)
    }
  }, [enabled, hasActive, refresh])

  return { requests, error, errorCode, loading, refresh, track, cancel, add }
}
