import { afterEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { MemoryRouter, Route, Routes, useLocation } from 'react-router'
import type { NodeBrowserProps } from '../components/NodeBrowser'
import { api } from '../api/client'
import type { DriveNode, Me } from '../api/types'
import { SessionProvider, type Session } from '../lib/session'
import { DrivePathPage, FolderPage } from './FolderPage'

// The browser itself is covered elsewhere; here it shows what the page hands it.
vi.mock('../components/NodeBrowser', () => ({
  NodeBrowser: (p: NodeBrowserProps) => (
    <div>
      <ul aria-label="listed">
        {p.nodes.map((n) => (
          <li key={n.id}>{n.name}</li>
        ))}
      </ul>
      <p data-testid="meta">{p.meta}</p>
      {p.listHeader}
      {p.toolbarExtra}
      {p.aside}
      {p.hasMore && <button onClick={p.onLoadMore}>more</button>}
      {p.tagView?.sort && <button onClick={() => p.tagView!.sort!.onChange('model.width')}>sort by width</button>}
      {p.tagView && <output data-testid="cols">{p.tagView.columns.join(',')}</output>}
    </div>
  ),
}))

function node(id: string, patch: Partial<DriveNode> = {}): DriveNode {
  return {
    id,
    parent_id: 'root',
    kind: 'file',
    name: `${id}.pdf`,
    size: 1,
    mime: 'application/pdf',
    restricted: false,
    created_at: '',
    updated_at: '',
    created_by: null,
    current_version: null,
    role: 'editor',
    can: { read: true, upload: true, write: true, delete: true, share: true, manage: true },
    uri: '',
    thumbnail: false,
    indexed: 'semantic',
    trashed_at: null,
    ...patch,
  }
}

// The page moves to the folder's path address and remounts; under a full parallel run that takes a while.
const SLOW = { timeout: 4000 }

const session = { me: { root_id: 'root', user: { id: 'u1', name: 'Ada', base_role: 'member' } } as unknown as Me, config: {}, signOut: async () => {} } as unknown as Session

function Where() {
  const l = useLocation()
  return <output data-testid="where">{l.pathname}</output>
}

/** The page has moved on to the folder's path address (and remounted there). */
async function settled() {
  await waitFor(() => expect(screen.getByTestId('where').textContent).toBe('/drive/CBUS'), SLOW)
}

function wrap(url: string) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <SessionProvider value={session}>
      <QueryClientProvider client={qc}>
        <MemoryRouter initialEntries={[url]}>
          <Routes>
            <Route path="/f/:id" element={<FolderPage />} />
            {/* The page moves on to the folder's path address, keeping ?tag=. */}
            <Route path="/drive/*" element={<DrivePathPage />} />
          </Routes>
          <Where />
        </MemoryRouter>
      </QueryClientProvider>
    </SessionProvider>,
  )
}

function mocks() {
  const folder = node('cbus', { kind: 'folder', name: 'CBUS', mime: null as unknown as string })
  vi.spyOn(api, 'node').mockResolvedValue({ node: folder, path: [{ id: 'root', name: '' }] } as never)
  vi.spyOn(api, 'resolve').mockResolvedValue(folder as never)
  vi.spyOn(api, 'tagFacets').mockResolvedValue({ properties: [], labels: [], total: 0, capped: false })
  const children = vi.spyOn(api, 'children').mockResolvedValue({ items: [node('plain')], next_cursor: null })
  const search = vi.spyOn(api, 'search').mockImplementation(async (q) => ({
    semantic: true,
    items: [{ node: node(q.cursor ? 'deep2' : 'deep1', { parent_id: 'sub' }), score: 1, match: 'filter', snippets: [] }],
    next_cursor: q.cursor ? null : 'c2',
  }))
  return { children, search }
}

