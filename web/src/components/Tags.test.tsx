import { afterEach, describe, expect, it, vi } from 'vitest'
import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { MemoryRouter } from 'react-router'
import type { ReactNode } from 'react'
import { api, ApiError } from '../api/client'
import type { DriveNode, Tag } from '../api/types'
import { MAX_APPLY, TagChip, TagDialog, TagsSection } from './Tags'

function file(id: string, patch: Partial<DriveNode> = {}): DriveNode {
  return {
    id,
    parent_id: 'root',
    kind: 'file',
    name: 'Chair.glb',
    size: 100,
    mime: 'model/gltf-binary',
    restricted: false,
    created_at: '',
    updated_at: '',
    created_by: null,
    current_version: null,
    role: 'editor',
    can: { read: true, upload: true, write: true, delete: true, share: false, manage: false },
    uri: '',
    thumbnail: false,
    indexed: 'semantic',
    trashed_at: null,
    ...patch,
  }
}

function tag(s: string, patch: Partial<Tag> = {}): Tag {
  const i = s.indexOf(':')
  return {
    tag: s,
    name: i < 0 ? s : s.slice(0, i),
    ...(i < 0 ? {} : { value: s.slice(i + 1) }),
    source: 'person',
    set_by: { id: 'u1', name: 'Ada' },
    at: '2026-11-11T09:00:00Z',
    ...patch,
  }
}

function wrap(ui: ReactNode, qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })) {
  return render(
    <QueryClientProvider client={qc}>
      <MemoryRouter>{ui}</MemoryRouter>
    </QueryClientProvider>,
  )
}

function quiet() {
  vi.spyOn(api, 'tagSuggestions').mockResolvedValue({ items: [] })
}

