import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { MemoryRouter } from 'react-router'
import { api } from '../api/client'
import type { DriveNode, Me } from '../api/types'
import { SessionProvider, type Session } from '../lib/session'
import { UploadProvider } from '../lib/uploads'
import { NodeBrowser } from './NodeBrowser'
import { Toaster } from './Toast'

const all = { read: true, upload: true, write: true, delete: true, share: true, manage: true }

function n(id: string, kind: DriveNode['kind'], name: string): DriveNode {
  return {
    id,
    parent_id: 'root',
    kind,
    name,
    size: 0,
    mime: kind === 'file' ? 'text/plain' : '',
    restricted: false,
    created_at: '2026-11-01T00:00:00Z',
    updated_at: '2026-11-01T00:00:00Z',
    created_by: null,
    current_version: null,
    role: 'manager',
    can: all,
    uri: '',
    thumbnail: false,
    indexed: 'text',
    trashed_at: null,
  }
}

const tower = n('tower', 'folder', 'Avengers Tower')
const notes = n('notes', 'file', 'notes.txt')
const session = { me: { root_id: 'root', user: { id: 'u1', name: 'Ada', base_role: 'member' } } as unknown as Me, config: {}, signOut: async () => {} } as unknown as Session

function browse(nodes: DriveNode[]) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <SessionProvider value={session}>
      <QueryClientProvider client={qc}>
        <UploadProvider>
          
            <MemoryRouter>
              <NodeBrowser mode="collection" nodes={nodes} loading={false} error={null} onRetry={() => {}} columns={['size']} title="Everything" empty="Nothing" label="Files" />
              <Toaster />
            </MemoryRouter>
          
        </UploadProvider>
      </QueryClientProvider>
    </SessionProvider>,
  )
}

const row = (name: string) => screen.getAllByText(name).map((e) => e.closest('[role="row"]')).find(Boolean) as HTMLElement

describe('pinning from a folder view', () => {
  beforeEach(() => {
    vi.spyOn(HTMLElement.prototype, 'offsetHeight', 'get').mockReturnValue(800)
    vi.spyOn(HTMLElement.prototype, 'offsetWidth', 'get').mockReturnValue(1000)
    vi.spyOn(HTMLElement.prototype, 'clientHeight', 'get').mockReturnValue(800)
    vi.spyOn(globalThis, 'fetch').mockImplementation(async () => new Response(JSON.stringify({ items: [], next_cursor: null }), { status: 200, headers: { 'Content-Type': 'application/json' } }))
    vi.spyOn(api, 'pins').mockResolvedValue({ items: [], hidden: 0 })
  })
  afterEach(() => {
    vi.restoreAllMocks()
    localStorage.clear()
  })

  it('Shift+P pins the highlighted folder, says so with Undo, and does nothing on a file', async () => {
    const pin = vi.spyOn(api, 'pin').mockResolvedValue(undefined)
    const unpin = vi.spyOn(api, 'unpin').mockResolvedValue(undefined)
    browse([tower, notes])
    await waitFor(() => expect(api.pins).toHaveBeenCalled())
    const grid = screen.getByRole('grid')

    fireEvent.click(row('notes.txt'))
    fireEvent.keyDown(grid, { key: 'P', shiftKey: true })
    expect(pin).not.toHaveBeenCalled()

    fireEvent.click(row('Avengers Tower'))
    fireEvent.keyDown(grid, { key: 'P', shiftKey: true })
    await waitFor(() => expect(pin).toHaveBeenCalledWith('tower'))
    expect(await screen.findByText('Pinned “Avengers Tower” to the sidebar')).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'Undo' }))
    await waitFor(() => expect(unpin).toHaveBeenCalledWith('tower'))
  })

  it('the row menu offers Pin to sidebar with its key', async () => {
    browse([tower])
    await waitFor(() => expect(api.pins).toHaveBeenCalled())
    await waitFor(() => {
      fireEvent.contextMenu(row('Avengers Tower'))
      within(screen.getByRole('menu')).getByRole('menuitem', { name: /Pin to sidebar/ })
    })
    expect(within(screen.getByRole('menu')).getByRole('menuitem', { name: /Pin to sidebar/ }).textContent).toContain('Shift P')
  })
})
