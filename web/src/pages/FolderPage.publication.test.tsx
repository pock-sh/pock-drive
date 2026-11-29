import { afterEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { MemoryRouter, Route, Routes, useLocation, useNavigate } from 'react-router'
import type { NodeBrowserProps } from '../components/NodeBrowser'
import { api } from '../api/client'
import type { DriveNode, Me } from '../api/types'
import { SessionProvider, type Session } from '../lib/session'
import { DrivePathPage, FolderPage } from './FolderPage'

// The browser is covered elsewhere; here each listed folder opens by id, as it does there.
vi.mock('../components/NodeBrowser', async () => {
  const { useNavigate } = await import('react-router')
  return {
    NodeBrowser: (p: NodeBrowserProps) => {
      const navigate = useNavigate()
      return (
        <div>
          <p data-testid="meta">{p.meta}</p>
          <ul aria-label="listed">
            {p.nodes.map((n) => (
              <li key={n.id}>
                <button onClick={() => navigate(`/f/${n.target?.id ?? n.id}`)}>{n.name}</button>
              </li>
            ))}
          </ul>
        </div>
      )
    },
  }
})

const FROZEN_AT = '2026-11-12T12:00:00Z'

function node(id: string, patch: Partial<DriveNode> = {}): DriveNode {
  return {
    id,
    parent_id: 'root',
    kind: 'folder',
    name: id,
    size: 0,
    mime: '',
    restricted: false,
    created_at: '',
    updated_at: '',
    created_by: null,
    current_version: null,
    role: 'manager',
    can: { read: true, upload: true, write: true, delete: true, share: true, manage: true },
    uri: '',
    thumbnail: false,
    indexed: 'semantic',
    trashed_at: null,
    ...patch,
  }
}

const SLOW = { timeout: 4000 }

const session = { me: { root_id: 'root', user: { id: 'u1', name: 'Ada', base_role: 'member' } } as unknown as Me, config: {}, signOut: async () => {} } as unknown as Session

function Where() {
  const l = useLocation()
  const navigate = useNavigate()
  return (
    <>
      <output data-testid="where">{`${l.pathname}${l.search}`}</output>
      {/* Elsewhere in the app, as a bookmark or a search result would open it. */}
      <button onClick={() => navigate('/search')}>Go to search</button>
      <button onClick={() => navigate('/f/v2a')}>Open v2a directly</button>
    </>
  )
}

function wrap(url: string) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <SessionProvider value={session}>
      <QueryClientProvider client={qc}>
        <MemoryRouter initialEntries={[url]}>
          <Routes>
            <Route path="/f/:id" element={<FolderPage />} />
            <Route path="/drive/*" element={<DrivePathPage />} />
            <Route path="/search" element={<p>Search</p>} />
          </Routes>
          <Where />
        </MemoryRouter>
      </QueryClientProvider>
    </SessionProvider>,
  )
}

/**
 * wood/v3 is frozen; its variantA is a shortcut to wood/v2/variantA (folder
 * "v2a"). Opened by id with ?publication=v3, v2a lists v3's frozen results.
 */
function mocks() {
  const wood = { id: 'wood', name: 'wood' }
  const v2 = { id: 'v2', name: 'v2' }
  const v3 = node('v3', { parent_id: 'wood', frozen_at: FROZEN_AT })
  const v2a = node('v2a', { parent_id: 'v2', name: 'variantA' })
  const pub = { id: 'v3', name: 'v3', frozen_at: FROZEN_AT }
  const nodeCall = vi.spyOn(api, 'node').mockImplementation(async (id: string, publication?: string) => {
    if (id === 'v3') return { node: v3, path: [{ id: 'root', name: '' }, wood] } as never
    // "v4" is still freezing; "gone" was a freeze since deleted.
    const shown =
      publication === 'v3' ? { ...v2a, publication: pub } : publication === 'v4' ? { ...v2a, publication_state: 'building' } : publication ? { ...v2a, publication_state: 'gone' } : v2a
    return { node: shown, path: [{ id: 'root', name: '' }, wood, v2] } as never
  })
  vi.spyOn(api, 'resolve').mockImplementation(async (q) => (q.path === '/wood/v3' ? v3 : v2a) as never)
  const children = vi.spyOn(api, 'children').mockImplementation(async (id: string) => ({
    items:
      id === 'v3'
        ? [node('s-a', { parent_id: 'v3', kind: 'shortcut', name: 'variantA', target: v2a })]
        : [node('f1', { parent_id: 'v2a', kind: 'file', name: 'render.png', mime: 'image/png' })],
    next_cursor: null,
  }))
  return { nodeCall, children }
}

const where = () => screen.getByTestId('where').textContent ?? ''

