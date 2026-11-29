import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import type { ReactNode } from 'react'
import { MemoryRouter } from 'react-router'
import { api, ApiError } from '../../api/client'
import { tfApi, type Freeze, type Provider, type Run, type RunDetail, type Transform, type WorkerStatus } from '../../api/transforms'
import type { DriveNode, Me } from '../../api/types'
import { ProtectionActions, ProtectionRows, SEAL_MEANS, FreezeDialog } from '../../components/FolderProtection'
import { SessionProvider, type Session } from '../../lib/session'
import { operationsById } from '../../lib/transformGraph'
import { BuildSection, FolderParamsSection } from './RuleSections'
import { SettingsFields } from './TransformsShared'
import { TransformFreezes, freezeCounts } from './TransformFreezes'
import { TransformProviders } from './TransformProviders'
import { TransformsTab } from './TransformsTab'
import { LiveStrip, TransformRuns, handOffAfter, runPercent, timeSplit } from './TransformRuns'

function sessionFor(role: 'admin' | 'member', manage = false): Session {
  return {
    me: { root_id: 'root', user: { id: 'u1', name: 'Harrison', base_role: role, capabilities: { manage_transforms: manage } } } as unknown as Me,
    config: {},
    signOut: async () => {},
  } as unknown as Session
}

function wrap(children: ReactNode, { path = '/', session = sessionFor('admin') }: { path?: string; session?: Session } = {}) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <SessionProvider value={session}>
      <QueryClientProvider client={qc}>
        <MemoryRouter initialEntries={[path]}>{children}</MemoryRouter>
      </QueryClientProvider>
    </SessionProvider>,
  )
}

const providers: Provider[] = [
  {
    id: 'magick',
    available: true,
    digest: 'd1',
    operations: [
      {
        id: 'magick.resize',
        inputs: [{ name: 'in', kind: 'image' }],
        outputs: [{ name: 'out', kind: 'image' }],
        settings: { type: 'object', properties: { max_px: { type: 'integer', minimum: 16, maximum: 8192 } } },
        class: 'inline',
        timeout_seconds: 30,
        memory_mb: 1024,
        deterministic: true,
      },
    ],
  },
  {
    id: 'ffmpeg',
    available: true,
    digest: 'd2',
    operations: [
      { id: 'ffmpeg.transcode', inputs: [{ name: 'in', kind: 'video' }], outputs: [{ name: 'out', kind: 'video' }], settings: {}, class: 'job', timeout_seconds: 1800, memory_mb: 2048, deterministic: true },
    ],
  },
  { id: 'gpu', available: false, digest: 'd3', operations: [] },
]
const ops = operationsById(providers)

const previews: Transform = {
  id: 't1',
  binding_count: 1,
  name: 'Texture previews',
  class: 'inline',
  created_at: '2026-11-18T00:00:00Z',
  updated_at: '2026-11-18T00:00:00Z',
  graph: {
    inputs: { images: { match: 'source/*.png', kind: 'image' } },
    nodes: [{ id: 'resize', op: 'magick.resize', in: { in: { input: 'images' } }, each: 'images' }],
    outputs: [{ path: '{images.stem}.jpg', from: { node: 'resize', port: 'out' } }],
  },
}

function folder(over: Partial<DriveNode> = {}): DriveNode {
  return {
    id: 'f1',
    name: 'release',
    kind: 'folder',
    parent_id: 'p1',
    can: { read: true, write: true, manage: true },
    ...over,
  } as unknown as DriveNode
}

beforeEach(() => {
  localStorage.clear()
  vi.spyOn(api, 'node').mockImplementation(
    async (id: string) =>
      ({
        node: folder({ id, name: id === 'f1' ? 'release' : id, sealed: false, parent_id: id === 'p1' ? 'root' : 'p1' }),
        path: [
          { id: 'root', name: 'Drive' },
          { id: 'sb', name: 'Sandbox' },
        ],
      }) as never,
  )
})
afterEach(() => vi.restoreAllMocks())

