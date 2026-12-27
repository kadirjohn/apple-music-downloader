import { fireEvent, render, screen, within } from '@testing-library/react'
import { MemoryRouter, useLocation } from 'react-router-dom'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { catalogApi, requestsApi } from '../api/endpoints'
import type { ArtistDiscographyResponse, CatalogAlbumDetail } from '../api/guest'
import { CatalogExplorer, parseCatalogLink, type CatalogBrowseApi } from '../components/CatalogExplorer'
import { SearchSuggestions } from '../components/SearchSuggestions'
import { memberBackend } from '../downloads/backends'
import { DownloadsProvider } from '../downloads/DownloadsProvider'
import { Search } from '../pages/Search'

const album: CatalogAlbumDetail = {
  storefront: 'us',
  id: '10',
  url: 'https://music.apple.com/us/album/a/10',
  title: 'Two Discs',
  artist_name: 'Band',
  artist_id: '7',
  track_count: 3,
  disc_count: 2,
  tracks: [
    { id: '1', url: 'https://music.apple.com/us/song/a/1', disc_number: 1, track_number: 1, name: 'First' },
    { id: '2', url: '', disc_number: 1, track_number: 2, name: 'Gone' },
    { id: '3', url: 'https://music.apple.com/us/song/c/3', disc_number: 2, track_number: 1, name: 'Other side' },
  ],
}

const discography = (include: string): ArtistDiscographyResponse => ({
  storefront: 'us',
  artist: { apple_id: '7', url: 'u', title: 'Band' },
  include,
  sections: [
    { id: 'albums', label: 'Albums', count: 1 },
    { id: 'singles', label: 'Singles & EPs', count: 1 },
    { id: 'music_videos', label: 'Music Videos', count: 1 },
  ],
  albums: [{ apple_id: include === 'singles' ? '12' : '11', url: 'u', title: include === 'singles' ? 'A single' : 'An album' }],
  next_offset: 0,
})

function fakeApi() {
  return {
    getAlbum: vi.fn(async () => album),
    getPlaylist: vi.fn(async () => album),
    getArtistAlbums: vi.fn(async (_id: string, q?: { include?: string }) => discography(q?.include ?? 'all')),
  } satisfies CatalogBrowseApi
}

describe('parseCatalogLink', () => {
  it('opens album, playlist and artist links and leaves single songs to the track path', () => {
    expect(parseCatalogLink('https://music.apple.com/tr/album/name/123456')).toEqual({ kind: 'album', id: '123456', storefront: 'tr' })
    expect(parseCatalogLink(' https://music.apple.com/us/album/123456 ')).toEqual({ kind: 'album', id: '123456', storefront: 'us' })
    expect(parseCatalogLink('https://music.apple.com/us/playlist/mix/pl.u-Ab12')).toEqual({ kind: 'playlist', id: 'pl.u-Ab12', storefront: 'us' })
    expect(parseCatalogLink('https://music.apple.com/tr/artist/mabel-matiz/450552292')).toEqual({ kind: 'artist', id: '450552292', storefront: 'tr' })
    for (const other of [
      'https://music.apple.com/us/album/name/123456?i=123457',
      'https://music.apple.com/us/song/name/123457',
      'https://music.apple.com/us/playlist/mine/p.personal',
      'https://example.com/us/album/name/123456',
      'blue train',
    ]) {
      expect(parseCatalogLink(other)).toBeNull()
    }
  })
})

