import { useEffect, useState } from 'react'
import { Link, useParams } from 'react-router-dom'
import { GlassTabs } from '@/components/liquid-glass/glass-tabs'
import { ApiError, type TrackDetail } from '../api/client'
import { catalogApi, requestsApi } from '../api/endpoints'
import { useGuestOpen, useStatus } from '../api/status'
import { Button } from '../components/Button'
import { Cover, setAmbience } from '../components/Cover'
import { IconCheck, IconDownload, IconSend, IconShare } from '../components/icons'
import { Toggle } from '../components/Toggle'
import { ErrorBanner, RadioCards, Skeleton, StateBadge, TagList, clockDuration, formatBytes } from '../components/ui'
import { DownloadButton, DownloadNote, GlassProgressBar, levelOf } from '../downloads/DownloadButton'
import { useDownloads } from '../downloads/DownloadsProvider'
import { shareTrack } from '../share'
import { webChoice } from './Search'

type Way = 'web' | 'telegram'

export function Track() {
  const { trackId = '' } = useParams<{ trackId: string }>()
  const [track, setTrack] = useState<TrackDetail | null>(null)
  const [profileId, setProfileId] = useState('')
  const [way, setWay] = useState<Way>('web')
  const [error, setError] = useState('')
  const downloads = useDownloads()
  const guestOpen = useGuestOpen()
  const status = useStatus()

  useEffect(() => {
    let left = false
    catalogApi
      .track(trackId)
      .then((t) => {
        if (left) return
        setTrack(t)
        setAmbience(t.title)
        document.title = `${t.title} · ${t.artist}`
        // A profile the source cannot serve is never chosen for the member, so the first
        // press always does something.
        const first =
          t.available_profiles.find((p) => p.availability === 'ready') ??
          t.available_profiles.find((p) => p.availability === 'needs_acquisition')
        setProfileId(first?.profile_id ?? '')
        setWay(t.permitted_modes.length > 0 && t.permitted_modes.every((m) => m === 'telegram_native') ? 'telegram' : 'web')
      })
      .catch((err: unknown) => {
        if (!left) setError(err instanceof ApiError ? err.message : 'Parça yüklenemedi.')
      })
    return () => {
      left = true
    }
  }, [trackId])

  // Once its file has been made, the server knows its format and size; show them.
  const stage = downloads.forTrack(trackId)?.stage
  const finished = stage === 'done' || stage === 'handed_off'
  useEffect(() => {
    if (finished) catalogApi.track(trackId).then(setTrack, () => undefined)
  }, [finished, trackId])

  if (error) return <ErrorBanner message={error} />
  if (!track) return <TrackSkeleton />

  const canTelegram = track.permitted_modes.includes('telegram_native')
  // An empty list means nothing has been prepared yet, not that nothing is allowed.
  const canWeb = track.permitted_modes.length === 0 || track.permitted_modes.some((m) => m !== 'telegram_native')
  const usable = track.available_profiles.filter((p) => p.availability !== 'unavailable')
  const item = downloads.forTrack(track.track_id)
  const wanted = webChoice(track, profileId)

  return (
    <>
      <div className="track-hero">
        <Cover title={track.title} src={track.artwork_url} level={levelOf(item, downloads.asking.has(track.track_id))} settled={item?.stage === 'done'} />
        <div style={{ minWidth: 0 }}>
          <h1>{track.title}</h1>
          <div className="who">{track.artist}</div>
          <div className="specs">
            {track.album && <span>{track.album}</span>}
            {track.duration_ms ? <span>{clockDuration(track.duration_ms)}</span> : null}
            {track.release_date && <span>{track.release_date}</span>}
            {track.isrc && <span>{track.isrc}</span>}
          </div>
          <div className="panel-actions">
            {canTelegram && canWeb && (
              <GlassTabs<Way>
                aria-label="Teslim yöntemi"
                size="lg"
                value={way}
                onValueChange={setWay}
                options={[
                  { value: 'web', label: 'İndir', icon: <IconDownload /> },
                  { value: 'telegram', label: 'Telegram', icon: <IconSend /> },
                ]}
              />
            )}
            {way === 'web' ? (
              <DownloadButton wanted={wanted} />
            ) : (
              <TelegramButton key={`${track.track_id}:${profileId}`} trackId={track.track_id} profileId={profileId} />
            )}
            <Button
              variant="glass"
              size="lg"
              iconOnly
              icon={<IconShare />}
              aria-label="Paylaş"
              title="Paylaş"
              onClick={() =>
                void shareTrack({ trackId: track.track_id, title: track.title, artist: track.artist }, { guestOpen: guestOpen === true, publicUrl: status?.public_url })
              }
            />
          </div>
          {way === 'web' && <GlassProgressBar wanted={wanted} />}
          {way === 'web' && <DownloadNote wanted={wanted} />}
          {!track.source_mapped && <span className="badge warn">Kaynak eşleşmesi yok</span>}
          <TagList tags={track.tags} />
        </div>
      </div>

      <div className="stack">
        <section>
          <h2 className="section-title">Kalite</h2>
          {usable.length === 0 ? (
            <p className="muted">Bu parça için indirilebilir bir kalite yok.</p>
          ) : (
            <RadioCards
              label="Kalite"
              value={profileId}
              onChange={setProfileId}
              options={usable.map((p) => ({
                value: p.profile_id,
                title: p.display_name,
                mark: <StateBadge state={p.availability} />,
                hint: [
                  p.actual_container ? p.actual_container.toUpperCase() : 'Biçim hazırlanınca belli olur',
                  p.actual_codec?.toUpperCase() === p.actual_container?.toUpperCase() ? '' : p.actual_codec,
                  p.bytes ? formatBytes(p.bytes) : '',
                ]
                  .filter(Boolean)
                  .join(' · '),
              }))}
            />
          )}
        </section>
        {way === 'web' && canWeb && (
          <div className="card toggle-row">
            <Toggle
              label="Bu tarayıcıda da sakla"
              description="İnternetsiz dinler, sunucuya gitmeden yeniden kaydedersiniz. Bu tarayıcıyı kullanan herkes görebilir."
              checked={downloads.keep}
              onChange={downloads.setKeep}
            />
          </div>
        )}
      </div>
    </>
  )
}