describe('Rules › Folder name parameters', () => {
  const size = { setting: 'resize.max_px', min: 64, max: 2048, step: 64, presets: [256, 1024] }

  it('has a row per placeholder, lists the preset folders and links an unlisted name by path', () => {
    wrap(<FolderParamsSection folderName="preview-{size}" params={{ size }} onChange={() => {}} transform={previews} ops={ops} problems={[]} examplePath="/Sandbox/items/chair" />)
    expect(screen.getByText(/its value wins over the setting the transform or this rule would give that step/)).toBeTruthy()
    expect(screen.getAllByRole('group').length).toBeGreaterThan(0)
    const chips = screen.getByRole('list', { name: 'Listed folders' })
    expect(within(chips).getAllByRole('listitem').map((li) => li.textContent?.trim())).toEqual(['preview-256', 'preview-1024'])
    const link = screen.getByRole('link', { name: /\/Sandbox\/items\/chair\/preview-\d+/ })
    expect(link.getAttribute('href')).toMatch(/^\/drive\/Sandbox\/items\/chair\/preview-\d+$/)
    expect(link.textContent).not.toMatch(/preview-(256|1024)$/)
  })

  it('shows the server’s problem on the parameter it names', () => {
    wrap(
      <FolderParamsSection
        folderName="preview-{size}"
        params={{ size }}
        onChange={() => {}}
        transform={previews}
        ops={ops}
        problems={[{ path: 'params.size', message: 'max_px: The maximum value is 8192.' }]}
        examplePath={null}
      />,
    )
    expect(screen.getByText('The maximum value is 8192.')).toBeTruthy()
  })

  it('says nothing is listed without presets, and renders nothing without placeholders', () => {
    const { unmount } = wrap(
      <FolderParamsSection folderName="preview-{size}" params={{ size: { ...size, presets: undefined } }} onChange={() => {}} transform={previews} ops={ops} problems={[]} examplePath={null} />,
    )
    expect(screen.getByText(/None listed/)).toBeTruthy()
    unmount()
    const { container } = wrap(<FolderParamsSection folderName="preview" params={{}} onChange={() => {}} transform={previews} ops={ops} problems={[]} examplePath={null} />)
    expect(container.textContent).toBe('')
  })
})

describe('Rules › Settings problems', () => {
  it('puts every per-key override problem next to its own field', () => {
    const schema = { type: 'object', properties: { max_px: { type: 'integer', maximum: 8192 }, quality: { type: 'integer', minimum: 1 } } } as never
    render(
      <SettingsFields
        schema={schema}
        values={{ max_px: 9000, quality: 0 }}
        idPrefix="t"
        onChange={() => {}}
        problems={[
          { path: 'settings.resize.max_px', message: 'The maximum value is 8192.' },
          { path: 'settings.resize.quality', message: 'The minimum value is 1.' },
        ]}
      />,
    )
    expect(document.getElementById('t-max_px')!.closest('.field')!.querySelector('.field-error')!.textContent).toBe('The maximum value is 8192.')
    expect(document.getElementById('t-quality')!.closest('.field')!.querySelector('.field-error')!.textContent).toBe('The minimum value is 1.')
  })
})

describe('Rules › Build', () => {
  it('always builds on open, toggles the other triggers with their cost, and names the class', () => {
    const onChange = vi.fn()
    wrap(<BuildSection build={['on_read']} onChange={onChange} cls="job" />)
    const onOpen = screen.getByRole('switch', { name: /When someone opens a file/ })
    expect((onOpen as HTMLInputElement).disabled || onOpen.getAttribute('aria-disabled') === 'true').toBe(true)
    expect(screen.getByText(/Uses worker time even for files nobody opens/)).toBeTruthy()
    expect(screen.getByText('In the queue')).toBeTruthy()
    expect(screen.getByText(/answers “being generated”/)).toBeTruthy()
    fireEvent.click(screen.getByRole('switch', { name: /When an item’s files change/ }))
    expect(onChange).toHaveBeenCalledWith(['on_read', 'on_source_change'])
  })

  it('has no “being generated” note for a transform that runs while you wait', () => {
    wrap(<BuildSection build={['on_read', 'on_binding_change']} onChange={() => {}} cls="inline" />)
    expect(screen.getByText('While you wait')).toBeTruthy()
    expect(screen.queryByText(/being generated/)).toBeNull()
  })
})

