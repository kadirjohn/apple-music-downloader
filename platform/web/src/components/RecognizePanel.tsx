import { useEffect, useRef, useState } from 'react'
import { GuestError, type LiveCatalogSong, type RecognizeResponse } from '../api/guest'
import { Button } from './Button'
import { Cover } from './Cover'
import { IconAlert, IconRefresh, IconShazam, IconUpload, IconX } from './icons'
import { GlassLayer } from './liquid-glass/glass-layer'
import { clockDuration } from './ui'

const TARGET_RATE = 16000
// Progressive probe checkpoints (seconds): quick initial hit + expanding retries up to 20s.
const PROBE_SECS = [3.5, 7.5, 11.5, 16, 20]
const MAX_LISTEN_SECS = 22
const SILENCE_RMS_THRESHOLD = 0.008
const SILENCE_HINT_SECS = 3.5

type ListenPhase = 'idle' | 'listening' | 'searching' | 'expanding' | 'tough' | 'decoding' | 'file-matching'

interface PhaseCopy {
  title: string
  subtitle: string
  mode: 'eq' | 'dots'
}

const PHASE_COPY: Record<Exclude<ListenPhase, 'idle'>, PhaseCopy> = {
  listening: {
    title: 'Müzik dinleniyor',
    subtitle: 'Cihazının şarkıyı net duyduğundan emin ol',
    mode: 'eq',
  },
  searching: {
    title: 'Eşleşme aranıyor',
    subtitle: 'Lütfen bekle',
    mode: 'dots',
  },
  expanding: {
    title: 'Arama genişletiliyor',
    subtitle: 'Bir saniye daha…',
    mode: 'dots',
  },
  tough: {
    title: 'Bu biraz zorlu',
    subtitle: 'Son deneme yapılıyor…',
    mode: 'dots',
  },
  decoding: {
    title: 'Ses analiz ediliyor',
    subtitle: 'Dosyadan akustik parmak izi hazırlanıyor',
    mode: 'dots',
  },
  'file-matching': {
    title: 'Eşleşme aranıyor',
    subtitle: 'Shazam veritabanında kontrol ediliyor',
    mode: 'dots',
  },
}

/**
 * Area-averaging (box-filtered) downsampler to 16 kHz mono Int16 PCM.
 * Prevents frequencies above 8 kHz (hi-hats, sibilance) from aliasing into
 * Shazam's 250–5500 Hz landmark band when downsampling 48/44.1 kHz mics.
 */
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
  if (ratio > 1) {
    for (let i = 0; i < outLen; i++) {
      const start = i * ratio
      const end = Math.min(input.length, (i + 1) * ratio)
      const i0 = Math.floor(start)
      const i1 = Math.min(input.length - 1, Math.floor(end))
      let sum = 0
      let weight = 0
      for (let j = i0; j <= i1; j++) {
        const lo = Math.max(start, j)
        const hi = Math.min(end, j + 1)
        const w = Math.max(0, hi - lo)
        if (w > 0) {
          sum += (input[j] ?? 0) * w
          weight += w
        }
      }
      const s = Math.max(-1, Math.min(1, weight > 0 ? sum / weight : 0))
      out[i] = s < 0 ? Math.round(s * 32768) : Math.round(s * 32767)
    }
    return out
  }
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

