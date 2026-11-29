import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { MemoryRouter } from 'react-router'
import { api } from '../api/client'
import type { DriveNode, Me } from '../api/types'
import { SessionProvider, type Session } from '../lib/session'
import { UploadProvider } from '../lib/uploads'
import { DetailsPanel } from './DetailsPanel'
import { NodeBrowser } from './NodeBrowser'
import { Toaster } from './Toast'
import { stoppedCopy } from '../lib/actions'

const all = { read: true, upload: true, write: true, delete: true, share: true, manage: true }

function n(id: string, kind: DriveNode['kind'], name: string, parent: string | null, extra: Partial<DriveNode> = {}): DriveNode {
  return {
    id,
    parent_id: parent,
    kind,
    name,
    size: kind === 'file' ? 4 : 0,
    mime: kind === 'file' ? 'text/plain' : '',
    restricted: false,
    created_at: '2026-11-01T00:00:00Z',
    updated_at: '2026-11-01T00:00:00Z',
    created_by: null,
    current_version: kind === 'file' ? ({ id: `${id}-v1`, number: 1, size: 4, mime: 'text/plain', sha256: null, created_at: '2026-11-01T00:00:00Z' } as DriveNode['current_version']) : null,
    role: 'manager',
    can: { ...all, upload: kind === 'folder' },
    uri: '',
    thumbnail: false,
    indexed: 'text',
    trashed_at: null,
    ...extra,
  }
}

const root = n('root', 'folder', '', null)
const plans = n('plans', 'folder', 'Plans', 'root')
const dest = n('dest', 'folder', 'Dest', 'root')
const pub = n('pub', 'folder', 'Chair', 'root')
const v1 = n('v1', 'folder', 'v1', 'pub')
const v2 = n('v2', 'folder', 'v2', 'pub')
const notes = n('notes', 'file', 'notes.txt', 'pub')
const current = n('current', 'shortcut', 'current', 'pub', { target: v1, can: { ...all, upload: false } })

const tree: Record<string, { node: DriveNode; kids: DriveNode[] }> = {
  root: { node: root, kids: [plans, dest, pub] },
  dest: { node: dest, kids: [] },
  pub: { node: pub, kids: [v1, v2, current, notes] },
  v1: { node: v1, kids: [] },
  v2: { node: v2, kids: [] },
}

const session = { me: { root_id: 'root', user: { id: 'u1', name: 'Ada', base_role: 'member' } } as unknown as Me, config: {}, signOut: async () => {} } as unknown as Session

function withApp(ui: React.ReactNode) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <SessionProvider value={session}>
      <QueryClientProvider client={qc}>
        <UploadProvider>
          
            <MemoryRouter>
              {ui}
              <Toaster />
            </MemoryRouter>
          
        </UploadProvider>
      </QueryClientProvider>
    </SessionProvider>,
  )
}

function browse(nodes: DriveNode[]) {
  return withApp(<NodeBrowser mode="collection" nodes={nodes} loading={false} error={null} onRetry={() => {}} columns={['size']} title="Everything" empty="Nothing" label="Files" />)
}

const row = (name: string) => screen.getAllByText(name).map((e) => e.closest('[role="row"]')).find(Boolean) as HTMLElement
const menuLabels = () => within(screen.getByRole('menu')).getAllByRole('menuitem').map((m) => m.textContent ?? '')

