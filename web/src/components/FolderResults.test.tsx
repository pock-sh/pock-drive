import { afterEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen } from '@testing-library/react'
import { MemoryRouter, Route, Routes, useLocation } from 'react-router'
import { api } from '../api/client'
import type { DriveNode, Me, SearchHit } from '../api/types'
import { SessionProvider, type Session } from '../lib/session'
import { FolderResults } from './FolderResults'

const folder = (id: string, name: string): DriveNode =>
  ({ id, parent_id: 'p1', kind: 'folder', name, size: 0, mime: '', restricted: false, created_at: '', updated_at: '', created_by: null, current_version: null, role: 'viewer', can: { read: true }, uri: '', thumbnail: false, indexed: 'none', trashed_at: null }) as unknown as DriveNode

const session = { me: { root_id: 'root', user: { id: 'u1', name: 'Ada', base_role: 'member' } } as unknown as Me, config: {}, signOut: async () => {} } as unknown as Session

function Where() {
  const l = useLocation()
  return <output data-testid="where">{l.pathname + l.search}</output>
}

const hits: (SearchHit & { pinned?: boolean })[] = [
  { node: folder('t', 'Avengers Tower'), score: 1, match: 'keyword', name_match: 'exact', snippets: [], path: [{ id: 'root', name: 'Drive' }, { id: 'p1', name: 'Projects' }], pinned: true },
  { node: folder('a', 'Avengers Tower (2024)'), score: 1, match: 'keyword', name_match: 'prefix', snippets: [], path: [{ id: 'root', name: 'Drive' }, { id: null, name: '…' }] },
]

describe('FolderResults', () => {
  afterEach(() => vi.restoreAllMocks())

  it('lists the matching folders with where they are, pinned marked, and logs the one opened', () => {
    const opened = vi.spyOn(api, 'searchOpened').mockResolvedValue(undefined)
    const more = vi.fn()
    render(
      <SessionProvider value={session}>
        <MemoryRouter>
          <FolderResults folders={hits} more={3} q="avengers tower" onMore={more} />
          <Routes>
            <Route path="*" element={<Where />} />
          </Routes>
        </MemoryRouter>
      </SessionProvider>,
    )
    const region = screen.getByRole('region', { name: 'Folders' })
    const buttons = region.querySelectorAll('.folder-result')
    expect(buttons[0]!.textContent).toContain('Drive › Projects')
    expect(buttons[0]!.textContent).toContain('pinned')
    // A folder above it the person can't open reads "…".
    expect(buttons[1]!.textContent).toContain('Drive › …')
    fireEvent.click(screen.getByRole('button', { name: '3 more folders' }))
    expect(more).toHaveBeenCalled()
    fireEvent.click(buttons[1]!)
    expect(screen.getByTestId('where').textContent).toBe('/f/a')
    expect(opened).toHaveBeenCalledWith({ q: 'avengers tower', node_id: 'a', rank: 2, section: 'folders', surface: 'page' })
  })
})