describe('FolderPage with tag filters', () => {
  afterEach(() => vi.restoreAllMocks())

  it('lists the folder’s children when there are no filters', async () => {
    const { children, search } = mocks()
    wrap('/f/cbus')
    expect(await screen.findByText('plain.pdf', undefined, SLOW)).toBeTruthy()
    expect(children).toHaveBeenCalled()
    expect(search).not.toHaveBeenCalled()
  })

  it('browses everything below the folder through search when ?tag= is set, page by page', async () => {
    const { children, search } = mocks()
    wrap('/f/cbus?tag=model.constructor:Vitra&tag=-status:draft')
    await settled()
    expect(await screen.findByText('deep1.pdf', undefined, SLOW)).toBeTruthy()
    expect(children).not.toHaveBeenCalled()
    expect(search).toHaveBeenCalledWith(expect.objectContaining({ folder_id: 'cbus', tag: ['model.constructor:Vitra', '-status:draft'] }), expect.anything())
    expect(search.mock.calls[0]![0].q).toBeUndefined()
    expect(screen.getByText(/Showing everything in/).textContent).toContain('CBUS')
    fireEvent.click(screen.getByRole('button', { name: 'more' }))
    expect(await screen.findByText('deep2.pdf', undefined, SLOW)).toBeTruthy()
    expect(search).toHaveBeenLastCalledWith(expect.objectContaining({ cursor: 'c2' }), expect.anything())
  })

  it('saves the filtered folder as a view with its tags', async () => {
    mocks()
    const create = vi.spyOn(api, 'createSavedSearch').mockResolvedValue({ id: 's1', name: 'x' } as never)
    wrap('/f/cbus?tag=model.constructor:Vitra')
    await settled()
    await screen.findByText('deep1.pdf', undefined, SLOW)
    fireEvent.click(screen.getByRole('button', { name: 'Save as view' }))
    fireEvent.click(await screen.findByRole('button', { name: 'Save' }, SLOW))
    await waitFor(() => expect(create).toHaveBeenCalled(), SLOW)
    expect(create.mock.calls[0]![0]).toEqual(expect.objectContaining({ q: '', folder_id: 'cbus', tags: ['model.constructor:Vitra'] }))
  })
})

