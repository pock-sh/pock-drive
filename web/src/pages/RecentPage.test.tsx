import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { MemoryRouter } from 'react-router'
import { ApiError, api } from '../api/client'
import type { DriveNode, Me } from '../api/types'
import { SessionProvider, type Session } from '../lib/session'
import { UploadProvider } from '../lib/uploads'
import { visitsApi, type VisitedNode } from '../lib/visits'
import { CollectionPage } from './CollectionPage'

const all = { read: true, upload: true, write: true, delete: true, share: true, manage: true }
function visited(id: string, name: string, kind: DriveNode['kind'] = 'folder'): VisitedNode {
  return {
    id,
    parent_id: 'root',
    kind,
    name,
    size: 0,
    mime: '',
    restricted: false,
    created_at: '2026-11-01T00:00:00Z',
    updated_at: '2026-11-01T00:00:00Z',
    created_by: null,
    current_version: null,
    role: 'manager',
    can: all,
    uri: '',
    thumbnail: false,
    indexed: 'none',
    trashed_at: null,
    visited_at: '2026-11-23T00:00:00Z',
    visits: 1,
    frecency: 1,
  }
}
const session = { me: { root_id: 'root', user: { id: 'u1', name: 'Ada', base_role: 'member' } } as unknown as Me, config: {}, signOut: async () => {} } as unknown as Session

function renderRecent(path = '/recent') {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <SessionProvider value={session}>
      <QueryClientProvider client={qc}>
        <UploadProvider>
          
            <MemoryRouter initialEntries={[path]}>
              <CollectionPage kind="recent" />
            </MemoryRouter>
          
        </UploadProvider>
      </QueryClientProvider>
    </SessionProvider>,
  )
}

const row = (name: string) => screen.getAllByText(name).map((e) => e.closest('[role="row"]')).find(Boolean) as HTMLElement

describe('Recent: Recently opened', () => {
  beforeEach(() => {
    vi.spyOn(HTMLElement.prototype, 'offsetHeight', 'get').mockReturnValue(800)
    vi.spyOn(HTMLElement.prototype, 'offsetWidth', 'get').mockReturnValue(1000)
    vi.spyOn(HTMLElement.prototype, 'clientHeight', 'get').mockReturnValue(800)
    vi.spyOn(globalThis, 'fetch').mockImplementation(async () => new Response(JSON.stringify({ items: [], next_cursor: null }), { status: 200, headers: { 'Content-Type': 'application/json' } }))
    vi.spyOn(api, 'recent').mockResolvedValue({ items: [visited('c1', 'changed-by-someone.pdf', 'file')], next_cursor: null } as never)
  })
  afterEach(() => {
    vi.restoreAllMocks()
    localStorage.clear()
  })

  it('shows what you opened first, says it is private, and switches to what changed', async () => {
    vi.spyOn(visitsApi, 'list').mockResolvedValue({ items: [visited('t', 'Avengers Tower')], paused: false })
    renderRecent()
    expect(await screen.findByText('Avengers Tower')).toBeTruthy()
    expect(screen.getByText(/Only you can see this list/)).toBeTruthy()
    const tabs = screen.getByRole('navigation', { name: 'Recent' })
    expect(within(tabs).getByRole('link', { name: 'Recently opened' }).getAttribute('aria-current')).toBe('page')
    fireEvent.click(within(tabs).getByRole('link', { name: 'Changed in the drive' }))
    expect(await screen.findByText('changed-by-someone.pdf')).toBeTruthy()
  })

  it('removes one from the row menu; pauses; clears only after asking', async () => {
    vi.spyOn(visitsApi, 'list').mockResolvedValue({ items: [visited('t', 'Avengers Tower')], paused: false })
    const forget = vi.spyOn(visitsApi, 'forget').mockResolvedValue(undefined)
    const pause = vi.spyOn(visitsApi, 'pause').mockResolvedValue(undefined)
    renderRecent()
    await screen.findByText('Avengers Tower')
    await waitFor(() => {
      fireEvent.contextMenu(row('Avengers Tower'))
      within(screen.getByRole('menu')).getByRole('menuitem', { name: /Remove from Recently opened/ })
    })
    fireEvent.click(within(screen.getByRole('menu')).getByRole('menuitem', { name: /Remove from Recently opened/ }))
    await waitFor(() => expect(forget).toHaveBeenCalledWith('t'))

    fireEvent.click(screen.getByRole('button', { name: 'Pause' }))
    await waitFor(() => expect(pause).toHaveBeenCalledWith(true))

    forget.mockClear()
    fireEvent.click(screen.getByRole('button', { name: 'Clear history…' }))
    expect(forget).not.toHaveBeenCalled()
    fireEvent.click(screen.getByRole('button', { name: 'Clear' }))
    await waitFor(() => expect(forget).toHaveBeenCalledWith())
  })

  it('on a server without the history, shows only what changed, without tabs', async () => {
    vi.spyOn(visitsApi, 'list').mockRejectedValue(new ApiError(404, 'not_found', 'Not Found'))
    renderRecent()
    expect(await screen.findByText('changed-by-someone.pdf')).toBeTruthy()
    expect(screen.queryByRole('navigation', { name: 'Recent' })).toBeNull()
  })
})