/** Telegram delivers it, so there is nothing to wait for here: ask, then follow the request. */
function TelegramButton({ trackId, profileId }: { trackId: string; profileId: string }) {
  const [state, setState] = useState<'idle' | 'busy' | 'sent'>('idle')
  const [error, setError] = useState('')
  const [fallback, setFallback] = useState(true)

  async function send() {
    setState('busy')
    setError('')
    try {
      // randomUUID needs HTTPS, and a home server is often opened without it.
      const key = crypto.randomUUID?.() ?? `web-${Date.now()}-${Math.random().toString(36).slice(2)}`
      await requestsApi.create(trackId, profileId, 'telegram_first', fallback, key)
      setState('sent')
    } catch (err) {
      setError(err instanceof ApiError ? err.message : 'Talep oluşturulamadı.')
      setState('idle')
    }
  }

  if (state === 'sent') {
    return (
      <>
        <span className="badge ok">
          <IconCheck size={13} />
          Talep oluşturuldu
        </span>
        <Button variant="primary" size="lg" asChild>
          <Link to="/requests">Taleplerime git</Link>
        </Button>
      </>
    )
  }
  return (
    <>
      <Button variant="primary" size="lg" icon={<IconSend />} busy={state === 'busy'} disabled={!profileId || state === 'busy'} onClick={() => void send()}>
        Telegram’a gönder
      </Button>
      <label className="check-row" style={{ order: 9, flexBasis: '100%' }}>
        <input type="checkbox" checked={fallback} onChange={(e) => setFallback(e.target.checked)} />
        Telegram’a ulaşmazsa web indirmesine izin ver
      </label>
      {error && (
        <div style={{ order: 10, flexBasis: '100%' }}>
          <ErrorBanner message={error} />
        </div>
      )}
    </>
  )
}

function TrackSkeleton() {
  return (
    <div className="track-hero" aria-busy="true" aria-label="Yükleniyor">
      <div className="skeleton" style={{ width: '100%', height: 'auto', aspectRatio: 1, borderRadius: 24 }} />
      <div style={{ width: '100%' }}>
        <Skeleton lines={4} />
      </div>
    </div>
  )
}