describe('FolderPage in a frozen publication', () => {
  afterEach(() => vi.restoreAllMocks())

  it('says Frozen with the date once in the frozen folder’s header', async () => {
    mocks()
    wrap('/f/v3')
    await waitFor(() => expect(where()).toBe('/drive/wood/v3'), SLOW)
    expect(await screen.findByText('Frozen 12 Nov 2026', undefined, SLOW)).toBeTruthy()
    expect(screen.getAllByText(/^Frozen/)).toHaveLength(1)
  })

  it('keeps ?publication= going into a folder the publication reaches through a shortcut', async () => {
    const { nodeCall, children } = mocks()
    wrap('/f/v3')
    await waitFor(() => expect(where()).toBe('/drive/wood/v3'), SLOW)
    fireEvent.click(await screen.findByRole('button', { name: 'variantA' }, SLOW))
    await waitFor(() => expect(where()).toBe('/drive/wood/v2/variantA?publication=v3'), SLOW)
    expect(nodeCall).toHaveBeenCalledWith('v2a', 'v3')
    expect(children).toHaveBeenCalledWith('v2a', expect.objectContaining({ publication: 'v3' }), expect.anything())
    expect(await screen.findByRole('button', { name: 'render.png' }, SLOW)).toBeTruthy()
    // The header says where these results come from, once, by name.
    expect(await screen.findByText('Frozen copy from v3', undefined, SLOW)).toBeTruthy()
    expect(screen.getAllByText(/^Frozen/)).toHaveLength(1)
  })

  it('doesn’t adopt the publication for a folder opened after leaving its listing', async () => {
    const { nodeCall } = mocks()
    wrap('/f/v3')
    await waitFor(() => expect(where()).toBe('/drive/wood/v3'), SLOW)
    await screen.findByRole('button', { name: 'variantA' }, SLOW)
    fireEvent.click(screen.getByRole('button', { name: 'Go to search' }))
    await waitFor(() => expect(where()).toBe('/search'), SLOW)
    fireEvent.click(screen.getByRole('button', { name: 'Open v2a directly' }))
    await waitFor(() => expect(where()).toBe('/drive/wood/v2/variantA'), SLOW)
    expect(await screen.findByRole('button', { name: 'render.png' }, SLOW)).toBeTruthy()
    expect(nodeCall).not.toHaveBeenCalledWith('v2a', 'v3')
    expect(screen.queryByText(/^Frozen/)).toBeNull()
  })

  it('shows Freezing… and keeps the parameter while the freeze builds', async () => {
    mocks()
    wrap('/f/v2a?publication=v4')
    await waitFor(() => expect(where()).toBe('/drive/wood/v2/variantA?publication=v4'), SLOW)
    expect(await screen.findByText('Freezing…', undefined, SLOW)).toBeTruthy()
    expect(screen.queryByText(/^Frozen/)).toBeNull()
  })

  it('falls back to live results for a saved link to a freeze that is gone', async () => {
    const { children } = mocks()
    wrap('/f/v2a?publication=gone')
    await waitFor(() => expect(where()).toBe('/drive/wood/v2/variantA'), SLOW)
    expect(await screen.findByText(/frozen copy is no longer available/, undefined, SLOW)).toBeTruthy()
    expect(await screen.findByRole('button', { name: 'render.png' }, SLOW)).toBeTruthy()
    await waitFor(() => expect(children).toHaveBeenCalledWith('v2a', expect.not.objectContaining({ publication: expect.anything() }), expect.anything()))
    expect(screen.queryByText(/^Frozen/)).toBeNull()
  })

  it('opens a folder by id outside a publication with its own results', async () => {
    const { nodeCall, children } = mocks()
    wrap('/f/v2a')
    await waitFor(() => expect(where()).toBe('/drive/wood/v2/variantA'), SLOW)
    expect(await screen.findByRole('button', { name: 'render.png' }, SLOW)).toBeTruthy()
    expect(nodeCall).not.toHaveBeenCalledWith('v2a', 'v3')
    expect(children.mock.calls.every(([, q]) => !q.publication)).toBe(true)
    expect(screen.queryByText(/^Frozen/)).toBeNull()
  })

  it('passes an explicit ?publication= on to the node and its listing', async () => {
    const { nodeCall, children } = mocks()
    wrap('/f/v2a?publication=v3')
    await waitFor(() => expect(where()).toBe('/drive/wood/v2/variantA?publication=v3'), SLOW)
    expect(nodeCall).toHaveBeenCalledWith('v2a', 'v3')
    await waitFor(() => expect(children).toHaveBeenCalledWith('v2a', expect.objectContaining({ publication: 'v3' }), expect.anything()))
    expect(await screen.findByText('Frozen copy from v3', undefined, SLOW)).toBeTruthy()
  })
})