describe('Runs › second pass', () => {
  const base: Run = {
    id: 'r1',
    item_id: 'item',
    item_path: '/Sandbox/videos/clip',
    binding_id: 'b1',
    binding_folder_name: 'web-{h}',
    concrete_folder: 'web-480',
    transform_name: 'Transcode',
    key: 'k',
    class: 'job',
    state: 'running',
    error: null,
    worker: 'w',
    queued_at: '2026-11-18T08:00:00Z',
    started_at: '2026-11-18T08:00:02Z',
    finished_at: null,
    eager: false,
    started_by: null,
    promoted_at: null,
    handed_off_at: null,
    unserved_since: null,
  } as Run
  const detail = { ...base, plan: { key: 'k', steps: [], outputs: [] }, steps: [{ step_id: 's', key: 'k', state: 'running', percent: 42.4, started_at: base.started_at }] } as unknown as RunDetail

  function setup(items: Run[]) {
    vi.spyOn(tfApi, 'providers').mockResolvedValue({ items: providers })
    vi.spyOn(tfApi, 'bindings').mockResolvedValue({ items: [] })
    vi.spyOn(tfApi, 'list').mockResolvedValue({ items: [] })
    vi.spyOn(tfApi, 'runs').mockImplementation(async (f) => ({ items: f.state === 'queued' ? items.filter((r) => r.state === 'queued') : f.state ? items.filter((r) => r.state === f.state) : items }))
    vi.spyOn(tfApi, 'run').mockResolvedValue(detail)
    vi.spyOn(tfApi, 'workers').mockResolvedValue(workers)
  }
  const workers: WorkerStatus = {
    served: ['transform.inline', 'transform.job'],
    workers: [
      { id: 'w1', kinds: ['transform.inline', 'transform.job'], providers: [{ id: 'magick', digest: 'd1' }], started_at: '2026-11-18T07:00:00Z', seen_at: '2026-11-18T08:00:00Z' },
      { id: 'w2', kinds: ['transform.job'], providers: [{ id: 'ffmpeg', digest: 'd2' }], started_at: '2026-11-18T07:00:00Z', seen_at: '2026-11-18T08:00:00Z' },
    ],
    kinds: [
      { kind: 'transform.dedicated.gpu', served: false, queued: 3, running: 0 },
      { kind: 'transform.inline', served: true, queued: 0, running: 2 },
      { kind: 'transform.job', served: true, queued: 4, running: 1 },
    ],
  }

  it('works out hand-off, percent and queue versus run time', () => {
    expect(handOffAfter({ started_at: '2026-11-18T08:00:00Z', handed_off_at: '2026-11-18T08:00:05.4Z' })).toBe(5)
    expect(handOffAfter({ started_at: '2026-11-18T08:00:00Z', handed_off_at: null })).toBeNull()
    expect(runPercent(detail)).toBe(42)
    expect(runPercent(undefined)).toBeNull()
    expect(timeSplit({ ...base, finished_at: '2026-11-18T08:00:12Z', state: 'done' })).toEqual({ waited: 2000, ran: 10000 })
  })

  it('shows the class, the concrete folder, progress, background and hand-off', async () => {
    setup([{ ...base, eager: true, handed_off_at: '2026-11-18T08:00:05Z' }])
    wrap(<TransformRuns />)
    const row = (await screen.findByText('/Sandbox/videos/clip')).closest('tr')!
    expect(within(row).getByText('web-480')).toBeTruthy()
    expect(within(row).getByText('In the queue')).toBeTruthy()
    expect(within(row).getByText('Background')).toBeTruthy()
    expect(within(row).getByText('Moved to the queue after 3 s')).toBeTruthy()
    expect(within(row).getByText('queued')).toBeTruthy()
    await waitFor(() => expect(within(row).getByRole('progressbar').getAttribute('aria-valuenow')).toBe('42'))
  })

  it('marks a run no worker serves', async () => {
    setup([{ ...base, state: 'queued', started_at: null, unserved_since: '2026-11-18T08:01:00Z' }])
    wrap(<TransformRuns />)
    const row = (await screen.findByText('/Sandbox/videos/clip')).closest('tr')!
    expect(within(row).getByText('No worker for this kind')).toBeTruthy()
  })

  it('counts queued and running per kind from the workers report, failed in the last hour, and kinds no worker serves', async () => {
    const recent = new Date(Date.now() - 10 * 60_000).toISOString()
    const old = new Date(Date.now() - 3 * 3600_000).toISOString()
    setup([
      { ...base, id: 'c', state: 'failed', finished_at: recent },
      { ...base, id: 'd', state: 'failed', finished_at: old },
    ])
    wrap(<LiveStrip />)
    const strip = screen.getByLabelText('Right now')
    await waitFor(() => expect(within(strip).getByText('Failed, last hour').nextElementSibling?.textContent).toBe('1'))
    await waitFor(() => expect(within(strip).getByText('Queued').nextElementSibling?.textContent).toBe('7'))
    expect(within(strip).getByText('Running').nextElementSibling?.textContent).toBe('3')
    expect(within(strip).getByText('Waiting for a worker').nextElementSibling?.textContent).toBe('3')
    expect(within(strip).getByText('Workers online').nextElementSibling?.textContent).toBe('2 · While you wait, In the queue · no worker for gpu (dedicated)')
    expect(tfApi.runs).not.toHaveBeenCalledWith(expect.objectContaining({ state: 'queued' }), expect.anything())
  })

  it('says who started a run, or that it was background work someone then opened', async () => {
    setup([base])
    vi.mocked(tfApi.run).mockResolvedValue({ ...detail, eager: true, promoted_at: '2026-11-18T08:00:01Z' })
    wrap(<TransformRuns />)
    fireEvent.click(await screen.findByText('/Sandbox/videos/clip'))
    const dialog = await screen.findByRole('dialog')
    expect((await within(dialog).findByText('Started by')).nextElementSibling?.textContent).toBe('The rule’s Build setting')
    expect(within(dialog).getByText(/Someone opened its file while it waited in the background/)).toBeTruthy()
  })
})