describe('TagsSection', () => {
  afterEach(() => vi.restoreAllMocks())

  it('suggests existing tags while typing and adds the chosen one on Enter', async () => {
    quiet()
    const search = vi.spyOn(api, 'tagSearch').mockResolvedValue([
      { tag: 'model.category.chair', count: 14 },
      { tag: 'model.category.chaise', count: 2 },
    ])
    const apply = vi.spyOn(api, 'applyTags').mockResolvedValue({ items: [{ id: 'f1', tags: [tag('model.category.chair')] }], hints: [] })
    wrap(<TagsSection node={file('f1', { tags: [] })} />)

    const input = screen.getByRole('combobox', { name: 'Add a tag' })
    fireEvent.change(input, { target: { value: 'cha' } })
    await screen.findByRole('option', { name: /chair/ })
    expect(search).toHaveBeenCalledWith('cha', undefined, expect.anything())
    const opts = within(screen.getByRole('listbox')).getAllByRole('option')
    // Names in use first; making a new one is the last, quiet row.
    expect(opts.map((o) => o.textContent)).toHaveLength(3)
    expect(opts[2]!.textContent).toContain('New tag')
    expect(opts[0]!.textContent).toContain('chair')
    expect(opts[0]!.textContent).toContain('14')
    expect(opts[0]!.getAttribute('aria-selected')).toBe('true')

    fireEvent.keyDown(input, { key: 'Enter' })
    await waitFor(() => expect(apply).toHaveBeenCalledWith(['f1'], { add: ['model.category.chair'] }))
    // The chip shows the new tag; the leaf is the emphasis.
    expect(await screen.findByRole('link', { name: /model\.category\.chair/ })).toBeTruthy()
  })

  it('offers values after a colon, and a quiet "New tag" row when nothing matches', async () => {
    quiet()
    const values = vi.spyOn(api, 'tagValues').mockResolvedValue({ name: 'maker', values: [{ value: 'Vitra', count: 3 }], numeric: false })
    vi.spyOn(api, 'tagSearch').mockResolvedValue([])
    wrap(<TagsSection node={file('f1', { tags: [] })} />)
    const input = screen.getByRole('combobox', { name: 'Add a tag' })

    fireEvent.change(input, { target: { value: 'maker:vi' } })
    const opt = await screen.findByRole('option', { name: /Vitra/ })
    expect(values).toHaveBeenCalledWith('maker', 'vi', undefined, expect.anything())
    expect(opt.textContent).toContain('3')

    fireEvent.change(input, { target: { value: 'brandnew' } })
    expect(await screen.findByRole('option', { name: /New tag/ })).toBeTruthy()

    fireEvent.keyDown(input, { key: 'Escape' })
    expect(screen.queryByRole('listbox')).toBeNull()
  })

  it('shows "Did you mean" from the server and swaps with one click', async () => {
    quiet()
    vi.spyOn(api, 'tagSearch').mockResolvedValue([])
    const apply = vi
      .spyOn(api, 'applyTags')
      .mockResolvedValueOnce({
        items: [{ id: 'f1', tags: [tag('model.category.chiar')] }],
        hints: [{ tag: 'model.category.chiar', did_you_mean: ['model.category.chair'], reason: 'similar_name' }],
      })
      .mockResolvedValueOnce({ items: [{ id: 'f1', tags: [tag('model.category.chair')] }], hints: [] })
    wrap(<TagsSection node={file('f1', { tags: [] })} />)
    const input = screen.getByRole('combobox', { name: 'Add a tag' })
    fireEvent.change(input, { target: { value: 'model.category.chiar' } })
    await screen.findByRole('option', { name: /New tag/ })
    fireEvent.keyDown(input, { key: 'Enter' })

    const line = await screen.findByText(/Did you mean/)
    const swap = within(line.closest('.tag-hint') as HTMLElement).getByRole('button', { name: /model\.category\.chair/ })
    fireEvent.click(swap)
    await waitFor(() => expect(apply).toHaveBeenLastCalledWith(['f1'], { add: ['model.category.chair'], remove: ['model.category.chiar'] }))
    await waitFor(() => expect(screen.queryByText(/Did you mean/)).toBeNull())
  })

  it('removes own tags only: inherited ones say where they come from', async () => {
    quiet()
    const apply = vi.spyOn(api, 'applyTags').mockResolvedValue({ items: [{ id: 'f1', tags: [] }], hints: [] })
    const node = file('f1', {
      tags: [tag('status:done'), tag('project.cbus', { inherited_from: { id: 'p', name: 'CBUS' } }), tag('secret.x', { inherited_from: {} })],
    })
    wrap(<TagsSection node={node} />)

    expect(screen.getByRole('button', { name: 'Remove tag status:done' })).toBeTruthy()
    expect(screen.queryByRole('button', { name: /Remove tag project\.cbus/ })).toBeNull()
    expect(screen.queryByRole('button', { name: /Remove tag secret\.x/ })).toBeNull()
    expect(screen.getByRole('link', { name: /project\.cbus/ }).closest('.tag-chip')!.getAttribute('title')).toContain('From CBUS')
    expect(screen.getByRole('link', { name: /secret\.x/ }).closest('.tag-chip')!.getAttribute('title')).toContain('From a folder above')
    // Grouped under the top-level namespace.
    expect(screen.getByText('project', { selector: '.tag-group-h' })).toBeTruthy()

    fireEvent.click(screen.getByRole('button', { name: 'Remove tag status:done' }))
    await waitFor(() => expect(apply).toHaveBeenCalledWith(['f1'], { remove: ['status:done'] }))
  })

  it('never adds a stale suggestion: Enter adds what is typed until the list has caught up', async () => {
    vi.useFakeTimers()
    try {
      quiet()
      vi.spyOn(api, 'tagSearch').mockResolvedValue([{ tag: 'status:draft', count: 4 }])
      // Values answer for "dr"; the request for "do" never comes back.
      vi.spyOn(api, 'tagValues').mockImplementation((_n, q) =>
        q === 'dr' ? Promise.resolve({ name: 'status', values: [{ value: 'draft', count: 4 }], numeric: false }) : new Promise(() => {}),
      )
      const apply = vi.spyOn(api, 'applyTags').mockImplementation(async (_ids, body) => ({ items: [{ id: 'f1', tags: (body.add ?? []).map((t) => tag(t)) }], hints: [] }))
      wrap(<TagsSection node={file('f1', { tags: [] })} />)
      const input = screen.getByRole('combobox', { name: 'Add a tag' })
      // Each round lets React commit what the last timers changed (the debounce, then the query).
      const settle = async () => {
        for (let i = 0; i < 4; i++) await act(async () => void (await vi.advanceTimersByTimeAsync(200)))
      }

      // The names list for "status" shows status:draft; typing on fast and pressing Enter adds what was typed.
      fireEvent.change(input, { target: { value: 'status' } })
      await settle()
      expect(screen.getByRole('option', { name: /draft/ })).toBeTruthy()
      fireEvent.change(input, { target: { value: 'status:done' } })
      fireEvent.keyDown(input, { key: 'Enter' })
      await settle()
      expect(apply).toHaveBeenLastCalledWith(['f1'], { add: ['status:done'] })

      // Placeholder rows (the previous value search) aren't offered either.
      fireEvent.change(input, { target: { value: 'status:dr' } })
      await settle()
      expect(screen.getByRole('option', { name: /draft/ })).toBeTruthy()
      fireEvent.change(input, { target: { value: 'status:do' } })
      await settle()
      expect(screen.queryByRole('option', { name: /draft/ })).toBeNull()
      fireEvent.keyDown(input, { key: 'Enter' })
      await settle()
      expect(apply).toHaveBeenLastCalledWith(['f1'], { add: ['status:do'] })
    } finally {
      vi.useRealTimers()
    }
  })

  it('keeps the text and says why when the server refuses the tag', async () => {
    quiet()
    vi.spyOn(api, 'tagSearch').mockResolvedValue([])
    vi.spyOn(api, 'applyTags').mockRejectedValue(new ApiError(403, 'forbidden', 'Only admins can write tags under “model”.'))
    wrap(<TagsSection node={file('f1', { tags: [] })} />)
    const input = screen.getByRole('combobox', { name: 'Add a tag' }) as HTMLInputElement
    // The live region is there before anything goes wrong, so the message is announced.
    const status = screen.getByRole('status')
    expect(status.textContent).toBe('')
    fireEvent.change(input, { target: { value: 'model.thing' } })
    await screen.findByRole('option', { name: /New tag/ })
    fireEvent.keyDown(input, { key: 'Enter' })
    await waitFor(() => expect(status.textContent).toContain('Only admins can write tags under “model”.'))
    expect(input.value).toBe('model.thing')
    expect(input.getAttribute('aria-invalid')).toBe('true')
  })

  it('opens on the first option with ArrowDown, ignores Enter mid-composition, and controls the list only while it shows', async () => {
    quiet()
    vi.spyOn(api, 'tagSearch').mockResolvedValue([
      { tag: 'model.category.chair', count: 14 },
      { tag: 'model.category.chaise', count: 2 },
    ])
    const apply = vi.spyOn(api, 'applyTags').mockResolvedValue({ items: [], hints: [] })
    wrap(<TagsSection node={file('f1', { tags: [] })} />)
    const input = screen.getByRole('combobox', { name: 'Add a tag' })
    expect(input.getAttribute('aria-controls')).toBeNull()
    fireEvent.change(input, { target: { value: 'cha' } })
    await screen.findByRole('option', { name: /chair/ })
    fireEvent.keyDown(input, { key: 'ArrowDown' })
    fireEvent.keyDown(input, { key: 'ArrowDown' })
    expect(screen.getAllByRole('option')[2]!.getAttribute('aria-selected')).toBe('true')
    fireEvent.keyDown(input, { key: 'Escape' })
    expect(screen.queryByRole('listbox')).toBeNull()
    expect(input.getAttribute('aria-controls')).toBeNull()

    fireEvent.keyDown(input, { key: 'ArrowDown' })
    const list = screen.getByRole('listbox')
    expect(input.getAttribute('aria-controls')).toBe(list.id)
    const first = within(list).getAllByRole('option')[0]!
    expect(first.getAttribute('aria-selected')).toBe('true')
    expect(input.getAttribute('aria-activedescendant')).toBe(first.id)

    fireEvent.keyDown(input, { key: 'Enter', isComposing: true })
    expect(apply).not.toHaveBeenCalled()
    fireEvent.keyDown(input, { key: 'Enter' })
    await waitFor(() => expect(apply).toHaveBeenCalledWith(['f1'], { add: ['model.category.chair'] }))
  })

  it('keeps "New tag" at the bottom while the names in use are still on their way', async () => {
    quiet()
    let answer: (v: { tag: string; count: number }[]) => void = () => {}
    vi.spyOn(api, 'tagSearch').mockImplementation(() => new Promise((res) => (answer = res)))
    wrap(<TagsSection node={file('f1', { tags: [] })} />)
    const input = screen.getByRole('combobox', { name: 'Add a tag' })
    fireEvent.change(input, { target: { value: 'cha' } })

    // Before the lookup answers: a quiet placeholder where the names will go, then "New tag".
    const list = screen.getByRole('listbox')
    expect(list.getAttribute('aria-busy')).toBe('true')
    expect(list.firstElementChild!.textContent).toBe('Looking for tags in use…')
    expect(within(list).getAllByRole('option').map((o) => o.textContent)).toEqual([expect.stringContaining('New tag')])

    await waitFor(() => expect(api.tagSearch).toHaveBeenCalled())
    await act(async () => answer([{ tag: 'model.category.chair', count: 14 }]))
    await screen.findByRole('option', { name: /chair/ })
    const opts = within(screen.getByRole('listbox')).getAllByRole('option')
    expect(opts.map((o) => o.textContent)).toEqual([expect.stringContaining('chair'), expect.stringContaining('New tag')])
    expect(screen.queryByText('Looking for tags in use…')).toBeNull()
    expect(screen.getByRole('listbox').getAttribute('aria-busy')).toBeNull()
  })

  it('heads every namespace group, A–Z, one-word properties included, plain labels last', () => {
    const node = file('f1', {
      role: 'viewer',
      can: { read: true, upload: false, write: false, delete: false, share: false, manage: false },
      tags: [tag('urgent'), tag('status:review'), tag('model.maker:Vitra', { inherited_from: { id: 'p', name: 'CBUS' } }), tag('model.size:2')],
    })
    wrap(<TagsSection node={node} />)
    expect([...document.querySelectorAll('.tag-group-h')].map((h) => h.textContent)).toEqual(['model', 'status', 'Other'])
    // Under its heading a one-word property reads as its value.
    const status = screen.getByRole('list', { name: 'Tags under status' })
    expect(status.textContent).toBe('review')
    expect(status.querySelector('.tag-sep')).toBeNull()
    // Own before inherited within a group.
    const model = within(screen.getByRole('list', { name: 'Tags under model' })).getAllByRole('link')
    expect(model.map((l) => l.getAttribute('aria-label'))).toEqual(['model.size:2', 'model.maker:Vitra, from cbus'])
  })

  it('shows tags but no input or remove buttons to a viewer', () => {
    const sugg = vi.spyOn(api, 'tagSuggestions')
    const node = file('f1', { role: 'viewer', can: { read: true, upload: false, write: false, delete: false, share: false, manage: false }, tags: [tag('status:done')] })
    wrap(<TagsSection node={node} />)
    expect(screen.getByRole('link', { name: /status:done/ })).toBeTruthy()
    expect(screen.queryByRole('combobox')).toBeNull()
    expect(screen.queryByRole('button', { name: /Remove tag/ })).toBeNull()
    expect(sugg).not.toHaveBeenCalled()
  })

  it('adds a suggested tag with one click', async () => {
    vi.spyOn(api, 'tagSuggestions').mockResolvedValue({ items: [{ tag: 'model.category.chair', support: 3, of: 5, from: 'folder' }] })
    const apply = vi.spyOn(api, 'applyTags').mockResolvedValue({ items: [{ id: 'f1', tags: [tag('model.category.chair')] }], hints: [] })
    wrap(<TagsSection node={file('f1', { tags: [] })} />)
    // Suggestions are asked for once the person goes to add a tag.
    fireEvent.focus(screen.getByRole('combobox', { name: 'Add a tag' }))
    const chip = await screen.findByRole('button', { name: /Add suggested tag model\.category\.chair/ })
    fireEvent.click(chip)
    await waitFor(() => expect(apply).toHaveBeenCalledWith(['f1'], { add: ['model.category.chair'] }))
  })
})

