import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import type { ReactNode } from 'react'
import { MemoryRouter } from 'react-router'
import { api, ApiError } from '../../api/client'
import { REDACTED, tfApi, type Binding, type Provider, type RunDetail, type Transform } from '../../api/transforms'
import type { Me } from '../../api/types'
import { SessionProvider, type Session } from '../../lib/session'
import { canManageTransforms } from './AdminPage'
import { TransformProviders } from './TransformProviders'
import { RulePreview, TransformRules } from './TransformRules'
import { InputLine, TransformRuns } from './TransformRuns'
import { TransformsTab } from './TransformsTab'

const session = {
  me: { root_id: 'root', user: { id: 'u1', name: 'Harrison', base_role: 'admin' } } as unknown as Me,
  config: {},
  signOut: async () => {},
} as unknown as Session

function wrap(children: ReactNode, path = '/') {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <SessionProvider value={session}>
      <QueryClientProvider client={qc}>
        <MemoryRouter initialEntries={[path]}>{children}</MemoryRouter>
      </QueryClientProvider>
    </SessionProvider>,
  )
}

const forbidden = () => new ApiError(403, 'forbidden', 'forbidden')

const providers: Provider[] = [
  {
    id: 'magick',
    available: true,
    digest: 'ac4347774060deadbeef',
    operations: [
      {
        id: 'magick.resize',
        inputs: [{ name: 'in', kind: 'image' }],
        outputs: [{ name: 'out', kind: 'image' }],
        settings: {
          type: 'object',
          properties: { format: { type: 'string', enum: ['jpg', 'png'] }, max_px: { type: 'integer', minimum: 16, maximum: 8192 }, quality: { type: 'integer', default: 85 } },
          required: ['format', 'max_px'],
          additionalProperties: false,
        },
        class: 'inline',
        timeout_seconds: 30,
        memory_mb: 4096,
        deterministic: true,
      },
    ],
  },
  { id: 'rosetta', available: false, digest: '0123456789abcdef', operations: [] },
]

const previews: Transform = {
  id: 't1',
  binding_count: 1,
  name: 'Texture previews',
  class: 'inline',
  created_at: '2026-11-18T00:00:00Z',
  updated_at: '2026-11-18T00:00:00Z',
  graph: {
    inputs: { images: { match: 'source/maps/*.png', min: 1, kind: 'image' } },
    nodes: [{ id: 'resize', op: 'magick.resize', settings: { format: 'jpg', max_px: 512 }, in: { in: { input: 'images' } }, each: 'images', x_custom: { keep: true } }],
    outputs: [{ path: '{images.stem}.jpg', from: { node: 'resize', port: 'out' } }],
    layout: { zoom: 2 },
  },
}
const unused: Transform = { ...previews, binding_count: 0, id: 't2', name: 'Spare' }

const rule: Binding = {
  id: 'b1',
  anchor_id: 'lib',
  anchor_path: '/Sandbox/library',
  pattern: '*',
  transform_id: 't1',
  folder_name: 'preview',
  params: {},
  build: ['on_read'],
  settings: {},
  on_miss: 'wait',
  wait_seconds: 60,
  keep_days: null,
  outputs_public: false,
  never_archive: false,
  labels: { consumer: 'web' },
  state: 'on',
  created_at: '2026-11-18T00:00:00Z',
  updated_at: '2026-11-18T00:00:00Z',
}

const names: Record<string, string> = { lib: 'library', item: 'oak-chair' }
beforeEach(() => {
  // The runs screen remembers its quick filter.
  localStorage.clear()
  vi.spyOn(api, 'node').mockImplementation(
    async (id: string) =>
      ({
        node: { id, name: names[id] ?? id },
        path: [
          { id: 'root', name: 'Drive' },
          { id: 'sb', name: 'Sandbox' },
        ],
      }) as never,
  )
})
afterEach(() => vi.restoreAllMocks())

