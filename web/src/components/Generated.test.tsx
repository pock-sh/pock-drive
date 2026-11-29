import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { QueryClient, QueryClientProvider, type InfiniteData } from '@tanstack/react-query'
import { MemoryRouter } from 'react-router'
import { keys } from '../api/queries'
import type { DriveNode, Generated, Me, Page } from '../api/types'
import { createTransformHandler, downloadWhenGenerated, type GeneratedNode } from '../lib/generated'
import { emptySelection } from '../lib/selection'
import { SessionProvider, type Session } from '../lib/session'
import { UploadProvider } from '../lib/uploads'
import { FileList } from './FileList'
import { GeneratedAction, GeneratedFolderNote, GeneratedRows } from './Generated'
import { NodeBrowser } from './NodeBrowser'
import { Preview } from './Preview'
import { DetailsPanel } from './DetailsPanel'
import { Toaster } from './Toast'

beforeAll(() => {
  // jsdom has no layout; give the scroller a size so the virtualizer renders rows.
  Object.defineProperty(HTMLElement.prototype, 'offsetHeight', { configurable: true, get: () => 600 })
  Object.defineProperty(HTMLElement.prototype, 'offsetWidth', { configurable: true, get: () => 900 })
  Object.defineProperty(HTMLElement.prototype, 'clientHeight', { configurable: true, get: () => 600 })
  Object.defineProperty(HTMLElement.prototype, 'clientWidth', { configurable: true, get: () => 900 })
})

function plain(id: string, kind: 'file' | 'folder' = 'file'): DriveNode {
  return {
    id,
    parent_id: 'item',
    kind,
    name: kind === 'folder' ? 'preview' : 'albedo.jpg',
    size: kind === 'folder' ? 0 : 1_200_000,
    mime: kind === 'folder' ? '' : 'image/jpeg',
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
  }
}

function list(nodes: DriveNode[], view: 'list' | 'grid' = 'list') {
  return render(
    <FileList
      nodes={nodes}
      view={view}
      selection={emptySelection}
      onSelectionChange={() => {}}
      columns={['size']}
      onOpen={() => {}}
      onContextMenu={() => {}}
      onKey={() => {}}
      label="Folder contents"
    />,
  )
}

describe('a node without `generated`', () => {
  it('renders exactly as before, in the list and the grid', () => {
    const a = list([plain('f1'), plain('d1', 'folder')])
    expect(a.container.querySelector('[role="grid"]')!.innerHTML).toMatchSnapshot()
    a.unmount()
    const b = list([plain('f1'), plain('d1', 'folder')], 'grid')
    expect(b.container.querySelector('[role="grid"]')!.innerHTML).toMatchSnapshot()
  })
})

const MB12 = 1_258_291 // 1.2 MiB

function gen(id: string, g: Partial<Generated> = {}, kind: 'file' | 'folder' = 'file'): GeneratedNode {
  const n = plain(id, kind)
  return {
    ...n,
    name: kind === 'folder' ? 'preview' : `${id}.jpg`,
    size: kind === 'folder' ? 0 : MB12,
    generated: { item_id: 'item', binding_id: 'b1', path: kind === 'folder' ? 'preview' : `preview/${id}.jpg`, built: false, size_exact: false, state: 'not_built', ...g },
  }
}

const row = (name: string) => screen.getByText(name).closest('[role="row"]') as HTMLElement