describe('Copy to… and Change target…', () => {
  beforeEach(() => {
    vi.spyOn(HTMLElement.prototype, 'offsetHeight', 'get').mockReturnValue(800)
    vi.spyOn(HTMLElement.prototype, 'offsetWidth', 'get').mockReturnValue(1000)
    vi.spyOn(HTMLElement.prototype, 'clientHeight', 'get').mockReturnValue(800)
    vi.spyOn(globalThis, 'fetch').mockImplementation(async () => new Response(JSON.stringify({ items: [], next_cursor: null }), { status: 200, headers: { 'Content-Type': 'application/json' } }))
    vi.spyOn(api, 'node').mockImplementation(async (id: string) => {
      const t = tree[id]!
      const path = t.node.parent_id ? [{ id: 'root', name: '' }] : []
      return { node: t.node, path } as never
    })
    vi.spyOn(api, 'children').mockImplementation(async (id: string) => ({ items: tree[id]?.kids ?? [], next_cursor: null }) as never)
  })
  afterEach(() => {
    vi.restoreAllMocks()
    localStorage.clear()
  })

  it('copies a folder into the folder picked, and the toast opens the copy', async () => {
    const copy = vi.spyOn(api, 'copyNode').mockResolvedValue({ node: n('copy1', 'folder', 'Plans', 'dest'), folders: 1, files: 0, shortcuts: 0, bytes: 0 })
    browse([plans, dest])
    fireEvent.contextMenu(row('Plans'))
    fireEvent.click(within(screen.getByRole('menu')).getByRole('menuitem', { name: /Copy to…/ }))
    const dialog = await screen.findByRole('dialog', { name: 'Copy “Plans”' })
    // The folder being copied can't be opened as its own destination.
    const own = await within(dialog).findByRole('option', { name: /Plans/ })
    expect((own as HTMLButtonElement).disabled).toBe(true)
    fireEvent.click(within(dialog).getByRole('option', { name: /Dest/ }))
    await within(dialog).findByText('No folders inside.', { exact: false })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Copy here' }))
    await waitFor(() => expect(copy).toHaveBeenCalledWith('plans', 'dest', expect.objectContaining({ idempotencyKey: expect.any(String) })))
    expect(await screen.findByText('Copied to Dest as “Plans”')).toBeTruthy()
    expect(screen.getByRole('button', { name: 'Open' })).toBeTruthy()
  })

  it('shows how far a copy has got, and Stop stops it', async () => {
    let seen: AbortSignal | undefined
    let sentKey: string | undefined
    const state = vi.spyOn(api, 'copyRequestState').mockResolvedValue({ state: 'none', result: null })
    vi.spyOn(api, 'copyNode').mockImplementation(async (_id, _dest, opts) => {
      seen = opts?.signal
      sentKey = opts?.idempotencyKey
      opts?.onProgress?.({ files: 0, bytes: 0, totalFiles: 4, totalBytes: 4 << 20 })
      opts?.onProgress?.({ files: 1, bytes: 1 << 20 })
      return new Promise((_resolve, reject) => opts?.signal?.addEventListener('abort', () => reject(new DOMException('stopped', 'AbortError'))))
    })
    browse([plans, dest])
    fireEvent.contextMenu(row('Plans'))
    fireEvent.click(within(screen.getByRole('menu')).getByRole('menuitem', { name: /Copy to…/ }))
    const dialog = await screen.findByRole('dialog', { name: 'Copy “Plans”' })
    await within(dialog).findByRole('option', { name: /Dest/ })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Copy here' }))
    const running = await screen.findByText('Copying “Plans” to Drive… 1 of 4 files · 1 MB of 4 MB')
    // The rest of the page stays usable while it runs.
    expect(screen.queryByRole('dialog')).toBeNull()
    fireEvent.click(within(running.closest('.toast') as HTMLElement).getByRole('button', { name: 'Stop' }))
    expect(seen?.aborted).toBe(true)
    expect(await screen.findByText('Copy stopped; nothing was copied')).toBeTruthy()
    // It asked the drive, by the copy's key, what became of it.
    expect(state).toHaveBeenCalledWith(sentKey)
  })

  it('says a copy stopped just after it was made was copied', async () => {
    vi.spyOn(api, 'copyNode').mockImplementation(async (_id, _dest, opts) => {
      opts?.onProgress?.({ files: 0, bytes: 0, totalFiles: 1, totalBytes: 4 })
      return new Promise((_resolve, reject) => opts?.signal?.addEventListener('abort', () => reject(new DOMException('stopped', 'AbortError'))))
    })
    vi.spyOn(api, 'copyRequestState').mockResolvedValue({ state: 'done', result: { node: n('copy1', 'folder', 'Plans', 'root'), folders: 1, files: 1, shortcuts: 0, bytes: 4 } })
    browse([plans, dest])
    fireEvent.contextMenu(row('Plans'))
    fireEvent.click(within(screen.getByRole('menu')).getByRole('menuitem', { name: /Copy to…/ }))
    const dialog = await screen.findByRole('dialog', { name: 'Copy “Plans”' })
    await within(dialog).findByRole('option', { name: /Dest/ })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Copy here' }))
    const running = await screen.findByText(/Copying “Plans” to Drive…/)
    fireEvent.click(within(running.closest('.toast') as HTMLElement).getByRole('button', { name: 'Stop' }))
    const told = await screen.findByText('Copy stopped, but “Plans” had already been copied to Drive')
    expect(within(told.closest('.toast') as HTMLElement).getByRole('button', { name: 'Open' })).toBeTruthy()
  })

  it('says why a copy was refused', async () => {
    vi.spyOn(api, 'copyNode').mockRejectedValue(new Error('this folder holds items you can’t open'))
    browse([plans, dest])
    fireEvent.contextMenu(row('Plans'))
    fireEvent.click(within(screen.getByRole('menu')).getByRole('menuitem', { name: /Copy to…/ }))
    const dialog = await screen.findByRole('dialog', { name: 'Copy “Plans”' })
    await within(dialog).findByRole('option', { name: /Dest/ })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Copy here' }))
    expect(await screen.findByText(/Couldn’t copy “Plans”/)).toBeTruthy()
  })

  it('re-points a shortcut after confirming the old and new target by name', async () => {
    const retarget = vi.spyOn(api, 'retargetShortcut').mockResolvedValue({ ...current, target: v2 })
    browse([current])
    fireEvent.contextMenu(row('current'))
    fireEvent.click(within(screen.getByRole('menu')).getByRole('menuitem', { name: /Change target…/ }))
    const picker = await screen.findByRole('dialog', { name: 'Change where “current” points' })
    // It opens where the current target is; files can be chosen too, the shortcut itself can't.
    expect((await within(picker).findByRole('option', { name: /current/ }) as HTMLButtonElement).disabled).toBe(true)
    fireEvent.click(within(picker).getByRole('option', { name: /notes\.txt/ }))
    expect(within(picker).getByRole('option', { name: /notes\.txt/ }).getAttribute('aria-selected')).toBe('true')
    fireEvent.click(within(picker).getByRole('option', { name: /notes\.txt/ })) // and unchosen again
    fireEvent.click(within(picker).getByRole('option', { name: /v2/ }))
    await within(picker).findByText(/picks the folder “v2”/)
    fireEvent.click(within(picker).getByRole('button', { name: 'Choose' }))
    const confirm = await screen.findByRole('dialog', { name: 'Change target?' })
    expect(confirm.textContent).toContain('“current” points at “v1”. It will point at “v2” instead.')
    expect(retarget).not.toHaveBeenCalled()
    fireEvent.click(within(confirm).getByRole('button', { name: 'Change target' }))
    await waitFor(() => expect(retarget).toHaveBeenCalledWith('current', 'v2'))
    expect(await screen.findByText('“current” now points at “v2”')).toBeTruthy()
  })

  it('can pick a file as the new target', async () => {
    const retarget = vi.spyOn(api, 'retargetShortcut').mockResolvedValue({ ...current, target: notes })
    browse([current])
    fireEvent.contextMenu(row('current'))
    fireEvent.click(within(screen.getByRole('menu')).getByRole('menuitem', { name: /Change target…/ }))
    const picker = await screen.findByRole('dialog', { name: 'Change where “current” points' })
    fireEvent.click(await within(picker).findByRole('option', { name: /notes\.txt/ }))
    fireEvent.click(within(picker).getByRole('button', { name: 'Choose' }))
    const confirm = await screen.findByRole('dialog', { name: 'Change target?' })
    expect(confirm.textContent).toContain('It will point at “notes.txt” instead.')
    fireEvent.click(within(confirm).getByRole('button', { name: 'Change target' }))
    await waitFor(() => expect(retarget).toHaveBeenCalledWith('current', 'notes'))
  })

  it('offers neither action where the person may not use it', () => {
    const readOnly = n('ro', 'shortcut', 'read only', 'pub', { target: v1, can: { ...all, upload: false, write: false, delete: false } })
    const sealed = n('sealed', 'shortcut', 'sealed one', 'pub', { target: v1, sealed: true })
    const pending = n('pending', 'file', 'uploading.bin', 'pub', { current_version: null })
    browse([readOnly, sealed, plans, pending])
    for (const [name, retarget, copy] of [
      ['read only', false, true],
      ['sealed one', false, true],
      ['Plans', false, true],
      ['uploading.bin', false, false],
    ] as const) {
      fireEvent.contextMenu(row(name))
      const labels = menuLabels()
      expect([name, labels.some((l) => l.startsWith('Change target…'))]).toEqual([name, retarget])
      expect([name, labels.some((l) => l.startsWith('Copy to…'))]).toEqual([name, copy])
      fireEvent.keyDown(screen.getByRole('menu'), { key: 'Escape' })
    }
  })
})