describe('CatalogExplorer', () => {
  it('groups tracks by disc and hands the chosen one to the caller', async () => {
    const onSelectSong = vi.fn()
    const onOpen = vi.fn()
    render(<CatalogExplorer api={fakeApi()} stack={[{ kind: 'album', id: '10' }]} onOpen={onOpen} onBack={() => {}} onSelectSong={onSelectSong} />)

    const second = await screen.findByRole('region', { name: 'Disk 2' })
    expect(within(second).queryByText('First')).toBeNull()
    expect(screen.getByText('Gone').closest('button')).toBeDisabled()

    fireEvent.click(within(second).getByText('Other side'))
    expect(onSelectSong).toHaveBeenCalledWith(expect.objectContaining({ apple_id: '3', title: 'Other side', album: 'Two Discs', url: 'https://music.apple.com/us/song/c/3' }))

    fireEvent.click(screen.getByRole('button', { name: 'Band' }))
    expect(onOpen).toHaveBeenCalledWith({ kind: 'artist', id: '7', storefront: 'us' })
  })

  it('switches artist shelves using only the ones Apple listed', async () => {
    const api = fakeApi()
    const onOpen = vi.fn()
    render(<CatalogExplorer api={api} stack={[{ kind: 'artist', id: '7' }]} onOpen={onOpen} onBack={() => {}} onSelectSong={() => {}} />)

    await screen.findByText('An album')
    expect(screen.getAllByRole('tab').map((t) => t.textContent)).toEqual(['Tümü', 'Albümler', 'Tekliler ve EP’ler'])

    fireEvent.click(screen.getByRole('tab', { name: 'Tekliler ve EP’ler' }))
    fireEvent.click(await screen.findByText('A single'))
    expect(api.getArtistAlbums).toHaveBeenLastCalledWith('7', { storefront: undefined, include: 'singles' })
    expect(onOpen).toHaveBeenCalledWith({ kind: 'album', id: '12', storefront: 'us' })
  })
})

describe('Search history', () => {
  beforeEach(() => {
    vi.stubGlobal('matchMedia', () => ({ matches: false, addEventListener: () => {}, removeEventListener: () => {} }))
    vi.stubGlobal('EventSource', class { addEventListener() {} close() {} })
  })
  afterEach(() => {
    vi.unstubAllGlobals()
    vi.restoreAllMocks()
  })

  it('restores the explorer once and forgets it when closed', async () => {
    vi.spyOn(catalogApi, 'getAlbum').mockResolvedValue(album)
    vi.spyOn(requestsApi, 'list').mockResolvedValue({ requests: [], total: 0 })
    let state: unknown
    function Probe() {
      state = useLocation().state
      return null
    }
    render(
      <MemoryRouter initialEntries={[{ pathname: '/', state: { explorer: [{ kind: 'album', id: '10' }] } }]}>
        <DownloadsProvider backend={memberBackend}>
          <Search />
        </DownloadsProvider>
        <Probe />
      </MemoryRouter>,
    )
    await screen.findByText('Other side')
    expect(state).toHaveProperty('explorer')
    fireEvent.click(screen.getByRole('button', { name: 'Geri' }))
    expect(screen.queryByText('Other side')).toBeNull()
    expect(state).toBeNull()
  })
})

describe('Search suggestions menu', () => {
  beforeEach(() => {
    vi.stubGlobal('matchMedia', () => ({ matches: true, addEventListener: () => {}, removeEventListener: () => {} }))
    vi.stubGlobal('EventSource', class { addEventListener() {} close() {} })
  })
  afterEach(() => {
    vi.unstubAllGlobals()
    vi.restoreAllMocks()
  })

  it('does not reopen over the results of a term that was already searched', async () => {
    const suggestions = vi.spyOn(catalogApi, 'suggestions').mockResolvedValue(['mabel matiz'])
    vi.spyOn(catalogApi, 'search').mockResolvedValue({ query: 'mabel', query_kind: 'text', results: [], count: 0 })
    vi.spyOn(catalogApi, 'liveSearch').mockResolvedValue({ enabled: true, results: [] })
    vi.spyOn(requestsApi, 'list').mockResolvedValue({ requests: [], total: 0 })
    render(
      <MemoryRouter initialEntries={['/?q=mabel']}>
        <DownloadsProvider backend={memberBackend}>
          <Search />
        </DownloadsProvider>
      </MemoryRouter>,
    )
    const input = screen.getByLabelText('Arama')
    expect(input).toHaveFocus()
    await new Promise((r) => setTimeout(r, 250))
    expect(suggestions).not.toHaveBeenCalled()

    fireEvent.change(input, { target: { value: 'mabel m' } })
    expect(await screen.findByRole('option', { name: 'mabel matiz' })).toBeInTheDocument()
  })
})

describe('SearchSuggestions', () => {
  it('shows at most three rows', () => {
    render(<SearchSuggestions items={['a', 'b', 'c', 'd', 'e']} activeIndex={-1} onPick={() => {}} />)
    expect(screen.getAllByRole('option')).toHaveLength(3)
  })
})
