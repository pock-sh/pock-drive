import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { QueryClient, QueryClientProvider, useQuery } from '@tanstack/react-query'
import type { ReactNode } from 'react'
import { MemoryRouter } from 'react-router'
import { api, ApiError } from '../api/client'
import { keys } from '../api/queries'
import { tfApi, type Binding, type Freeze, type Provider, type Transform } from '../api/transforms'
import type { DriveNode, Generated, Me } from '../api/types'
import { dropRefusal } from '../lib/dnd'
import type { GeneratedNode } from '../lib/generated'
import { emptySelection } from '../lib/selection'
import { endSession, SessionProvider, type Session } from '../lib/session'
import { UploadProvider } from '../lib/uploads'
import { FolderParamsSection } from '../pages/admin/RuleSections'
import { RulePreview, TransformRules } from '../pages/admin/TransformRules'
import { FileList } from './FileList'
import { ProtectionActions, ProtectionRows } from './FolderProtection'
import { GeneratedRows } from './Generated'
import { NodeBrowser } from './NodeBrowser'
import { Toaster } from './Toast'

// Rough edges found proving transforms by hand (ui-polish2).

beforeAll(() => {
  Object.defineProperty(HTMLElement.prototype, 'offsetHeight', { configurable: true, get: () => 600 })
  Object.defineProperty(HTMLElement.prototype, 'offsetWidth', { configurable: true, get: () => 900 })
  Object.defineProperty(HTMLElement.prototype, 'clientHeight', { configurable: true, get: () => 600 })
  Object.defineProperty(HTMLElement.prototype, 'clientWidth', { configurable: true, get: () => 900 })
})
afterEach(() => vi.restoreAllMocks())

function sessionFor(role: 'admin' | 'member' = 'admin'): Session {
  return { me: { root_id: 'root', user: { id: 'u1', name: 'Harrison', base_role: role, capabilities: {} } } as unknown as Me, config: {}, signOut: async () => {} } as unknown as Session
}

function wrap(children: ReactNode, { path = '/', session = sessionFor() }: { path?: string; session?: Session } = {}) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <SessionProvider value={session}>
      <QueryClientProvider client={qc}>
        <UploadProvider>
          
            <MemoryRouter initialEntries={[path]}>
              {children}
              <Toaster />
            </MemoryRouter>
          
        </UploadProvider>
      </QueryClientProvider>
    </SessionProvider>,
  )
}

function node(id: string, over: Partial<DriveNode> = {}): DriveNode {
  return {
    id,
    parent_id: 'item',
    kind: 'file',
    name: `${id}.jpg`,
    size: 1_200_000,
    mime: 'image/jpeg',
    restricted: false,
    created_at: '2026-11-01T00:00:00Z',
    updated_at: '2026-11-01T00:00:00Z',
    created_by: null,
    current_version: null,
    role: 'viewer',
    can: { read: true, upload: false, write: false, delete: false, share: false, manage: false },
    uri: `https://drive.pock.test/n/${id}`,
    thumbnail: false,
    indexed: 'none',
    trashed_at: null,
    ...over,
  } as DriveNode
}

function gen(id: string, g: Partial<Generated> = {}): GeneratedNode {
  return node(id, { generated: { item_id: 'item', binding_id: 'b1', path: `preview/${id}.jpg`, built: false, size_exact: false, state: 'not_built', ...g } }) as GeneratedNode
}

function list(nodes: DriveNode[]) {
  return wrap(
    <FileList nodes={nodes} view="list" selection={emptySelection} onSelectionChange={() => {}} columns={['size']} onOpen={() => {}} onContextMenu={() => {}} onKey={() => {}} label="Folder contents" />,
  )
}

describe('1 · a file that failed last time', () => {
  const failedBefore = { last_error_step: 'magick.resize', last_error: 'no decode delegate', last_failed_at: '2026-11-18T01:00:00Z' }

  it('says so in its row, quietly, and that opening tries again', () => {
    list([gen('a', failedBefore), gen('b')])
    const row = screen.getByText('a.jpg').closest('[role="row"]') as HTMLElement
    expect(within(row).getByText('Couldn’t be generated last time · opens will try again')).toBeTruthy()
    expect(row.querySelector('.gen-text-not_built')).not.toBeNull()
    const other = screen.getByText('b.jpg').closest('[role="row"]') as HTMLElement
    expect(within(other).getByText('Made when opened')).toBeTruthy()
  })

  it('says so in the details, with the step and what it said', () => {
    vi.spyOn(api, 'node').mockResolvedValue({ node: gen('a', failedBefore), path: [] } as never)
    wrap(
      <dl className="info">
        <GeneratedRows node={gen('a', { ...failedBefore, sources: [] })} />
      </dl>,
    )
    expect(screen.getByText('Couldn’t be generated last time · opens will try again')).toBeTruthy()
    expect(screen.getByText('Resizing failed')).toBeTruthy()
    expect(screen.getByText('no decode delegate')).toBeTruthy()
  })
})

