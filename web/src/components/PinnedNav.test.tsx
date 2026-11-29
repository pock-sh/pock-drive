import { afterEach, describe, expect, it, vi } from 'vitest'
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { MemoryRouter } from 'react-router'
import { ApiError, api } from '../api/client'
import type { DriveNode } from '../api/types'
import { NODE_DRAG_TYPE, nodeDrag } from '../lib/dragmove'
import { UploadProvider } from '../lib/uploads'
import * as toasts from './Toast'
import { PinnedNav } from './PinnedNav'

function folder(id: string, name: string, can: Partial<DriveNode['can']> = {}): DriveNode {
  return {
    id,
    parent_id: 'root',
    kind: 'folder',
    name,
    size: 0,
    mime: '',
    restricted: false,
    created_at: '',
    updated_at: '',
    created_by: null,
    current_version: null,
    role: 'editor',
    can: { read: true, upload: true, write: true, delete: true, share: false, manage: false, ...can },
    uri: '',
    thumbnail: false,
    indexed: 'none',
    trashed_at: null,
  }
}

function renderNav() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={qc}>
      <MemoryRouter>
        <UploadProvider>
          
            <PinnedNav />
          
        </UploadProvider>
      </MemoryRouter>
    </QueryClientProvider>,
  )
}

const pins = [folder('p1', 'Site photos'), folder('p2', 'Plans'), folder('p3', 'Read only', { upload: false })]
const over = (el: Element, types: string[]) => fireEvent.dragOver(el, { dataTransfer: { types, dropEffect: 'none' }, clientY: 0 })

