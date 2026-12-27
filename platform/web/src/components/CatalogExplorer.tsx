import { useEffect, useRef, useState } from 'react'
import { ApiError } from '../api/client'
import {
  GuestError,
  type ArtistAlbumsQuery,
  type ArtistDiscographyResponse,
  type CatalogAlbumDetail,
  type CatalogTrack,
  type LiveCatalogHit,
  type LiveCatalogSong,
  type LiveSearchResponse,
} from '../api/guest'
import { Button } from './Button'
import { Cover } from './Cover'
import { IconChevronRight } from './icons'
import { traitBadges } from './RecognizePanel'
import { Empty, TrackListSkeleton, clockDuration } from './ui'

export interface ExplorerTarget {
  kind: 'album' | 'playlist' | 'artist'
  id: string
  storefront?: string
}

/** The member and visitor clients both answer these. */
export interface CatalogBrowseApi {
  getAlbum(id: string, storefront?: string): Promise<CatalogAlbumDetail>
  getPlaylist(id: string, storefront?: string): Promise<CatalogAlbumDetail>
  getArtistAlbums(id: string, query?: ArtistAlbumsQuery): Promise<ArtistDiscographyResponse>
}

export interface CatalogShelfData {
  storefront?: string
  artists: LiveCatalogHit[]
  albums: LiveCatalogHit[]
  playlists: LiveCatalogHit[]
}

export function shelvesOf(live: LiveSearchResponse | null): CatalogShelfData | null {
  if (!live) return null
  return { storefront: live.storefront, artists: live.artists ?? [], albums: live.albums ?? [], playlists: live.playlists ?? [] }
}

export function hasShelves(data: CatalogShelfData | null): boolean {
  return Boolean(data && data.artists.length + data.albums.length + data.playlists.length > 0)
}

/**
 * An Apple Music album, playlist or artist link. An album link with `?i=` names one song,
 * so it is left to the single-track path.
 */
export function parseCatalogLink(input: string): ExplorerTarget | null {
  let url: URL
  try {
    url = new URL(input.trim())
  } catch {
    return null
  }
  if (!/^https?:$/.test(url.protocol) || !/^(beta\.)?music\.apple\.com$/.test(url.hostname)) return null
  const [storefront, kind, ...rest] = url.pathname.split('/').filter(Boolean)
  if (!/^[a-z]{2}$/i.test(storefront ?? '') || rest.length < 1 || rest.length > 2) return null
  const id = rest[rest.length - 1]
  if (kind === 'album' && /^\d{1,20}$/.test(id) && !url.searchParams.has('i')) {
    return { kind: 'album', id, storefront: storefront.toLowerCase() }
  }
  if (kind === 'artist' && /^\d{1,20}$/.test(id)) {
    return { kind: 'artist', id, storefront: storefront.toLowerCase() }
  }
  if (kind === 'playlist' && /^pl\.[A-Za-z0-9._-]{1,200}$/.test(id)) {
    return { kind: 'playlist', id, storefront: storefront.toLowerCase() }
  }
  return null
}

/** Apple's artist shelves, by the ids the server passes through. */
const SECTION_LABELS: Record<string, string> = {
  albums: 'Albümler',
  singles: 'Tekliler ve EP’ler',
  live: 'Canlı',
  compilations: 'Derlemeler',
  appears_on: 'Yer Aldıkları',
}

const year = (date?: string) => date?.slice(0, 4) ?? ''

function errorText(err: unknown): string {
  return err instanceof GuestError || err instanceof ApiError ? err.message : 'Sunucuya ulaşılamadı.'
}

function AlbumCards({ items, onPick, sub }: { items: LiveCatalogHit[]; onPick: (hit: LiveCatalogHit) => void; sub: (hit: LiveCatalogHit) => string }) {
  return (
    <>
      {items.map((hit) => (
        <button key={hit.apple_id} type="button" className="shelf-card" onClick={() => onPick(hit)}>
          <Cover title={hit.title} src={hit.artwork_url} />
          <span className="shelf-title">{hit.title}</span>
          <span className="shelf-sub">{sub(hit)}</span>
        </button>
      ))}
    </>
  )
}