describe('Providers › classes', () => {
  it('explains each run class', async () => {
    vi.spyOn(tfApi, 'providers').mockResolvedValue({ items: providers })
    wrap(<TransformProviders />)
    await screen.findByRole('heading', { name: 'ffmpeg' })
    for (const words of ['While you wait', 'In the queue', 'On a dedicated worker']) expect(screen.getAllByText(words).length).toBeGreaterThan(0)
  })
})

describe('Freezes', () => {
  const ready: Freeze = {
    id: 'z1',
    folder_id: 'f1',
    folder_path: '/Sandbox/release',
    state: 'ready',
    created_by: { id: 'u1', name: 'Harrison' },
    created_at: '2026-11-18T08:00:00Z',
    captured: true,
    captured_at: '2026-11-18T08:05:00Z',
    built: 6,
    total: 6,
    failed: 0,
    failures: [],
  }
  const failed: Freeze = {
    ...ready,
    id: 'z2',
    folder_id: 'f2',
    state: 'failed',
    built: 4,
    failed: 2,
    folder_path: '/Sandbox/other',
    captured: false,
    captured_at: null,
    created_by: { id: 'u9', name: 'Ben' },
    failures: [{ item_id: 'i1', path: 'chair/preview/base.jpg', error: 'magick exited 1' }],
  }

  it('counts made, failed and still-recording files', () => {
    expect(freezeCounts(ready)).toBe('6 of 6 files made')
    expect(freezeCounts(failed)).toBe('4 of 6 files made, 2 failed')
    expect(freezeCounts({ ...ready, state: 'building', captured: false, total: 0 })).toBe('Recording what’s there…')
  })

  it('lists folder, state, files, who and when', async () => {
    vi.spyOn(tfApi, 'freezes').mockResolvedValue({ items: [ready] })
    wrap(<TransformFreezes />)
    const row = (await screen.findByText('/Sandbox/release')).closest('tr')!
    expect(within(row).getByText('Ready')).toBeTruthy()
    expect(within(row).getByText('6 of 6 files made')).toBeTruthy()
    expect(within(row).getByText('You')).toBeTruthy()
    expect(api.node).not.toHaveBeenCalled()
  })

  it('names who froze it and when the capture completed, and shows a ready freeze’s problem', async () => {
    const odd = { ...ready, created_by: { id: 'u9', name: 'Ben' }, problem: 'The mount reaches more paths through it than a freeze records.' }
    vi.spyOn(tfApi, 'freezes').mockResolvedValue({ items: [odd] })
    vi.spyOn(tfApi, 'freeze').mockResolvedValue(odd)
    wrap(<TransformFreezes />, { path: '/?f=z1' })
    const drawer = await screen.findByRole('dialog')
    const frozen = await within(drawer).findByText('Frozen')
    expect(frozen.nextElementSibling?.textContent).toContain('by Ben')
    expect(frozen.nextElementSibling?.textContent).toContain('Started')
    expect(within(drawer).getByRole('alert').textContent).toContain('more paths')
  })

  it('has an empty state', async () => {
    vi.spyOn(tfApi, 'freezes').mockResolvedValue({ items: [] })
    wrap(<TransformFreezes />)
    expect(await screen.findByText('No frozen folders')).toBeTruthy()
  })

  it('refreshes while a freeze is building', async () => {
    const list = vi.spyOn(tfApi, 'freezes').mockResolvedValue({ items: [{ ...ready, state: 'building', built: 2 }] })
    vi.useFakeTimers({ shouldAdvanceTime: true })
    try {
      wrap(<TransformFreezes />)
      expect(await screen.findByText(/1 freeze building · refreshing/)).toBeTruthy()
      const before = list.mock.calls.length
      await vi.advanceTimersByTimeAsync(3500)
      expect(list.mock.calls.length).toBeGreaterThan(before)
    } finally {
      vi.useRealTimers()
    }
  })

  it('shows a failed freeze’s failures, and lets its managers delete it or try again', async () => {
    vi.spyOn(tfApi, 'freezes').mockResolvedValue({ items: [failed] })
    vi.spyOn(tfApi, 'freeze').mockResolvedValue(failed)
    const again = vi.spyOn(tfApi, 'retryFreeze').mockResolvedValue({ ...failed, state: 'building' })
    const create = vi.spyOn(tfApi, 'createFreeze')
    wrap(<TransformFreezes />, { path: '/?f=z2', session: sessionFor('member', true) })
    const dialog = await screen.findByRole('dialog')
    expect(await within(dialog).findByText('chair/preview/base.jpg')).toBeTruthy()
    expect(within(dialog).getByText('magick exited 1')).toBeTruthy()
    await waitFor(() => expect(within(dialog).getByRole('button', { name: 'Delete' })).toBeTruthy())
    fireEvent.click(within(dialog).getByRole('button', { name: 'Try again' }))
    await waitFor(() => expect(again).toHaveBeenCalledWith('z2'))
    expect(create).not.toHaveBeenCalled()
    expect(within(dialog).getByText('by Ben')).toBeTruthy()
  })

  it('removes a freeze only after typing the folder name, saying what stops being pinned', async () => {
    vi.spyOn(tfApi, 'freezes').mockResolvedValue({ items: [ready] })
    vi.spyOn(tfApi, 'freeze').mockResolvedValue(ready)
    const remove = vi.spyOn(tfApi, 'removeFreeze').mockResolvedValue(undefined)
    wrap(<TransformFreezes />, { path: '/?f=z1' })
    const drawer = await screen.findByRole('dialog')
    fireEvent.click(await within(drawer).findByRole('button', { name: 'Delete' }))
    const confirm = await screen.findByRole('dialog', { name: /Remove the freeze on “release”/ })
    expect(confirm.textContent).toContain('6 generated files')
    expect(confirm.textContent).toContain('stop being pinned')
    const go = within(confirm).getByRole('button', { name: 'Remove freeze' }) as HTMLButtonElement
    expect(go.disabled).toBe(true)
    fireEvent.change(within(confirm).getByLabelText('Type “release” to confirm'), { target: { value: 'release' } })
    fireEvent.click(go)
    await waitFor(() => expect(remove).toHaveBeenCalledWith('z1'))
  })

  it('offers no Delete on a working freeze to a non-admin', async () => {
    vi.spyOn(tfApi, 'freezes').mockResolvedValue({ items: [ready] })
    vi.spyOn(tfApi, 'freeze').mockResolvedValue(ready)
    wrap(<TransformFreezes />, { path: '/?f=z1', session: sessionFor('member', true) })
    const drawer = await screen.findByRole('dialog')
    await within(drawer).findByText('6 of 6 files made')
    expect(within(drawer).queryByRole('button', { name: 'Delete' })).toBeNull()
  })
})