describe('generated entries in the list', () => {
  it('carry a badge on the icon; only a generated folder says “Generated”; never a drop target', () => {
    const { container } = list([gen('a', { state: 'built', built: true, size_exact: true }), gen('p', {}, 'folder')])
    const r = row('a.jpg')
    expect(r.querySelector('.gen-badge')).not.toBeNull()
    expect(within(r).queryByText('Generated')).toBeNull()
    const folder = container.querySelector('[data-row][id$="p"]') as HTMLElement
    expect(within(folder).getByText('Generated')).toBeTruthy()
    expect(folder.querySelector('.gen-badge')).not.toBeNull()
    expect(folder.hasAttribute('data-drop-folder')).toBe(false)
    expect(folder.hasAttribute('data-folder-id')).toBe(false)
  })

  it('says a state in a few words after the name; Ready says nothing', () => {
    list([
      gen('ready', { state: 'built', built: true, size_exact: true }),
      gen('lazy'),
      gen('busy', { state: 'building', progress: { run_id: 'r', step: 1, steps: 2, label: 'magick.convert' } }),
      gen('bad', { state: 'failed', error_step: 'magick.resize', error: 'exit 1' }),
    ])
    expect(row('ready.jpg').querySelector('.gen-text')).toBeNull()
    expect(within(row('lazy.jpg')).getByText('Made when opened')).toBeTruthy()
    const busy = row('busy.jpg').querySelector('.gen-text')!
    expect(busy.textContent).toBe('Generating · step 1 of 2')
    expect(busy.getAttribute('title')).toBe('Generating · Step 1 of 2 · Converting')
    const bad = row('bad.jpg').querySelector('.gen-text')!
    expect(bad.textContent).toBe('Couldn’t be generated')
    expect(bad.querySelector('svg')).not.toBeNull()
    expect(bad.getAttribute('title')).toBe('Couldn’t be generated: resizing failed')
    // No state dots.
    expect(document.querySelector('.gen-mark')).toBeNull()
  })

  it('shows an estimated size with a tilde until it is built', () => {
    list([gen('lazy'), gen('ready', { state: 'built', built: true, size_exact: true })])
    expect(within(row('lazy.jpg')).getByText('~1.2 MB')).toBeTruthy()
    expect(within(row('ready.jpg')).getByText('1.2 MB')).toBeTruthy()
  })

  it('draws a determinate bar at the right fraction with the step, or an indeterminate one with no counts', () => {
    list([gen('busy', { state: 'building', progress: { run_id: 'r', step: 2, steps: 3, label: 'magick.resize' } }), gen('vague', { state: 'building' })])
    const bar = within(row('busy.jpg')).getByRole('progressbar')
    expect(bar.getAttribute('aria-valuenow')).toBe('33')
    expect(bar.getAttribute('aria-valuetext')).toBe('Step 2 of 3 · Resizing')
    expect((bar.querySelector('.gen-bar-fill') as HTMLElement).style.width).toBe('33%')
    const vague = within(row('vague.jpg')).getByRole('progressbar')
    expect(vague.hasAttribute('aria-valuenow')).toBe(false)
    expect(vague.classList.contains('is-indeterminate')).toBe(true)
  })

  it('reserves no room for a bar unless it is generating', () => {
    list([gen('lazy'), gen('ready', { state: 'built', built: true, size_exact: true })])
    expect(screen.queryAllByRole('progressbar')).toHaveLength(0)
  })

  it('badges the tile and says the state under the name in the grid; a ready tile shows its size', () => {
    list([gen('lazy'), gen('ready', { state: 'built', built: true, size_exact: true })], 'grid')
    const lazy = screen.getByRole('gridcell', { name: /lazy\.jpg/ })
    expect(lazy.querySelector('.card-media .gen-badge')).not.toBeNull()
    expect(within(lazy).getByText('Made when opened')).toBeTruthy()
    expect(within(screen.getByRole('gridcell', { name: /ready\.jpg/ })).getByText('1.2 MB')).toBeTruthy()
  })

  it('says it once in a generated folder’s titleblock: the rule that makes it', () => {
    render(<GeneratedFolderNote g={gen('p', { binding_name: 'Texture previews' }, 'folder').generated} />)
    expect(screen.getByText('Generated by Texture previews')).toBeTruthy()
  })
})

