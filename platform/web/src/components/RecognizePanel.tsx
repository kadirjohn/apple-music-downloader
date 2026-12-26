import { useEffect, useRef, useState } from 'react'
import type { LiveCatalogSong, RecognizeResponse } from '../api/guest'
import { Button } from './Button'
import { Cover } from './Cover'
import { IconAlert, IconMic, IconUpload, IconX } from './icons'
import { GlassLayer } from './liquid-glass/glass-layer'
import { clockDuration } from './ui'

const TARGET_RATE = 16000
const PROBE_SECS = [4, 8, 12, 16]
const MAX_LISTEN_SECS = 18

function resampleTo16kInt16(input: Float32Array, srcRate: number): Int16Array {
  if (srcRate === TARGET_RATE) {
    const out = new Int16Array(input.length)
    for (let i = 0; i < input.length; i++) {
      const s = Math.max(-1, Math.min(1, input[i]))
      out[i] = s < 0 ? Math.round(s * 32768) : Math.round(s * 32767)
    }
    return out
  }
  const ratio = srcRate / TARGET_RATE
  const outLen = Math.max(1, Math.floor(input.length / ratio))
  const out = new Int16Array(outLen)
  for (let i = 0; i < outLen; i++) {
    const pos = i * ratio
    const idx = Math.floor(pos)
    const frac = pos - idx
    const a = input[idx] ?? 0
    const b = input[Math.min(idx + 1, input.length - 1)] ?? a
    const s = Math.max(-1, Math.min(1, a + (b - a) * frac))
    out[i] = s < 0 ? Math.round(s * 32768) : Math.round(s * 32767)
  }
  return out
}

function int16ToBase64(pcm: Int16Array): string {
  const bytes = new Uint8Array(pcm.buffer, pcm.byteOffset, pcm.byteLength)
  let bin = ''
  const chunk = 0x8000
  for (let i = 0; i < bytes.length; i += chunk) {
    bin += String.fromCharCode(...bytes.subarray(i, i + chunk))
  }
  return btoa(bin)
}

function concatInt16(chunks: Int16Array[], maxSamples: number): Int16Array {
  let total = 0
  for (const c of chunks) total += c.length
  const take = Math.min(total, maxSamples)
  const out = new Int16Array(take)
  let skip = total - take
  let offset = 0
  for (const c of chunks) {
    if (skip >= c.length) {
      skip -= c.length
      continue
    }
    const slice = skip > 0 ? c.subarray(skip) : c
    skip = 0
    const n = Math.min(slice.length, take - offset)
    out.set(slice.subarray(0, n), offset)
    offset += n
    if (offset >= take) break
  }
  return out
}

export function traitBadges(song: LiveCatalogSong): string[] {
  const out: string[] = []
  const traits = new Set(song.audio_traits ?? [])
  if (traits.has('hi-res-lossless')) out.push('Hi-Res Lossless')
  else if (traits.has('lossless')) out.push('Lossless')
  if (traits.has('atmos') || traits.has('spatial')) out.push('Dolby Atmos')
  if (song.apple_digital_master) out.push('Digital Master')
  return out
}