describe('Freeze a folder', () => {
  it('seals and freezes by default, explaining the order to publish in', async () => {
    const seal = vi.spyOn(api, 'seal').mockResolvedValue(undefined)
    const create = vi.spyOn(tfApi, 'createFreeze').mockResolvedValue({} as Freeze)
    wrap(<FreezeDialog folder={{ id: 'f1', name: 'release' }} onClose={() => {}} />)
    const dialog = screen.getByRole('dialog')
    expect(dialog.textContent).toContain('Only an admin can remove a freeze.')
    for (const step of ['Seal it', 'Freeze it.', 'Wait until Admin › Freezes says Ready.', 'Then point links at it.']) expect(dialog.textContent).toContain(step)
    const go = (await within(dialog).findByRole('button', { name: 'Seal and freeze' })) as HTMLButtonElement
    await waitFor(() => expect(go.disabled).toBe(false))
    fireEvent.click(go)
    await waitFor(() => expect(create).toHaveBeenCalledWith('f1', true))
    expect(seal).toHaveBeenCalledWith('f1')
    expect(seal.mock.invocationCallOrder[0]!).toBeLessThan(create.mock.invocationCallOrder[0]!)
  })

  it('can freeze without sealing, sending require_sealed false', async () => {
    const seal = vi.spyOn(api, 'seal').mockResolvedValue(undefined)
    const create = vi.spyOn(tfApi, 'createFreeze').mockResolvedValue({} as Freeze)
    wrap(<FreezeDialog folder={{ id: 'f1', name: 'release' }} onClose={() => {}} />)
    fireEvent.click(await screen.findByRole('button', { name: 'Freeze without sealing' }))
    await waitFor(() => expect(create).toHaveBeenCalledWith('f1', false))
    expect(seal).not.toHaveBeenCalled()
  })

  it('reports a failed seal as nothing frozen', async () => {
    vi.spyOn(api, 'seal').mockRejectedValue(new ApiError(409, 'conflict', 'upload in progress'))
    const create = vi.spyOn(tfApi, 'createFreeze')
    wrap(<FreezeDialog folder={{ id: 'f1', name: 'release' }} onClose={() => {}} />)
    const go = (await screen.findByRole('button', { name: 'Seal and freeze' })) as HTMLButtonElement
    await waitFor(() => expect(go.disabled).toBe(false))
    fireEvent.click(go)
    expect((await screen.findByRole('alert')).textContent).toBe('Nothing was frozen. A file in it finished uploading moments ago. Try again in a minute.')
    expect(create).not.toHaveBeenCalled()
  })

  it('says the folder is now sealed when sealing worked and freezing didn’t', async () => {
    vi.spyOn(api, 'seal').mockResolvedValue(undefined)
    vi.spyOn(tfApi, 'createFreeze').mockRejectedValue(new ApiError(409, 'conflict', 'this folder already has a freeze'))
    wrap(<FreezeDialog folder={{ id: 'f1', name: 'release' }} onClose={() => {}} />)
    const go = (await screen.findByRole('button', { name: 'Seal and freeze' })) as HTMLButtonElement
    await waitFor(() => expect(go.disabled).toBe(false))
    fireEvent.click(go)
    const alert = await screen.findByRole('alert')
    expect(alert.textContent).toContain('The folder is now sealed, but freezing it failed.')
    expect(alert.textContent).toContain('This folder already has a freeze.')
  })

  it('sends require_sealed with every freeze, once', async () => {
    const calls: unknown[] = []
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (_u, init) => {
      calls.push(JSON.parse(String((init as RequestInit).body)))
      return new Response(JSON.stringify({ id: 'z' }), { status: 201, headers: { 'Content-Type': 'application/json' } })
    })
    await expect(tfApi.createFreeze('f1', false)).resolves.toEqual({ id: 'z' })
    expect(calls).toEqual([{ folder_id: 'f1', require_sealed: false }])
  })
})

