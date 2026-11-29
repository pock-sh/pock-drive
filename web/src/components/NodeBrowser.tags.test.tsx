import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { MemoryRouter } from 'react-router'
import { useState } from 'react'
import { api } from '../api/client'
import type { DriveNode, Me } from '../api/types'
import { SessionProvider, type Session } from '../lib/session'
import { UploadProvider } from '../lib/uploads'
import { NodeBrowser } from './NodeBrowser'

function node(id: string, status: string): DriveNode {
  return {
    id,
    parent_id: 'root',
    kind: 'file',
    name: `${id}.pdf`,
    size: 1,
    mime: 'application/pdf',
    restricted: false,
    created_at: '2026-10-01T00:00:00Z',
    updated_at: '2026-10-01T00:00:00Z',
    created_by: null,
    current_version: null,
    role: 'editor',
    can: { read: true, upload: true, write: true, delete: true, share: false, manage: false },
    uri: '',
    thumbnail: false,
    indexed: 'text',
    trashed_at: null,
    tags: [{ tag: `status:${status}`, name: 'status', value: status, source: 'person', at: '' }],
  }
}

const page = (from: number, n: number) => Array.from({ length: n }, (_, i) => node(`n${from + i}`, (from + i) % 2 ? 'done' : 'draft'))

const session = { me: { root_id: 'root', user: { id: 'u1', name: 'Ada', base_role: 'member' } } as unknown as Me, config: {}, signOut: async () => {} } as unknown as Session

/**
 * A listing that pages like a real one: `pages` says what each load brings
 * ('fail' for a refused page), and `loads` counts the requests.
 */
function Harness({ first, pages, groupBy: initial = '', loads }: { first: DriveNode[]; pages: (number | 'fail')[]; groupBy?: string; loads: { n: number } }) {
  const [nodes, setNodes] = useState(first)
  const [failed, setFailed] = useState(false)
  const [groupBy, setGroupBy] = useState(initial)
  const [columns, setColumns] = useState<string[]>([])
  const onLoadMore = () => {
    const next = pages[loads.n]
    loads.n++
    if (next === 'fail') return setFailed(true)
    setFailed(false)
    setNodes((ns) => [...ns, ...page(ns.length, next ?? 0)])
  }
  return (
    <NodeBrowser
      mode="collection"
      nodes={nodes}
      loading={false}
      error={null}
      onRetry={() => {}}
      hasMore
      loadMoreError={failed}
      onLoadMore={onLoadMore}
      columns={['modified']}
      title="Everything"
      empty="Nothing"
      label="Files"
      tagView={{ columns, onColumns: setColumns, groupBy, onGroupBy: setGroupBy }}
    />
  )
}

function wrap(props: Parameters<typeof Harness>[0]) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <SessionProvider value={session}>
      <QueryClientProvider client={qc}>
        <UploadProvider>
          
            <MemoryRouter>
              <Harness {...props} />
            </MemoryRouter>
          
        </UploadProvider>
      </QueryClientProvider>
    </SessionProvider>,
  )
}

describe('NodeBrowser grouping', () => {
  beforeEach(() => {
    // The virtual list needs a size to render rows in jsdom.
    vi.spyOn(HTMLElement.prototype, 'offsetHeight', 'get').mockReturnValue(800)
    vi.spyOn(HTMLElement.prototype, 'offsetWidth', 'get').mockReturnValue(1000)
    vi.spyOn(HTMLElement.prototype, 'clientHeight', 'get').mockReturnValue(800)
    vi.spyOn(api, 'tagValues').mockResolvedValue({ name: 'status', values: [], numeric: false })
    vi.spyOn(api, 'tagRules').mockResolvedValue({ items: [] } as never)
  })
  afterEach(() => {
    vi.restoreAllMocks()
    localStorage.clear()
  })

  it('offers Group by in the toolbar, then a Board layout that replaces the list', async () => {
    const loads = { n: 0 }
    wrap({ first: page(0, 4), pages: [], loads })
    const layout = screen.getByRole('radiogroup', { name: 'Layout' })
    expect(within(layout).queryByRole('radio', { name: /Board/ })).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'Group by' }))
    fireEvent.click(await screen.findByRole('menuitem', { name: 'status' }))
    expect(await screen.findByRole('button', { name: 'Group by: status' })).toBeTruthy()
    expect(within(layout).getByRole('radio', { name: /Grid/ }).hasAttribute('disabled')).toBe(true)
    fireEvent.click(within(layout).getByRole('radio', { name: /Board/ }))
    const board = await screen.findByRole('region', { name: 'Files, by status' })
    expect(within(board).getAllByRole('region').map((s) => s.getAttribute('aria-label'))).toEqual(['done, 2', 'draft, 2', 'No value, 0'])
    fireEvent.click(within(layout).getByRole('radio', { name: /List/ }))
    expect(screen.queryByRole('region', { name: 'Files, by status' })).toBeNull()
  })

  it('loads pages to group them and stops at the first 1,000', async () => {
    const loads = { n: 0 }
    wrap({ first: page(0, 400), pages: [400, 400, 400, 400], groupBy: 'status', loads })
    expect(await screen.findByText(/Showing the first 1,000/)).toBeTruthy()
    // 400 → 800 → 1,200: two pages, never a third.
    expect(loads.n).toBe(2)
    await new Promise((r) => setTimeout(r, 20))
    expect(loads.n).toBe(2)
  })

  it('stops after a failed page until Retry', async () => {
    const loads = { n: 0 }
    wrap({ first: page(0, 10), pages: ['fail', 10, 'fail'], groupBy: 'status', loads })
    const note = await screen.findByRole('alert')
    expect(note.textContent).toContain('Couldn’t load more')
    await new Promise((r) => setTimeout(r, 20))
    expect(loads.n).toBe(1)
    fireEvent.click(within(note).getByRole('button', { name: 'Retry' }))
    // Retry brings a page, and loading goes on to the next one, which fails and stops again.
    await waitFor(() => expect(loads.n).toBe(3))
    await new Promise((r) => setTimeout(r, 20))
    expect(loads.n).toBe(3)
    expect(screen.getByRole('alert').textContent).toContain('Retry')
  })
})