describe('the transform.run stream event', () => {
  it('moves a row from not built to building to ready in place, without refetching the list', async () => {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } })
    const pages: InfiniteData<Page<DriveNode>> = { pages: [{ items: [gen('a'), plain('other')], next_cursor: null }], pageParams: [null] }
    qc.setQueryData(keys.children('p', 'name', 'asc'), pages)
    const fetchSpy = vi.spyOn(globalThis, 'fetch')
    const on = createTransformHandler(qc)
    const read = () => qc.getQueryData<InfiniteData<Page<DriveNode>>>(keys.children('p', 'name', 'asc'))!.pages[0]!.items[0]!.generated!
    on({ item_id: 'item', binding_id: 'b1', path: 'preview/a.jpg', state: 'building', progress: { run_id: 'r1', step: 1, steps: 2, label: 'magick.resize' } })
    expect(read().state).toBe('building')
    expect(read().progress?.step).toBe(1)
    on({ item_id: 'item', binding_id: 'b1', path: 'preview/a.jpg', state: 'failed', run_id: 'failed-run', error: 'Broken input' })
    expect(read().error).toBe('Broken input')
    expect(read().run_id).toBe('failed-run')
    on({ item_id: 'item', binding_id: 'b1', path: 'preview/a.jpg', state: 'built', size: 0 })
    expect(read().size_exact).toBe(true)
    expect(qc.getQueryData<InfiniteData<Page<DriveNode>>>(keys.children('p', 'name', 'asc'))!.pages[0]!.items[0]!.size).toBe(0)
    expect(read().state).toBe('built')
    expect(read().built).toBe(true)
    expect(read().progress).toBeUndefined()
    // Another binding's file at the same path is left alone.
    on({ item_id: 'item', binding_id: 'b2', path: 'preview/a.jpg', state: 'failed', error_step: 'x' })
    expect(read().state).toBe('built')
    expect(fetchSpy).not.toHaveBeenCalled()
    expect(qc.getQueryState(keys.children('p', 'name', 'asc'))!.isInvalidated).toBe(false)
    fetchSpy.mockRestore()
  })
})

const session = { me: { root_id: 'root', user: { id: 'u1', name: 'Ada', base_role: 'member' } } as unknown as Me, config: {}, signOut: async () => {} } as unknown as Session

function withApp(ui: React.ReactNode) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <SessionProvider value={session}>
      <QueryClientProvider client={qc}>
        <UploadProvider>
          
            <MemoryRouter>{ui}</MemoryRouter>
          
        </UploadProvider>
      </QueryClientProvider>
    </SessionProvider>,
  )
}

function Details({ node, entries }: { node: GeneratedNode; entries?: DriveNode[] }) {
  return (
    <>
      <dl className="info">
        <GeneratedRows node={node} entries={entries} />
      </dl>
      <GeneratedAction node={node} entries={entries} />
    </>
  )
}