describe('PinnedNav', () => {
  afterEach(() => {
    vi.restoreAllMocks()
    nodeDrag.set(null)
  })

  it('renders nothing when the server has no pins (404)', async () => {
    const spy = vi.spyOn(api, 'pins').mockRejectedValue(new ApiError(404, 'not_found', 'Not Found'))
    const { container } = renderNav()
    await waitFor(() => expect(spy).toHaveBeenCalled())
    expect(container.querySelector('.pins')).toBeNull()
  })

  it('lists pinned folders as links, in order', async () => {
    vi.spyOn(api, 'pins').mockResolvedValue({ items: pins })
    renderNav()
    const section = await screen.findByRole('region', { name: 'Pinned' })
    const links = section.querySelectorAll('a')
    expect([...links].map((a) => a.textContent)).toEqual(['Site photos', 'Plans', 'Read only'])
    expect(links[1]!.getAttribute('href')).toBe('/f/p2')
  })

  it('reorders with Alt+arrows and sends the new order', async () => {
    vi.spyOn(api, 'pins').mockResolvedValue({ items: pins })
    const spy = vi.spyOn(api, 'reorderPins').mockResolvedValue(undefined)
    renderNav()
    const link = await screen.findByRole('link', { name: 'Site photos' })
    fireEvent.keyDown(link, { key: 'ArrowDown', altKey: true })
    await waitFor(() => expect(spy).toHaveBeenCalledWith(['p2', 'p1', 'p3']))
    expect(screen.getByRole('status').textContent).toBe('Site photos moved to position 2 of 3')
  })

  it('takes a move drag, refuses one it can’t take, and moves on drop', async () => {
    vi.spyOn(api, 'pins').mockResolvedValue({ items: pins })
    vi.spyOn(api, 'node').mockResolvedValue({ node: pins[1]!, path: [{ id: 'root', name: 'Drive' }] })
    const update = vi.spyOn(api, 'updateNode').mockResolvedValue(folder('x', 'x'))
    renderNav()
    await screen.findByRole('link', { name: 'Plans' })
    const item = (id: string) => document.querySelector(`[data-pin-id="${id}"]`)!

    nodeDrag.set([{ ...folder('f9', 'Notes.pdf'), kind: 'file', parent_id: 'elsewhere' }])
    over(item('p2'), [NODE_DRAG_TYPE])
    expect(item('p2').className).toContain('is-drop')
    over(item('p3'), [NODE_DRAG_TYPE])
    expect(item('p3').className).toContain('is-refused')
    expect(item('p3').textContent).toContain('You can’t add to Read only')
    // The drag ending anywhere else (Esc, a drop on the list) clears the highlight.
    act(() => nodeDrag.set(null))
    expect(item('p3').className).not.toContain('is-refused')
    nodeDrag.set([{ ...folder('f9', 'Notes.pdf'), kind: 'file', parent_id: 'elsewhere' }])

    fireEvent.drop(item('p2'), { dataTransfer: { types: [NODE_DRAG_TYPE] } })
    await waitFor(() => expect(update).toHaveBeenCalledWith('f9', { parent_id: 'p2' }))
    expect(nodeDrag.get()).toBeNull()
  })

  it('refuses a folder dropped onto its own pin, and file drops without upload rights', async () => {
    vi.spyOn(api, 'pins').mockResolvedValue({ items: pins })
    vi.spyOn(api, 'node').mockResolvedValue({ node: pins[0]!, path: [] })
    renderNav()
    await screen.findByRole('link', { name: 'Plans' })
    const item = (id: string) => document.querySelector(`[data-pin-id="${id}"]`)!
    nodeDrag.set([pins[0]!])
    over(item('p1'), [NODE_DRAG_TYPE])
    expect(item('p1').textContent).toContain('Can’t move a folder into itself')
    nodeDrag.set(null)
    over(item('p3'), ['Files'])
    expect(item('p3').className).toContain('is-refused')
    over(item('p2'), ['Files'])
    expect(item('p2').textContent).toContain('Upload to Plans')
  })
  it('with nothing pinned, says how to pin and pins a folder dropped on that line', async () => {
    vi.spyOn(api, 'pins').mockResolvedValue({ items: [], hidden: 0 })
    const pin = vi.spyOn(api, 'pin').mockResolvedValue(undefined)
    renderNav()
    const line = await screen.findByText(/Right-click a folder › Pin to sidebar/)
    nodeDrag.set([{ ...folder('f1', 'Avengers Tower'), parent_id: 'root' }])
    over(line, [NODE_DRAG_TYPE])
    expect(line.textContent).toBe('Drop to pin')
    fireEvent.drop(line, { dataTransfer: { types: [NODE_DRAG_TYPE] } })
    await waitFor(() => expect(pin).toHaveBeenCalledWith('f1'))
  })

  it('shows the parent only when two pins share a name, and the full place on hover', async () => {
    const a = { ...folder('m1', 'Models'), path: [{ id: 'root', name: 'Drive' }, { id: 't1', name: 'Avengers Tower' }], location: { id: 't1', name: 'Avengers Tower' } }
    const b = { ...folder('m2', 'Models'), path: [{ id: 'root', name: 'Drive' }, { id: null, name: '…' }], location: null }
    const c = { ...folder('d1', 'Drawings'), path: [{ id: 'root', name: 'Drive' }, { id: 't1', name: 'Avengers Tower' }], location: { id: 't1', name: 'Avengers Tower' } }
    vi.spyOn(api, 'pins').mockResolvedValue({ items: [a, b, c], hidden: 0 })
    renderNav()
    const first = await screen.findByRole('link', { name: /^Models\s*,\s*in Avengers Tower$/ })
    expect(first.getAttribute('title')).toBe('Drive › Avengers Tower › Models')
    // A parent the person can't open is never named.
    expect(screen.getByRole('link', { name: 'Models' }).textContent).toBe('Models')
    expect(screen.getByRole('link', { name: 'Drawings' }).textContent).toBe('Drawings')
  })

  it('says how many pins are unavailable and removes them after a second step', async () => {
    vi.spyOn(api, 'pins').mockResolvedValue({ items: [pins[0]!], hidden: 2 })
    const drop = vi.spyOn(api, 'dropHiddenPins').mockResolvedValue({ removed: 2 })
    renderNav()
    expect(await screen.findByText('2 pinned folders are unavailable')).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'Remove 2 unavailable pins…' }))
    expect(drop).not.toHaveBeenCalled()
    fireEvent.click(screen.getByRole('button', { name: 'Yes, remove 2 unavailable pins' }))
    await waitFor(() => expect(drop).toHaveBeenCalled())
  })

  it('shows a cover, falling back to the folder icon when it fails to load', async () => {
    vi.spyOn(api, 'pins').mockResolvedValue({ items: [{ ...pins[0]!, cover_id: 'c1' }], hidden: 0 })
    renderNav()
    const link = await screen.findByRole('link', { name: 'Site photos' })
    const img = link.querySelector('img')!
    expect(img).toBeTruthy()
    fireEvent.error(img)
    expect(link.querySelector('img')).toBeNull()
    expect(link.querySelector('svg')).toBeTruthy()
  })

  it('unpins with Shift+P or from the actions button, with Undo', async () => {
    vi.spyOn(api, 'pins').mockResolvedValue({ items: pins, hidden: 0 })
    const unpin = vi.spyOn(api, 'unpin').mockResolvedValue(undefined)
    const toast = vi.spyOn(toasts, 'toast')
    renderNav()
    const link = await screen.findByRole('link', { name: 'Plans' })
    link.focus()
    fireEvent.keyDown(link, { key: 'P', shiftKey: true })
    // Focus moves to a neighbouring pin, not to the page.
    expect(document.activeElement?.closest('[data-pin-id]')).toBeTruthy()
    expect(document.activeElement?.closest('[data-pin-id]')?.getAttribute('data-pin-id')).not.toBe('p2')
    await waitFor(() => expect(unpin).toHaveBeenCalledWith('p2'))
    await waitFor(() => expect(toast.mock.calls.at(-1)?.[0]).toBe('Unpinned “Plans”'))
    expect(toast.mock.calls.at(-1)?.[1]?.action?.label).toBe('Undo')
    fireEvent.click(screen.getByRole('button', { name: 'Actions for Site photos' }))
    fireEvent.click(await screen.findByRole('menuitem', { name: /Unpin from sidebar/ }))
    await waitFor(() => expect(unpin).toHaveBeenCalledWith('p1'))
  })
})