describe('the details panel of a shortcut', () => {
  beforeEach(() => {
    vi.spyOn(globalThis, 'fetch').mockImplementation(async () => new Response(JSON.stringify({ items: [], next_cursor: null }), { status: 200, headers: { 'Content-Type': 'application/json' } }))
  })
  afterEach(() => vi.restoreAllMocks())

  const panel = (canRetarget: boolean, onRetarget = vi.fn()) =>
    withApp(
      <DetailsPanel
        target={{ kind: 'node', node: current }}
        mode="folder"
        onClose={() => {}}
        onShare={() => {}}
        onPreview={() => {}}
        onDownload={() => {}}
        onCopyLink={() => {}}
        onRetarget={onRetarget}
        canRetarget={() => canRetarget}
      />,
    )

  it('offers “Change target…” when the person may re-point it', () => {
    const onRetarget = vi.fn()
    panel(true, onRetarget)
    fireEvent.click(screen.getByRole('button', { name: 'Change target…' }))
    expect(onRetarget).toHaveBeenCalledWith(current)
  })

  it('leaves it out otherwise', () => {
    panel(false)
    expect(screen.queryByRole('button', { name: 'Change target…' })).toBeNull()
  })
})

describe('stoppedCopy', () => {
  afterEach(() => vi.restoreAllMocks())

  it('waits while the copy is still being saved, then gives up saying so', async () => {
    const state = vi.spyOn(api, 'copyRequestState').mockResolvedValue({ state: 'running', result: null })
    expect(await stoppedCopy('k', { tries: 3, everyMs: 1 })).toBe('running')
    expect(state).toHaveBeenCalledTimes(3)
  })

  it('returns the copy once it lands, or null when it was undone', async () => {
    const result = { node: n('c', 'file', 'a.txt', 'd'), folders: 0, files: 1, shortcuts: 0, bytes: 4 }
    vi.spyOn(api, 'copyRequestState').mockResolvedValueOnce({ state: 'running', result: null }).mockResolvedValueOnce({ state: 'done', result })
    expect(await stoppedCopy('k', { tries: 3, everyMs: 1 })).toEqual(result)
    vi.spyOn(api, 'copyRequestState').mockResolvedValue({ state: 'none', result: null })
    expect(await stoppedCopy('k', { tries: 3, everyMs: 1 })).toBeNull()
  })
})
