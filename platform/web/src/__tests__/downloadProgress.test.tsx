import { act, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { Cover } from '../components/Cover'
import type { RequestSnapshot } from '../api/client'
import { fromMember, type Backend, type Remote, type Wanted } from '../downloads/backends'
import { DownloadButton, DownloadNote, GlassProgressBar, levelOf, progressView } from '../downloads/DownloadButton'
import { DownloadsProvider, useDownloads, type Download } from '../downloads/DownloadsProvider'

const fetchFile = vi.fn()
const handToBrowser = vi.fn()
const exportBlob = vi.fn(() => true)
const save = vi.fn()

vi.mock('../downloads/transfer', async (load) => ({
  ...(await load<typeof import('../downloads/transfer')>()),
  fetchFile: (...args: unknown[]) => fetchFile(...args),
  handToBrowser: (url: string) => handToBrowser(url),
}))
vi.mock('../downloads/deviceLibrary', async (load) => ({
  ...(await load<typeof import('../downloads/deviceLibrary')>()),
  askToKeep: vi.fn(),
  estimateFits: async () => true,
  list: async () => [],
  onLibraryChanged: () => () => undefined,
  exportBlob: () => exportBlob(),
  save: () => save(),
}))
// The glass surface needs a real canvas; the meter's numbers do not.
vi.mock('@/components/liquid-glass/glass-layer', () => ({ GlassLayer: () => null }))
vi.mock('../components/Button', () => ({
  Button: ({ children, icon, onClick, ...rest }: { children?: React.ReactNode; icon?: React.ReactNode; onClick?: () => void; 'aria-label'?: string }) => (
    <button type="button" aria-label={rest['aria-label']} onClick={onClick}>
      {icon}
      {children}
    </button>
  ),
}))

const WANTED: Wanted = { trackId: 'trk_1', profileId: 'prf_1', title: 'Song', artist: 'Artist' }

const at = (patch: Partial<Download>): Download => ({ ...WANTED, id: 'req_1', stage: 'receiving', ...patch })

function deferred<T>() {
  let resolve!: (value: T) => void
  let reject!: (reason: unknown) => void
  const promise = new Promise<T>((res, rej) => ((resolve = res), (reject = rej)))
  return { promise, resolve, reject }
}

let downloads: ReturnType<typeof useDownloads>

function Screen() {
  downloads = useDownloads()
  const item = downloads.forTrack(WANTED.trackId)
  return (
    <>
      <span data-testid="stage">{item?.stage}</span>
      <Cover title="Song" level={levelOf(item)} />
      <DownloadButton wanted={WANTED} />
      <GlassProgressBar wanted={WANTED} />
      <DownloadNote wanted={WANTED} />
    </>
  )
}

/** A cached track: ready as soon as it is asked for. */
function mount(remote: Partial<Remote> = {}) {
  const made: Remote = { ...WANTED, id: 'req_1', phase: 'ready', bytes: 1000, ...remote }
  const grant = deferred<{ url: string }>()
  let created = false
  const backend: Backend = {
    kind: 'guest',
    list: async () => (created ? [made] : []),
    create: async () => ((created = true), made),
    cancel: async () => undefined,
    grant: () => grant.promise,
    pollMs: 1000,
  }
  render(
    <DownloadsProvider backend={backend}>
      <Screen />
    </DownloadsProvider>,
  )
  return { grant }
}

/** What each part of the screen says, as one record. */
function shown() {
  const bar = screen.queryByRole('progressbar')
  const ring = document.querySelector<SVGElement>('svg.ring')
  const cover = document.querySelector<HTMLElement>('.cover')!
  return {
    bar: bar?.getAttribute('aria-valuenow') ?? null,
    barText: bar?.querySelector('.glass-progress-pct')?.textContent ?? null,
    ring: ring && !ring.classList.contains('is-unknown') ? Math.round(Number(ring.style.getPropertyValue('--p')) * 100) : null,
    note: /%(\d+)/.exec(document.querySelector('.sheet-note')!.textContent ?? '')?.[1] ?? null,
    cover: cover.style.getPropertyValue('--level') === '' ? null : Math.round(Number(cover.style.getPropertyValue('--level')) * 100),
  }
}

const all = (pct: number) => ({ bar: String(pct), barText: `%${pct}`, ring: pct, cover: pct })

beforeEach(() => {
  let now = 0
  // Every report is past the redraw throttle.
  vi.spyOn(performance, 'now').mockImplementation(() => (now += 200))
  save.mockResolvedValue(undefined)
})

afterEach(() => {
  vi.restoreAllMocks()
  fetchFile.mockReset()
  handToBrowser.mockReset()
  exportBlob.mockClear()
  save.mockReset()
  sessionStorage.clear()
  localStorage.clear()
})

/** Drive one transfer by hand. */
function transfer() {
  const done = deferred<{ blob: Blob; filename: string }>()
  let report!: (received: number, total: number) => void
  fetchFile.mockImplementation((_url: string, onProgress: typeof report, signal: AbortSignal) => {
    report = onProgress
    // A real read ends when it is aborted.
    signal.addEventListener('abort', () => done.reject(new DOMException('aborted', 'AbortError')))
    return done.promise
  })
  return {
    tick: (received: number, total = 1000) => act(() => report(received, total)),
    finish: () => act(async () => done.resolve({ blob: new Blob([new Uint8Array(1000)]), filename: 'song.wav' })),
  }
}

describe('one download, one number', () => {
  it('takes a cached track from 0% to 100% with every part agreeing', async () => {
    const { grant } = mount()
    const t = transfer()
    await act(() => downloads.start(WANTED))

    // Waiting for the grant and the first byte: nothing is here yet, so nothing is claimed.
    expect(screen.getByTestId('stage')).toHaveTextContent('connecting')
    expect(shown()).toEqual({ ...all(0), note: null })
    expect(document.body.textContent).not.toMatch(/%(68|74|79|82)/)

    await act(async () => grant.resolve({ url: '/file' }))
    expect(shown()).toEqual({ ...all(0), note: null })

    for (const [received, pct] of [[0, 0], [4, 0], [290, 29], [500, 50], [999, 99], [1000, 100]]) {
      t.tick(received)
      expect(shown()).toEqual({ ...all(pct), note: String(pct) })
    }

    await t.finish()
    expect(screen.getByTestId('stage')).toHaveTextContent('done')
    expect(screen.getByRole('button', { name: 'İndirildi' })).toBeInTheDocument()
    expect(shown().cover).toBe(100)
  })

  it('never steps back within an attempt, and starts a retry at 0%', async () => {
    const { grant } = mount()
    const t = transfer()
    await act(() => downloads.start(WANTED))
    await act(async () => grant.resolve({ url: '/file' }))
    const seen: number[] = []
    for (let received = 0; received <= 700; received += 35) {
      t.tick(received)
      seen.push(shown().cover!)
    }
    expect(seen).toEqual([...seen].sort((a, b) => a - b))

    await act(() => downloads.cancel({ id: 'req_1' }))
    const retry = transfer()
    await act(() => downloads.start(WANTED))
    expect(screen.getByTestId('stage')).toHaveTextContent('connecting')
    expect(shown()).toEqual({ ...all(0), note: null })
    retry.tick(100)
    expect(shown()).toEqual({ ...all(10), note: '10' })
    expect(fetchFile).toHaveBeenCalledTimes(2)
  })

  it('shows bytes but no percentage when the size is unknown', async () => {
    const { grant } = mount({ bytes: undefined })
    const t = transfer()
    await act(() => downloads.start(WANTED))
    await act(async () => grant.resolve({ url: '/file' }))
    t.tick(4200, 0)
    expect(shown()).toEqual({ bar: null, barText: '…', ring: null, note: null, cover: 0 })
    expect(screen.getByText(/indi$/)).toBeInTheDocument()

    const over = progressView(at({ received: 1200, bytes: 1000 }))
    expect(over.fraction).toBeNull()
    expect(over.note).not.toContain('%')
  })

  it('falls back to the known size when the response names none', async () => {
    const { grant } = mount({ bytes: 1000 })
    const t = transfer()
    await act(() => downloads.start(WANTED))
    await act(async () => grant.resolve({ url: '/file' }))
    t.tick(250, 0)
    expect(shown()).toEqual({ ...all(25), note: '25' })
  })

  it('counts none of the server’s preparation towards the file', () => {
    const view = progressView(at({ stage: 'preparing', progress: 0.96, progressStage: 'packaging' }))
    expect(view).toMatchObject({ busy: true, fraction: null, level: 0 })
    expect(view.note).not.toContain('%')
    expect(progressView(undefined, true)).toMatchObject({ fraction: null, level: 0 })
  })

  it('leaves a large file to the browser without calling it downloaded', async () => {
    const { grant } = mount({ bytes: 300 * 1024 * 1024 })
    await act(() => downloads.start(WANTED))
    await act(async () => grant.resolve({ url: '/file' }))
    expect(handToBrowser).toHaveBeenCalledWith('/file')
    expect(screen.getByTestId('stage')).toHaveTextContent('handed_off')
    expect(screen.getByRole('button', { name: 'Tarayıcı indiriyor' })).toBeInTheDocument()
    expect(document.body.textContent).not.toContain('İndirildi')
    expect(shown()).toMatchObject({ bar: null, cover: null, note: null })
  })

  it('hands the file over before keeping a copy here, and only warns if that fails', async () => {
    localStorage.setItem('amdl-guest-keep', '1')
    const stored = deferred<void>()
    save.mockReturnValue(stored.promise)
    const { grant } = mount()
    const t = transfer()
    await act(() => downloads.start(WANTED))
    await act(async () => grant.resolve({ url: '/file' }))
    await t.finish()

    expect(exportBlob).toHaveBeenCalledTimes(1)
    expect(screen.getByTestId('stage')).toHaveTextContent('saving')
    expect(shown()).toMatchObject({ ...all(100) })

    await act(async () => stored.reject(new Error('quota')))
    await waitFor(() => expect(screen.getByTestId('stage')).toHaveTextContent('done'))
    expect(document.querySelector('.sheet-note')).toHaveTextContent('yalnızca indirildi')
  })

  it('asks often only while something is moving', async () => {
    vi.useFakeTimers()
    try {
      let held = true
      const list = vi.fn(async (): Promise<Remote[]> => [{ ...WANTED, id: 'req_1', phase: 'queued', held }])
      const backend: Backend = { kind: 'member', list, create: vi.fn(), cancel: vi.fn(), grant: vi.fn(), pollMs: 1500 }
      render(
        <DownloadsProvider backend={backend}>
          <Screen />
        </DownloadsProvider>,
      )
      // The first answer arms the timer.
      await act(() => vi.advanceTimersByTimeAsync(0))
      await act(() => vi.advanceTimersByTimeAsync(9_000))
      expect(list).toHaveBeenCalledTimes(1)
      held = false
      await act(() => vi.advanceTimersByTimeAsync(1_500))
      expect(list).toHaveBeenCalledTimes(2)
      await act(() => vi.advanceTimersByTimeAsync(1_600))
      expect(list).toHaveBeenCalledTimes(3)
    } finally {
      vi.useRealTimers()
    }
  })

  it('tells a held request from one waiting its turn', () => {
    const snapshot = { request_id: 'req_1', track_id: 'trk_1', state: 'waiting' }
    expect(fromMember({ ...snapshot, waiting_reason: 'provider_cooldown' } as RequestSnapshot).held).toBe(true)
    expect(fromMember({ ...snapshot, waiting_reason: 'queue' } as RequestSnapshot).held).toBe(false)
  })

  it('reads a member’s live preparation stage and size', () => {
    const snapshot = { request_id: 'req_1', track_id: 'trk_1', state: 'processing', progress: 0.4, progress_stage: 'decrypting', bytes: 1000 }
    expect(fromMember(snapshot as RequestSnapshot)).toMatchObject({ phase: 'preparing', progress: 0.4, progressStage: 'decrypting', bytes: 1000 })
  })
})
