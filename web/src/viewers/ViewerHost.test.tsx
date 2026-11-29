import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import type { ReactNode } from 'react'
import { MemoryRouter } from 'react-router'
import { api } from '../api/client'
import { dbApi } from '../api/databases'
import type { DriveNode } from '../api/types'
import { Preview } from '../components/Preview'
import { dismissAll, Toaster } from '../components/Toast'
import { avengersPage } from './project/fixture'
import { createViewerRegistry } from './registry'
import { forgetSignatures } from './signature'
import { sqliteHead } from './testing'
import type { ViewerDefinition, ViewerProps } from './types'
import { ViewerHost } from './ViewerHost'

vi.mock('../components/DatabasePreview', () => ({ default: ({ node }: { node: DriveNode }) => <div data-testid="database">tables of {node.name}</div> }))
vi.mock('../components/ModelViewer', () => ({ default: () => <div data-testid="model-viewer" /> }))

const source = { id: 'n1:v1', name: 'thing.bin', mime: 'application/octet-stream', size: 2048, kind: 'file' as const, src: '/c', textKey: ['t'] }

function wrap(ui: ReactNode, at = '/') {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={qc}>
      <MemoryRouter initialEntries={[at]}>{ui}</MemoryRouter>
    </QueryClientProvider>,
  )
}

const shows = (label: string) =>
  function Shows(p: ViewerProps) {
    return (
      <div data-testid="viewer">
        {label}:{p.source.name}
      </div>
    )
  }

function registry(...defs: ViewerDefinition[]) {
  const r = createViewerRegistry()
  for (const d of defs) r.register(d)
  return r
}
const def = (id: string, label: string, priority: number, over: Partial<ViewerDefinition> = {}): ViewerDefinition => ({ id, label, match: {}, priority, component: shows(label), ...over })

beforeEach(() => localStorage.clear())
afterEach(() => {
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
  forgetSignatures()
})