describe('10 · the transform that makes it', () => {
  it('is called what it is: “Generated by” its transform', () => {
    vi.spyOn(api, 'node').mockResolvedValue({ node: gen('a'), path: [] } as never)
    wrap(
      <dl className="info">
        <GeneratedRows node={gen('a', { binding_name: 'Map previews', labels: { use: 'web' }, sources: [] })} />
      </dl>,
    )
    const label = screen.getByText('Generated by')
    expect(label.tagName).toBe('DT')
    expect(within(label.closest('.info-row') as HTMLElement).getByText('Map previews')).toBeTruthy()
    expect(screen.queryByText('Rule')).toBeNull()
  })
})

describe('2 · Freeze… on a folder that already has a freeze', () => {
  const folder = (over: Partial<DriveNode> = {}) =>
    ({ id: 'f1', name: 'release', kind: 'folder', parent_id: 'p1', can: { read: true, write: true, manage: true }, sealed: true, ...over }) as unknown as DriveNode
  const freeze = (over: Partial<Freeze>): Freeze => ({
    id: 'z1',
    folder_id: 'f1',
    folder_path: '/Sandbox/release',
    state: 'building',
    created_by: { id: 'u1', name: 'Harrison' },
    created_at: '2026-11-18T08:00:00Z',
    captured: true,
    captured_at: null,
    built: 2,
    total: 5,
    failed: 0,
    failures: [],
    ...over,
  })
  const both = (n: DriveNode) => (
    <>
      <dl>
        <ProtectionRows node={n} />
      </dl>
      <ProtectionActions node={n} />
    </>
  )

  it('shows a freeze in progress instead, with how far it has got', async () => {
    vi.spyOn(tfApi, 'freezes').mockResolvedValue({ items: [freeze({})] })
    wrap(both(folder()))
    expect(await screen.findByText('Freezing…')).toBeTruthy()
    expect(screen.getByText('2 of 5 files made')).toBeTruthy()
    expect(screen.getByRole('progressbar', { name: 'Made so far' })).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'Freeze…' })).toBeNull()
  })

  it('shows a failed freeze with “Try again”, and offers Freeze… again', async () => {
    vi.spyOn(tfApi, 'freezes').mockResolvedValue({ items: [freeze({ id: 'z0', state: 'failed', created_at: '2026-11-17T08:00:00Z', error: 'a source was trashed' })] })
    const retry = vi.spyOn(tfApi, 'retryFreeze').mockResolvedValue(freeze({ id: 'z0' }))
    wrap(both(folder()))
    expect(await screen.findByText('Freeze failed')).toBeTruthy()
    expect(screen.getByText('a source was trashed')).toBeTruthy()
    expect(screen.getByRole('button', { name: 'Freeze…' })).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'Try again' }))
    await waitFor(() => expect(retry).toHaveBeenCalledWith('z0'))
  })

  it('offers Freeze… when there is none, and says Frozen for a ready one', async () => {
    vi.spyOn(tfApi, 'freezes').mockResolvedValue({ items: [] })
    const { unmount } = wrap(both(folder()))
    expect(await screen.findByRole('button', { name: 'Freeze…' })).toBeTruthy()
    unmount()
    wrap(both(folder({ frozen_at: '2026-11-18T10:00:00Z' })))
    expect(screen.getByText(/^Frozen 18 Nov 2026/)).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'Freeze…' })).toBeNull()
  })
})