describe('Details panel › seal and freeze', () => {
  it('offers Freeze… and Seal… to an admin, with the exact seal wording', async () => {
    const seal = vi.spyOn(api, 'seal').mockResolvedValue(undefined)
    // Freeze… waits to know the folder has no freeze yet.
    vi.spyOn(tfApi, 'freezes').mockResolvedValue({ items: [] })
    wrap(<ProtectionActions node={folder()} />)
    expect(await screen.findByRole('button', { name: 'Freeze…' })).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'Seal…' }))
    const dialog = await screen.findByRole('dialog')
    expect(within(dialog).getByText(SEAL_MEANS)).toBeTruthy()
    expect(SEAL_MEANS).toBe('Nothing inside can be changed, added, renamed or deleted. Only an admin can undo this.')
    fireEvent.click(within(dialog).getByRole('button', { name: 'Seal folder' }))
    await waitFor(() => expect(seal).toHaveBeenCalledWith('f1'))
  })

  it('offers nothing to a member without manage_transforms, or on a generated folder', () => {
    const { container, unmount } = wrap(<ProtectionActions node={folder()} />, { session: sessionFor('member') })
    expect(container.textContent).toBe('')
    unmount()
    const gen = wrap(<ProtectionActions node={folder({ generated: {} as never })} />)
    expect(gen.container.textContent).toBe('')
  })

  it('lets a manager with manage_transforms seal, but only an admin unseal (typed)', async () => {
    const own = folder({ sealed: true, sealed_at: '2026-11-18T09:00:00Z', sealed_by: { id: 'u1', name: 'Harrison' } })
    const { unmount } = wrap(<ProtectionActions node={own} />, { session: sessionFor('member', true) })
    expect(screen.queryByRole('button', { name: 'Seal…' })).toBeNull()
    expect(screen.queryByRole('button', { name: 'Unseal…' })).toBeNull()
    unmount()
    // Sealed only from above: nothing to unseal here.
    const inherited = wrap(<ProtectionActions node={folder({ sealed: true, sealed_via: { id: 'p1', name: 'library' } })} />)
    expect(screen.queryByRole('button', { name: 'Unseal…' })).toBeNull()
    inherited.unmount()
    const unseal = vi.spyOn(api, 'unseal').mockResolvedValue(undefined)
    wrap(<ProtectionActions node={own} />)
    fireEvent.click(await screen.findByRole('button', { name: 'Unseal…' }))
    const dialog = await screen.findByRole('dialog')
    const go = within(dialog).getByRole('button', { name: 'Unseal' }) as HTMLButtonElement
    expect(go.disabled).toBe(true)
    fireEvent.change(within(dialog).getByLabelText('Type “release” to confirm'), { target: { value: 'release' } })
    fireEvent.click(go)
    await waitFor(() => expect(unseal).toHaveBeenCalledWith('f1'))
  })

  it('shows Frozen with its date, and who sealed it and when', async () => {
    const activity = vi.spyOn(api, 'activity')
    wrap(
      <dl>
        <ProtectionRows node={folder({ sealed: true, sealed_at: '2026-11-18T09:00:00Z', sealed_by: { id: 'u1', name: 'Harrison' }, frozen_at: '2026-11-18T10:00:00Z' })} />
      </dl>,
    )
    expect(screen.getByText(/^Frozen 18 Nov 2026/)).toBeTruthy()
    expect(screen.getByText(/18 Nov 2026 by Harrison/)).toBeTruthy()
    expect(activity).not.toHaveBeenCalled()
    expect(api.node).not.toHaveBeenCalled()
    expect(screen.getByText(SEAL_MEANS)).toBeTruthy()
    expect(screen.getByRole('link', { name: 'See the freeze' }).getAttribute('href')).toBe('/admin/freezes?folder=f1')
  })

  it('names the sealed folder above it, or says there is one when you can’t open it', () => {
    const { unmount } = wrap(
      <dl>
        <ProtectionRows node={folder({ sealed: true, sealed_via: { id: 'p1', name: 'library' } })} />
      </dl>,
    )
    expect(screen.getByRole('link', { name: 'library' }).getAttribute('href')).toBe('/f/p1')
    unmount()
    wrap(
      <dl>
        <ProtectionRows node={folder({ sealed: true })} />
      </dl>,
    )
    expect(screen.getByText('By a folder above it')).toBeTruthy()
    expect(api.node).not.toHaveBeenCalled()
  })
})