export function CatalogShelves({ data, onOpen }: { data: CatalogShelfData; onOpen: (target: ExplorerTarget) => void }) {
  const { storefront } = data
  if (!hasShelves(data)) return null
  return (
    <div className="shelves">
      {data.artists.length > 0 && (
        <section aria-label="Sanatçılar">
          <h2 className="section-title">Sanatçılar</h2>
          <div className="shelf">
            {data.artists.map((a) => (
              <button key={a.apple_id} type="button" className="artist-chip" onClick={() => onOpen({ kind: 'artist', id: a.apple_id, storefront })}>
                <Cover title={a.title} src={a.artwork_url} />
                <span className="shelf-title">{a.title}</span>
              </button>
            ))}
          </div>
        </section>
      )}
      {data.albums.length > 0 && (
        <section aria-label="Albümler">
          <h2 className="section-title">Albümler</h2>
          <div className="shelf">
            <AlbumCards items={data.albums} sub={(h) => h.artist ?? ''} onPick={(h) => onOpen({ kind: 'album', id: h.apple_id, storefront })} />
          </div>
        </section>
      )}
      {data.playlists.length > 0 && (
        <section aria-label="Çalma listeleri">
          <h2 className="section-title">Çalma listeleri</h2>
          <div className="shelf">
            <AlbumCards items={data.playlists} sub={(h) => h.artist ?? ''} onPick={(h) => onOpen({ kind: 'playlist', id: h.apple_id, storefront })} />
          </div>
        </section>
      )}
    </div>
  )
}

interface ExplorerProps {
  api: CatalogBrowseApi
  /** Root first; the last entry is on screen. Back from the root closes the explorer. */
  stack: ExplorerTarget[]
  busyUrl?: string | null
  onOpen: (target: ExplorerTarget) => void
  onBack: () => void
  onSelectSong: (song: LiveCatalogSong) => void
}

export function CatalogExplorer({ stack, onBack, ...rest }: ExplorerProps) {
  return (
    <div className="explorer">
      {stack.map((target, i) => (
        // Earlier levels stay mounted, so Back keeps their shelf and what was loaded.
        <div key={`${i}-${target.kind}-${target.id}`} hidden={i !== stack.length - 1}>
          <Level target={target} onBack={onBack} {...rest} />
        </div>
      ))}
    </div>
  )
}

type LevelProps = Omit<ExplorerProps, 'stack'> & { target: ExplorerTarget }

function Level({ target, onBack, ...rest }: LevelProps) {
  const top = useRef<HTMLDivElement>(null)
  useEffect(() => top.current?.scrollIntoView?.({ block: 'nearest' }), [])
  return (
    <div ref={top} className="explorer-level">
      <Button size="sm" className="explorer-back" onClick={onBack}>
        <span className="explorer-back-arrow" aria-hidden="true">
          <IconChevronRight size={14} />
        </span>
        Geri
      </Button>
      {target.kind === 'artist' ? <ArtistView target={target} {...rest} /> : <AlbumView target={target} {...rest} />}
    </div>
  )
}

type ViewProps = Omit<LevelProps, 'onBack'>

function AlbumView({ api, target, busyUrl, onOpen, onSelectSong }: ViewProps) {
  const [album, setAlbum] = useState<CatalogAlbumDetail | null>(null)
  const [problem, setProblem] = useState('')
  const { kind, id, storefront } = target

  useEffect(() => {
    let left = false
    const pending = kind === 'playlist' ? api.getPlaylist(id, storefront) : api.getAlbum(id, storefront)
    pending.then(
      (a) => !left && setAlbum(a),
      (err: unknown) => !left && setProblem(errorText(err)),
    )
    return () => {
      left = true
    }
  }, [api, kind, id, storefront])

  if (problem) return <Empty title="Açılamadı" hint={problem} />
  if (!album) return <TrackListSkeleton rows={6} />

  const discs = [...new Set(album.tracks.map((t) => t.disc_number))]
  const badges = traitBadges(album)
  const facts = [year(album.release_date), album.genre, `${album.track_count} parça`].filter(Boolean).join(' · ')

  function pick(t: CatalogTrack) {
    onSelectSong({
      apple_id: t.id,
      url: t.url,
      title: t.name,
      artist: t.artist_name ?? '',
      album: kind === 'album' ? album!.title : t.album_name,
      artwork_url: t.artwork_url || album!.artwork_url,
      duration_ms: t.duration_ms,
      audio_traits: t.audio_traits,
      apple_digital_master: t.apple_digital_master,
      content_rating: t.content_rating,
    })
  }

  return (
    <>
      <header className="explorer-head">
        <Cover title={album.title} src={album.artwork_url} />
        <div className="explorer-meta">
          <h2>{album.title}</h2>
          {album.artist_name &&
            (album.artist_id ? (
              <button type="button" className="explorer-artist" onClick={() => onOpen({ kind: 'artist', id: album.artist_id!, storefront: album.storefront })}>
                {album.artist_name}
              </button>
            ) : (
              <p>{album.artist_name}</p>
            ))}
          <p className="muted small">{facts}</p>
          {badges.length > 0 && (
            <span className="live-traits">
              {badges.map((b) => (
                <span key={b} className="trait-pill">{b}</span>
              ))}
            </span>
          )}
        </div>
      </header>
      {discs.map((disc) => (
        <section key={disc} aria-label={`Disk ${disc}`}>
          {discs.length > 1 && <h3 className="section-title">Disk {disc}</h3>}
          <div className="pub-list">
            {album.tracks
              .filter((t) => t.disc_number === disc)
              .map((t) => {
                const busy = busyUrl === t.url && t.url !== ''
                // Visitors and members can only bring in songs Apple actually offers.
                const unavailable = !t.url || Boolean(t.kind)
                return (
                  <button key={`${t.track_number}-${t.id}`} type="button" className="pub-result" disabled={busy || unavailable} onClick={() => pick(t)}>
                    {kind === 'playlist' ? <Cover title={t.name} src={t.artwork_url} /> : <span className="track-number">{t.track_number}</span>}
                    <span className="meta">
                      <span className="title">{t.name}</span>
                      <span className="sub">{t.artist_name}</span>
                    </span>
                    <span className="tail">
                      {busy ? (
                        <span className="small muted">Hazırlanıyor…</span>
                      ) : unavailable ? (
                        <span className="small muted">{t.kind ? 'Video' : 'Kullanılamıyor'}</span>
                      ) : t.duration_ms ? (
                        <span>{clockDuration(t.duration_ms)}</span>
                      ) : null}
                    </span>
                  </button>
                )
              })}
          </div>
        </section>
      ))}
    </>
  )
}

