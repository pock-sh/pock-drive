import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { createRef } from 'react'
import { MemoryRouter, Route, Routes, useLocation } from 'react-router'
import { api, type SearchQuery } from '../api/client'
import type { DriveNode, Me, SearchHit } from '../api/types'
import { announceOpen } from '../lib/popovers'
import { addRecent } from '../lib/search'
import { CONTENT_DELAY, NAMES_DELAY } from '../lib/searchRows'
import { SessionProvider, type Session } from '../lib/session'
import { visitsApi, type VisitedNode } from '../lib/visits'
import { SearchBox } from './SearchBox'

function node(id: string, name: string, kind: 'file' | 'folder' = 'file'): DriveNode {
  return {
    id,
    parent_id: 'p1',
    kind,
    name,
    size: 10,
    mime: kind === 'file' ? 'application/pdf' : '',
    restricted: false,
    created_at: '2026-10-01T00:00:00Z',
    updated_at: '2026-10-20T00:00:00Z',
    created_by: null,
    current_version: null,
    role: 'editor',
    can: { read: true, upload: true, write: true, delete: true, share: false, manage: false },
    uri: '',
    thumbnail: false,
    indexed: 'none',
    trashed_at: null,
  }
}

const path = [
  { id: 'root', name: 'Drive' },
  { id: 'p1', name: 'Projects' },
]
const hit = (n: DriveNode, extra: Partial<SearchHit> = {}): SearchHit => ({ node: n, score: 1, match: 'keyword', snippets: [], location: { id: 'p1', name: 'Projects' }, path, ...extra })

const session = { me: { root_id: 'root', user: { id: 'u1', name: 'Ada', base_role: 'member' } } as unknown as Me, config: {}, signOut: async () => {} } as unknown as Session

function Where() {
  const l = useLocation()
  return <output data-testid="where">{l.pathname + l.search}</output>
}

function renderBox(at = '/') {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  const ref = createRef<HTMLInputElement>()
  render(
    <QueryClientProvider client={qc}>
      <SessionProvider value={session}>
        <MemoryRouter initialEntries={[at]}>
          <SearchBox inputRef={ref} />
          <Routes>
            <Route path="*" element={<Where />} />
          </Routes>
        </MemoryRouter>
      </SessionProvider>
    </QueryClientProvider>,
  )
  return screen.getByRole('combobox')
}

const where = () => screen.getByTestId('where').textContent
const optionNames = () => screen.getAllByRole('option').map((o) => o.querySelector('.sq-name')?.textContent ?? o.textContent)

const tower = node('t', 'Avengers Tower', 'folder')
const plans = node('b', 'Plans', 'folder')
const level3 = node('a', 'Level 3 plan.pdf')
const manifest = node('m', 'project.manifest.json')