describe('Providers', () => {
  it('shows availability, the digest and each operation readably', async () => {
    vi.spyOn(tfApi, 'providers').mockResolvedValue({ items: providers })
    wrap(<TransformProviders />)
    const card = (await screen.findByRole('heading', { name: 'magick' })).closest('article')!
    expect(within(card).getByText('Available')).toBeTruthy()
    expect(within(card).getByText('ac4347774060')).toBeTruthy()
    expect(within(card).getByText('magick.resize')).toBeTruthy()
    expect(within(card).getByText('One of jpg, png. Required.')).toBeTruthy()
    expect(within(card).getByText('Whole number, 16 to 8192. Required.')).toBeTruthy()
    expect(within(card).getByText('Whole number. Default 85.')).toBeTruthy()
    const off = screen.getByRole('heading', { name: 'rosetta' }).closest('article')!
    expect(within(off).getByText('Unavailable')).toBeTruthy()
  })

  it('has empty, loading, error and permission-denied states', async () => {
    const spy = vi.spyOn(tfApi, 'providers').mockReturnValue(new Promise(() => {}))
    const { unmount } = wrap(<TransformProviders />)
    expect(screen.getByRole('status', { name: 'Loading providers' })).toBeTruthy()
    unmount()
    spy.mockResolvedValue({ items: [] })
    const second = wrap(<TransformProviders />)
    expect(await screen.findByText('No providers registered')).toBeTruthy()
    second.unmount()
    spy.mockRejectedValue(new ApiError(500, 'internal', 'boom'))
    const third = wrap(<TransformProviders />)
    expect(await screen.findByRole('button', { name: /try again/i })).toBeTruthy()
    third.unmount()
    spy.mockRejectedValue(forbidden())
    wrap(<TransformProviders />)
    expect(await screen.findByText('You can’t manage transforms')).toBeTruthy()
  })
})

describe('Transforms list', () => {
  it('lists name, class, steps and how many rules use each', async () => {
    vi.spyOn(tfApi, 'list').mockResolvedValue({ items: [previews, unused] })
    vi.spyOn(tfApi, 'bindings').mockResolvedValue({ items: [rule] })
    wrap(<TransformsTab />)
    const row = (await screen.findByRole('button', { name: 'Texture previews' })).closest('tr')!
    expect(within(row).getByText('While you wait')).toBeTruthy()
    expect(within(row).getByText('magick.resize per images')).toBeTruthy()
    expect(within(row).getByText('1')).toBeTruthy()
    expect(within(screen.getByRole('button', { name: 'Spare' }).closest('tr')!).getByText('None')).toBeTruthy()
  })

  it('has empty and permission-denied states', async () => {
    const spy = vi.spyOn(tfApi, 'list').mockResolvedValue({ items: null })
    vi.spyOn(tfApi, 'bindings').mockResolvedValue({ items: null })
    const { unmount } = wrap(<TransformsTab />)
    expect(await screen.findByText('No transforms yet')).toBeTruthy()
    unmount()
    spy.mockRejectedValue(forbidden())
    wrap(<TransformsTab />)
    expect(await screen.findByText('You can’t manage transforms')).toBeTruthy()
  })

  it('says when an opened transform no longer exists', async () => {
    vi.spyOn(tfApi, 'list').mockResolvedValue({ items: [previews] })
    vi.spyOn(tfApi, 'bindings').mockResolvedValue({ items: [] })
    wrap(<TransformsTab />, '/admin/transforms?t=gone')
    expect(await screen.findByText('This transform doesn’t exist')).toBeTruthy()
  })
})