interface ReleasePage {
  include: string
  items: LiveCatalogHit[]
  next: number
}

function ArtistView({ api, target, onOpen }: ViewProps) {
  const { id, storefront } = target
  const [include, setInclude] = useState('all')
  const [head, setHead] = useState<ArtistDiscographyResponse | null>(null)
  const [page, setPage] = useState<ReleasePage | null>(null)
  const [loadingMore, setLoadingMore] = useState(false)
  const [problem, setProblem] = useState('')
  // The shelf on screen: a late answer for another one is dropped.
  const shown = useRef(include)
  shown.current = include

  useEffect(() => {
    let left = false
    setProblem('')
    setLoadingMore(false)
    api.getArtistAlbums(id, { storefront, include }).then(
      (res) => {
        if (left) return
        setHead(res)
        setPage({ include, items: res.albums, next: res.next_offset })
      },
      (err: unknown) => !left && setProblem(errorText(err)),
    )
    return () => {
      left = true
    }
  }, [api, id, storefront, include])

  function more(from: ReleasePage) {
    setLoadingMore(true)
    api.getArtistAlbums(id, { storefront, include: from.include, offset: from.next }).then(
      (res) => {
        if (shown.current !== from.include) return
        const have = new Set(from.items.map((h) => h.apple_id))
        setPage({ include: from.include, items: [...from.items, ...res.albums.filter((h) => !have.has(h.apple_id))], next: res.next_offset })
        setLoadingMore(false)
      },
      (err: unknown) => {
        if (shown.current !== from.include) return
        setProblem(errorText(err))
        setLoadingMore(false)
      },
    )
  }

  if (problem && !head) return <Empty title="Açılamadı" hint={problem} />
  if (!head) return <TrackListSkeleton rows={6} />

  const tabs = head.sections.filter((s) => SECTION_LABELS[s.id])
  const current = page?.include === include ? page : null
  const name = head.artist?.title ?? ''

  return (
    <>
      <header className="explorer-head is-artist">
        <Cover title={name} src={head.artist?.artwork_url} />
        <div className="explorer-meta">
          <h2>{name}</h2>
          {head.artist?.genre && <p className="muted small">{head.artist.genre}</p>}
        </div>
      </header>
      {tabs.length > 0 && (
        <div className="explorer-tabs" role="tablist" aria-label="Yayın türü">
          {[{ id: 'all' }, ...tabs].map((s) => (
            <button key={s.id} type="button" role="tab" aria-selected={include === s.id} onClick={() => setInclude(s.id)}>
              {SECTION_LABELS[s.id] ?? 'Tümü'}
            </button>
          ))}
        </div>
      )}
      {problem && <Empty title="Açılamadı" hint={problem} />}
      {!current && !problem && <TrackListSkeleton rows={4} />}
      {current && (
        <>
          <div className="release-grid">
            <AlbumCards
              items={current.items}
              sub={(h) => [year(h.release_date), SECTION_LABELS[h.release_kind ?? '']].filter(Boolean).join(' · ')}
              onPick={(h) => onOpen({ kind: 'album', id: h.apple_id, storefront: head.storefront })}
            />
          </div>
          {current.next > 0 && (
            <button type="button" className="btn sm explorer-more" disabled={loadingMore} onClick={() => more(current)}>
              {loadingMore ? 'Yükleniyor…' : 'Daha fazla'}
            </button>
          )}
        </>
      )}
    </>
  )
}