describe('3 · rule preview through a shortcut', () => {
  it('lists the item at the shortcut’s path, marked', () => {
    render(
      <MemoryRouter>
        <RulePreview
          ready
          pending={false}
          failed={false}
          folderName="preview"
          data={{
            matches: [
              { item_id: 'red', path: 'v1/red', folders: ['preview'] },
              { item_id: 'red', path: 'v2/red', folders: ['preview'], via_shortcut: true },
            ],
            failures: [],
            truncated: false,
          }}
        />
      </MemoryRouter>,
    )
    const items = within(screen.getByRole('list', { name: 'Folders that get it' })).getAllByRole('listitem')
    expect(items).toHaveLength(2)
    expect(within(items[0]!).queryByText('via shortcut')).toBeNull()
    expect(within(items[1]!).getByText('via shortcut')).toBeTruthy()
  })
})

describe('4 · dropping files where nothing can be added', () => {
  it('names why for a sealed folder and a generated one', () => {
    expect(dropRefusal(node('s', { kind: 'folder', name: 'release', sealed: true }))).toBe('release is sealed: nothing can be added.')
    expect(dropRefusal(gen('g'))).toBe('Generated folders are read-only')
    expect(dropRefusal(node('o', { kind: 'folder', name: 'open', can: { read: true, upload: true } as DriveNode['can'] }))).toBeNull()
  })

  it('marks the rows so a drop on them says so', () => {
    list([node('s', { kind: 'folder', name: 'release', sealed: true }), node('g', { kind: 'folder', name: 'preview', generated: { item_id: 'i', binding_id: 'b', path: 'preview', built: false, size_exact: false, state: 'not_built' } })])
    expect(document.getElementById('row-s')!.dataset.dropRefusal).toBe('release is sealed: nothing can be added.')
    expect(document.getElementById('row-g')!.dataset.dropRefusal).toBe('Generated folders are read-only')
  })

  it('shows the quiet toast on a drop into a sealed folder', async () => {
    vi.spyOn(HTMLElement.prototype, 'offsetHeight', 'get').mockReturnValue(800)
    const sealed = node('f', { kind: 'folder', name: 'release', sealed: true, can: { read: true, upload: false, write: false, delete: false, share: false, manage: false } })
    wrap(<NodeBrowser mode="folder" folder={sealed} nodes={[]} loading={false} error={null} onRetry={() => {}} columns={['size']} title="release" empty="Nothing" label="Files" />)
    const target = document.querySelector('.browser-list') ?? document.body.firstElementChild!
    const dataTransfer = { types: ['Files'], files: [], items: [], dropEffect: 'none' }
    fireEvent.dragEnter(target, { dataTransfer })
    fireEvent.drop(target, { dataTransfer })
    expect(await screen.findByText('release is sealed: nothing can be added.')).toBeTruthy()
  })
})

describe('5 · range parameters', () => {
  const ops = new Map([
    [
      'magick.resize',
      {
        id: 'magick.resize',
        provider: 'magick',
        class: 'inline',
        inputs: [],
        outputs: [],
        settings: { type: 'object', properties: { max_px: { type: 'integer', minimum: 64, maximum: 2048 } } },
      },
    ],
  ]) as never
  const transform = { id: 't', name: 'Map previews', graph: { inputs: {}, nodes: [{ id: 'resize', op: 'magick.resize' }], outputs: [] } } as unknown as Transform

  it('starts empty, with the setting’s bounds as placeholders and help', () => {
    const onChange = vi.fn()
    wrap(<FolderParamsSection folderName="preview-{size}" params={{ size: { setting: '' } }} onChange={onChange} transform={transform} ops={ops} problems={[]} examplePath={null} />)
    fireEvent.change(screen.getByLabelText('Controls'), { target: { value: 'resize.max_px' } })
    expect(onChange).toHaveBeenLastCalledWith({ size: { setting: 'resize.max_px' } })
  })

  it('shows bounds as placeholders, and the mistake in the server’s words, once', () => {
    const p = { setting: 'resize.max_px', min: 64, max: 2048, step: 64, presets: [100] }
    wrap(
      <FolderParamsSection
        folderName="preview-{size}"
        params={{ size: p }}
        onChange={() => {}}
        transform={transform}
        ops={ops}
        problems={[{ path: 'params.size.presets', message: '100 is not between 64 and 2048 in steps of 64' }]}
        examplePath={null}
      />,
    )
    expect(screen.getAllByText('100 is not between 64 and 2048 in steps of 64')).toHaveLength(1)
    const from = screen.getByLabelText('From') as HTMLInputElement
    expect(from.type).toBe('number')
    expect(from.placeholder).toBe('64')
    expect((screen.getByLabelText('To') as HTMLInputElement).placeholder).toBe('2048')
    expect(screen.getByText('The setting allows 64 to 2048.')).toBeTruthy()
  })

  it('8 · says a bound beyond the setting once, not in two wordings', () => {
    wrap(
      <FolderParamsSection
        folderName="preview-{size}"
        params={{ size: { setting: 'resize.max_px', min: 64, max: 9024, step: 64 } }}
        onChange={() => {}}
        transform={transform}
        ops={ops}
        problems={[{ path: 'params.size', message: 'max_px: The maximum value is 2048.' }]}
        examplePath={null}
      />,
    )
    const group = screen.getByRole('group', { name: 'Parameter size' })
    expect(within(group).getAllByText(/(maximum|at most).*2048/i).map((e) => e.textContent)).toEqual(['The maximum value is 2048.'])
  })
})

