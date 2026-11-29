import { afterEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { MemoryRouter, Route, Routes, useLocation } from 'react-router'
import { api } from '../api/client'
import type { Me, ServiceAccount, TagNode, TagRule } from '../api/types'
import { SessionProvider, type Session } from '../lib/session'
import { TagsPage } from './TagsPage'

const lockRule: TagRule = { prefix: 'model', write: 'admins', service_id: null, single: false, description: 'Set by the asset pipeline' }

const tree: Record<string, TagNode[]> = {
  '': [
    { name: 'model', segment: 'model', count: 40, has_children: true, has_values: false, rule: lockRule },
    { name: 'status', segment: 'status', count: 1000, more: true, has_children: false, has_values: true },
  ],
  model: [
    { name: 'model.constructor', segment: 'constructor', count: 12, has_children: true, has_values: true, rule: lockRule },
    { name: 'model.category', segment: 'category', count: 30, has_children: false, has_values: false, rule: lockRule },
  ],
  'model.constructor': [{ name: 'model.constructor.legacy', segment: 'legacy', count: 2, has_children: false, has_values: false, rule: lockRule }],
}

const farm = { id: 'svc1', name: 'Render farm', kind: 'service' } as unknown as ServiceAccount

function session(role: 'admin' | 'member'): Session {
  return { me: { root_id: 'root', user: { id: 'u1', name: 'Ada', base_role: role } } as unknown as Me, config: {}, signOut: async () => {} } as unknown as Session
}

function Where() {
  const l = useLocation()
  return <output data-testid="where">{l.pathname + l.search}</output>
}

function mockApi() {
  const treeSpy = vi.spyOn(api, 'tagTree').mockImplementation(async (prefix: string) => ({ items: tree[prefix] ?? [] }))
  vi.spyOn(api, 'tagRules').mockResolvedValue({ items: [lockRule] })
  vi.spyOn(api, 'tagValues').mockImplementation(async (name: string, q?: string) => ({
    name,
    numeric: false,
    values: ['done', 'draft', 'review', 'blocked', 'archived', 'held']
      .map((value, i) => ({ value, count: 10 - i }))
      .filter((v) => !q || v.value.includes(q.toLowerCase())),
  }))
  vi.spyOn(api, 'tagSearch').mockImplementation(async (q: string) => (q === 'status' ? [{ tag: 'status', count: 1000, more: true }] : []))
  return treeSpy
}

function renderPage(role: 'admin' | 'member' = 'member') {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  render(
    <QueryClientProvider client={qc}>
      <SessionProvider value={session(role)}>
        <MemoryRouter initialEntries={['/tags']}>
          <Routes>
            <Route path="/tags" element={<TagsPage />} />
            <Route path="*" element={<Where />} />
          </Routes>
        </MemoryRouter>
      </SessionProvider>
    </QueryClientProvider>,
  )
}

const item = (name: string) => screen.getByRole('treeitem', { name: new RegExp(`^${name.replace(/\./g, '\\.')},`) })

describe('TagsPage', () => {
  afterEach(() => vi.restoreAllMocks())

  it('shows the vocabulary as a tree that expands and collapses from the keyboard', async () => {
    mockApi()
    renderPage()
    const tree = await screen.findByRole('tree', { name: 'Tags' })
    // Top-level names are sections, open from the start.
    const model = await within(tree).findByRole('treeitem', { name: /^model,/ })
    await waitFor(() => expect(model.getAttribute('aria-expanded')).toBe('true'))
    const ctor = await within(tree).findByRole('treeitem', { name: /^model\.constructor,/ })
    expect(ctor.getAttribute('aria-level')).toBe('2')
    expect(ctor.getAttribute('aria-expanded')).toBe('false')
    // Segment shown, full name as the tooltip; a click opens the drive filtered by it.
    const link = within(ctor).getByRole('link', { name: 'constructor' })
    expect(link.getAttribute('title')).toBe('model.constructor')
    expect(link.getAttribute('href')).toBe('/?tag=model.constructor')
    // "at least" counts read as 1,000+.
    expect(within(item('status')).getByText('1,000+')).toBeTruthy()
    // The rule's lock sits on the name it is set on, not on every name below.
    expect(within(model).getAllByText('Set by the asset pipeline')).toHaveLength(1)

    ctor.focus()
    fireEvent.keyDown(ctor, { key: 'ArrowRight' })
    await waitFor(() => expect(ctor.getAttribute('aria-expanded')).toBe('true'))
    const legacy = await within(ctor).findByRole('treeitem', { name: /^model\.constructor\.legacy,/ })
    fireEvent.keyDown(ctor, { key: 'ArrowRight' })
    expect(document.activeElement).toBe(legacy)
    fireEvent.keyDown(legacy, { key: 'ArrowLeft' })
    expect(document.activeElement).toBe(ctor)
    fireEvent.keyDown(ctor, { key: 'ArrowLeft' })
    expect(ctor.getAttribute('aria-expanded')).toBe('false')
    fireEvent.keyDown(ctor, { key: 'ArrowDown' })
    expect(document.activeElement).toBe(item('model.category'))
    fireEvent.keyDown(document.activeElement!, { key: 'Enter' })
    expect(screen.getByTestId('where').textContent).toBe('/?tag=model.category')
  })

  it('opens a property’s top values as chips that filter the drive', async () => {
    mockApi()
    renderPage()
    const status = await screen.findByRole('treeitem', { name: /^status,/ })
    fireEvent.click(within(status).getByRole('button', { name: 'Show values of status' }))
    const values = await within(status).findByRole('list', { name: 'Values of status' })
    const chips = within(values).getAllByRole('link')
    expect(chips).toHaveLength(5)
    expect(chips[0]!.getAttribute('href')).toBe('/?tag=status%3Adone')
    expect(within(status).getByText('and 1 more')).toBeTruthy()
  })

  it('switches to flat matches while searching', async () => {
    mockApi()
    renderPage()
    await screen.findByRole('tree', { name: 'Tags' })
    fireEvent.change(screen.getByRole('searchbox', { name: 'Find a tag' }), { target: { value: 'status' } })
    const matches = await screen.findByRole('list', { name: 'Matching tags' })
    expect(screen.queryByRole('tree')).toBeNull()
    expect(within(matches).getByRole('link', { name: /status/ }).getAttribute('href')).toBe('/?tag=status')
    expect(within(matches).getByText('1,000+')).toBeTruthy()
  })

  it('says how to start when there are no tags', async () => {
    vi.spyOn(api, 'tagTree').mockResolvedValue({ items: [] })
    vi.spyOn(api, 'tagRules').mockResolvedValue({ items: [] })
    renderPage()
    expect(await screen.findByText('No tags yet')).toBeTruthy()
    expect(screen.getByText(/Add one from any file’s details panel/)).toBeTruthy()
  })

  it('gives people who are not admins no actions', async () => {
    mockApi()
    renderPage('member')
    await screen.findByRole('treeitem', { name: /^model\.constructor,/ })
    expect(screen.queryByRole('button', { name: /^Actions for/ })).toBeNull()
    expect(screen.queryByRole('button', { name: 'Add rule' })).toBeNull()
    expect(screen.queryByRole('button', { name: /^Edit rule/ })).toBeNull()
    // The rules themselves are readable by anyone.
    expect(within(screen.getByRole('region', { name: 'Rules' })).getByText('Only admins can write')).toBeTruthy()
  })

  it('renames a name with a preview, then refreshes the tree', async () => {
    const treeSpy = mockApi()
    const rename = vi.spyOn(api, 'renameTag').mockResolvedValue({ changed: 14 })
    renderPage('admin')
    const ctor = await screen.findByRole('treeitem', { name: /^model\.constructor,/ })
    fireEvent.click(within(ctor).getByRole('button', { name: 'Actions for model.constructor' }))
    fireEvent.click(await screen.findByRole('menuitem', { name: 'Rename…' }))
    const dialog = await screen.findByRole('dialog', { name: /Rename/ })
    const input = within(dialog).getByLabelText('New name')
    fireEvent.change(input, { target: { value: 'model.maker' } })
    await waitFor(() => expect(within(dialog).getByTestId('rename-preview').textContent).toBe('model.constructor and 1 tag below it → model.maker'))
    expect(within(dialog).queryByText(/merges into/)).toBeNull()

    // Onto a name in use (an exact lookup of its level): the merge is spelled out.
    fireEvent.change(input, { target: { value: 'model.category' } })
    expect(await within(dialog).findByText(/merges into the existing tag/)).toBeTruthy()
    // Below itself is refused before it reaches the server.
    fireEvent.change(input, { target: { value: 'model.constructor.x' } })
    expect(await within(dialog).findByText(/below itself/)).toBeTruthy()
    expect(within(dialog).getByText(/including files you can’t open/)).toBeTruthy()

    fireEvent.change(input, { target: { value: 'model.maker' } })
    const button = within(dialog).getByRole('button', { name: 'Rename' }) as HTMLButtonElement
    await waitFor(() => expect(button.disabled).toBe(false))
    const calls = treeSpy.mock.calls.length
    fireEvent.click(button)
    await waitFor(() => expect(rename).toHaveBeenCalledWith({ from: 'model.constructor', to: 'model.maker' }))
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    await waitFor(() => expect(treeSpy.mock.calls.length).toBeGreaterThan(calls))
  })

  it('waits for the merge check before it can submit, then asks before merging', async () => {
    mockApi()
    const rename = vi.spyOn(api, 'renameTag').mockResolvedValue({ changed: 12 })
    renderPage('admin')
    const ctor = await screen.findByRole('treeitem', { name: /^model\.constructor,/ })
    fireEvent.click(within(ctor).getByRole('button', { name: 'Actions for model.constructor' }))
    fireEvent.click(await screen.findByRole('menuitem', { name: 'Rename…' }))
    const dialog = await screen.findByRole('dialog', { name: /Rename/ })
    const input = within(dialog).getByLabelText('New name')
    const form = input.closest('form')!
    const button = within(dialog).getByRole('button', { name: 'Rename' }) as HTMLButtonElement

    fireEvent.change(input, { target: { value: 'model.category' } })
    // The check hasn't answered for this text: Enter does nothing.
    expect(within(dialog).getByText(/Checking whether model\.category is in use/)).toBeTruthy()
    expect(button.disabled).toBe(true)
    fireEvent.submit(form)
    expect(rename).not.toHaveBeenCalled()

    // It answers that the target exists: the warning shows and the merge needs a yes.
    expect(await within(dialog).findByText(/merges into the existing tag/)).toBeTruthy()
    expect(within(dialog).queryByText(/Checking whether/)).toBeNull()
    expect(button.disabled).toBe(true)
    fireEvent.submit(form)
    expect(rename).not.toHaveBeenCalled()
    fireEvent.click(within(dialog).getByRole('checkbox', { name: 'Merge into model.category' }))
    expect(button.disabled).toBe(false)
    fireEvent.click(button)
    await waitFor(() => expect(rename).toHaveBeenCalledWith({ from: 'model.constructor', to: 'model.category' }))
  })

  it('says when names already exist under the target', async () => {
    const treeSpy = mockApi()
    treeSpy.mockImplementation(async (prefix: string) => ({
      items: prefix === 'model.maker' ? [{ name: 'model.maker.old', segment: 'old', count: 1, has_children: false, has_values: false }] : (tree[prefix] ?? []),
    }))
    renderPage('admin')
    const ctor = await screen.findByRole('treeitem', { name: /^model\.constructor,/ })
    fireEvent.click(within(ctor).getByRole('button', { name: 'Actions for model.constructor' }))
    fireEvent.click(await screen.findByRole('menuitem', { name: 'Rename…' }))
    const dialog = await screen.findByRole('dialog', { name: /Rename/ })
    fireEvent.change(within(dialog).getByLabelText('New name'), { target: { value: 'model.maker' } })
    expect(await within(dialog).findByText('Names that already exist under model.maker will be merged.')).toBeTruthy()
    expect(within(dialog).queryByText(/merges into the existing tag/)).toBeNull()
    expect(within(dialog).getByRole('checkbox', { name: 'Merge into model.maker' })).toBeTruthy()
    expect((within(dialog).getByRole('button', { name: 'Rename' }) as HTMLButtonElement).disabled).toBe(true)
  })

  it('says a rule set on the renamed name stays where it is', async () => {
    mockApi()
    renderPage('admin')
    const model = await screen.findByRole('treeitem', { name: /^model,/ })
    fireEvent.click(within(model).getAllByRole('button', { name: 'Actions for model' })[0]!)
    fireEvent.click(await screen.findByRole('menuitem', { name: 'Rename…' }))
    const dialog = await screen.findByRole('dialog', { name: /Rename/ })
    fireEvent.change(within(dialog).getByLabelText('New name'), { target: { value: 'asset' } })
    expect(await within(dialog).findByText(/Rules for model are not moved/)).toBeTruthy()
    expect(within(dialog).getByRole('button', { name: 'See the rules' })).toBeTruthy()
  })

  it('asks for 500 names a level, says when a level is cut there, and marks the preview count as partial', async () => {
    const many: TagNode[] = Array.from({ length: 500 }, (_, i) => ({ name: `big.n${i}`, segment: `n${i}`, count: 1, has_children: false, has_values: false }))
    const treeSpy = vi
      .spyOn(api, 'tagTree')
      .mockImplementation(async (prefix: string) => ({
        items: prefix === '' ? [{ name: 'big', segment: 'big', count: 600, has_children: true, has_values: false }] : prefix === 'big' ? many : [],
      }))
    vi.spyOn(api, 'tagRules').mockResolvedValue({ items: [] })
    renderPage('admin')
    expect(await screen.findByText('Showing the first 500. Search to find the rest.')).toBeTruthy()
    expect(treeSpy).toHaveBeenCalledWith('big', undefined, expect.anything(), 500)

    const big = screen.getByRole('treeitem', { name: /^big,/ })
    fireEvent.click(within(big).getByRole('button', { name: 'Actions for big' }))
    fireEvent.click(await screen.findByRole('menuitem', { name: 'Rename…' }))
    const dialog = await screen.findByRole('dialog', { name: /Rename/ })
    fireEvent.change(within(dialog).getByLabelText('New name'), { target: { value: 'large' } })
    await waitFor(() => expect(within(dialog).getByTestId('rename-preview').textContent).toBe('big and 500+ tags below it → large'))
  })

  it('renames one value of a property', async () => {
    mockApi()
    const rename = vi.spyOn(api, 'renameTag').mockResolvedValue({ changed: 3 })
    renderPage('admin')
    const status = await screen.findByRole('treeitem', { name: /^status,/ })
    fireEvent.click(within(status).getByRole('button', { name: 'Actions for status' }))
    fireEvent.click(await screen.findByRole('menuitem', { name: 'Rename…' }))
    const dialog = await screen.findByRole('dialog', { name: /Rename/ })
    fireEvent.click(await within(dialog).findByRole('radio', { name: 'One value' }))
    fireEvent.change(within(dialog).getByLabelText('Value'), { target: { value: 'draft' } })
    fireEvent.change(within(dialog).getByLabelText('New value'), { target: { value: 'done' } })
    expect(await within(dialog).findByText(/merges into the existing value/)).toBeTruthy()
    fireEvent.change(within(dialog).getByLabelText('New value'), { target: { value: 'Draft' } })
    expect(await within(dialog).findByText(/Only the spelling changes/)).toBeTruthy()
    fireEvent.click(within(dialog).getByRole('button', { name: 'Rename' }))
    await waitFor(() => expect(rename).toHaveBeenCalledWith({ name: 'status', from_value: 'draft', to_value: 'Draft' }))
  })

  it('deletes after confirming with the count', async () => {
    mockApi()
    const del = vi.spyOn(api, 'deleteTag').mockResolvedValue({ changed: 12 })
    renderPage('admin')
    const ctor = await screen.findByRole('treeitem', { name: /^model\.constructor,/ })
    fireEvent.click(within(ctor).getByRole('button', { name: 'Actions for model.constructor' }))
    fireEvent.click(await screen.findByRole('menuitem', { name: 'Delete…' }))
    const dialog = await screen.findByRole('dialog', { name: /Delete/ })
    expect(within(dialog).getByText(/12 items carry it/)).toBeTruthy()
    fireEvent.click(within(dialog).getByRole('button', { name: 'Delete tag' }))
    await waitFor(() => expect(del).toHaveBeenCalledWith({ name: 'model.constructor' }))
  })

  it('puts a rule from the rule editor', async () => {
    mockApi()
    vi.spyOn(api, 'adminServices').mockResolvedValue({ items: [farm] })
    const put = vi.spyOn(api, 'putTagRule').mockImplementation(async (r) => ({ ...lockRule, ...r, service_id: r.service_id ?? null }))
    renderPage('admin')
    const rules = await screen.findByRole('region', { name: 'Rules' })
    fireEvent.click(within(rules).getByRole('button', { name: 'Add rule' }))
    const dialog = await screen.findByRole('dialog', { name: 'New rule' })
    fireEvent.change(within(dialog).getByLabelText('Applies to'), { target: { value: 'Asset.Pipeline' } })
    fireEvent.click(within(dialog).getByRole('radio', { name: 'A service account' }))
    const picker = await within(dialog).findByLabelText('Service account')
    await within(dialog).findByRole('option', { name: 'Render farm' })
    fireEvent.change(picker, { target: { value: 'svc1' } })
    fireEvent.click(within(dialog).getByRole('switch', { name: /One value only/ }))
    fireEvent.change(within(dialog).getByLabelText('Description'), { target: { value: 'Written by the pipeline' } })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Save rule' }))
    await waitFor(() =>
      expect(put).toHaveBeenCalledWith({ prefix: 'asset.pipeline', write: 'service', service_id: 'svc1', single: true, description: 'Written by the pipeline' }),
    )
  })

  it('edits a rule from a row, keeping its prefix', async () => {
    mockApi()
    const put = vi.spyOn(api, 'putTagRule').mockImplementation(async (r) => ({ ...lockRule, ...r, service_id: null }))
    renderPage('admin')
    const model = await screen.findByRole('treeitem', { name: /^model,/ })
    fireEvent.click(within(model).getAllByRole('button', { name: 'Actions for model' })[0]!)
    fireEvent.click(await screen.findByRole('menuitem', { name: 'Rule…' }))
    const dialog = await screen.findByRole('dialog', { name: 'Rule for model' })
    expect((within(dialog).getByLabelText('Applies to') as HTMLInputElement).readOnly).toBe(true)
    fireEvent.click(within(dialog).getByRole('radio', { name: 'Anyone' }))
    fireEvent.click(within(dialog).getByRole('button', { name: 'Save rule' }))
    await waitFor(() => expect(put).toHaveBeenCalledWith({ prefix: 'model', write: 'anyone', service_id: null, single: false, description: 'Set by the asset pipeline' }))
  })
})