export function RecognizePanel({
  recognize,
  onSelectSong,
  onClose,
}: {
  recognize: (pcmB64: string, signal?: AbortSignal) => Promise<RecognizeResponse>
  onSelectSong: (song: LiveCatalogSong) => void
  onClose: () => void
}) {
  const [stage, setStage] = useState<'idle' | 'listening' | 'decoding' | 'matching'>('idle')
  const [elapsed, setElapsed] = useState(0)
  const [level, setLevel] = useState(0)
  const [result, setResult] = useState<RecognizeResponse | null>(null)
  const [error, setError] = useState('')
  const fileRef = useRef<HTMLInputElement>(null)
  const cleanupRef = useRef<(() => void) | null>(null)
  const abortRef = useRef<AbortController | null>(null)

  const stopListening = () => {
    cleanupRef.current?.()
    cleanupRef.current = null
    abortRef.current?.abort()
    abortRef.current = null
    setStage('idle')
    setLevel(0)
  }

  useEffect(() => () => stopListening(), [])

  async function startMic() {
    stopListening()
    setError('')
    setResult(null)
    setElapsed(0)
    if (!navigator.mediaDevices?.getUserMedia) {
      setError('Bu tarayıcı mikrofon erişimini desteklemiyor. Ses dosyası seçerek deneyebilirsin.')
      return
    }
    try {
      const stream = await navigator.mediaDevices.getUserMedia({
        audio: { echoCancellation: false, noiseSuppression: false, autoGainControl: false },
      })
      const ctx = new AudioContext()
      const src = ctx.createMediaStreamSource(stream)
      const proc = ctx.createScriptProcessor(4096, 1, 1)
      const chunks: Int16Array[] = []
      let totalSamples = 0
      let nextProbeIdx = 0
      let inFlight = false
      let finished = false
      const controller = new AbortController()
      abortRef.current = controller

      const teardown = () => {
        if (finished) return
        finished = true
        proc.disconnect()
        src.disconnect()
        stream.getTracks().forEach((t) => t.stop())
        void ctx.close().catch(() => undefined)
      }
      cleanupRef.current = teardown
      setStage('listening')

      const runProbe = async (isFinal: boolean) => {
        if (finished || inFlight) return
        inFlight = true
        if (isFinal) setStage('matching')
        try {
          const pcm = concatInt16(chunks, 12 * TARGET_RATE)
          const res = await recognize(int16ToBase64(pcm), controller.signal)
          if (controller.signal.aborted) return
          if (res.matched) {
            teardown()
            cleanupRef.current = null
            setStage('idle')
            setLevel(0)
            setResult(res)
            return
          }
          if (isFinal) {
            teardown()
            cleanupRef.current = null
            setStage('idle')
            setLevel(0)
            setResult(res)
          }
        } catch (err) {
          if (!controller.signal.aborted && isFinal) {
            teardown()
            cleanupRef.current = null
            setStage('idle')
            setLevel(0)
            setError(err instanceof Error ? err.message : 'Şarkı tanınamadı.')
          }
        } finally {
          inFlight = false
        }
      }

      proc.onaudioprocess = (ev) => {
        if (finished) return
        const input = ev.inputBuffer.getChannelData(0)
        let sum = 0
        for (let i = 0; i < input.length; i++) sum += input[i] * input[i]
        const rms = Math.sqrt(sum / input.length)
        setLevel(Math.min(1, rms * 6))
        const pcm = resampleTo16kInt16(input, ctx.sampleRate)
        chunks.push(pcm)
        totalSamples += pcm.length
        const sec = totalSamples / TARGET_RATE
        setElapsed(Math.floor(sec))

        if (nextProbeIdx < PROBE_SECS.length && sec >= PROBE_SECS[nextProbeIdx] && !inFlight) {
          const isFinal = nextProbeIdx === PROBE_SECS.length - 1
          nextProbeIdx++
          void runProbe(isFinal)
        } else if (sec >= MAX_LISTEN_SECS && !inFlight) {
          void runProbe(true)
        }
      }

      src.connect(proc)
      proc.connect(ctx.destination)
    } catch (err) {
      const name = err instanceof DOMException ? err.name : ''
      if (name === 'NotAllowedError' || name === 'PermissionDeniedError') {
        setError('Mikrofon izni reddedildi. İzin ver veya bir ses dosyası seç.')
      } else {
        setError('Mikrofon başlatılamadı. Ses dosyası seçerek de tanıyabilirsin.')
      }
      setStage('idle')
    }
  }

  async function onPickFile(file: File | null) {
    if (!file) return
    stopListening()
    setError('')
    setResult(null)
    setStage('decoding')
    const controller = new AbortController()
    abortRef.current = controller
    try {
      const buf = await file.arrayBuffer()
      const ctx = new AudioContext()
      const audio = await ctx.decodeAudioData(buf.slice(0))
      void ctx.close().catch(() => undefined)
      // Mix down to mono and take up to 16s starting at ~20% into the clip (or 0 for short clips).
      const len = audio.length
      const mono = new Float32Array(len)
      for (let ch = 0; ch < audio.numberOfChannels; ch++) {
        const d = audio.getChannelData(ch)
        for (let i = 0; i < len; i++) mono[i] += d[i] / audio.numberOfChannels
      }
      const maxWin = Math.floor(16 * audio.sampleRate)
      let slice = mono
      if (mono.length > maxWin) {
        const start = Math.min(Math.floor(mono.length * 0.2), mono.length - maxWin)
        slice = mono.subarray(start, start + maxWin)
      }
      const pcm = resampleTo16kInt16(slice, audio.sampleRate)
      setStage('matching')
      const res = await recognize(int16ToBase64(pcm), controller.signal)
      if (!controller.signal.aborted) {
        setResult(res)
        setStage('idle')
      }
    } catch (err) {
      if (!controller.signal.aborted) {
        setError(err instanceof Error ? err.message : 'Ses dosyası çözümlenemedi.')
        setStage('idle')
      }
    }
  }

  const busy = stage !== 'idle'
  const allHits: LiveCatalogSong[] = []
  if (result?.song) allHits.push(result.song)
  if (result?.editions) allHits.push(...result.editions)

  return (
    <div className="recognize-panel capsule" data-glass-host="">
      <GlassLayer surface="hybrid" swell={false} />
      <div className="recognize-inner">
        <div className="row-between">
          <div className="row" style={{ gap: 'var(--s-2)' }}>
            <IconMic size={18} />
            <strong>Şarkı Tanı (Shazam)</strong>
            <span className="small faint">Giriş gerekmez</span>
          </div>
          <Button variant="ghost" size="sm" iconOnly icon={<IconX size={16} />} aria-label="Kapat" onClick={() => { stopListening(); onClose() }} />
        </div>

        <div className="row" style={{ gap: 'var(--s-2)', flexWrap: 'wrap' }}>
          {stage === 'listening' ? (
            <Button variant="danger" onClick={stopListening}>
              Dinlemeyi durdur ({elapsed}s)
            </Button>
          ) : (
            <Button variant="primary" icon={<IconMic size={16} />} busy={busy} disabled={busy} onClick={() => void startMic()}>
              Mikrofonla dinle
            </Button>
          )}
          <Button variant="glass" icon={<IconUpload size={16} />} disabled={busy} onClick={() => fileRef.current?.click()}>
            Ses dosyası seç
          </Button>
          <input
            ref={fileRef}
            type="file"
            accept="audio/*,video/mp4,video/webm,.m4a,.mp3,.flac,.wav,.ogg,.opus"
            style={{ display: 'none' }}
            onChange={(e) => {
              const f = e.target.files?.[0] ?? null
              e.target.value = ''
              void onPickFile(f)
            }}
          />
          {stage === 'listening' && (
            <div className="recognize-meter" aria-hidden="true">
              <span style={{ transform: `scaleX(${Math.max(0.08, level).toFixed(2)})` }} />
            </div>
          )}
          {stage === 'decoding' && <span className="small muted">Ses çözümleniyor…</span>}
          {stage === 'matching' && <span className="small muted">Shazam ile eşleştiriliyor…</span>}
        </div>

        {error && (
          <div className="banner err" role="alert">
            <IconAlert size={16} />
            <span>{error}</span>
          </div>
        )}

        {result && !result.matched && (
          <p className="small muted" style={{ margin: 0 }}>
            Eşleşme bulunamadı. Şarkıya biraz daha yaklaşarak veya daha net bir bölümle tekrar dene.
          </p>
        )}

        {result?.matched && (
          <div className="recognize-matches">
            {allHits.length > 0 ? (
              allHits.map((hit, i) => (
                <button
                  key={`${hit.apple_id}-${i}`}
                  type="button"
                  className="pub-result"
                  onClick={() => onSelectSong(hit)}
                >
                  <Cover title={hit.title} src={hit.artwork_url} />
                  <span className="meta">
                    <span className="title">
                      {hit.title}
                      {i > 0 && <span className="badge info" style={{ marginLeft: 8 }}>Alternatif sürüm</span>}
                    </span>
                    <span className="sub">
                      {hit.artist}
                      {hit.album ? ` · ${hit.album}` : ''}
                    </span>
                    {traitBadges(hit).length > 0 && (
                      <span className="live-traits">
                        {traitBadges(hit).map((b) => (
                          <span key={b} className="trait-pill">{b}</span>
                        ))}
                      </span>
                    )}
                  </span>
                  <span className="tail">
                    {hit.duration_ms ? <span>{clockDuration(hit.duration_ms)}</span> : null}
                    <span className="badge ok">Seç</span>
                  </span>
                </button>
              ))
            ) : (
              <div className="row" style={{ gap: 'var(--s-3)' }}>
                <Cover title={result.match.title ?? '?'} src={result.match.artwork_url} />
                <div>
                  <strong>{result.match.title}</strong>
                  <div className="small muted">{result.match.artist}{result.match.album ? ` · ${result.match.album}` : ''}</div>
                  <div className="small faint">Apple Music kataloğunda doğrudan sürüm bulunamadı.</div>
                </div>
              </div>
            )}
          </div>
        )}
      </div>
    </div>
  )
}