describe('SearchBox', () => {
  let calls: SearchQuery[]
  let names: SearchHit[]
  let inside: SearchHit[]
  let visits: VisitedNode[]
  beforeEach(() => {
    localStorage.clear()
    calls = []
    names = [hit(level3), hit(plans)]
    inside = []
    visits = []
    vi.spyOn(api, 'search').mockImplementation(async (query) => {
      calls.push(query)
      const q = (query.q ?? '').toLowerCase()
      if (query.lite) return { semantic: true, items: inside }
      return { semantic: false, items: names.filter((h) => h.node.name.toLowerCase().includes(q)) }
    })
    vi.spyOn(api, 'searchOpened').mockResolvedValue(undefined)
    vi.spyOn(api, 'pins').mockResolvedValue({ items: [] } as never)
    vi.spyOn(visitsApi, 'list').mockImplementation(async () => ({ items: visits, paused: false }))
    vi.spyOn(api, 'node').mockResolvedValue({ node: { ...node('f1', 'Site'), kind: 'folder' }, path: [] })
  })
  afterEach(() => {
    vi.useRealTimers()
    vi.restoreAllMocks()
  })

  it('groups matching names into Folders and Files, each row with its path, as a listbox', async () => {
    const box = renderBox()
    fireEvent.focus(box)
    fireEvent.change(box, { target: { value: 'plan' } })
    await waitFor(() => expect(screen.getAllByRole('option')).toHaveLength(3))
    expect(calls[0]).toEqual(expect.objectContaining({ q: 'plan', quick: 1 }))
    expect(within(screen.getByRole('group', { name: 'Folders' })).getByRole('option').textContent).toContain('Plans')
    expect(within(screen.getByRole('group', { name: 'Files' })).getByRole('option').textContent).toContain('Drive › Projects')
    const options = screen.getAllByRole('option')
    expect(options[2]!.textContent).toContain('Search everything for “plan”')
    expect(box.getAttribute('aria-expanded')).toBe('true')
    expect(options[1]!.querySelector('mark')!.textContent).toBe('plan')
  })

  it('pre-selects the folder whose name was typed: Enter opens it, ⇧Enter searches everything', async () => {
    names = [hit(manifest, { name_match: 'contains' }), hit(tower, { name_match: 'exact' })]
    const box = renderBox()
    fireEvent.focus(box)
    fireEvent.change(box, { target: { value: 'avengers tower' } })
    await waitFor(() => expect(box.getAttribute('aria-activedescendant')).toBe(screen.getAllByRole('option')[0]!.id))
    expect(screen.getAllByRole('option')[0]!.textContent).toContain('Avengers Tower')
    expect(screen.getAllByRole('status').map((s) => s.textContent)).toContain('1 folder. Enter opens Avengers Tower.')
    fireEvent.keyDown(box, { key: 'Enter', shiftKey: true })
    expect(where()).toBe('/search?q=avengers+tower')
    fireEvent.focus(box)
    fireEvent.change(box, { target: { value: 'avengers tower' } })
    await waitFor(() => expect(box.getAttribute('aria-activedescendant')).toBe(screen.getAllByRole('option')[0]!.id))
    fireEvent.keyDown(box, { key: 'Enter' })
    expect(where()).toBe('/f/t')
    expect(api.searchOpened).toHaveBeenCalledWith({ q: 'avengers tower', node_id: 't', rank: 1, section: 'folders', surface: 'box' })
  })

  it('↓/↑ move from the pre-selected row; files open previewed in their folder', async () => {
    const box = renderBox()
    fireEvent.focus(box)
    fireEvent.change(box, { target: { value: 'plan' } })
    // "Plans" starts with "plan": pre-selected.
    await waitFor(() => expect(screen.getAllByRole('option')[0]!.getAttribute('aria-selected')).toBe('true'))
    fireEvent.keyDown(box, { key: 'ArrowDown' })
    const file = screen.getAllByRole('option')[1]!
    expect(box.getAttribute('aria-activedescendant')).toBe(file.id)
    fireEvent.keyDown(box, { key: 'Enter' })
    expect(where()).toBe('/f/p1?preview=a')
  })

  it('Enter before the names arrive searches everything (never a stale pre-selection)', async () => {
    const box = renderBox()
    fireEvent.focus(box)
    fireEvent.change(box, { target: { value: 'level 3' } })
    fireEvent.keyDown(box, { key: 'Enter' })
    expect(where()).toBe('/search?q=level+3')
    fireEvent.blur(box)
    fireEvent.change(box, { target: { value: '' } })
    fireEvent.focus(box)
    await waitFor(() => expect(optionNames()).toEqual(['level 3']))
  })

  it('looks inside files once typing pauses, showing snippets, without repeating a name row', async () => {
    names = [hit(tower, { name_match: 'exact' })]
    inside = [hit(tower), hit(manifest, { snippets: [{ text: 'Avengers Tower is a 32-storey tower', locator: null }] })]
    const box = renderBox()
    fireEvent.focus(box)
    fireEvent.change(box, { target: { value: 'avengers tower' } })
    const group = await screen.findByRole('group', { name: 'Inside files' })
    expect(within(group).getAllByRole('option')).toHaveLength(1)
    expect(within(group).getByRole('option').textContent).toContain('32-storey')
    expect(calls.find((c) => c.lite)).toEqual(expect.objectContaining({ q: 'avengers tower', lite: 1 }))
  })

  it('promises a search by meaning only while meaning search works', async () => {
    vi.spyOn(api, 'config').mockResolvedValue({ auth_mode: 'dev', public_base_url: '', embedder: true })
    let semantic = true
    vi.spyOn(api, 'search').mockImplementation(async (query) => ({ semantic: query.lite ? semantic : false, items: [] }))
    const box = renderBox()
    fireEvent.focus(box)
    fireEvent.change(box, { target: { value: 'qzxv' } })
    expect(await screen.findByText('Nothing named “qzxv”. Press Enter to search inside files and by meaning.')).toBeTruthy()
    // The embedder is configured but not answering: keyword matches only.
    semantic = false
    fireEvent.change(box, { target: { value: 'qzxvw' } })
    expect(await screen.findByText('Nothing named “qzxvw”. Press Enter to search inside files.')).toBeTruthy()
  })

  it('meets its budget: names asked 120 ms after typing pauses, contents at 250 ms, each keystroke starting over', async () => {
    vi.useFakeTimers()
    const box = renderBox()
    fireEvent.focus(box)
    fireEvent.change(box, { target: { value: 'pl' } })
    await act(async () => vi.advanceTimersByTime(NAMES_DELAY - 20))
    fireEvent.change(box, { target: { value: 'plan' } })
    await act(async () => vi.advanceTimersByTime(NAMES_DELAY - 1))
    expect(calls).toHaveLength(0)
    await act(async () => vi.advanceTimersByTime(1))
    expect(calls).toEqual([expect.objectContaining({ q: 'plan', quick: 1 })])
    await act(async () => vi.advanceTimersByTime(CONTENT_DELAY - NAMES_DELAY - 1))
    expect(calls.filter((c) => c.lite)).toHaveLength(0)
    await act(async () => vi.advanceTimersByTime(1))
    expect(calls.filter((c) => c.lite)).toEqual([expect.objectContaining({ q: 'plan', lite: 1 })])
    // Two characters: names only, never contents.
    fireEvent.change(box, { target: { value: 'pl' } })
    await act(async () => vi.advanceTimersByTime(CONTENT_DELAY * 2))
    expect(calls.filter((c) => c.lite && c.q === 'pl')).toHaveLength(0)
  })

  it('what you opened shows before typing, privately, with Pause and Clear; it matches by name at once', async () => {
    visits = [{ ...tower, path: [{ id: 'root', name: 'Drive' }], visited_at: '2026-11-20T00:00:00Z', visits: 3, frecency: 3 }]
    const pause = vi.spyOn(visitsApi, 'pause').mockResolvedValue(undefined)
    const forget = vi.spyOn(visitsApi, 'forget').mockResolvedValue(undefined)
    const box = renderBox()
    fireEvent.focus(box)
    const group = await screen.findByRole('group', { name: 'Recently opened' })
    expect(within(group).getByRole('option').textContent).toContain('Avengers Tower')
    expect(screen.getByText('Only you see this')).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'Pause' }))
    await waitFor(() => expect(pause).toHaveBeenCalledWith(true))
    // Clearing can't be undone: it asks first, as the Recent page does.
    fireEvent.click(screen.getByRole('button', { name: /Clear history/ }))
    expect(forget).not.toHaveBeenCalled()
    expect(screen.getByText(/Clear everything you opened\?/)).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'Keep' }))
    expect(forget).not.toHaveBeenCalled()
    fireEvent.click(screen.getByRole('button', { name: /Clear history/ }))
    fireEvent.click(screen.getByRole('button', { name: 'Clear' }))
    await waitFor(() => expect(forget).toHaveBeenCalledWith())
    // Typing: your own item that starts with the words shows before the server answers.
    names = []
    fireEvent.change(box, { target: { value: 'aven' } })
    expect(within(screen.getByRole('group', { name: 'Folders' })).getByRole('option').textContent).toContain('Avengers Tower')
    expect(calls).toHaveLength(0)
  })

  it('asks for what you opened when the box opens, not when the page loads', async () => {
    const box = renderBox()
    await new Promise((r) => setTimeout(r, 20))
    expect(visitsApi.list).not.toHaveBeenCalled()
    fireEvent.focus(box)
    await waitFor(() => expect(visitsApi.list).toHaveBeenCalledTimes(1))
  })

  it('one top-bar popover at a time: the list says it opened, and closes when the bell opens', async () => {
    const heard: string[] = []
    const on = (e: Event) => heard.push((e as CustomEvent<string>).detail)
    window.addEventListener('drive:popover-open', on)
    const box = renderBox()
    fireEvent.focus(box)
    fireEvent.change(box, { target: { value: 'plan' } })
    await screen.findAllByRole('option')
    expect(heard).toContain('search')
    act(() => announceOpen('bell'))
    await waitFor(() => expect(screen.queryByRole('listbox')).toBeNull())
    expect((box as HTMLInputElement).value).toBe('plan')
    window.removeEventListener('drive:popover-open', on)
  })

  it('Esc closes the list, a second Esc clears the box', async () => {
    const box = renderBox()
    fireEvent.focus(box)
    fireEvent.change(box, { target: { value: 'plan' } })
    await screen.findAllByRole('option')
    fireEvent.keyDown(box, { key: 'Escape' })
    expect(screen.queryByRole('listbox')).toBeNull()
    expect((box as HTMLInputElement).value).toBe('plan')
    fireEvent.keyDown(box, { key: 'Escape' })
    expect((box as HTMLInputElement).value).toBe('')
  })

  it('inside a folder, the “In …” chip scopes the live results', async () => {
    const box = renderBox('/f/f1')
    fireEvent.focus(box)
    fireEvent.change(box, { target: { value: 'plan' } })
    await screen.findAllByRole('option')
    fireEvent.click(await screen.findByRole('button', { name: /In Site/ }))
    await waitFor(() => expect(calls[calls.length - 1]).toEqual(expect.objectContaining({ q: 'plan', folder_id: 'f1' })))
    fireEvent.keyDown(box, { key: 'Enter', shiftKey: true })
    expect(where()).toBe('/search?q=plan&folder=f1')
  })

  it('says when nothing is named that, and when names couldn’t be searched', async () => {
    const box = renderBox()
    fireEvent.focus(box)
    fireEvent.change(box, { target: { value: 'zz' } })
    expect(await screen.findByText(/Nothing named “zz”/)).toBeTruthy()
    vi.mocked(api.search).mockRejectedValue(new Error('down'))
    fireEvent.change(box, { target: { value: 'zy' } })
    expect(await screen.findByText('Couldn’t search names just now.')).toBeTruthy()
  })

  it('recent searches show when empty, and can be removed', async () => {
    addRecent('u1', 'drawings')
    addRecent('u1', 'survey')
    addRecent('u1', 'levels')
    const box = renderBox()
    fireEvent.focus(box)
    expect(optionNames()).toEqual(['levels', 'survey', 'drawings'])
    // An option holds nothing interactive (ARIA combobox): the × is a pointer shortcut hidden from assistive tech.
    for (const o of screen.getAllByRole('option')) expect(o.querySelector('button, a, input, [tabindex]')).toBeNull()
    fireEvent.click(document.querySelector('[data-remove="levels"]')!)
    expect(optionNames()).toEqual(['survey', 'drawings'])
    // Keyboard: Delete removes the highlighted one.
    fireEvent.keyDown(box, { key: 'ArrowDown' })
    fireEvent.keyDown(box, { key: 'Delete' })
    expect(optionNames()).toEqual(['drawings'])
    expect(calls).toHaveLength(0)
  })

  it('keeps its screen-reader status mounted before the list opens, so the first result is announced', async () => {
    const box = renderBox()
    const live = () => document.querySelector('.search-wrap > [role="status"]')
    const status = live()!
    expect(status.getAttribute('aria-live')).toBe('polite')
    fireEvent.focus(box)
    fireEvent.change(box, { target: { value: 'plan' } })
    await waitFor(() => expect(live()!.textContent).toContain('1 folder, 1 file.'))
    expect(live()).toBe(status)
  })

  it('the highlight stays on the row chosen when results arrive above it', async () => {
    vi.useFakeTimers()
    inside = [hit(manifest, { snippets: [{ text: 'the plan for level 3', locator: null }] })]
    const box = renderBox()
    fireEvent.focus(box)
    fireEvent.change(box, { target: { value: 'plan' } })
    await act(async () => vi.advanceTimersByTime(NAMES_DELAY))
    await act(async () => {})
    expect(optionNames()).toEqual(['Plans', 'Level 3 plan.pdf', expect.stringContaining('Search everything')])
    // From the pre-selected folder: ↓ the file, ↓ "Search everything".
    fireEvent.keyDown(box, { key: 'ArrowDown' })
    fireEvent.keyDown(box, { key: 'ArrowDown' })
    const chosen = () => document.getElementById(box.getAttribute('aria-activedescendant') ?? '')?.textContent
    expect(chosen()).toContain('Search everything')
    // Inside files arrive, above "Search everything".
    await act(async () => vi.advanceTimersByTime(CONTENT_DELAY))
    await act(async () => {})
    expect(screen.getByRole('group', { name: 'Inside files' })).toBeTruthy()
    expect(chosen()).toContain('Search everything')
    // ↑ goes from where the highlight is now.
    fireEvent.keyDown(box, { key: 'ArrowUp' })
    expect(chosen()).toContain('project.manifest.json')
  })
})