describe('details for a generated file or folder', () => {
  let calls: { method: string; url: string }[] = []
  beforeEach(() => {
    calls = []
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      calls.push({ method: init?.method ?? 'GET', url: String(input) })
      return new Response(init?.method === 'POST' ? '{}' : JSON.stringify({ items: [], next_cursor: null }), { status: init?.method === 'POST' ? 202 : 200, headers: { 'Content-Type': 'application/json' } })
    })
  })
  afterEach(() => vi.restoreAllMocks())

  it('names what it is made from, the rule and its state, and offers “Generate now”', async () => {
    const n = gen('a', { binding_name: 'Previews', labels: { size: '512 px' }, sources: [{ id: 's1', name: 'albedo.png' }] })
    withApp(<Details node={n} />)
    expect(screen.getByText('Made when opened')).toBeTruthy()
    expect(screen.getByText('Previews')).toBeTruthy()
    expect(screen.getByText('size 512 px')).toBeTruthy()
    expect(screen.getByRole('link', { name: 'albedo.png' }).getAttribute('href')).toBe('/n/s1')
    fireEvent.click(screen.getByRole('button', { name: 'Generate now' }))
    await waitFor(() => expect(calls.some((c) => c.method === 'POST' && c.url === '/api/v1/transforms/items/item/build?path=preview%2Fa.jpg')).toBe(true))
  })

  it('asks the file itself what it is made from and when, as a listing leaves that out', async () => {
    const own = gen('a', { state: 'built', built: true, size_exact: true, built_at: '2026-11-18T01:00:00Z', build_ms: 2400, sources: [{ id: 's1', name: 'albedo.png' }] })
    vi.mocked(globalThis.fetch).mockImplementation(async (input) => {
      const body = /\/api\/v1\/nodes\/a(\?|$)/.test(String(input)) ? { node: own, path: [] } : { items: [], next_cursor: null }
      return new Response(JSON.stringify(body), { status: 200, headers: { 'Content-Type': 'application/json' } })
    })
    withApp(<Details node={gen('a', { state: 'built', built: true, size_exact: true })} />)
    expect((await screen.findByRole('link', { name: 'albedo.png' })).getAttribute('href')).toBe('/n/s1')
    expect(screen.getByText(/2\.4 s/)).toBeTruthy()
  })

  it('says Ready, when it was built and how long it took, for a built file', () => {
    withApp(<Details node={gen('a', { state: 'built', built: true, size_exact: true, built_at: '2026-11-18T01:00:00Z', build_ms: 2400 })} />)
    expect(screen.getByText('Ready')).toBeTruthy()
    expect(screen.getByText(/2\.4 s/)).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'Generate now' })).toBeNull()
  })

  it('shows the failed step and “Try again” only when retry is allowed', async () => {
    const failed = { state: 'failed' as const, error_step: 'magick.resize', error: 'convert: no decode delegate', progress: { run_id: 'run9', step: 1, steps: 1, label: 'magick.resize' } }
    const a = withApp(<Details node={gen('a', failed)} />)
    expect(screen.getByText('Couldn’t be generated')).toBeTruthy()
    expect(screen.getByText(/Resizing/)).toBeTruthy()
    expect(screen.getByText('convert: no decode delegate')).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'Try again' })).toBeNull()
    a.unmount()
    withApp(<Details node={gen('a', { ...failed, can_retry: true })} />)
    fireEvent.click(screen.getByRole('button', { name: 'Try again' }))
    await waitFor(() => expect(calls.some((c) => c.method === 'POST' && c.url === '/api/v1/transforms/runs/run9/retry')).toBe(true))
  })

  it('counts a generated folder’s files by state and offers “Generate all”', async () => {
    const folder = gen('p', {}, 'folder')
    const kids = [gen('a'), gen('b'), gen('c', { state: 'built', built: true, size_exact: true })]
    withApp(<Details node={folder} entries={kids} />)
    expect(screen.getByText('1 ready, 2 made when opened')).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'Generate all' }))
    await waitFor(() => expect(calls.some((c) => c.method === 'POST' && c.url === '/api/v1/transforms/items/item/build?path=preview')).toBe(true))
  })
})

describe('the menu on a generated file', () => {
  beforeEach(() => {
    vi.spyOn(HTMLElement.prototype, 'offsetHeight', 'get').mockReturnValue(800)
    vi.spyOn(HTMLElement.prototype, 'offsetWidth', 'get').mockReturnValue(1000)
    vi.spyOn(HTMLElement.prototype, 'clientHeight', 'get').mockReturnValue(800)
  })
  afterEach(() => vi.restoreAllMocks())

  it('leaves write actions out instead of greying them', () => {
    withApp(
      <NodeBrowser mode="collection" nodes={[gen('a')]} loading={false} error={null} onRetry={() => {}} columns={['size']} title="Everything" empty="Nothing" label="Files" />,
    )
    fireEvent.contextMenu(row('a.jpg'))
    const menu = screen.getByRole('menu')
    const labels = within(menu).getAllByRole('menuitem').map((m) => m.textContent ?? '')
    expect(labels.some((l) => l.startsWith('Preview'))).toBe(true)
    expect(labels.some((l) => l.startsWith('Download'))).toBe(true)
    for (const gone of ['Rename', 'Move to…', 'Move to trash', 'Tag…', 'Share…', 'See who has access', 'Create shortcut…']) {
      expect(labels.some((l) => l.startsWith(gone))).toBe(false)
    }
  })
})