describe('TagsSection stays quiet', () => {
  afterEach(() => vi.restoreAllMocks())

  it('makes no tag requests when an untagged node is selected (no tags field means none)', async () => {
    const get = vi.spyOn(api, 'getTags').mockResolvedValue([])
    const sugg = vi.spyOn(api, 'tagSuggestions').mockResolvedValue({ items: [] })
    // As listed by the server: an untagged node has no `tags` field at all.
    const { rerender } = wrap(<TagsSection node={file('f1')} fromListing />)
    await act(async () => {
      await new Promise((r) => setTimeout(r, 20))
    })
    rerender(
      <QueryClientProvider client={new QueryClient()}>
        <MemoryRouter>
          <TagsSection node={file('f2')} fromListing />
        </MemoryRouter>
      </QueryClientProvider>,
    )
    await act(async () => {
      await new Promise((r) => setTimeout(r, 20))
    })
    expect(get).not.toHaveBeenCalled()
    expect(sugg).not.toHaveBeenCalled()
    // Going to add one asks for suggestions, once.
    fireEvent.focus(screen.getByRole('combobox', { name: 'Add a tag' }))
    await waitFor(() => expect(sugg).toHaveBeenCalledTimes(1))
    expect(get).not.toHaveBeenCalled()
  })

  it('follows the listing when it comes back with new tags', async () => {
    const get = vi.spyOn(api, 'getTags').mockResolvedValue([])
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
    const view = (n: DriveNode) => (
      <QueryClientProvider client={qc}>
        <MemoryRouter>
          <TagsSection node={n} fromListing />
        </MemoryRouter>
      </QueryClientProvider>
    )
    const { rerender } = render(view(file('f1')))
    expect(screen.queryByRole('link', { name: /status:done/ })).toBeNull()
    rerender(view(file('f1', { tags: [tag('status:done')] })))
    expect(await screen.findByRole('link', { name: /status:done/ })).toBeTruthy()
    expect(get).not.toHaveBeenCalled()
  })

  it('asks the server for the tags of a node that did not come from a listing (a shortcut’s original), and never caches it as untagged', async () => {
    const get = vi.spyOn(api, 'getTags').mockResolvedValue([tag('status:done')])
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
    wrap(<TagsSection node={file('target')} />, qc)
    expect(qc.getQueryData(['node-tags', 'target'])).toBeUndefined()
    expect(await screen.findByRole('link', { name: /status:done/ })).toBeTruthy()
    expect(get).toHaveBeenCalledTimes(1)
  })

  it('trusts a tags field wherever the node came from, an empty one included', async () => {
    const get = vi.spyOn(api, 'getTags').mockResolvedValue([])
    wrap(<TagsSection node={file('target', { tags: [tag('status:done')] })} />)
    expect(screen.getByRole('link', { name: /status:done/ })).toBeTruthy()
    await act(async () => {
      await new Promise((r) => setTimeout(r, 20))
    })
    expect(get).not.toHaveBeenCalled()
  })

  it('fetches the whole set when a listing shows the cap of 100 tags', async () => {
    const hundred = Array.from({ length: 100 }, (_, i) => tag(`t${String(i).padStart(3, '0')}`))
    const get = vi.spyOn(api, 'getTags').mockResolvedValue([...hundred, tag('zz.last')])
    wrap(<TagsSection node={file('f1', { tags: hundred })} fromListing />)
    expect(await screen.findByRole('link', { name: /zz\.last/ })).toBeTruthy()
    expect(get).toHaveBeenCalledTimes(1)
  })

  it('refreshes what is inside a folder after tagging it: everything below inherits', async () => {
    vi.spyOn(api, 'tagSearch').mockResolvedValue([])
    vi.spyOn(api, 'applyTags').mockResolvedValue({ items: [{ id: 'fold', tags: [tag('urgent')] }], hints: [] })
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
    const inv = vi.spyOn(qc, 'invalidateQueries')
    wrap(<TagsSection node={file('fold', { kind: 'folder', tags: [] })} fromListing />, qc)
    const input = screen.getByRole('combobox', { name: 'Add a tag' })
    fireEvent.change(input, { target: { value: 'urgent' } })
    await screen.findByRole('option', { name: /New tag/ })
    fireEvent.keyDown(input, { key: 'Enter' })
    await waitFor(() => expect(inv.mock.calls.map((c) => JSON.stringify(c[0]?.queryKey))).toContain(JSON.stringify(['children', 'fold'])))
    expect(inv.mock.calls.map((c) => JSON.stringify(c[0]?.queryKey))).toContain(JSON.stringify(['search']))
  })

  it('refreshes open filtered listings after a write, even with the live stream down', async () => {
    vi.spyOn(api, 'tagSearch').mockResolvedValue([])
    vi.spyOn(api, 'applyTags').mockResolvedValue({ items: [{ id: 'f1', tags: [tag('urgent')] }], hints: [] })
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
    const inv = vi.spyOn(qc, 'invalidateQueries')
    wrap(<TagsSection node={file('f1')} />, qc)
    const input = screen.getByRole('combobox', { name: 'Add a tag' })
    fireEvent.change(input, { target: { value: 'urgent' } })
    await screen.findByRole('option', { name: /New tag/ })
    fireEvent.keyDown(input, { key: 'Enter' })
    await waitFor(() => expect(inv.mock.calls.map((c) => JSON.stringify(c[0]?.queryKey))).toContain(JSON.stringify(['search'])))
    expect(inv.mock.calls.map((c) => JSON.stringify(c[0]?.queryKey))).toContain(JSON.stringify(['saved-searches', 'results']))
  })

  it('shows a capped autocomplete count as "1,000+", as the Tags page does', async () => {
    vi.spyOn(api, 'tagSearch').mockResolvedValue([{ tag: 'status', count: 1000, more: true }])
    wrap(<TagsSection node={file('f1', { tags: [] })} />)
    fireEvent.change(screen.getByRole('combobox', { name: 'Add a tag' }), { target: { value: 'sta' } })
    const opt = await screen.findByRole('option', { name: /status/ })
    expect(opt.querySelector('.tag-opt-n')!.textContent).toBe('1,000+')
  })
})

