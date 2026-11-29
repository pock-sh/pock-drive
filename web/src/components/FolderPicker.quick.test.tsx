import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { ApiError, api } from '../api/client'
import type { DriveNode, Me } from '../api/types'
import { readDestinations } from '../lib/destinations'
import { SessionProvider, type Session } from '../lib/session'
import { FolderPicker } from './FolderPicker'

const all = { read: true, upload: true, write: true, delete: true, share: true, manage: true }
function folder(id: string, name: string, parent: string | null = 'root'): DriveNode {
  return {
    id,
    parent_id: parent,
    kind: 'folder',
    name,
    size: 0,
    mime: '',
    restricted: false,
    created_at: '',
    updated_at: '',
    created_by: null,
    current_version: null,
    role: 'manager',
    can: all,
    uri: '',
    thumbnail: false,
    indexed: 'none',
    trashed_at: null,
  }
}

const root = folder('root', '', null)
const tower = folder('tower', 'Avengers Tower')
const models = folder('models', 'Models', 'tower')
const drawings = folder('drawings', 'Drawings', 'tower')
const gone = folder('gone', 'Secret project')
const byId: Record<string, DriveNode> = { root, tower, models, drawings }
const session = { me: { root_id: 'root', user: { id: 'u1', name: 'Ada', base_role: 'member' } } as unknown as Me, config: {}, signOut: async () => {} } as unknown as Session

function pick(props: Partial<Parameters<typeof FolderPicker>[0]> = {}) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  const onPick = vi.fn()
  render(
    <SessionProvider value={session}>
      <QueryClientProvider client={qc}>
        <FolderPicker title="Move “a.txt”" confirmLabel="Move here" quick onPick={onPick} onClose={() => {}} {...props} />
      </QueryClientProvider>
    </SessionProvider>,
  )
  return onPick
}

describe('FolderPicker quick destinations', () => {
  beforeEach(() => {
    vi.spyOn(api, 'node').mockImplementation(async (id: string) => {
      if (!byId[id]) throw new ApiError(404, 'not_found', 'Not Found')
      const n = byId[id]!
      return { node: n, path: n.parent_id === 'tower' ? [{ id: 'root', name: 'Drive' }, { id: 'tower', name: 'Avengers Tower' }] : n.parent_id ? [{ id: 'root', name: 'Drive' }] : [] } as never
    })
    vi.spyOn(api, 'children').mockImplementation(async (id: string) => ({ items: Object.values(byId).filter((n) => n.parent_id === id), next_cursor: null }) as never)
    vi.spyOn(api, 'pins').mockResolvedValue({ items: [{ ...models, path: [{ id: 'root', name: 'Drive' }, { id: 'tower', name: 'Avengers Tower' }], location: { id: 'tower', name: 'Avengers Tower' } }], hidden: 0 })
  })
  afterEach(() => {
    vi.restoreAllMocks()
    localStorage.clear()
  })

  it('shows pinned and recent folders; a chip opens the folder, and the pick is remembered', async () => {
    localStorage.setItem('drive.recentDestinations.u1', JSON.stringify(['drawings', 'gone']))
    const onPick = pick()
    const pinned = await screen.findByRole('group', { name: 'Pinned folders' })
    const recent = await screen.findByRole('group', { name: 'Recent folders' })
    expect(within(pinned).getByRole('button', { name: 'Models' })).toBeTruthy()
    expect(await within(recent).findByRole('button', { name: 'Drawings' })).toBeTruthy()
    // One they can't open any more is dropped, never named.
    await waitFor(() => expect(readDestinations('u1')).toEqual(['drawings']))
    expect(screen.queryByText(gone.name)).toBeNull()

    fireEvent.click(within(pinned).getByRole('button', { name: 'Models' }))
    expect(await screen.findByText('Models', { selector: 'strong' })).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'Move here' }))
    expect(onPick).toHaveBeenCalledWith({ id: 'models', name: 'Models' })
    expect(readDestinations('u1')).toEqual(['models', 'drawings'])
  })

  it('disables the folder being moved and moves between chips with arrow keys', async () => {
    vi.spyOn(api, 'pins').mockResolvedValue({ items: [models, drawings], hidden: 0 })
    localStorage.setItem('drive.recentDestinations.u1', JSON.stringify(['drawings', 'tower']))
    pick({ disabledIds: new Set(['tower']) })
    const recent = await screen.findByRole('group', { name: 'Recent folders' })
    const tw = await within(recent).findByRole('button', { name: 'Avengers Tower' })
    expect((tw as HTMLButtonElement).disabled).toBe(true)
    // A pinned folder isn't repeated under Recent.
    expect(within(recent).queryByRole('button', { name: 'Drawings' })).toBeNull()
    const pinned = screen.getByRole('group', { name: 'Pinned folders' })
    const [m, d] = within(pinned).getAllByRole('button')
    m!.focus()
    fireEvent.keyDown(m!, { key: 'ArrowRight' })
    expect(document.activeElement).toBe(d)
    fireEvent.keyDown(d!, { key: 'ArrowRight' })
    expect(document.activeElement).toBe(d)
    fireEvent.keyDown(d!, { key: 'ArrowLeft' })
    expect(document.activeElement).toBe(m)
  })

  it('is off unless asked for (admin pickers stay plain)', async () => {
    pick({ quick: false })
    await screen.findByRole('listbox', { name: 'Folders' })
    expect(screen.queryByRole('group', { name: 'Pinned folders' })).toBeNull()
    expect(api.pins).not.toHaveBeenCalled()
  })
})