describe('opening a file that is not built yet', () => {
  let calls: { method: string; url: string }[] = []
  beforeEach(() => {
    calls = []
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      calls.push({ method: init?.method ?? 'GET', url: String(input) })
      return new Response('{}', { status: 202, headers: { 'Content-Type': 'application/json' } })
    })
  })
  afterEach(() => vi.restoreAllMocks())

  it('starts it, shows the progress in the preview, then the file', async () => {
    const n = gen('a', { state: 'not_built' })
    const r = withApp(<Preview node={n} large />)
    await waitFor(() => expect(calls.filter((c) => c.method === 'POST' && c.url.includes('/transforms/items/item/build')).length).toBe(1))
    expect(screen.getByText('Made when it’s opened.')).toBeTruthy()
    r.rerender(
      <SessionProvider value={session}>
        <QueryClientProvider client={new QueryClient()}>
          <MemoryRouter>
            <Preview node={gen('a', { state: 'building', progress: { run_id: 'r', step: 1, steps: 2, label: 'magick.resize' } })} large />
          </MemoryRouter>
        </QueryClientProvider>
      </SessionProvider>,
    )
    expect(screen.getByRole('progressbar').getAttribute('aria-valuetext')).toBe('Step 1 of 2 · Resizing')
    r.rerender(
      <SessionProvider value={session}>
        <QueryClientProvider client={new QueryClient()}>
          <MemoryRouter>
            <Preview node={gen('a', { state: 'built', built: true, size_exact: true })} large />
          </MemoryRouter>
        </QueryClientProvider>
      </SessionProvider>,
    )
    expect(screen.queryByRole('progressbar')).toBeNull()
    expect(document.querySelector('img')).not.toBeNull()
  })

  it('in the details pane, waits to be asked', async () => {
    withApp(<Preview node={gen('a')} />)
    await new Promise((r) => setTimeout(r, 20))
    expect(calls.filter((c) => c.method === 'POST')).toHaveLength(0)
  })
})

describe('downloading a file that is not built yet', () => {
  let calls: { method: string; url: string }[] = []
  beforeEach(() => {
    calls = []
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
      calls.push({ method: init?.method ?? 'GET', url: String(input) })
      return new Response('{}', { status: 202, headers: { 'Content-Type': 'application/json' } })
    })
  })
  afterEach(() => vi.restoreAllMocks())

  it('waits with a progress toast, then downloads; cancelling stops the wait only', async () => {
    const qc = new QueryClient()
    const on = createTransformHandler(qc)
    render(<Toaster />)
    const start = vi.fn()
    downloadWhenGenerated(qc, gen('a'), start)
    await waitFor(() => expect(calls.some((c) => c.method === 'POST' && c.url.endsWith('/build?path=preview%2Fa.jpg'))).toBe(true))
    expect(screen.getByText('Generating “a.jpg” · waiting to start')).toBeTruthy()
    on({ item_id: 'item', binding_id: 'b1', path: 'preview/a.jpg', state: 'building', progress: { run_id: 'r', step: 1, steps: 2, label: 'magick.resize', percent: 50 } })
    await waitFor(() => expect(screen.getByText('Generating “a.jpg” · Step 1 of 2 · Resizing · 50%')).toBeTruthy())
    expect(screen.getByRole('progressbar').getAttribute('aria-valuenow')).toBe('25')
    on({ item_id: 'item', binding_id: 'b1', path: 'preview/a.jpg', state: 'built' })
    expect(start).toHaveBeenCalledWith('/api/v1/nodes/a/download')
    await waitFor(() => expect(screen.queryByText(/Generating “a\.jpg”/)).toBeNull())

    const later = vi.fn()
    downloadWhenGenerated(qc, gen('b', { state: 'building' }), later)
    await waitFor(() => expect(screen.getByRole('button', { name: 'Cancel' })).toBeTruthy())
    fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
    on({ item_id: 'item', binding_id: 'b1', path: 'preview/b.jpg', state: 'built' })
    expect(later).not.toHaveBeenCalled()
    // Already building: nothing more is asked of the server.
    expect(calls.filter((c) => c.url.includes('preview%2Fb.jpg'))).toHaveLength(0)
  })
})

