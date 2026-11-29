import { afterEach, beforeAll, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { MemoryRouter, Route, Routes, useNavigate } from 'react-router'
import { api } from '../api/client'
import type { DriveNode, Me, SavedSearch, SearchHit, Tag } from '../api/types'
import { SessionProvider, type Session } from '../lib/session'
import { SavedSearchPage } from './SavedSearchPage'
import { SearchPage } from './SearchPage'

beforeAll(() => {
  // jsdom has no layout; give the list a size so its rows render.
  Object.defineProperty(HTMLElement.prototype, 'offsetHeight', { configurable: true, get: () => 600 })
  Object.defineProperty(HTMLElement.prototype, 'offsetWidth', { configurable: true, get: () => 900 })
  Object.defineProperty(HTMLElement.prototype, 'clientHeight', { configurable: true, get: () => 600 })
  Object.defineProperty(HTMLElement.prototype, 'clientWidth', { configurable: true, get: () => 900 })
})

function tag(name: string, value: string): Tag {
  return { tag: `${name}:${value}`, name, value, num: Number.isFinite(Number(value)) ? Number(value) : undefined, source: 'person', at: '' }
}

function hit(id: string, tags: Tag[] = []): SearchHit {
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
    role: 'editor',
    can: { read: true, upload: true, write: true, delete: true, share: false, manage: false },
    uri: '',
    thumbnail: false,
    indexed: 'semantic',
    trashed_at: null,
    tags,
  } as DriveNode
  return { node, score: 1, match: 'filter', snippets: [] }
}

const session = { me: { root_id: 'root', user: { id: 'u1', name: 'Ada', base_role: 'member' } } as unknown as Me, config: {}, signOut: async () => {} } as unknown as Session

/** Goes to another address inside the router, as a sidebar link would. */
function GoTo() {
  const navigate = useNavigate()
  return (
    <button type="button" onClick={() => navigate('/saved/s2')}>
      Open the other view
    </button>
  )
}

function wrap(url: string) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <SessionProvider value={session}>
      <QueryClientProvider client={qc}>
        <MemoryRouter initialEntries={[url]}>
          <GoTo />
          <Routes>
            <Route path="/search" element={<SearchPage />} />
            <Route path="/saved/:id" element={<SavedSearchPage />} />
          </Routes>
        </MemoryRouter>
      </QueryClientProvider>
    </SessionProvider>,
  )
}

const hits = [hit('wide', [tag('model.width', '200'), tag('status', 'done')]), hit('narrow', [tag('model.width', '40'), tag('status', 'draft')]), hit('plain')]
const rows = () => [...document.querySelectorAll('.fl-row')].map((r) => r.id.replace('row-', ''))