describe('Transform editor', () => {
  function openEditor(t: Transform = previews, bindings: Binding[] = [rule]) {
    vi.spyOn(tfApi, 'list').mockResolvedValue({ items: [previews, unused] })
    vi.spyOn(tfApi, 'bindings').mockResolvedValue({ items: bindings })
    vi.spyOn(tfApi, 'providers').mockResolvedValue({ items: providers })
    return wrap(<TransformsTab />, `/admin/transforms?t=${t.id}`)
  }

  it('places validation problems next to their field and in the summary', async () => {
    vi.spyOn(tfApi, 'validate').mockResolvedValue({ problems: [{ path: 'nodes[0].settings', message: 'settings.max_px violates maximum 8192' }] })
    openEditor()
    const summary = await screen.findByText('1 problem', {}, { timeout: 2000 })
    expect(summary.closest('.tf-check')!.textContent).toContain('Step 1 (resize) › Settings')
    const field = document.getElementById('tf-node-0-set-max_px')!
    expect(field.getAttribute('aria-invalid')).toBe('true')
    expect(field.closest('.field')!.textContent).toContain('At most 8192')
    // The summary link jumps to the field.
    fireEvent.click(screen.getByRole('button', { name: 'Step 1 (resize) › Settings' }))
    expect(document.activeElement).toBe(field)
  })

  it('round-trips the form and JSON tabs, keeping fields the form doesn’t know', async () => {
    vi.spyOn(tfApi, 'validate').mockResolvedValue({ problems: [] })
    const update = vi.spyOn(tfApi, 'update').mockImplementation(async (_id, body) => ({ ...previews, ...body }))
    openEditor()
    const maxPx = (await screen.findByLabelText(/^Max px/)) as HTMLInputElement
    expect(maxPx.value).toBe('512')
    fireEvent.change(maxPx, { target: { value: '1024' } })

    fireEvent.click(screen.getByRole('radio', { name: 'JSON' }))
    const json = screen.getByLabelText('Graph') as HTMLTextAreaElement
    const shown = JSON.parse(json.value)
    expect(shown.nodes[0].settings.max_px).toBe(1024)
    expect(shown.nodes[0].x_custom).toEqual({ keep: true })
    expect(shown.layout).toEqual({ zoom: 2 })

    // Broken JSON is flagged and blocks the form tab until fixed.
    fireEvent.change(json, { target: { value: '{"nodes": [' } })
    expect(screen.getByRole('alert').textContent).toMatch(/Not valid JSON/)
    expect((screen.getByRole('radio', { name: 'Form' }) as HTMLInputElement).disabled).toBe(true)

    shown.nodes[0].settings.max_px = 2048
    shown.extra_top = 'new'
    fireEvent.change(json, { target: { value: JSON.stringify(shown, null, 2) } })
    fireEvent.click(screen.getByRole('radio', { name: 'Form' }))
    expect(((await screen.findByLabelText(/^Max px/)) as HTMLInputElement).value).toBe('2048')

    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(update).toHaveBeenCalled())
    const saved = update.mock.calls[0]![1].graph
    expect(saved.nodes![0]!.settings).toEqual({ format: 'jpg', max_px: 2048 })
    expect(saved.nodes![0]!.x_custom).toEqual({ keep: true })
    expect(saved.layout).toEqual({ zoom: 2 })
    expect(saved.extra_top).toBe('new')
  })

  it('refuses to delete a transform a rule uses, naming the rules', async () => {
    vi.spyOn(tfApi, 'validate').mockResolvedValue({ problems: [] })
    const remove = vi.spyOn(tfApi, 'remove').mockResolvedValue(undefined)
    openEditor()
    fireEvent.click(await screen.findByRole('button', { name: 'Delete' }))
    expect(await screen.findByText('“Texture previews” is in use')).toBeTruthy()
    expect(screen.getByText(/A rule uses it/)).toBeTruthy()
    expect(screen.getByText('preview')).toBeTruthy()
    expect(await screen.findByText('/Sandbox/library')).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'Delete transform' })).toBeNull()
    expect(remove).not.toHaveBeenCalled()
  })

  it('shows rules from a deletion conflict when the list has changed', async () => {
    vi.spyOn(tfApi, 'validate').mockResolvedValue({ problems: [] })
    vi.spyOn(tfApi, 'remove').mockRejectedValue(new ApiError(409, 'transform_in_use', 'A rule uses this transform.', undefined, undefined, {
      body: { bindings: [{ id: 'b2', anchor_path: '/New library', folder_name: 'renders' }] },
    }))
    openEditor(unused, [])
    fireEvent.click(await screen.findByRole('button', { name: 'Delete' }))
    fireEvent.click(await screen.findByRole('button', { name: 'Delete transform' }))
    expect(await screen.findByText('“Spare” is in use')).toBeTruthy()
    expect(screen.getByText('/New library')).toBeTruthy()
    expect(screen.getByText('renders')).toBeTruthy()
  })

  it('confirms before deleting an unused transform', async () => {
    vi.spyOn(tfApi, 'validate').mockResolvedValue({ problems: [] })
    const remove = vi.spyOn(tfApi, 'remove').mockResolvedValue(undefined)
    openEditor(unused, [rule])
    fireEvent.click(await screen.findByRole('button', { name: 'Delete' }))
    expect(await screen.findByText('Delete “Spare”?')).toBeTruthy()
    expect(screen.getByText(/No rule uses it/)).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'Delete transform' }))
    await waitFor(() => expect(remove).toHaveBeenCalledWith('t2'))
  })
})

