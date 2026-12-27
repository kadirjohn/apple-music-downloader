import { createContext, useCallback, useContext, useEffect, useMemo, useRef, useState, type CSSProperties, type ReactNode } from 'react'
import { GlassLayer } from '@/components/liquid-glass/glass-layer'
import { Cover } from '../components/Cover'
import { Button } from '../components/Button'
import { IconPause, IconPlay, IconX } from '../components/icons'
import { warn } from '../components/notify'
import { clockDuration } from '../components/ui'
import { get, type DeviceFileMeta } from '../downloads/deviceLibrary'

interface Player {
  current: DeviceFileMeta | null
  playing: boolean
  /** Play a kept file, or pause it when it is the one playing. */
  toggle: (file: DeviceFileMeta) => void
  stop: () => void
  audio: HTMLAudioElement | null
}

const Context = createContext<Player | null>(null)

export function usePlayer(): Player {
  const ctx = useContext(Context)
  if (!ctx) throw new Error('usePlayer must be used within PlayerProvider')
  return ctx
}

/**
 * Plays files this browser already holds. The bytes come from its own storage, so listening
 * costs the server nothing and works offline.
 */
export function PlayerProvider({ children }: { children: ReactNode }) {
  const [current, setCurrent] = useState<DeviceFileMeta | null>(null)
  const [playing, setPlaying] = useState(false)
  const [audio] = useState(() => (typeof Audio === 'undefined' ? null : new Audio()))
  const url = useRef('')

  const release = useCallback(() => {
    if (url.current) URL.revokeObjectURL(url.current)
    url.current = ''
  }, [])

  const stop = useCallback(() => {
    audio?.pause()
    audio?.removeAttribute('src')
    release()
    setCurrent(null)
  }, [audio, release])

  const toggle = useCallback(
    (file: DeviceFileMeta) => {
      if (!audio) return
      if (current?.key === file.key && url.current) {
        if (audio.paused) void audio.play().catch(() => undefined)
        else audio.pause()
        return
      }
      void (async () => {
        const stored = await get(file.key).catch(() => null)
        if (!stored) {
          warn(`${file.title} çalınamadı`, { description: 'Bu tarayıcıdaki kopya okunamadı. Parçayı yeniden indirin.' })
          return
        }
        release()
        url.current = URL.createObjectURL(stored.blob)
        audio.src = url.current
        setCurrent(file)
        try {
          await audio.play()
        } catch (err) {
          // Another press replaced this one before it began.
          if (err instanceof DOMException && err.name === 'AbortError') return
          stop()
          warn(`${file.title} çalınamadı`, {
            description: `Bu tarayıcı ${file.format ?? 'bu biçimi'} çalamıyor. Dosyayı indirip bir oynatıcıda açın.`,
          })
        }
      })()
    },
    [audio, current, release, stop],
  )

  useEffect(() => {
    if (!audio) return
    const sync = () => setPlaying(!audio.paused && !audio.ended)
    const events = ['play', 'pause', 'ended'] as const
    events.forEach((e) => audio.addEventListener(e, sync))
    return () => {
      events.forEach((e) => audio.removeEventListener(e, sync))
      audio.pause()
    }
  }, [audio])

  // The lock screen and the keyboard's media keys control it too.
  useEffect(() => {
    if (!current || !('mediaSession' in navigator)) return
    navigator.mediaSession.metadata = new MediaMetadata({ title: current.title, artist: current.artist, album: current.album })
    return () => {
      navigator.mediaSession.metadata = null
    }
  }, [current])

  const value = useMemo(() => ({ current, playing, toggle, stop, audio }), [current, playing, toggle, stop, audio])
  return <Context.Provider value={value}>{children}</Context.Provider>
}

export function MiniPlayer() {
  const { current, playing, toggle, stop, audio } = usePlayer()
  const [at, setAt] = useState({ time: 0, length: 0 })

  useEffect(() => {
    if (!audio) return
    const read = () => setAt({ time: audio.currentTime, length: Number.isFinite(audio.duration) ? audio.duration : 0 })
    read()
    const events = ['timeupdate', 'durationchange', 'seeked'] as const
    events.forEach((e) => audio.addEventListener(e, read))
    return () => events.forEach((e) => audio.removeEventListener(e, read))
  }, [audio])

  if (!current || !audio) return null
  const share = at.length ? (at.time / at.length) * 100 : 0
  return (
    <section className="player" aria-label="Oynatıcı" data-glass-host="">
      <GlassLayer surface="hybrid" swell={false} floating />
      <Cover title={current.title} src={current.artworkDataUrl || current.artworkUrl} />
      <div className="now">
        <div className="line">
          <strong className="truncate">{current.title}</strong>
          <span className="who truncate">{current.artist}</span>
          <time>
            {clockDuration(at.time * 1000 || 1)} / {clockDuration(at.length * 1000)}
          </time>
        </div>
        <input
          type="range"
          min={0}
          max={at.length || 1}
          step={0.1}
          value={at.time}
          aria-label="Konum"
          aria-valuetext={clockDuration(at.time * 1000 || 1)}
          style={{ '--at': `${share}%` } as CSSProperties}
          onChange={(e) => {
            audio.currentTime = Number(e.target.value)
          }}
        />
      </div>
      <div className="controls">
        <Button variant="ghost" iconOnly icon={playing ? <IconPause size={20} /> : <IconPlay size={20} />} aria-label={playing ? 'Duraklat' : 'Çal'} onClick={() => toggle(current)} />
        <Button variant="ghost" iconOnly icon={<IconX size={18} />} aria-label="Oynatıcıyı kapat" onClick={stop} />
      </div>
    </section>
  )
}