describe('ViewerHost', () => {
  it('draws the best match, and offers the others one click away', () => {
    wrap(<ViewerHost source={source} surface="drive" large registry={registry(def('t.a', 'First', 200), def('t.b', 'Second', 100))} />)
    expect(screen.getByTestId('viewer').textContent).toBe('First:thing.bin')
    fireEvent.click(screen.getByRole('button', { name: 'Second' }))
    expect(screen.getByTestId('viewer').textContent).toBe('Second:thing.bin')
    expect(screen.getByRole('button', { name: 'Second' }).getAttribute('aria-pressed')).toBe('true')
  })

  it('shows no switch when one viewer matches, and none in the side panel', () => {
    wrap(<ViewerHost source={source} surface="drive" large registry={registry(def('t.a', 'First', 200))} />)
    expect(screen.queryByRole('group', { name: 'View as' })).toBeNull()
    wrap(<ViewerHost source={source} surface="drive" large={false} registry={registry(def('t.a', 'First', 200), def('t.b', 'Second', 100))} />)
    expect(screen.queryByRole('group', { name: 'View as' })).toBeNull()
  })

  it('opens the viewer a ?viewer= link names, and ignores one that is not a candidate', () => {
    const reg = registry(def('t.a', 'First', 200), def('t.b', 'Second', 100))
    wrap(<ViewerHost source={source} surface="drive" large registry={reg} />, '/f/x?preview=n1&viewer=t.b')
    expect(screen.getByTestId('viewer').textContent).toBe('Second:thing.bin')
    document.body.innerHTML = ''
    wrap(<ViewerHost source={source} surface="drive" large registry={reg} />, '/f/x?preview=n1&viewer=drive.image')
    expect(screen.getByTestId('viewer').textContent).toBe('First:thing.bin')
  })

  it('remembers "always open these files this way" per type', () => {
    const reg = registry(def('t.a', 'First', 200), def('t.b', 'Second', 100))
    const first = wrap(<ViewerHost source={source} surface="drive" large registry={reg} />)
    fireEvent.click(screen.getByRole('button', { name: 'Second' }))
    const always = screen.getByRole('button', { name: 'Always open these files this way' })
    always.focus()
    fireEvent.click(always)
    // The button is gone; focus is on the viewer now remembered, not lost to the page.
    expect(screen.queryByRole('button', { name: 'Always open these files this way' })).toBeNull()
    expect(document.activeElement).toBe(screen.getByRole('button', { name: 'Second' }))
    first.unmount()
    wrap(<ViewerHost source={{ ...source, id: 'n2:v1' }} surface="drive" large registry={reg} />)
    expect(screen.getByTestId('viewer').textContent).toBe('Second:thing.bin')
    expect(screen.queryByRole('button', { name: 'Always open these files this way' })).toBeNull()
  })

  it('confirms "always open" with an Undo, says so after, and offers the way back to the default', () => {
    act(() => dismissAll())
    const reg = registry(def('t.a', 'First', 200), def('t.b', 'Second', 100))
    wrap(
      <>
        <ViewerHost source={source} surface="drive" large registry={reg} />
        <Toaster />
      </>,
    )
    fireEvent.click(screen.getByRole('button', { name: 'Second' }))
    fireEvent.click(screen.getByRole('button', { name: 'Always open these files this way' }))
    expect(screen.getByText('Files like this will open as Second from now on.')).toBeTruthy()
    expect(screen.getByText('Always opens as Second')).toBeTruthy()
    // Undo puts the default back.
    fireEvent.click(screen.getByRole('button', { name: 'Undo' }))
    expect(screen.queryByText('Always opens as Second')).toBeNull()
    expect(screen.getByRole('button', { name: 'Always open these files this way' })).toBeTruthy()
    // Remembered again, then reset from the switch itself.
    fireEvent.click(screen.getByRole('button', { name: 'Always open these files this way' }))
    fireEvent.click(screen.getByRole('button', { name: 'Use the default' }))
    expect(screen.getByText('Files like this will open as First again.')).toBeTruthy()
    expect(screen.queryByText('Always opens as Second')).toBeNull()
    act(() => dismissAll())
  })

  it('moves to the next viewer with a note when one breaks or gives up, and to the card when none is left', () => {
    vi.spyOn(console, 'error').mockImplementation(() => {})
    vi.spyOn(console, 'warn').mockImplementation(() => {})
    const Boom = () => {
      throw new Error('kaboom')
    }
    const GivesUp = ({ onUnsupported }: ViewerProps) => {
      onUnsupported('not this one')
      return null
    }
    wrap(<ViewerHost source={source} surface="drive" large registry={registry(def('t.boom', 'Boom', 300, { component: Boom }), def('t.plain', 'Plain', 100))} />)
    expect(screen.getByTestId('viewer').textContent).toBe('Plain:thing.bin')
    expect(screen.getByRole('status').textContent).toContain('Couldn’t open as Boom: kaboom Showing Plain.')
    document.body.innerHTML = ''
    wrap(<ViewerHost source={source} surface="drive" large registry={registry(def('t.gives', 'Picky', 300, { component: GivesUp }))} />)
    expect(screen.getByText(/Couldn’t show this file: not this one/)).toBeTruthy()
  })

  it('never loads a heavy viewer in the side panel when it shows its picture there', () => {
    const load = vi.fn(async () => ({ default: shows('Heavy') }))
    wrap(<ViewerHost source={{ ...source, thumbnailSrc: '/thumb.png' }} surface="drive" large={false} registry={registry(def('t.heavy', 'Heavy', 200, { component: undefined, load, small: 'picture' }))} />)
    expect(load).not.toHaveBeenCalled()
    expect(screen.getByRole('img').getAttribute('src')).toBe('/thumb.png')
  })

  it('loads a lazy viewer behind a spinner', async () => {
    wrap(<ViewerHost source={source} surface="drive" large registry={registry(def('t.lazy', 'Lazy', 200, { component: undefined, load: async () => ({ default: shows('Lazy') }) }))} />)
    expect((await screen.findByTestId('viewer')).textContent).toBe('Lazy:thing.bin')
  })
})