describe('TagChip', () => {
  it('links to the drive filtered by the tag, namespace muted and leaf strong', () => {
    wrap(<TagChip tag={tag('model.category.chair')} />)
    const link = screen.getByRole('link', { name: /model\.category\.chair/ })
    expect(link.getAttribute('href')).toBe('/?tag=model.category.chair')
    expect(link.querySelector('.tag-path')!.textContent).toContain('model')
    expect(link.querySelector('.tag-leaf')!.textContent).toBe('chair')
  })

  it('shows a property as a muted name and a strong value', () => {
    wrap(<TagChip tag={tag('maker:Herman Miller')} />)
    const link = screen.getByRole('link', { name: /maker:Herman Miller/ })
    expect(link.querySelector('.tag-path')!.textContent).toContain('maker')
    expect(link.querySelector('.tag-val')!.textContent).toBe('Herman Miller')
  })
})

describe('TagDialog', () => {
  afterEach(() => vi.restoreAllMocks())

  it('adds and removes tags across a selection in one request', async () => {
    vi.spyOn(api, 'tagSearch').mockResolvedValue([])
    const apply = vi.spyOn(api, 'applyTags').mockResolvedValue({ items: [], hints: [] })
    const onClose = vi.fn()
    const nodes = [file('a', { tags: [tag('status:draft')] }), file('b', { tags: [tag('status:draft'), tag('urgent')] })]
    wrap(<TagDialog ids={['a', 'b']} nodes={nodes} onClose={onClose} />)

    const input = screen.getByRole('combobox', { name: 'Add a tag' })
    fireEvent.change(input, { target: { value: 'review' } })
    await screen.findByRole('option', { name: /New tag/ })
    fireEvent.keyDown(input, { key: 'Enter' })
    expect(await screen.findByText('review')).toBeTruthy()

    // Tags already on the items, with how many carry each; one is marked for removal.
    const draft = screen.getByRole('checkbox', { name: /status:draft/ })
    expect(draft.closest('label')!.textContent).toContain('2 of 2')
    fireEvent.click(draft)

    fireEvent.click(screen.getByRole('button', { name: 'Apply' }))
    await waitFor(() => expect(apply).toHaveBeenCalledWith(['a', 'b'], { add: ['review'], remove: ['status:draft'] }))
    await waitFor(() => expect(onClose).toHaveBeenCalled())
  })

  it('shows a tag on only some items as mixed, and cycles it: on all, off all, back to as is', async () => {
    const apply = vi.spyOn(api, 'applyTags').mockResolvedValue({ items: [], hints: [] })
    const nodes = [file('a', { tags: [tag('status:draft')] }), file('b', { tags: [tag('status:draft'), tag('urgent')] })]
    wrap(<TagDialog ids={['a', 'b']} nodes={nodes} onClose={() => {}} />)

    const all = screen.getByRole('checkbox', { name: /status:draft/ }) as HTMLInputElement
    expect(all.checked).toBe(true)
    expect(all.indeterminate).toBe(false)

    const some = screen.getByRole('checkbox', { name: /urgent/ }) as HTMLInputElement
    expect(some.closest('label')!.textContent).toContain('1 of 2')
    const state = () => [some.checked, some.indeterminate, some.getAttribute('aria-checked')]
    expect(state()).toEqual([false, true, 'mixed'])
    const btn = screen.getByRole('button', { name: 'Apply' }) as HTMLButtonElement
    expect(btn.disabled).toBe(true)

    fireEvent.click(some)
    expect(state()).toEqual([true, false, 'true'])
    fireEvent.click(some)
    expect(state()).toEqual([false, false, 'false'])
    expect(some.closest('label')!.className).toContain('is-off')
    fireEvent.click(some)
    expect(state()).toEqual([false, true, 'mixed'])
    expect(btn.disabled).toBe(true)

    // On all goes out as an add.
    fireEvent.click(some)
    fireEvent.click(btn)
    await waitFor(() => expect(apply).toHaveBeenCalledWith(['a', 'b'], { add: ['urgent'] }))
  })

  it('refreshes open filtered listings after applying', async () => {
    vi.spyOn(api, 'tagSearch').mockResolvedValue([])
    vi.spyOn(api, 'applyTags').mockResolvedValue({ items: [], hints: [] })
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
    const inv = vi.spyOn(qc, 'invalidateQueries')
    wrap(<TagDialog ids={['a']} nodes={[file('a')]} onClose={() => {}} />, qc)
    const input = screen.getByRole('combobox', { name: 'Add a tag' })
    fireEvent.change(input, { target: { value: 'review' } })
    await screen.findByRole('option', { name: /New tag/ })
    fireEvent.keyDown(input, { key: 'Enter' })
    fireEvent.click(await screen.findByRole('button', { name: 'Apply' }))
    await waitFor(() => expect(inv.mock.calls.map((c) => JSON.stringify(c[0]?.queryKey))).toContain(JSON.stringify(['search'])))
    expect(inv.mock.calls.map((c) => JSON.stringify(c[0]?.queryKey))).toContain(JSON.stringify(['saved-searches', 'results']))
  })

  it('refuses more than the server takes in one request, before sending anything', async () => {
    vi.spyOn(api, 'tagSearch').mockResolvedValue([])
    const apply = vi.spyOn(api, 'applyTags')
    const ids = Array.from({ length: MAX_APPLY + 1 }, (_, i) => `n${i}`)
    wrap(<TagDialog ids={ids} onClose={() => {}} />)
    expect(screen.getByRole('alert').textContent).toContain('up to 500 items at once, and 501 are selected')
    const input = screen.getByRole('combobox', { name: 'Add a tag' })
    fireEvent.change(input, { target: { value: 'review' } })
    await screen.findByRole('option', { name: /New tag/ })
    fireEvent.keyDown(input, { key: 'Enter' })
    await screen.findByText('review')
    const btn = screen.getByRole('button', { name: 'Apply' }) as HTMLButtonElement
    expect(btn.disabled).toBe(true)
    fireEvent.click(btn)
    expect(apply).not.toHaveBeenCalled()
  })
})