async function decodeClipTo16kInt16(audio: AudioBuffer): Promise<Int16Array> {
  const maxSecs = 18
  const len = audio.length
  const mono = new Float32Array(len)
  for (let ch = 0; ch < audio.numberOfChannels; ch++) {
    const d = audio.getChannelData(ch)
    for (let i = 0; i < len; i++) mono[i] += d[i] / audio.numberOfChannels
  }
  const maxWin = Math.floor(maxSecs * audio.sampleRate)
  let slice = mono
  if (mono.length > maxWin) {
    const start = Math.min(Math.floor(mono.length * 0.2), mono.length - maxWin)
    slice = mono.subarray(start, start + maxWin)
  }

  // Prefer native OfflineAudioContext FIR resampler when available.
  if (typeof OfflineAudioContext !== 'undefined' && audio.sampleRate !== TARGET_RATE) {
    try {
      const targetLen = Math.max(1, Math.ceil((slice.length / audio.sampleRate) * TARGET_RATE))
      const offline = new OfflineAudioContext(1, targetLen, TARGET_RATE)
      const buf = offline.createBuffer(1, slice.length, audio.sampleRate)
      buf.copyToChannel(slice, 0)
      const src = offline.createBufferSource()
      src.buffer = buf
      src.connect(offline.destination)
      src.start(0)
      const rendered = await offline.startRendering()
      return resampleTo16kInt16(rendered.getChannelData(0), TARGET_RATE)
    } catch {
      // Fall back to area-averaging resampler below.
    }
  }
  return resampleTo16kInt16(slice, audio.sampleRate)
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

function isRateLimitedError(err: unknown): boolean {
  if (err instanceof GuestError) return err.status === 429 || err.code === 'rate_limited'
  if (err && typeof err === 'object' && 'status' in err) {
    return (err as { status?: number }).status === 429
  }
  return false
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
  const [phase, setPhase] = useState<ListenPhase>('idle')
  const [lowAudio, setLowAudio] = useState(false)
  const [result, setResult] = useState<RecognizeResponse | null>(null)
  const [error, setError] = useState('')
  const fileRef = useRef<HTMLInputElement>(null)
  const stageRef = useRef<HTMLDivElement>(null)
  const cleanupRef = useRef<(() => void) | null>(null)
  const abortRef = useRef<AbortController | null>(null)

  const resetVisualVars = () => {
    const el = stageRef.current
    if (!el) return
    el.style.setProperty('--amp', '0')
    for (let i = 0; i < 5; i++) el.style.setProperty(`--b${i}`, '0.28')
  }

  const stopListening = () => {
    cleanupRef.current?.()
    cleanupRef.current = null
    abortRef.current?.abort()
    abortRef.current = null
    setPhase('idle')
    setLowAudio(false)
    resetVisualVars()
  }

  useEffect(() => () => stopListening(), [])

  async function startMic() {
    stopListening()
    setError('')
    setResult(null)
    setLowAudio(false)
    if (!navigator.mediaDevices?.getUserMedia) {
      setError('Bu tarayıcı mikrofon erişimini desteklemiyor. Ses dosyası seçerek deneyebilirsin.')
      return
    }
    try {
      const stream = await navigator.mediaDevices.getUserMedia({
        audio: { echoCancellation: false, noiseSuppression: false, autoGainControl: false },
      })
      const ctx = new AudioContext()
      if (ctx.state === 'suspended') {
        await ctx.resume()
      }
      const src = ctx.createMediaStreamSource(stream)
      const analyser = ctx.createAnalyser()
      analyser.fftSize = 256
      analyser.smoothingTimeConstant = 0.72

      const proc = ctx.createScriptProcessor(4096, 1, 1)
      // Route through a zero-gain node so browsers keep ScriptProcessor active without speaker feedback.
      const mute = ctx.createGain()
      mute.gain.value = 0

      const chunks: Int16Array[] = []
      const freqBins = new Uint8Array(analyser.frequencyBinCount)
      let totalSamples = 0
      let nextProbeIdx = 0
      let inFlight = false
      let finished = false
      let heardAudio = false
      let silenceHintShown = false
      let currentPhase: ListenPhase = 'listening'
      let smoothAmp = 0
      let rafId = 0
      const controller = new AbortController()
      abortRef.current = controller

      const setPhaseIfChanged = (next: ListenPhase) => {
        if (currentPhase !== next) {
          currentPhase = next
          setPhase(next)
        }
      }

      const teardown = () => {
        if (finished) return
        finished = true
        if (rafId) cancelAnimationFrame(rafId)
        proc.onaudioprocess = null
        try {
          src.disconnect()
          analyser.disconnect()
          proc.disconnect()
          mute.disconnect()
        } catch {
          // Ignore disconnect errors on already-closed contexts.
        }
        stream.getTracks().forEach((t) => t.stop())
        void ctx.close().catch(() => undefined)
        resetVisualVars()
      }
      cleanupRef.current = teardown
      setPhase('listening')

      // Smooth 60fps audio-reactive visual loop writing CSS variables directly (zero React re-renders).
      const tickVisual = () => {
        if (finished) return
        analyser.getByteFrequencyData(freqBins)
        // Focus on vocal + musical bins (roughly 150 Hz – 4.5 kHz) for crisp symmetrical 5-bar EQ.
        const bandRanges: [number, number][] = [
          [2, 5],
          [5, 11],
          [11, 20],
          [20, 34],
          [34, 54],
        ]
        // Symmetrical ordering (outer bars lower, center bar fullest) like Shazam's equalizer.
        const symOrder = [4, 2, 0, 1, 3]
        let peak = 0
        const el = stageRef.current
        if (el) {
          for (let i = 0; i < 5; i++) {
            const [lo, hi] = bandRanges[symOrder[i]]
            let acc = 0
            for (let b = lo; b < hi && b < freqBins.length; b++) acc += freqBins[b]
            const avg = acc / Math.max(1, hi - lo) / 255
            if (avg > peak) peak = avg
            const bar = Math.min(1, 0.22 + avg * 1.15)
            el.style.setProperty(`--b${i}`, bar.toFixed(3))
          }
          smoothAmp = smoothAmp * 0.78 + Math.min(1, peak * 1.25) * 0.22
          el.style.setProperty('--amp', smoothAmp.toFixed(3))
        }
        rafId = requestAnimationFrame(tickVisual)
      }
      rafId = requestAnimationFrame(tickVisual)

      const runProbe = async (probeIdx: number, isFinal: boolean) => {
        if (finished || inFlight) return
        inFlight = true
        // Advance Shazam-like listening stage copy cleanly along the probe timeline.
        if (probeIdx === 0) setPhaseIfChanged('searching')
        else if (probeIdx === 2) setPhaseIfChanged('expanding')
        else if (probeIdx >= 3 || isFinal) setPhaseIfChanged('tough')

        try {
          // Early probes use latest 12s window; later expanding probes send up to 18s so backend picks top windows.
          const winSecs = probeIdx >= 2 ? 18 : 12
          const pcm = concatInt16(chunks, winSecs * TARGET_RATE)
          const res = await recognize(int16ToBase64(pcm), controller.signal)
          if (controller.signal.aborted || finished) return
          if (res.matched) {
            teardown()
            cleanupRef.current = null
            setPhase('idle')
            setLowAudio(false)
            setResult(res)
            return
          }
          if (isFinal) {
            teardown()
            cleanupRef.current = null
            setPhase('idle')
            setLowAudio(false)
            setResult(res)
          }
        } catch (err) {
          if (controller.signal.aborted || finished) return
          if (isFinal || isRateLimitedError(err)) {
            teardown()
            cleanupRef.current = null
            setPhase('idle')
            setLowAudio(false)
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
        if (rms >= SILENCE_RMS_THRESHOLD) {
          heardAudio = true
          if (silenceHintShown) {
            silenceHintShown = false
            setLowAudio(false)
          }
        }

        const pcm = resampleTo16kInt16(input, ctx.sampleRate)
        chunks.push(pcm)
        totalSamples += pcm.length
        const sec = totalSamples / TARGET_RATE

        if (!heardAudio && !silenceHintShown && sec >= SILENCE_HINT_SECS) {
          silenceHintShown = true
          setLowAudio(true)
        }

        if (nextProbeIdx < PROBE_SECS.length && sec >= PROBE_SECS[nextProbeIdx] && !inFlight) {
          const idx = nextProbeIdx
          const isFinal = idx === PROBE_SECS.length - 1
          nextProbeIdx++
          void runProbe(idx, isFinal)
        } else if (sec >= MAX_LISTEN_SECS && !inFlight) {
          void runProbe(PROBE_SECS.length - 1, true)
        }
      }

      src.connect(analyser)
      src.connect(proc)
      proc.connect(mute)
      mute.connect(ctx.destination)
    } catch (err) {
      const name = err instanceof DOMException ? err.name : ''
      if (name === 'NotAllowedError' || name === 'PermissionDeniedError') {
        setError('Mikrofon izni reddedildi. İzin ver veya bir ses dosyası seç.')
      } else if (name === 'NotFoundError' || name === 'DevicesNotFoundError') {
        setError('Mikrofon bulunamadı. Ses dosyası seçerek de şarkı tanıyabilirsin.')
      } else {
        setError('Mikrofon başlatılamadı. Ses dosyası seçerek de tanıyabilirsin.')
      }
      setPhase('idle')
    }
  }

  async function onPickFile(file: File | null) {
    if (!file) return
    stopListening()
    setError('')
    setResult(null)
    setPhase('decoding')
    const controller = new AbortController()
    abortRef.current = controller
    try {
      const buf = await file.arrayBuffer()
      const ctx = new AudioContext()
      const audio = await ctx.decodeAudioData(buf.slice(0))
      void ctx.close().catch(() => undefined)
      const pcm = await decodeClipTo16kInt16(audio)
      if (controller.signal.aborted) return
      setPhase('file-matching')
      const res = await recognize(int16ToBase64(pcm), controller.signal)
      if (!controller.signal.aborted) {
        setResult(res)
        setPhase('idle')
      }
    } catch (err) {
      if (!controller.signal.aborted) {
        setError(err instanceof Error ? err.message : 'Ses dosyası çözümlenemedi.')
        setPhase('idle')
      }
    }
  }

  const active = phase !== 'idle'
  const matched = Boolean(result?.matched)
  const noMatch = Boolean(result && !result.matched && !active)
  const allHits: LiveCatalogSong[] = []
  if (result?.song) allHits.push(result.song)
  if (result?.editions) allHits.push(...result.editions)
  const activeCopy = active ? PHASE_COPY[phase] : null
  const stageMode = active ? 'listening' : matched ? 'matched' : noMatch ? 'no-result' : 'idle'

  return (
    <div
      ref={stageRef}
      className={`recognize-panel capsule shazam-stage is-${stageMode}`}
      data-phase={phase}
      data-glass-host=""
    >
      <GlassLayer surface="hybrid" swell={false} />
      <div className="shazam-clip">
        <div className="shazam-aura" aria-hidden="true" />
        <div className="shazam-inner">
          <div className="shazam-topbar">
            <div className="shazam-badge">
              <IconShazam size={15} />
              <span>Shazam</span>
            </div>
            <Button
              variant="ghost"
              size="sm"
              iconOnly
              icon={<IconX size={16} />}
              aria-label="Kapat"
              onClick={() => {
                stopListening()
                onClose()
              }}
            />
          </div>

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

          {/* Idle & Active Listening Stage */}
          {!matched && !noMatch && (
            <div className="shazam-canvas">
              <div className="shazam-orb-wrap">
                {active && (
                  <>
                    <span className="shazam-sonar s1" aria-hidden="true" />
                    <span className="shazam-sonar s2" aria-hidden="true" />
                    <span className="shazam-sonar s3" aria-hidden="true" />
                  </>
                )}
                <span className="shazam-halo h3" aria-hidden="true" />
                <span className="shazam-halo h2" aria-hidden="true" />
                <span className="shazam-halo h1" aria-hidden="true" />

                <button
                  type="button"
                  className="shazam-orb"
                  aria-label={active ? 'Dinlemeyi durdur' : 'Şarkıyı dinlemek için dokun'}
                  onClick={() => (active ? stopListening() : void startMic())}
                >
                  <span className="shazam-orb-specular" aria-hidden="true" />
                  <IconShazam size={46} strokeWidth={2.5} className="shazam-orb-mark" />
                </button>
              </div>

              {active && activeCopy ? (
                <div className="shazam-status">
                  {activeCopy.mode === 'eq' ? (
                    <div className="shazam-eq" aria-hidden="true">
                      <span className="bar b0" />
                      <span className="bar b1" />
                      <span className="bar b2" />
                      <span className="bar b3" />
                      <span className="bar b4" />
                    </div>
                  ) : (
                    <div className="shazam-dots" aria-hidden="true">
                      <span />
                      <span />
                      <span />
                      <span />
                      <span />
                    </div>
                  )}

                  <div key={phase} className="shazam-phrase">
                    <strong className="shazam-title">{activeCopy.title}</strong>
                    <span className="shazam-sub">
                      {lowAudio && phase === 'listening'
                        ? 'Ses çok kısık görünüyor — müziğe biraz yaklaş'
                        : activeCopy.subtitle}
                    </span>
                  </div>

                  <button type="button" className="shazam-cancel-link" onClick={stopListening}>
                    Vazgeç
                  </button>
                </div>
              ) : (
                <div className="shazam-idle-copy">
                  <strong className="shazam-title">Dinlemek için dokun</strong>
                  <span className="shazam-sub">Çalan şarkıyı mikrofona dinlet ya da ses dosyası yükle</span>
                  <div className="shazam-actions">
                    <Button variant="glass" size="sm" icon={<IconUpload size={15} />} onClick={() => fileRef.current?.click()}>
                      Ses dosyası seç
                    </Button>
                  </div>
                </div>
              )}
            </div>
          )}

          {/* No Result State (matches classic Shazam clean retry card) */}
          {noMatch && (
            <div className="shazam-empty">
              <div className="shazam-empty-icon" aria-hidden="true">!</div>
              <strong className="shazam-title">Sonuç bulunamadı</strong>
              <span className="shazam-sub">Üzgünüz, bunu tam yakalayamadık. Müziğe biraz daha yaklaşıp tekrar dene.</span>
              <div className="shazam-actions">
                <Button variant="primary" icon={<IconRefresh size={15} />} onClick={() => void startMic()}>
                  Tekrar dene
                </Button>
                <Button variant="glass" icon={<IconUpload size={15} />} onClick={() => fileRef.current?.click()}>
                  Ses dosyası seç
                </Button>
              </div>
            </div>
          )}

          {/* Error Banner */}
          {error && (
            <div className="banner err" role="alert">
              <IconAlert size={16} />
              <span>{error}</span>
            </div>
          )}

          {/* Matched Track Result */}
          {matched && result && (
            <div className="shazam-matched">
              {allHits.length > 0 ? (
                <>
                  <div className="shazam-hero-match">
                    <Cover title={allHits[0].title} src={allHits[0].artwork_url} />
                    <div className="shazam-hero-meta">
                      <span className="shazam-match-kicker">Eşleşme bulundu</span>
                      <strong className="shazam-hero-title">{allHits[0].title}</strong>
                      <span className="shazam-hero-sub">
                        {allHits[0].artist}
                        {allHits[0].album ? ` · ${allHits[0].album}` : ''}
                      </span>
                      {traitBadges(allHits[0]).length > 0 && (
                        <span className="live-traits">
                          {traitBadges(allHits[0]).map((b) => (
                            <span key={b} className="trait-pill">{b}</span>
                          ))}
                        </span>
                      )}
                    </div>
                    <div className="shazam-hero-cta">
                      <Button variant="primary" onClick={() => onSelectSong(allHits[0])}>
                        Seç ve indir
                      </Button>
                    </div>
                  </div>

                  {allHits.length > 1 && (
                    <div className="recognize-matches">
                      <span className="small faint" style={{ paddingLeft: 4 }}>Alternatif sürümler</span>
                      {allHits.slice(1).map((hit, i) => (
                        <button
                          key={`${hit.apple_id}-${i}`}
                          type="button"
                          className="pub-result"
                          onClick={() => onSelectSong(hit)}
                        >
                          <Cover title={hit.title} src={hit.artwork_url} />
                          <span className="meta">
                            <span className="title">{hit.title}</span>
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
                      ))}
                    </div>
                  )}
                </>
              ) : (
                <div className="shazam-hero-match">
                  <Cover title={result.match.title ?? '?'} src={result.match.artwork_url} />
                  <div className="shazam-hero-meta">
                    <span className="shazam-match-kicker">Shazam eşleşmesi</span>
                    <strong className="shazam-hero-title">{result.match.title}</strong>
                    <span className="shazam-hero-sub">
                      {result.match.artist}
                      {result.match.album ? ` · ${result.match.album}` : ''}
                    </span>
                    <span className="small faint">Apple Music kataloğunda doğrudan sürüm bulunamadı.</span>
                  </div>
                </div>
              )}

              <div className="shazam-match-footer">
                <Button variant="glass" size="sm" icon={<IconShazam size={14} />} onClick={() => void startMic()}>
                  Başka şarkı tanı
                </Button>
                <Button variant="ghost" size="sm" icon={<IconUpload size={14} />} onClick={() => fileRef.current?.click()}>
                  Ses dosyası seç
                </Button>
              </div>
            </div>
          )}
        </div>
      </div>
    </div>
  )
}