describe('search snippets of Markdown files', () => {
  it('reads as words: no emphasis marks, headings, code ticks, link targets or table pipes', async () => {
    const { plainMarkdown } = await import('./SearchBox')
    expect(plainMarkdown('## Façade **Level 3** uses `GL-2` glass, see [spec](./spec.pdf)')).toBe('Façade Level 3 uses GL-2 glass, see spec')
    expect(plainMarkdown('| Level | Area |\n| --- | ---: |\n| 3 | 1,200 m² |')).toBe('Level · Area · 3 · 1,200 m²')
    expect(plainMarkdown('- *cladding* panels > 2 m')).toBe('cladding panels > 2 m')
    // As the server sends them: lines run together.
    expect(plainMarkdown('# Avengers Tower — site notes - Helipad clearance: **12 m** - Lobby: double height | Floor | Use | |---|---| | 0 | Lobby |')).toBe(
      'Avengers Tower — site notes · Helipad clearance: 12 m · Lobby: double height · Floor · Use · 0 · Lobby',
    )
  })
})

describe('search highlights', () => {
  it('joins matches with only spaces between, and keeps the rest apart', async () => {
    const { joinMarks } = await import('./SearchBox')
    expect(joinMarks(['', 'Avengers', ' ', 'Tower', ' massing.glb'])).toEqual(['', 'Avengers Tower', ' massing.glb'])
    expect(joinMarks(['', 'Avengers', ' – ', 'Tower', ''])).toEqual(['', 'Avengers', ' – ', 'Tower', ''])
    expect(joinMarks(['plain'])).toEqual(['plain'])
  })
})