describe('Rules', () => {
  it('lists rules grouped by their folder', async () => {
    vi.spyOn(tfApi, 'bindings').mockResolvedValue({ items: [rule, { ...rule, id: 'b2', folder_name: 'revit-2k', state: 'off' }] })
    vi.spyOn(tfApi, 'list').mockResolvedValue({ items: [previews] })
    wrap(<TransformRules />)
    expect(await screen.findByRole('link', { name: '/Sandbox/library' })).toBeTruthy()
    const row = screen.getByText('revit-2k').closest('tr')!
    expect(within(row).getByText('Texture previews')).toBeTruthy()
    expect(within(row).getByText('Off')).toBeTruthy()
    expect(within(screen.getByText('preview').closest('tr')!).getByText('consumer=web')).toBeTruthy()
  })

  it('has empty and permission-denied states', async () => {
    const spy = vi.spyOn(tfApi, 'bindings').mockResolvedValue({ items: [] })
    vi.spyOn(tfApi, 'list').mockResolvedValue({ items: [previews] })
    const { unmount } = wrap(<TransformRules />)
    expect(await screen.findByText('No rules yet')).toBeTruthy()
    unmount()
    spy.mockRejectedValue(forbidden())
    wrap(<TransformRules />)
    expect(await screen.findByText('You can’t manage transforms')).toBeTruthy()
  })

  it('previews matched folders, folders that don’t fit with why, and truncation', () => {
    const { rerender } = render(
      <MemoryRouter>
        <RulePreview
          ready
          pending={false}
          failed={false}
          folderName="preview"
          data={{
            matches: [{ item_id: 'a', path: 'oak-chair', folders: ['preview-1','preview-3'] }],
            failures: [{ item_id: 'b', path: 'item-empty', problems: [{ path: 'inputs.images', message: 'matched 0 files, minimum is 1' }] }],
            truncated: true,
          }}
        />
      </MemoryRouter>,
    )
    expect(screen.getByText('1 folder gets “preview”')).toBeTruthy()
    expect(within(screen.getByRole('list', { name: 'Folders that get it' })).getByText('oak-chair')).toBeTruthy()
    expect(screen.getByText(/preview-1.*preview-3/)).toBeTruthy()
    const fails = screen.getByRole('list', { name: 'Folders that don’t fit' })
    expect(within(fails).getByText('item-empty')).toBeTruthy()
    expect(within(fails).getByText('images: matched 0 files, minimum is 1')).toBeTruthy()
    expect(screen.getByText(/Only the first 100 folders are shown/)).toBeTruthy()

    rerender(
      <MemoryRouter>
        <RulePreview ready pending={false} failed={false} folderName="preview" off data={{ matches: [{ item_id: 'a', path: 'x' }, { item_id: 'c', path: 'y' }], failures: null, truncated: false }} />
      </MemoryRouter>,
    )
    expect(screen.getByText('2 folders would get “preview”')).toBeTruthy()
    expect(screen.getByText(/This rule is off/)).toBeTruthy()

    rerender(
      <MemoryRouter>
        <RulePreview ready={false} pending={false} failed={false} folderName="" data={undefined} />
      </MemoryRouter>,
    )
    expect(screen.getByText(/Choose a folder, a pattern, a transform and a folder name/)).toBeTruthy()
  })
})