describe('seal errors', () => {
  it('explains a seal refused for a recent upload', async () => {
    vi.spyOn(api, 'seal').mockRejectedValue(new ApiError(409, 'conflict', 'upload in progress'))
    wrap(<ProtectionActions node={folder()} />)
    fireEvent.click(screen.getByRole('button', { name: 'Seal…' }))
    fireEvent.click(within(await screen.findByRole('dialog')).getByRole('button', { name: 'Seal folder' }))
    expect(await screen.findByText(/finished uploading moments ago/)).toBeTruthy()
  })
})

describe('Transform editor › outputs, each and dedicated', () => {
  const vprov: Provider[] = [
    {
      id: 'ffmpeg',
      available: true,
      digest: 'd',
      operations: [
        { id: 'ffmpeg.frame_list', inputs: [{ name: 'in', kind: 'video' }], outputs: [{ name: 'list', kind: 'any' }], settings: {}, class: 'inline', timeout_seconds: 1, memory_mb: 1, deterministic: true },
        { id: 'ffmpeg.frames', inputs: [{ name: 'in', kind: 'video' }], outputs: [{ name: 'frames', kind: 'image', set: true }], settings: {}, class: 'job', timeout_seconds: 1, memory_mb: 1, deterministic: true },
      ],
    },
    ...providers,
  ]
  const frames: Transform = {
    ...previews,
    id: 't9',
    name: 'Frames',
    graph: {
      inputs: { src: { match: 'source/*.mp4', kind: 'video' } },
      nodes: [
        { id: 'names', op: 'ffmpeg.frame_list', in: { in: { input: 'src' } }, each: 'src' },
        { id: 'frames', op: 'ffmpeg.frames', in: { in: { input: 'src' } }, each: 'src' },
        { id: 'small', op: 'magick.resize', in: { in: { node: 'frames', port: 'frames' } }, each: 'frames.frames' },
      ],
      outputs: [{ path: '{src.stem}/', probe: { node: 'names', port: 'list' }, from: { node: 'frames', port: 'frames' } }],
    },
  }

  it('shows a probed output with its probe step, each over an earlier step’s files, and the dedicated problem', async () => {
    vi.spyOn(tfApi, 'list').mockResolvedValue({ items: [frames] })
    vi.spyOn(tfApi, 'bindings').mockResolvedValue({ items: [] })
    vi.spyOn(tfApi, 'providers').mockResolvedValue({ items: vprov })
    vi.spyOn(tfApi, 'validate').mockResolvedValue({ problems: [{ path: 'nodes', message: 'a graph can use only one dedicated provider' }] })
    wrap(<TransformsTab />, { path: '/admin/transforms?t=t9' })
    const probe = (await screen.findByLabelText('Names from')) as HTMLSelectElement
    expect(probe.selectedOptions[0]!.textContent).toBe('Step 1 · names → list')
    expect(screen.getByRole('radio', { name: 'Named by a step' }).getAttribute('aria-checked')).toBe('true')
    const each = document.getElementById('tf-node-2-each') as HTMLSelectElement
    expect(each.selectedOptions[0]!.textContent).toBe('Once per file of step 2 · frames → frames')
    expect((await screen.findAllByText('A transform can use only one provider that needs a dedicated worker.')).length).toBeGreaterThan(0)
    // Switching to an open output keeps a folder per file.
    fireEvent.click(screen.getByRole('radio', { name: 'Whatever it makes' }))
    expect(screen.queryByLabelText('Names from')).toBeNull()
    expect((document.getElementById('tf-out-0-path') as HTMLInputElement).value).toBe('{src.stem}/')
  })
})