describe('Search results with tag columns', () => {
  afterEach(() => {
    vi.restoreAllMocks()
    localStorage.clear()
  })

  it('a browse sorts by a tag column on the server', async () => {
    localStorage.setItem('drive.search-layout', 'list')
    localStorage.setItem('drive.cols.search', JSON.stringify(['model.width']))
    const search = vi.spyOn(api, 'search').mockResolvedValue({ semantic: true, items: hits, next_cursor: null })
    wrap('/search?tag=model.constructor:Vitra')
    await screen.findByText('wide.glb')
    fireEvent.click(screen.getByRole('button', { name: 'Sort by model.width' }))
    await waitFor(() => expect(search).toHaveBeenLastCalledWith(expect.objectContaining({ tag: ['model.constructor:Vitra'], sort: 'tag:model.width', order: 'asc' }), expect.anything()))
  })

  it('a search with words sorts the loaded rows itself and says so', async () => {
    localStorage.setItem('drive.search-layout', 'list')
    localStorage.setItem('drive.cols.search', JSON.stringify(['model.width']))
    const search = vi.spyOn(api, 'search').mockResolvedValue({ semantic: true, items: hits })
    wrap('/search?q=chair')
    await screen.findByText('wide.glb')
    expect(rows()).toEqual(['wide', 'narrow', 'plain'])
    const header = screen.getByRole('button', { name: 'Sort by model.width' })
    expect(header.closest('[role="columnheader"]')!.getAttribute('title')).toContain('Sorts the results loaded here')
    fireEvent.click(header)
    expect(rows()).toEqual(['narrow', 'wide', 'plain'])
    for (const [q] of search.mock.calls) expect(q.sort).toBeUndefined()
  })

  it('leaves the browser’s own context menu alone in the List layout (it has no menu of its own)', async () => {
    localStorage.setItem('drive.search-layout', 'list')
    vi.spyOn(api, 'search').mockResolvedValue({ semantic: true, items: hits, next_cursor: null })
    wrap('/search?tag=model.constructor:Vitra')
    await screen.findByText('wide.glb')
    const row = document.querySelector('.fl-row') as HTMLElement
    // fireEvent returns false when a handler called preventDefault.
    expect(fireEvent.contextMenu(row)).toBe(true)
    expect(fireEvent.contextMenu(document.querySelector('.fl-scroll, [role="grid"]') as HTMLElement)).toBe(true)
  })

  it('grouping switches the results to a sectioned list', async () => {
    vi.spyOn(api, 'search').mockResolvedValue({ semantic: true, items: hits })
    wrap('/search?q=chair')
    await screen.findByText('wide.glb')
    fireEvent.click(screen.getByRole('button', { name: 'Group by' }))
    fireEvent.click(await screen.findByRole('menuitem', { name: 'status' }))
    await waitFor(() => expect([...document.querySelectorAll('.fl-group')].map((g) => g.textContent)).toEqual(['done1 item', 'draft1 item', 'No value1 item']))
    expect(screen.getByRole('radio', { name: 'Board' })).toBeTruthy()
    expect(localStorage.getItem('drive.group.search')).toBe('status')
  })
})

describe('Saved view columns and grouping', () => {
  afterEach(() => {
    vi.restoreAllMocks()
    localStorage.clear()
  })

  const saved: SavedSearch = {
    id: 's1',
    name: 'Chairs',
    q: '',
    type: [],
    modified_within_days: null,
    owner: null,
    folder: { id: 'cbus', name: 'CBUS' },
    tags: ['model.constructor:Vitra'],
    columns: ['model.width'],
    group_by: '',
    pinned: false,
    mine: true,
    created_by: { id: 'u1', name: 'Ada' },
    created_at: '',
    updated_at: '',
  }

  it('shows the view’s own columns, sorts on the server, and saves a new grouping with Update view', async () => {
    localStorage.setItem('drive.search-layout', 'list')
    // The view's columns win over what this browser remembers for search.
    localStorage.setItem('drive.cols.search', JSON.stringify(['status']))
    const results = vi.spyOn(api, 'savedSearchResults').mockResolvedValue({ search: saved, semantic: true, items: hits, next_cursor: null })
    const update = vi.spyOn(api, 'updateSavedSearch').mockResolvedValue(saved)
    wrap('/saved/s1')
    await screen.findByText('wide.glb')
    expect(screen.getAllByRole('columnheader').map((h) => h.textContent)).toEqual(['Name', 'Modified', 'Size', 'width'])
    fireEvent.click(screen.getByRole('button', { name: 'Sort by model.width' }))
    await waitFor(() => expect(results).toHaveBeenLastCalledWith('s1', 50, expect.anything(), null, { sort: 'tag:model.width', order: 'asc' }))
    fireEvent.click(screen.getByRole('button', { name: 'Group by' }))
    fireEvent.click(await screen.findByRole('menuitem', { name: 'status' }))
    expect(await screen.findByText('These columns and grouping aren’t saved yet.')).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'Update view' }))
    await waitFor(() => expect(update).toHaveBeenCalledWith('s1', { group_by: 'status' }))
  })
})