describe('Runs', () => {
  const failedRun: RunDetail = {
    id: 'r1',
    item_id: 'item',
    item_path: '/Sandbox/oak-chair',
    binding_folder_name: 'preview',
    transform_name: 'Texture previews',
    failed_step_op: 'magick.resize',
    binding_id: 'b1',
    eager: false,
    started_by: { id: 'u2', name: 'Carl' },
    promoted_at: null,
    handed_off_at: null,
    unserved_since: null,
    key: 'ac9d163790d7f46a0000',
    class: 'inline',
    state: 'failed',
    error: 'magick exited 1',
    worker: 'w1',
    queued_at: '2026-11-18T08:00:00Z',
    started_at: '2026-11-18T08:00:00.010Z',
    finished_at: '2026-11-18T08:00:00.700Z',
    plan: {
      key: 'k',
      steps: [
        {
          id: 's1',
          op: 'magick.resize',
          key: 'sk',
          node_id: 'resize',
          settings: { format: 'jpg', max_px: 1024 },
          inputs: [
            { port: 'in', name: 'base_color.png', rel: 'source/maps/base_color.png', version_id: 'v' },
            { port: 'mask', name: REDACTED, rel: REDACTED },
          ],
        },
      ],
      outputs: [{ path: 'base_color.jpg', output: 'out', step_key: 'sk' }],
    },
    steps: [
      { step_id: 's1', key: 'sk', state: 'failed', error: 'magick exited 1', bytes_in: 2048, bytes_out: null, started_at: '2026-11-18T08:00:00.010Z', finished_at: '2026-11-18T08:00:00.600Z' },
    ],
  }

  function setup(items = [failedRun]) {
    vi.spyOn(tfApi, 'providers').mockResolvedValue({ items: providers })
    vi.spyOn(tfApi, 'bindings').mockResolvedValue({ items: [rule] })
    vi.spyOn(tfApi, 'list').mockResolvedValue({ items: [previews] })
    const runs = vi.spyOn(tfApi, 'runs').mockResolvedValue({ items })
    vi.spyOn(tfApi, 'run').mockResolvedValue(failedRun)
    vi.spyOn(tfApi, 'workers').mockResolvedValue({ served: [], workers: [], kinds: [] })
    return runs
  }

  it('lists runs with item, rule, state and duration, and filters on the server', async () => {
    const runs = setup()
    wrap(<TransformRuns />)
    const item = await screen.findByText('/Sandbox/oak-chair')
    const row = item.closest('tr')!
    expect(within(row).getByText('preview')).toBeTruthy()
    expect(within(row).getByText('Failed')).toBeTruthy()
    expect(api.node).not.toHaveBeenCalled()
    expect(within(row).getByText('magick.resize')).toBeTruthy()
    expect(within(row).getByText('690 ms')).toBeTruthy()
    fireEvent.change(screen.getByLabelText('Provider'), { target: { value: 'magick' } })
    await waitFor(() => expect(runs).toHaveBeenLastCalledWith(expect.objectContaining({ provider: 'magick' }), expect.anything()))
    fireEvent.click(screen.getByRole('radio', { name: 'Failing' }))
    await waitFor(() => expect(runs).toHaveBeenLastCalledWith(expect.objectContaining({ state: 'failed', provider: 'magick' }), expect.anything()))
  })

  it('opens a run’s step timeline, shows hidden inputs as hidden, and retries', async () => {
    setup()
    const retry = vi.spyOn(tfApi, 'retry').mockResolvedValue(undefined)
    wrap(<TransformRuns />)
    fireEvent.click(await screen.findByText('/Sandbox/oak-chair'))
    const dialog = await screen.findByRole('dialog')
    expect(await within(dialog).findByText('magick.resize')).toBeTruthy()
    expect(within(dialog).getByText('source/maps/base_color.png')).toBeTruthy()
    expect(within(dialog).getByText(/hidden: a file you can’t open/)).toBeTruthy()
    expect(within(dialog).getByText('format=jpg max_px=1024')).toBeTruthy()
    // The run's error is the step's: shown once, on the step.
    expect(within(dialog).getAllByText('magick exited 1')).toHaveLength(1)
    expect(within(dialog).getByText('base_color.jpg')).toBeTruthy()
    expect(within(dialog).getByText('Started by').nextElementSibling?.textContent).toBe('Carl')
    fireEvent.click(within(dialog).getByRole('button', { name: 'Retry' }))
    await waitFor(() => expect(retry).toHaveBeenCalledWith('r1'))
  })

  it('refreshes while a run is live', async () => {
    const runs = setup([{ ...failedRun, state: 'running', finished_at: null, error: null }])
    vi.useFakeTimers({ shouldAdvanceTime: true })
    try {
      wrap(<TransformRuns />)
      expect(await screen.findByText(/1 running · refreshing/)).toBeTruthy()
      const before = runs.mock.calls.length
      await vi.advanceTimersByTimeAsync(3500)
      expect(runs.mock.calls.length).toBeGreaterThan(before)
    } finally {
      vi.useRealTimers()
    }
  })

  it('has empty and permission-denied states', async () => {
    const runs = setup([])
    const { unmount } = wrap(<TransformRuns />)
    expect(await screen.findByText('No runs')).toBeTruthy()
    unmount()
    runs.mockRejectedValue(forbidden())
    wrap(<TransformRuns />)
    expect(await screen.findByText('You can’t manage transforms')).toBeTruthy()
  })

  it('shows a redacted input without its name', () => {
    render(<InputLine input={{ port: 'in', name: REDACTED, rel: REDACTED }} />)
    expect(screen.getByText(/hidden: a file you can’t open/)).toBeTruthy()
    expect(screen.queryByText(REDACTED)).toBeNull()
  })
})

describe('who sees Transforms', () => {
  it('is admins and accounts with manage_transforms', () => {
    expect(canManageTransforms({ base_role: 'admin' })).toBe(true)
    expect(canManageTransforms({ base_role: 'member', capabilities: { manage_transforms: true } })).toBe(true)
    expect(canManageTransforms({ base_role: 'member', capabilities: { manage_transforms: false } })).toBe(false)
    expect(canManageTransforms({ base_role: 'guest' })).toBe(false)
  })
})