describe('FolderPage tag columns', () => {
  afterEach(() => {
    vi.restoreAllMocks()
    localStorage.clear()
  })

  const width = (id: string, w: string) =>
    node(id, { tags: [{ tag: `model.width:${w}`, name: 'model.width', value: w, num: Number(w), source: 'person', at: '' }] })
  const listed = () => [...screen.getByRole('list', { name: 'listed' }).querySelectorAll('li')].map((li) => li.textContent)

  it('a filtered folder asks search to sort by the tag column, then reverses', async () => {
    const { search } = mocks()
    wrap('/f/cbus?tag=model.constructor:Vitra')
    await settled()
    await screen.findByText('deep1.pdf', undefined, SLOW)
    fireEvent.click(screen.getByRole('button', { name: 'sort by width' }))
    await waitFor(() => expect(search).toHaveBeenLastCalledWith(expect.objectContaining({ folder_id: 'cbus', tag: ['model.constructor:Vitra'], sort: 'tag:model.width', order: 'asc' }), expect.anything()), SLOW)
    fireEvent.click(screen.getByRole('button', { name: 'sort by width' }))
    await waitFor(() => expect(search).toHaveBeenLastCalledWith(expect.objectContaining({ sort: 'tag:model.width', order: 'desc' }), expect.anything()), SLOW)
  })

  it('a fully loaded folder sorts its own rows', async () => {
    const { children, search } = mocks()
    children.mockResolvedValue({ items: [width('w120', '120'), node('bare'), width('w80', '80')], next_cursor: null })
    wrap('/f/cbus')
    await settled()
    await screen.findByText('w120.pdf', undefined, SLOW)
    fireEvent.click(screen.getByRole('button', { name: 'sort by width' }))
    expect(listed()).toEqual(['w80.pdf', 'w120.pdf', 'bare.pdf'])
    fireEvent.click(screen.getByRole('button', { name: 'sort by width' }))
    expect(listed()).toEqual(['w120.pdf', 'w80.pdf', 'bare.pdf'])
    expect(search).not.toHaveBeenCalled()
  })

  it('a folder with more pages loads them, then sorts its own rows', async () => {
    const { children, search } = mocks()
    children.mockImplementation(async (_id, q) =>
      q.cursor ? { items: [width('w80', '80'), node('bare')], next_cursor: null } : { items: [width('w120', '120')], next_cursor: 'p2' },
    )
    wrap('/f/cbus')
    await settled()
    await screen.findByText('w120.pdf', undefined, SLOW)
    fireEvent.click(screen.getByRole('button', { name: 'sort by width' }))
    await waitFor(() => expect(listed()).toEqual(['w80.pdf', 'w120.pdf', 'bare.pdf']), SLOW)
    expect(children).toHaveBeenLastCalledWith('cbus', expect.objectContaining({ cursor: 'p2' }), expect.anything())
    expect(search).not.toHaveBeenCalled()
  })

  // Pages: 1 child, then 1,000 more, then still more: past the 1,000 a folder can sort itself.
  const big = (_id: string, q: { cursor?: string | null }) =>
    Promise.resolve(
      !q.cursor
        ? { items: [width('w120', '120')], next_cursor: 'p2' }
        : { items: Array.from({ length: 1000 }, (_, i) => node(`n${i}`)), next_cursor: q.cursor === 'p2' ? 'p3' : null },
    )

  it('sorting in place stops at 1,000 children and says so when the folder can’t be browsed', async () => {
    const { children, search } = mocks()
    const folder = node('cbus', { kind: 'folder', name: 'CBUS', mime: null as unknown as string, can: { read: false, upload: false, write: false, delete: false, share: false, manage: false } })
    vi.mocked(api.node).mockResolvedValue({ node: folder, path: [{ id: 'root', name: '' }] } as never)
    children.mockImplementation(big as never)
    wrap('/f/cbus')
    await settled()
    await screen.findByText('w120.pdf', undefined, SLOW)
    fireEvent.click(screen.getByRole('button', { name: 'sort by width' }))
    await waitFor(() => expect(screen.getByTestId('meta').textContent).toContain('Sorted within the first 1,000'), SLOW)
    expect(listed()[0]).toBe('w120.pdf')
    // Never asks past the first 1,000.
    expect(children.mock.calls.map((c) => c[1].cursor ?? null).filter(Boolean)).toEqual(['p2'])
    expect(search).not.toHaveBeenCalled()
  })

  it('a folder with more than 1,000 children switches to search’s browse in that order', async () => {
    const { children, search } = mocks()
    children.mockImplementation(big as never)
    wrap('/f/cbus')
    await settled()
    await screen.findByText('w120.pdf', undefined, SLOW)
    fireEvent.click(screen.getByRole('button', { name: 'sort by width' }))
    await waitFor(() => expect(search).toHaveBeenCalledWith(expect.objectContaining({ folder_id: 'cbus', sort: 'tag:model.width', order: 'asc' }), expect.anything()), SLOW)
    expect(await screen.findByText(/across everything in/, undefined, SLOW)).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'Back to this folder' }))
    expect(await screen.findByText('w120.pdf', undefined, SLOW)).toBeTruthy()
  })

  it('remembers columns per folder and saves them with the view', async () => {
    localStorage.setItem('drive.cols.cbus', JSON.stringify(['model.width']))
    localStorage.setItem('drive.group.cbus', 'status')
    mocks()
    const create = vi.spyOn(api, 'createSavedSearch').mockResolvedValue({ id: 's1', name: 'x' } as never)
    wrap('/f/cbus?tag=model.constructor:Vitra')
    await settled()
    await screen.findByText('deep1.pdf', undefined, SLOW)
    expect(screen.getByTestId('cols').textContent).toBe('model.width')
    fireEvent.click(screen.getByRole('button', { name: 'Save as view' }))
    fireEvent.click(await screen.findByRole('button', { name: 'Save' }, SLOW))
    await waitFor(() => expect(create).toHaveBeenCalled(), SLOW)
    expect(create.mock.calls[0]![0]).toEqual(expect.objectContaining({ columns: ['model.width'], group_by: 'status' }))
  })
})
