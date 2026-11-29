import { afterEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { MemoryRouter, Route, Routes } from 'react-router'
import { api } from '../api/client'
import type { DriveNode, Me, SavedSearch, SearchHit } from '../api/types'
import { SessionProvider, type Session } from '../lib/session'
import { SavedSearchPage } from './SavedSearchPage'
import { SearchPage } from './SearchPage'

function hit(id: string): SearchHit {
  const node = {
    id,
    parent_id: 'p',
    kind: 'file',
    name: `${id}.glb`,
    size: 1,
    mime: 'model/gltf-binary',
    restricted: false,
    created_at: '',
    updated_at: '2026-11-01T00:00:00Z',
    created_by: null,
    current_version: null,
    role: 'viewer',
    can: { read: true, upload: false, write: false, delete: false, share: false, manage: false },
    uri: '',
    thumbnail: false,
    indexed: 'semantic',
    trashed_at: null,
  } as DriveNode
  return { node, score: 1, match: 'filter', snippets: [] }
}

const session = { me: { root_id: 'root', user: { id: 'u1', name: 'Ada', base_role: 'member' } } as unknown as Me, config: {}, signOut: async () => {} } as unknown as Session

function wrap(url: string) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <SessionProvider value={session}>
      <QueryClientProvider client={qc}>
        <MemoryRouter initialEntries={[url]}>
          <Routes>
            <Route path="/search" element={<SearchPage />} />
            <Route path="/saved/:id" element={<SavedSearchPage />} />
          </Routes>
        </MemoryRouter>
      </QueryClientProvider>
    </SessionProvider>,
  )
}

describe('SearchPage with tag filters', () => {
  afterEach(() => vi.restoreAllMocks())

  it('sends the filters with the words', async () => {
    const search = vi.spyOn(api, 'search').mockResolvedValue({ semantic: true, items: [hit('a')] })
    wrap('/search?q=chair&tag=model.constructor:Vitra')
    expect(await screen.findByText('a.glb')).toBeTruthy()
    expect(search).toHaveBeenCalledWith(expect.objectContaining({ q: 'chair', tag: ['model.constructor:Vitra'] }), expect.anything())
    expect(search.mock.calls[0]![0].cursor).toBeUndefined()
  })

  it('browses filters without words a page at a time, with Load more', async () => {
    const search = vi.spyOn(api, 'search').mockImplementation(async (q) => ({ semantic: true, items: [hit(q.cursor ? 'b' : 'a')], next_cursor: q.cursor ? null : 'c2' }))
    wrap('/search?tag=model.constructor:Vitra')
    expect(await screen.findByText('a.glb')).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'Load more' }))
    expect(await screen.findByText('b.glb')).toBeTruthy()
    expect(search).toHaveBeenLastCalledWith(expect.objectContaining({ tag: ['model.constructor:Vitra'], cursor: 'c2' }), expect.anything())
    expect(screen.queryByRole('button', { name: 'Load more' })).toBeNull()
  })
})

describe('SavedSearchPage with tag filters', () => {
  afterEach(() => vi.restoreAllMocks())

  const saved: SavedSearch = {
    id: 's1',
    name: 'Vitra chairs',
    q: '',
    type: [],
    modified_within_days: null,
    owner: null,
    folder: { id: 'cbus', name: 'CBUS' },
    tags: ['model.constructor:Vitra'],
    pinned: false,
    mine: true,
    created_by: { id: 'u1', name: 'Ada' },
    created_at: '',
    updated_at: '',
  }

  it('shows its filters, refines them locally, and saves the change with Update view', async () => {
    vi.spyOn(api, 'savedSearchResults').mockResolvedValue({ search: saved, semantic: true, items: [hit('a')], next_cursor: null })
    const search = vi.spyOn(api, 'search').mockResolvedValue({ semantic: true, items: [hit('b')], next_cursor: null })
    const update = vi.spyOn(api, 'updateSavedSearch').mockResolvedValue({ ...saved, tags: [] })
    wrap('/saved/s1')
    expect(await screen.findByText('a.glb')).toBeTruthy()
    const chips = screen.getByRole('list', { name: 'Active filters' })
    fireEvent.click(within(chips).getByRole('button', { name: 'Remove filter model.constructor:Vitra' }))
    // The refinement runs as a plain search with the view's folder, unsaved.
    expect(await screen.findByText('b.glb')).toBeTruthy()
    expect(search).toHaveBeenCalledWith(expect.objectContaining({ folder_id: 'cbus', tag: undefined }), expect.anything())
    expect(screen.getByText('These filters aren’t saved yet.')).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'Update view' }))
    await waitFor(() => expect(update).toHaveBeenCalledWith('s1', { tags: [] }))
  })
})
