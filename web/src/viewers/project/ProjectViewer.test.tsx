import { afterEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { MemoryRouter } from 'react-router'
import { ApiError, api } from '../../api/client'
import { dbApi } from '../../api/databases'
import type { DriveNode } from '../../api/types'
import type { ViewerProps } from '../types'
import { avengersPage, MODEL_ID, MODEL_V2, PLAN_ID, SECRET_ID } from './fixture'
import ProjectViewer from './ProjectViewer'
import { PROJECT_SQL } from './query'

vi.mock('../../components/ModelViewer', () => ({
  default: ({ model }: { model: { name: string; bytes: number } }) => (
    <div data-testid="model-viewer">
      {model.name} {model.bytes}
    </div>
  ),
}))

const file = {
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
  current_version: { id: 'v9', number: 9, size: 475_000, mime: 'application/vnd.sqlite3', sha256: null, created_at: '2026-11-20T00:00:00Z' },
  role: 'viewer',
  can: { read: true, write: false, share: false, delete: false },
} as unknown as DriveNode

const glb = (over: Partial<DriveNode> = {}) =>
  ({
    ...file,
    id: MODEL_ID,
    name: 'low_poly_model.glb',
    size: 4_039_992,
    mime: 'model/gltf-binary',
    current_version: { id: MODEL_V2, number: 2, size: 4_039_992, mime: 'model/gltf-binary', sha256: 'abc123', created_at: '2026-11-19T00:00:00Z' },
    ...over,
  }) as DriveNode

const OPRJ = { format: 'sqlite' as const, application_id: 0x4f50524a, app: 'OPRJ', user_version: 10000 }

function answer(page: unknown) {
  return { version_id: 'v9', columns: ['page'], rows: [[JSON.stringify(page)]], truncated: false, limit: 1 }
}

function nodeLookup(readable: Record<string, DriveNode>) {
  return vi.spyOn(api, 'node').mockImplementation(async (id: string) => {
    const n = readable[id]
    if (!n) throw new ApiError(404, 'not_found', 'Not found')
    return { node: n, path: [] }
  })
}

function show(over: Partial<ViewerProps> = {}) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  const props: ViewerProps = {
    source: { id: 'p1:v9', name: 'project.sqlite', mime: 'application/vnd.sqlite3', size: 475_000, kind: 'file', src: '/c', textKey: ['t'] },
    node: file,
    large: true,
    features: { databases: { max_bytes: 1 << 26 } },
    signature: OPRJ,
    fallback: <div>fallback</div>,
    onUnsupported: vi.fn(),
    onChoose: vi.fn(),
    alternatives: [{ id: 'drive.database', label: 'Database' }],
    switcher: <div>switch</div>,
    ...over,
  }
  render(
    <QueryClientProvider client={qc}>
      <MemoryRouter>
        <ProjectViewer {...props} />
      </MemoryRouter>
    </QueryClientProvider>,
  )
  return props
}

afterEach(() => vi.restoreAllMocks())