describe('8 · the rule editor lists every problem once at the top', () => {
  it('puts a setting’s problem beside its field and in the summary', async () => {
    const providers: Provider[] = [
      {
        id: 'magick',
        available: true,
        digest: 'd',
        operations: [
          {
            id: 'magick.resize',
            inputs: [{ name: 'in', kind: 'image' }],
            outputs: [{ name: 'out', kind: 'image' }],
            settings: { type: 'object', properties: { quality: { type: 'integer', minimum: 1, maximum: 100 } } },
            class: 'inline',
            timeout_seconds: 30,
            memory_mb: 512,
            deterministic: true,
          },
        ],
      },
    ]
    const t = { id: 't1', name: 'Map previews', class: 'inline', binding_count: 1, created_at: '', updated_at: '', graph: { inputs: {}, nodes: [{ id: 'resize', op: 'magick.resize', in: {} }], outputs: [] } } as unknown as Transform
    const rule = { id: 'b1', anchor_id: 'lib', anchor_path: '/lib', pattern: '*', transform_id: 't1', folder_name: 'preview', params: {}, build: ['on_read'], settings: { resize: { quality: 500 } }, on_miss: 'wait', wait_seconds: 30, keep_days: null, outputs_public: false, never_archive: false, labels: {}, state: 'on', created_at: '', updated_at: '' } as Binding
    vi.spyOn(api, 'node').mockResolvedValue({ node: { id: 'lib', name: 'lib' }, path: [] } as never)
    vi.spyOn(tfApi, 'providers').mockResolvedValue({ items: providers } as never)
    vi.spyOn(tfApi, 'bindings').mockResolvedValue({ items: [rule] })
    vi.spyOn(tfApi, 'list').mockResolvedValue({ items: [t] })
    vi.spyOn(tfApi, 'preview').mockRejectedValue(new ApiError(422, 'invalid', 'invalid', undefined, undefined, { body: { problems: [{ path: 'settings.resize.quality', message: 'The maximum value is 100.' }] } }))
    wrap(<TransformRules />, { path: '/?r=b1' })
    const summary = await screen.findByRole('status', { name: 'Problems' }, { timeout: 3000 })
    expect(within(summary).getByText(/Settings › resize › quality/)).toBeTruthy()
    expect(within(summary).getByText(/The maximum value is 100\./)).toBeTruthy()
    const field = document.getElementById('tf-r-resize-quality')!.closest('.field') as HTMLElement
    expect(within(field).getAllByText('The maximum value is 100.')).toHaveLength(1)
  })
})

describe('9 · signing out', () => {
  it('drops the session where the app is watching for it, keeping the config', async () => {
    const qc = new QueryClient()
    function Probe() {
      const me = useQuery({ queryKey: keys.me, queryFn: async () => ({ user: { id: 'u1' } }), staleTime: 60_000 })
      return <p data-testid="who">{me.isPending ? 'loading' : me.data ? 'in' : 'out'}</p>
    }
    qc.setQueryData(['node', 'x'], { node: { id: 'x' } })
    render(
      <QueryClientProvider client={qc}>
        <Probe />
      </QueryClientProvider>,
    )
    await screen.findByText('in')
    act(() => endSession(qc, { site: 'drive' } as never))
    await waitFor(() => expect(screen.getByTestId('who').textContent).toBe('out'))
    expect(qc.getQueryData(['node', 'x'])).toBeUndefined()
    expect(qc.getQueryData(keys.config)).toEqual({ site: 'drive' })
  })
})

beforeEach(() => {
  try {
    localStorage.clear()
  } catch {
    /* ignore */
  }
})
