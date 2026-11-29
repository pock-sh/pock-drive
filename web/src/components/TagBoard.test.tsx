import { afterEach, describe, expect, it, vi } from 'vitest'
import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { MemoryRouter } from 'react-router'
import { ApiError, api } from '../api/client'
import type { DriveNode, Tag } from '../api/types'
import { TagBoard } from './TagBoard'
import { Toaster } from './Toast'

function tag(name: string, value: string, from?: { id?: string; name?: string }): Tag {
  return { tag: `${name}:${value}`, name, value, source: 'person', at: '2026-11-01T00:00:00Z', inherited_from: from }
}

function node(id: string, tags: Tag[], write = true): DriveNode {
  return {
    id,
    parent_id: 'root',
    kind: 'file',
    name: `${id}.pdf`,
    size: 1000,
    mime: 'application/pdf',
    restricted: false,
    created_at: '2026-10-01T00:00:00Z',
    updated_at: '2026-10-20T00:00:00Z',
    created_by: { id: 'u', name: 'Ada' },
    current_version: null,
    role: write ? 'editor' : 'viewer',
    can: { read: true, upload: write, write, delete: write, share: false, manage: false },
    uri: `https://drive.pock.test/n/${id}`,
    thumbnail: false,
    indexed: 'text',
    trashed_at: null,
    tags,
  }
}

const nodes = [
  node('a', [tag('status', 'draft'), tag('maker', 'Vitra')]),
  node('b', [tag('status', 'done')]),
  node('c', [tag('status', 'draft', { id: 'p', name: 'Projects' })]),
  node('ro', [tag('status', 'draft')], false),
  node('none', []),
]

function wrap(list = nodes, single = false) {
  vi.spyOn(api, 'tagValues').mockResolvedValue({ name: 'status', values: [{ value: 'review', count: 1 }], numeric: false })
  vi.spyOn(api, 'tagRules').mockResolvedValue({
    items: [{ prefix: 'status', single, write: 'anyone', service_id: null, description: '' }],
  } as never)
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={qc}>
      <MemoryRouter>
        <TagBoard nodes={list} name="status" label="Board" onOpen={() => {}} />
        <Toaster />
      </MemoryRouter>
    </QueryClientProvider>,
  )
}

const col = (name: RegExp) => screen.getByRole('region', { name: 'Board' }).querySelector<HTMLElement>(`section[aria-label^="${name.source}"]`)!
/** A card; `inCol` picks one copy of a node that is in several columns. */
const card = (id: string, inCol?: string) =>
  document.querySelector<HTMLElement>(inCol === undefined ? `[data-card="${id}"]` : `[data-card="${id}"][data-col="${inCol}"]`)!
const colOf = (id: string) => card(id).closest('section')!.dataset.boardCol
const colsOf = (id: string) => [...document.querySelectorAll<HTMLElement>(`[data-card="${id}"]`)].map((c) => c.closest('section')!.dataset.boardCol)

function dragTo(id: string, target: HTMLElement, fromCol?: string) {
  const dataTransfer = { setData: () => {}, effectAllowed: 'all', dropEffect: 'none', types: [] }
  const source = card(id, fromCol)
  fireEvent.dragStart(source, { dataTransfer })
  fireEvent.dragEnter(target, { dataTransfer })
  fireEvent.dragOver(target, { dataTransfer })
  fireEvent.drop(target, { dataTransfer })
  fireEvent.dragEnd(source, { dataTransfer })
}