describe('the project page', () => {
  it('reads the project with one read-only query on the version on screen, and shows it', async () => {
    const query = vi.spyOn(dbApi, 'query').mockResolvedValue(answer(avengersPage()))
    nodeLookup({ [MODEL_ID]: glb(), [PLAN_ID]: { ...file, id: PLAN_ID, name: 'drive-name-of-plan.pdf' } as DriveNode })
    show()
    expect(await screen.findByRole('heading', { name: 'Avengers Tower' })).toBeTruthy()
    expect(query).toHaveBeenCalledTimes(1)
    expect(query.mock.calls[0]![0]).toBe('p1')
    expect(query.mock.calls[0]![1]).toMatchObject({ sql: PROJECT_SQL, version_id: 'v9', limit: 1 })
    expect(screen.getByText('200 Park Avenue, New York, NY, 10166, US')).toBeTruthy()
    // The overview model is the drive file the project pins, in the drive's own 3D viewer.
    expect((await screen.findByTestId('model-viewer')).textContent).toContain('low_poly_model.glb 4039992')
    const floors = within(screen.getByRole('list', { name: 'Floors, top first' }))
    expect(floors.getAllByRole('button').map((b) => b.textContent)).toEqual([expect.stringContaining('Level 42'), expect.stringContaining('Level 41'), expect.stringContaining('Ground')])
    expect(screen.getByText('Lobby look')).toBeTruthy()
    expect(screen.getByText('Needs a camera')).toBeTruthy()
    expect(screen.getByText('Rev 2')).toBeTruthy()
    // The host draws the "view as" switch above the page, where the Database view has it too.
    expect(screen.queryByText('switch')).toBeNull()
  })

  it('selects a floor (click or arrow keys): its spaces, deliverables and references', async () => {
    vi.spyOn(dbApi, 'query').mockResolvedValue(answer(avengersPage()))
    nodeLookup({ [MODEL_ID]: glb(), [PLAN_ID]: { ...file, id: PLAN_ID } as DriveNode })
    show()
    fireEvent.click(await screen.findByRole('button', { name: /Level 41 Hangar/ }))
    expect(screen.getByRole('heading', { name: /Spaces on Level 41 Hangar/ })).toBeTruthy()
    expect(screen.getByRole('button', { name: /Research Lab/ })).toBeTruthy()
    expect(screen.getByText('Lab look')).toBeTruthy()
    expect(screen.queryByText('Lobby look')).toBeNull()
    expect(screen.getByText('Level 41 plan')).toBeTruthy()
    expect(screen.queryByText('Penthouse cutaway')).toBeNull()
    // ↑ moves to the floor above; Esc goes back to the whole building.
    const l41 = screen.getByRole('button', { name: /Level 41 Hangar/ })
    l41.focus()
    fireEvent.keyDown(l41, { key: 'ArrowUp' })
    expect(screen.getByRole('button', { name: /Level 42 Penthouse/ }).getAttribute('aria-pressed')).toBe('true')
    fireEvent.keyDown(screen.getByRole('button', { name: /Level 42 Penthouse/ }), { key: 'Escape' })
    expect(screen.queryByRole('heading', { name: /Spaces on/ })).toBeNull()
  })

  it('opens at the floor a link names', async () => {
    vi.spyOn(dbApi, 'query').mockResolvedValue(answer(avengersPage()))
    nodeLookup({ [MODEL_ID]: glb() })
    show({ fragment: 'space=at-penthouse' })
    expect(await screen.findByRole('heading', { name: /Spaces on Level 42 Penthouse/ })).toBeTruthy()
    expect(screen.getByRole('button', { name: /Penthouse Suite/ }).getAttribute('aria-pressed')).toBe('true')
  })

  it('shows a referenced file the person can’t read as unavailable, by the project’s name for it only', async () => {
    vi.spyOn(dbApi, 'query').mockResolvedValue(answer(avengersPage()))
    const lookups = nodeLookup({ [MODEL_ID]: glb(), [PLAN_ID]: { ...file, id: PLAN_ID, name: 'drive-name-of-plan.pdf' } as DriveNode })
    show()
    const row = (await screen.findByText('Penthouse cutaway')).closest('li')!
    // The drive says 404 alike for "no such file" and "not yours to see": the page can't tell them apart either.
    await waitFor(() => expect(within(row).getByText('Not in the drive, or not shared with you')).toBeTruthy())
    // The project's own label for the reference, as words.
    expect(within(row).getByText('Cutaway')).toBeTruthy()
    expect(within(screen.getByText('Level 41 plan').closest('li')!).getByText('Floor plan')).toBeTruthy()
    expect(within(row).queryByRole('link')).toBeNull()
    expect(lookups).toHaveBeenCalledWith(SECRET_ID)
    // A readable one links to its stable URL; the drive's own name for it is never shown.
    const plan = screen.getByRole('link', { name: 'Level 41 plan' })
    expect(plan.getAttribute('href')).toBe(`/n/${PLAN_ID}`)
    expect(screen.queryByText(/drive-name-of-plan/)).toBeNull()
    // Stored outside the drive: named, never fetched.
    expect(lookups.mock.calls.every(([id]) => id !== null)).toBe(true)
    expect(within(screen.getByText('Site survey').closest('li')!).getByText('S3')).toBeTruthy()
  })

  it('says “you can’t open this file” only when the drive shows the file but won’t open it', async () => {
    vi.spyOn(dbApi, 'query').mockResolvedValue(answer(avengersPage()))
    nodeLookup({ [MODEL_ID]: glb(), [SECRET_ID]: { ...file, id: SECRET_ID, name: 'x.pdf', can: { ...file.can, read: false } } as DriveNode })
    show()
    const row = (await screen.findByText('Penthouse cutaway')).closest('li')!
    await waitFor(() => expect(within(row).getByText('You can’t open this file')).toBeTruthy())
    expect(within(row).queryByText('Not in the drive, or not shared with you')).toBeNull()
  })

  it('never lets a section shrink: the page scrolls instead of drawing one over the next', async () => {
    const { readFileSync } = await import('node:fs')
    const css = readFileSync(`${process.cwd()}/src/viewers/project/project.css`, 'utf8')
    expect(css).toMatch(/\.project-page > \*\s*\{\s*flex: none;/)
  })

  it('explains a model it can’t show: none, outside the drive, or not available to the person', async () => {
    const query = vi.spyOn(dbApi, 'query').mockResolvedValue(answer(avengersPage({ model: null })))
    nodeLookup({})
    show()
    expect(await screen.findByText('No overview model yet')).toBeTruthy()
    query.mockResolvedValue(answer(avengersPage({ model: { storage: 's3', node_id: null, version_id: null, uri: 's3://b/k.glb', sha256: null } })))
    show({ source: { id: 'p1:v10', name: 'project.sqlite', mime: '', size: 1, kind: 'file', src: '/c', textKey: ['t2'] }, node: { ...file, current_version: { ...file.current_version!, id: 'v10' } } as DriveNode })
    expect(await screen.findByText('The overview model is stored outside the drive')).toBeTruthy()
  })

  it('says the model isn’t available to someone who can’t read it, without naming it', async () => {
    vi.spyOn(dbApi, 'query').mockResolvedValue(answer(avengersPage()))
    nodeLookup({})
    show()
    expect(await screen.findByText('The overview model isn’t available to you')).toBeTruthy()
    expect(screen.queryByTestId('model-viewer')).toBeNull()
    expect(screen.queryByText(/low_poly_model/)).toBeNull()
  })

  it('reads a pinned older model version at that version’s size, and says the drive has a newer one', async () => {
    vi.spyOn(dbApi, 'query').mockResolvedValue(answer(avengersPage()))
    nodeLookup({ [MODEL_ID]: glb({ current_version: { id: 'v3', number: 3, size: 5_000_000, mime: 'model/gltf-binary', sha256: null, created_at: '2026-11-21T00:00:00Z' } as DriveNode['current_version'] }) })
    vi.spyOn(api, 'versions').mockResolvedValue({ items: [{ id: MODEL_V2, number: 2, size: 4_000_000, mime: 'model/gltf-binary', sha256: null, created_at: '' }] } as never)
    show()
    expect((await screen.findByTestId('model-viewer')).textContent).toContain('4000000')
    expect(screen.getByText(/pins an older version of the model; the drive has version 3/)).toBeTruthy()
  })

  it('shows an empty project as one, not as an error', async () => {
    vi.spyOn(dbApi, 'query').mockResolvedValue(answer({ manifest: { revision: 1, updated_at: '2026-11-01T00:00:00Z' }, project: { name: 'Avengers Tower', address: [] }, floors: [], deliverables: [], references: [], changes: [] }))
    nodeLookup({})
    show()
    expect(await screen.findByText('No floors yet.')).toBeTruthy()
    expect(screen.getByText('No deliverables yet.')).toBeTruthy()
    expect(screen.getByText('This project refers to no files yet.')).toBeTruthy()
    expect(screen.getByText(/No changes are recorded/)).toBeTruthy()
  })

  it('reads a newer 1.x file and says so; another format major offers the tables instead', async () => {
    vi.spyOn(dbApi, 'query').mockResolvedValue(answer(avengersPage()))
    nodeLookup({ [MODEL_ID]: glb() })
    show({ signature: { ...OPRJ, user_version: 10300 } })
    expect(await screen.findByText(/This project file is format 1\.3; this page shows what format 1\.0 has/)).toBeTruthy()
  })

  it('does not read a file of another format major, and offers the database view', async () => {
    const query = vi.spyOn(dbApi, 'query')
    const props = show({ signature: { ...OPRJ, user_version: 20000 } })
    expect(screen.getByText('This project file is format 2.0')).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'Open as a database' }))
    expect(props.onChoose).toHaveBeenCalledWith('drive.database')
    expect(query).not.toHaveBeenCalled()
  })

  it('hands over to the database view when the file lacks the project tables', async () => {
    vi.spyOn(dbApi, 'query').mockRejectedValue(new ApiError(422, 'sql_error', 'no such table: floor'))
    const props = show()
    await waitFor(() => expect(props.onUnsupported).toHaveBeenCalledWith(expect.stringContaining('doesn’t have the tables')))
  })

  it('offers a retry when the drive is busy, without handing over', async () => {
    vi.spyOn(dbApi, 'query').mockRejectedValue(new ApiError(503, 'unavailable', 'Database reads are paused'))
    const props = show()
    expect(await screen.findByText('The project didn’t load')).toBeTruthy()
    expect(screen.getByRole('button', { name: 'Try again' })).toBeTruthy()
    expect(screen.getByRole('button', { name: 'Open as a database' })).toBeTruthy()
    expect(props.onUnsupported).not.toHaveBeenCalled()
  })

  it('renders hostile text as text', async () => {
    vi.spyOn(dbApi, 'query').mockResolvedValue(answer(avengersPage({ project: { name: '<img src=x onerror=alert(1)>', address: ['<b>bold</b>'] } })))
    nodeLookup({ [MODEL_ID]: glb() })
    show()
    expect(await screen.findByRole('heading', { name: '<img src=x onerror=alert(1)>' })).toBeTruthy()
    expect(document.querySelector('img[src="x"]')).toBeNull()
    expect(document.querySelector('b')).toBeNull()
  })
})