describe('the details panel on a generated file', () => {
  beforeEach(() => {
    vi.spyOn(globalThis, 'fetch').mockImplementation(async () => new Response('{}', { status: 200, headers: { 'Content-Type': 'application/json' } }))
  })
  afterEach(() => vi.restoreAllMocks())

  it('says Generated and read-only, shows the estimate, and has no sharing, versions or activity', () => {
    const n = gen('a', { binding_name: 'Previews' })
    withApp(
      <DetailsPanel
        target={{ kind: 'node', node: n }}
        mode="folder"
        onClose={() => {}}
        onShare={() => {}}
        onPreview={() => {}}
        onDownload={() => {}}
        onCopyLink={() => {}}
      />,
    )
    expect(screen.getByText('Generated, read-only')).toBeTruthy()
    expect(screen.getAllByText('~1.2 MB').length).toBeGreaterThan(0)
    expect(screen.getAllByRole('tab').map((t) => t.textContent)).toEqual(['Details'])
    expect(screen.queryByRole('button', { name: 'Share' })).toBeNull()
    expect(screen.queryByRole('button', { name: 'Access' })).toBeNull()
    expect(screen.getByRole('button', { name: 'Download' })).toBeTruthy()
    expect(screen.getByRole('button', { name: 'Generate now' })).toBeTruthy()
  })

  it('offers no zip and no pin for a generated folder: the server keeps neither', () => {
    withApp(
      <DetailsPanel
        target={{ kind: 'node', node: gen('p', {}, 'folder') }}
        mode="folder"
        onClose={() => {}}
        onShare={() => {}}
        onPreview={() => {}}
        onDownload={() => {}}
        onCopyLink={() => {}}
      />,
    )
    expect(screen.queryByRole('button', { name: 'Download' })).toBeNull()
    expect(screen.queryByRole('button', { name: /^(Pin|Unpin)$/ })).toBeNull()
    expect(screen.getByText('Generated, read-only')).toBeTruthy()
  })
})

describe('a sealed folder', () => {
  it('shows its lock and details and omits structural write actions', () => {
    const folder = { ...plain('release', 'folder'), sealed: true }
    const child = { ...plain('child', 'folder'), sealed: true }
    const browser = withApp(
      <NodeBrowser mode="folder" folder={folder} nodes={[child]} loading={false} error={null} onRetry={() => {}} columns={['size']} title="Release" empty="Nothing" label="Files" />,
    )
    expect(screen.getByTitle('Sealed folder')).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'New folder' })).toBeNull()
    expect(screen.queryByRole('button', { name: 'Upload' })).toBeNull()
    fireEvent.contextMenu(row(child.name))
    const menu = within(screen.getByRole('menu'))
    expect(menu.queryByRole('menuitem', { name: /Rename|Move to/ })).toBeNull()
    expect(menu.getByRole('menuitem', { name: /Tag…/ })).toBeTruthy()
    browser.unmount()
    withApp(<DetailsPanel target={{ kind: 'node', node: folder }} mode="folder" onClose={() => {}} onShare={() => {}} onPreview={() => {}} onDownload={() => {}} onCopyLink={() => {}} />)
    expect(screen.getByText('Sealed')).toBeTruthy()
  })
})
