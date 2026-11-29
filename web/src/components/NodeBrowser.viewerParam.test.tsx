import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { MemoryRouter, useLocation } from 'react-router'
import { api } from '../api/client'
import type { DriveNode, Me } from '../api/types'
import { SessionProvider, type Session } from '../lib/session'
import { UploadProvider } from '../lib/uploads'
import { NodeBrowser } from './NodeBrowser'

// ?viewer= (the "view as" choice) is for the file it was chosen on: stepping
// to another file or closing the preview drops it.

const all = { read: true, upload: true, write: true, delete: true, share: true, manage: true }
function file(id: string, name: string): DriveNode {
  return {
    id,
    parent_id: 'root',
    kind: 'file',
    name,
    size: 10,
    mime: 'text/plain',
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
const session = { me: { root_id: 'root', user: { id: 'u1', name: 'Ada', base_role: 'member' } } as unknown as Me, config: {}, signOut: async () => {} } as unknown as Session

function Where() {
  const l = useLocation()
  return <output data-testid="where">{l.search}</output>
}

function browse(url: string) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <SessionProvider value={session}>
      <QueryClientProvider client={qc}>
        <UploadProvider>
          
            <MemoryRouter initialEntries={[url]}>
              <NodeBrowser mode="collection" nodes={[file('a', 'a.txt'), file('b', 'b.txt')]} loading={false} error={null} onRetry={() => {}} columns={['size']} title="Everything" empty="Nothing" label="Files" />
              <Where />
            </MemoryRouter>
          
        </UploadProvider>
      </QueryClientProvider>
    </SessionProvider>,
  )
}

const where = () => new URLSearchParams(screen.getByTestId('where').textContent ?? '')

describe('?viewer= belongs to one file', () => {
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

  it('is dropped when the preview steps to another file', async () => {
    browse('/c?tab=x&preview=a&viewer=drive.text')
    const dialog = await screen.findByLabelText('Preview of a.txt')
    fireEvent.keyDown(dialog, { key: 'ArrowRight' })
    await screen.findByLabelText('Preview of b.txt')
    expect(where().get('preview')).toBe('b')
    expect(where().get('viewer')).toBeNull()
    expect(where().get('tab')).toBe('x')
  })

  it('is dropped when the preview closes, so the folder address does not carry it', async () => {
    browse('/c?tab=x&preview=a&viewer=drive.text')
    const dialog = await screen.findByLabelText('Preview of a.txt')
    fireEvent(dialog, new Event('cancel', { cancelable: true }))
    await waitFor(() => expect(where().get('preview')).toBeNull())
    expect(where().get('viewer')).toBeNull()
    expect(where().get('tab')).toBe('x')
  })
})

function Address() {
  const l = useLocation()
  return <output data-testid="address">{l.pathname + l.search + l.hash}</output>
}

describe('a ?preview= link moves on to the file’s address', () => {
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

  it('keeping its #page=2', async () => {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
    render(
      <SessionProvider value={session}>
        <QueryClientProvider client={qc}>
          <UploadProvider>
            
              <MemoryRouter initialEntries={['/drive/Avengers%20Tower?preview=a#page=2']}>
                <NodeBrowser
                  mode="collection"
                  nodes={[file('a', 'spec.pdf')]}
                  loading={false}
                  error={null}
                  onRetry={() => {}}
                  columns={['size']}
                  title="Avengers Tower"
                  empty="Nothing"
                  label="Files"
                  filePaths={{ previewId: null, urlFor: (n) => `/drive/Avengers%20Tower/${n.name}`, folderUrl: '/drive/Avengers%20Tower' }}
                />
                <Address />
              </MemoryRouter>
            
          </UploadProvider>
        </QueryClientProvider>
      </SessionProvider>,
    )
    await waitFor(() => expect(screen.getByTestId('address').textContent).toBe('/drive/Avengers%20Tower/spec.pdf#page=2'))
  })
})