describe('project files in the drive preview', () => {
  const sqlite = (over: Partial<DriveNode> = {}) =>
    ({
      id: 'p1',
      parent_id: 'folder-1',
      kind: 'file',
      name: 'project.sqlite',
      size: 475_000,
      mime: 'application/vnd.sqlite3',
      restricted: false,
      created_at: '2026-11-01T00:00:00Z',
      updated_at: '2026-11-20T00:00:00Z',
      created_by: null,
      current_version: { id: 'v9', number: 9, size: 475_000, mime: 'application/vnd.sqlite3', sha256: null, created_at: '2026-11-01T00:00:00Z' },
      role: 'viewer',
      can: { read: true, write: false, share: false, delete: false },
      ...over,
    }) as DriveNode

  function serve(appId: number, userVersion = 10000) {
    vi.spyOn(api, 'signedContentUrl').mockResolvedValue('https://bucket.test/p1?sig')
    const fetchMock = vi.fn(async () => new Response(sqliteHead(appId, userVersion), { status: 206 }))
    vi.stubGlobal('fetch', fetchMock)
    return fetchMock
  }

  const databasesOn = () => vi.spyOn(api, 'config').mockResolvedValue({ auth_mode: 'dev', public_base_url: '', embedder: false, databases: { max_bytes: 1 << 26 } })

  it('opens a project file (application id OPRJ) as the project page, with the database one click away', async () => {
    databasesOn()
    const fetchMock = serve(0x4f50524a)
    vi.spyOn(dbApi, 'query').mockResolvedValue({ version_id: 'v9', columns: ['page'], rows: [[JSON.stringify(avengersPage({ model: null }))]], truncated: false, limit: 1 })
    wrap(<Preview node={sqlite()} large info={false} />)
    expect(await screen.findByRole('heading', { name: 'Avengers Tower' })).toBeTruthy()
    const reads = (fetchMock.mock.calls as unknown as [string, RequestInit?][]).filter(([u]) => u === 'https://bucket.test/p1?sig')
    expect(reads).toHaveLength(1)
    expect(reads[0]![1]?.headers).toEqual({ Range: 'bytes=0-99' })
    fireEvent.click(screen.getByRole('button', { name: 'Database' }))
    expect((await screen.findByTestId('database')).textContent).toBe('tables of project.sqlite')
    // And back.
    fireEvent.click(screen.getByRole('button', { name: 'Project' }))
    expect(await screen.findByRole('heading', { name: 'Avengers Tower' })).toBeTruthy()
  })

  it('keeps the database viewer for any other SQLite file, with no choice to make', async () => {
    databasesOn()
    serve(0)
    wrap(<Preview node={sqlite({ name: 'todo.sqlite' })} large info={false} />)
    expect((await screen.findByTestId('database')).textContent).toBe('tables of todo.sqlite')
    expect(screen.queryByRole('group', { name: 'View as' })).toBeNull()
  })

  it('reads nothing extra with databases off, or in the side panel', async () => {
    vi.spyOn(api, 'config').mockResolvedValue({ auth_mode: 'dev', public_base_url: '', embedder: false })
    const fetchMock = serve(0x4f50524a)
    wrap(<Preview node={sqlite()} large info={false} />)
    await waitFor(() => expect(screen.getByText(/No preview for this file type/)).toBeTruthy())
    document.body.innerHTML = ''
    databasesOn()
    wrap(<Preview node={sqlite()} info={false} />)
    await waitFor(() => expect(screen.getByText(/No preview for this file type/)).toBeTruthy())
    expect((fetchMock.mock.calls as unknown as [string][]).filter(([u]) => u === 'https://bucket.test/p1?sig')).toEqual([])
    expect(screen.queryByTestId('database')).toBeNull()
  })
})