describe('TagBoard', () => {
  afterEach(() => vi.restoreAllMocks())

  it('has a column per value with counts, an empty column for a known value, and “No value” last', async () => {
    wrap()
    await screen.findByRole('region', { name: /^review, 0/ })
    const cols = [...document.querySelectorAll('section.board-col')].map((s) => s.getAttribute('aria-label'))
    expect(cols).toEqual(['done, 1', 'draft, 3', 'review, 0', 'No value, 1'])
    // A card shows its other properties.
    expect(card('a').querySelector('.bcard-tags')!.textContent).toContain('Vitra')
  })

  it('dragging a card to another column sets the value and moves the card at once', async () => {
    let resolve!: () => void
    const apply = vi.spyOn(api, 'applyTags').mockImplementation(() => new Promise((r) => (resolve = () => r({ items: [] } as never))))
    wrap()
    dragTo('a', col(/done/))
    expect(apply).toHaveBeenCalledWith(['a'], { set: ['status:done'] })
    expect(colOf('a')).toBe('done')
    expect(card('a').className).toContain('is-pending')
    await act(async () => resolve())
    expect(colOf('a')).toBe('done')
    expect(card('a').className).not.toContain('is-pending')
  })

  it('puts the card back and says why when the server refuses', async () => {
    vi.spyOn(api, 'applyTags').mockRejectedValue(new ApiError(403, 'forbidden', 'Only admins can set status'))
    wrap()
    dragTo('b', col(/draft/))
    expect(colOf('b')).toBe('draft')
    await waitFor(() => expect(colOf('b')).toBe('done'))
    const toasts = screen.getByRole('region', { name: 'Messages' })
    expect(within(toasts).getByRole('alert').textContent).toContain('Only admins can set status')
  })

  it('lists a multi-value card under each value, and moving one copy changes only that value', async () => {
    const apply = vi.spyOn(api, 'applyTags').mockResolvedValue({ items: [] } as never)
    wrap([node('m', [tag('status', 'draft'), tag('status', 'review')]), node('b', [tag('status', 'done')])])
    await screen.findByRole('region', { name: /^review, 1/ })
    expect(colsOf('m')).toEqual(['draft', 'review'])
    dragTo('m', col(/done/), 'draft')
    expect(apply).toHaveBeenCalledTimes(1)
    expect(apply).toHaveBeenCalledWith(['m'], { remove: ['status:draft'], add: ['status:done'] })
    expect(colsOf('m')).toEqual(['done', 'review'])
  })

  it('a single-valued rule moves a multi-value card by setting', async () => {
    const apply = vi.spyOn(api, 'applyTags').mockResolvedValue({ items: [] } as never)
    wrap([node('m', [tag('status', 'draft'), tag('status', 'review')])], true)
    await waitFor(() => expect(api.tagRules).toHaveBeenCalled())
    await act(async () => {})
    dragTo('m', col(/review/), 'draft')
    await waitFor(() => expect(apply).toHaveBeenCalledWith(['m'], { set: ['status:review'] }))
  })

  it('a drop on its own column writes nothing, and each drop writes once', async () => {
    const apply = vi.spyOn(api, 'applyTags').mockResolvedValue({ items: [] } as never)
    wrap()
    await screen.findByRole('region', { name: /^review, 0/ })
    dragTo('b', col(/done/))
    expect(apply).not.toHaveBeenCalled()
    expect(colOf('b')).toBe('done')
    dragTo('b', col(/draft/))
    expect(apply).toHaveBeenCalledTimes(1)
    await waitFor(() => expect(card('b').className).not.toContain('is-pending'))
    dragTo('a', col(/review/))
    expect(apply).toHaveBeenCalledTimes(2)
  })

  it('ignores a second drag of a card while its first write is in flight', async () => {
    let resolve!: () => void
    const apply = vi.spyOn(api, 'applyTags').mockImplementation(() => new Promise((r) => (resolve = () => r({ items: [] } as never))))
    wrap()
    dragTo('a', col(/done/))
    expect(card('a').getAttribute('draggable')).toBeNull()
    dragTo('a', col(/No value/))
    expect(apply).toHaveBeenCalledTimes(1)
    expect(colOf('a')).toBe('done')
    await act(async () => resolve())
    expect(card('a').getAttribute('draggable')).toBe('true')
  })

  it('a read-only card can’t be dragged and has no move menu', () => {
    const apply = vi.spyOn(api, 'applyTags')
    wrap()
    expect(card('ro').getAttribute('draggable')).toBeNull()
    expect(within(card('ro')).queryByRole('button', { name: /Move/ })).toBeNull()
    dragTo('ro', col(/done/))
    expect(apply).not.toHaveBeenCalled()
    expect(card('a').getAttribute('draggable')).toBe('true')
  })

  it('an inherited value moves by setting an own value, but can’t be dropped on “No value”', async () => {
    const apply = vi.spyOn(api, 'applyTags').mockResolvedValue({ items: [] } as never)
    wrap()
    expect(card('c').getAttribute('draggable')).toBe('true')
    const none = col(/No value/)
    const dataTransfer = { setData: () => {}, effectAllowed: 'all', dropEffect: 'none', types: [] }
    fireEvent.dragStart(card('c'), { dataTransfer })
    fireEvent.dragOver(none, { dataTransfer })
    expect(within(none).getByRole('note').textContent).toContain('the folder “Projects”')
    fireEvent.drop(none, { dataTransfer })
    expect(apply).not.toHaveBeenCalled()
    dragTo('c', col(/done/))
    expect(apply).toHaveBeenCalledWith(['c'], { set: ['status:done'] })
    // An own value comes off by dropping on "No value".
    dragTo('a', col(/No value/))
    await waitFor(() => expect(apply).toHaveBeenLastCalledWith(['a'], { remove: ['status:draft'] }))
  })

  it('moves from the keyboard with the card’s “Move to…” menu', async () => {
    const apply = vi.spyOn(api, 'applyTags').mockResolvedValue({ items: [] } as never)
    wrap()
    await screen.findByRole('region', { name: /^review, 0/ })
    fireEvent.click(within(card('c')).getByRole('button', { name: 'Move c.pdf to…' }))
    const menu = screen.getByRole('menu', { name: 'Move c.pdf to' })
    const items = within(menu).getAllByRole('menuitem')
    expect(items.map((i) => i.textContent)).toEqual(['done', 'review', 'No value'])
    // Its value comes from a folder: "No value" is off, and says why.
    expect(items[2]!.getAttribute('aria-disabled')).toBe('true')
    expect(items[2]!.getAttribute('title')).toContain('Projects')
    fireEvent.click(items[1]!)
    await waitFor(() => expect(apply).toHaveBeenCalledWith(['c'], { set: ['status:review'] }))
    expect(colOf('c')).toBe('review')
  })
})