describe('Saved views review fixes', () => {
  afterEach(() => {
    vi.restoreAllMocks()
    localStorage.clear()
  })

  const view = (id: string, patch: Partial<SavedSearch>): SavedSearch => ({
    id,
    name: id,
    q: '',
    type: [],
    modified_within_days: null,
    owner: null,
    folder: { id: 'cbus', name: 'CBUS' },
    tags: [],
    columns: [],
    group_by: '',
    pinned: true,
    mine: true,
    created_by: { id: 'u1', name: 'Ada' },
    created_at: '',
    updated_at: '',
    ...patch,
  })

  it('opens another view without the last one’s unsaved filters', async () => {
    const a = view('s1', { name: 'Vitra', tags: ['model.constructor:Vitra'] })
    const b = view('s2', { name: 'Done', tags: ['status:done'] })
    vi.spyOn(api, 'savedSearchResults').mockImplementation(async (id) => ({ search: id === 's1' ? a : b, semantic: true, items: [hit(`${id}-hit`)], next_cursor: null }))
    vi.spyOn(api, 'search').mockResolvedValue({ semantic: true, items: [hit('refined')], next_cursor: null })
    const update = vi.spyOn(api, 'updateSavedSearch').mockResolvedValue(b)
    wrap('/saved/s1')
    await screen.findByText('s1-hit.glb')
    fireEvent.click(screen.getByRole('button', { name: 'Remove filter model.constructor:Vitra' }))
    expect(await screen.findByText('These filters aren’t saved yet.')).toBeTruthy()

    fireEvent.click(screen.getByRole('button', { name: 'Open the other view' }))
    await screen.findByText('s2-hit.glb')
    expect(screen.getByRole('heading', { name: 'Done' })).toBeTruthy()
    expect(screen.getByRole('button', { name: 'Remove filter status:done' })).toBeTruthy()
    expect(screen.queryByText('These filters aren’t saved yet.')).toBeNull()
    expect(screen.queryByRole('button', { name: 'Update view' })).toBeNull()
    expect(update).not.toHaveBeenCalled()
  })

  it('opens a view that has a grouping as a grouped list', async () => {
    vi.spyOn(api, 'savedSearchResults').mockResolvedValue({ search: view('s1', { group_by: 'status' }), semantic: true, items: hits, next_cursor: null })
    wrap('/saved/s1')
    await screen.findByText('wide.glb')
    expect([...document.querySelectorAll('.fl-group')].map((g) => g.textContent)).toEqual(['done1 item', 'draft1 item', 'No value1 item'])
    expect(screen.getByRole('radio', { name: /List/ }).getAttribute('aria-checked')).toBe('true')
  })

  it('opens a view that has columns as a list with them', async () => {
    vi.spyOn(api, 'savedSearchResults').mockResolvedValue({ search: view('s1', { columns: ['model.width'] }), semantic: true, items: hits, next_cursor: null })
    wrap('/saved/s1')
    await screen.findByText('wide.glb')
    expect(screen.getAllByRole('columnheader').map((h) => h.textContent)).toEqual(['Name', 'Modified', 'Size', 'width'])
  })

  it('lists an item once when a later page repeats it (search and saved views)', async () => {
    vi.spyOn(api, 'search').mockImplementation(async (q) => ({ semantic: true, items: q.cursor ? [hit('a'), hit('b')] : [hit('a')], next_cursor: q.cursor ? null : 'c2' }))
    vi.spyOn(api, 'savedSearchResults').mockImplementation(async (_id, _limit, _signal, cursor) => ({
      search: view('s1', {}),
      semantic: true,
      items: cursor ? [hit('a'), hit('b')] : [hit('a')],
      next_cursor: cursor ? null : 'c2',
    }))
    const first = wrap('/search?tag=status:done')
    await screen.findByText('a.glb')
    fireEvent.click(screen.getByRole('button', { name: 'Load more' }))
    await screen.findByText('b.glb')
    expect(document.querySelectorAll('.result')).toHaveLength(2)
    first.unmount()

    wrap('/saved/s1')
    await screen.findByText('a.glb')
    fireEvent.click(screen.getByRole('button', { name: 'Load more' }))
    await screen.findByText('b.glb')
    expect(document.querySelectorAll('.result')).toHaveLength(2)
  })
})

