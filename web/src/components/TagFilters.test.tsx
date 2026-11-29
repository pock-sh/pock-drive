import { afterEach, describe, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { MemoryRouter, useLocation, useSearchParams } from 'react-router'
import { api } from '../api/client'
import type { TagFacets } from '../api/types'
import { filtersFromParams, withFilters } from '../lib/tags'
import { useTagFilterBar, type TagFilterProps } from './TagFilters'

/** The bar's pieces laid out together, as a page places them. */
function TagFilterBar(props: TagFilterProps) {
  const bar = useTagFilterBar(props)
  return (
    <>
      <div className="tf-bar">
        {bar.button}
        {bar.chips}
      </div>
      {bar.panel}
    </>
  )
}

const facets: TagFacets = {
  properties: [
    {
      name: 'model.constructor',
      count: 9,
      values: [
        { value: 'Vitra', count: 5 },
        { value: 'Herman Miller', count: 4 },
      ],
      numeric: false,
    },
    { name: 'model.width', count: 6, values: [{ value: '80', count: 3 }], numeric: true, min: 40, max: 220 },
  ],
  labels: [
    { name: 'model', segment: 'model', count: 12, has_children: true, has_values: false },
    { name: 'model.category', segment: 'category', count: 1000, more: true, has_children: true, has_values: false },
  ],
  total: 12,
  capped: false,
}

function Where() {
  const l = useLocation()
  return <output data-testid="where">{l.search}</output>
}

function Harness() {
  const [params, setParams] = useSearchParams()
  return <TagFilterBar filters={filtersFromParams(params)} onChange={(next) => setParams(withFilters(params, next))} facetsParams={{ folder_id: 'f1' }} />
}

function wrap(url = '/f/f1') {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={qc}>
      <MemoryRouter initialEntries={[url]}>
        <Harness />
        <Where />
      </MemoryRouter>
    </QueryClientProvider>,
  )
}

const tagsInUrl = () => new URLSearchParams(screen.getByTestId('where').textContent!).getAll('tag')

async function openPanel() {
  fireEvent.click(screen.getByRole('button', { name: /^Filter/ }))
  return screen.findByRole('region', { name: 'Tag filters' })
}

describe('TagFilterBar', () => {
  afterEach(() => vi.restoreAllMocks())

  it('ticking a value puts it in the URL at once and refetches the facets with it', async () => {
    const get = vi.spyOn(api, 'tagFacets').mockResolvedValue(facets)
    wrap()
    const panel = await openPanel()
    fireEvent.click(await within(panel).findByRole('checkbox', { name: /Vitra/ }))
    expect(tagsInUrl()).toEqual(['model.constructor:Vitra'])
    await waitFor(() => expect(get).toHaveBeenLastCalledWith(expect.objectContaining({ folder_id: 'f1', tag: ['model.constructor:Vitra'] }), expect.anything()))
    expect(within(panel).getByRole('checkbox', { name: /Vitra/ })).toHaveProperty('checked', true)
    // A second value of the same property is a second `tag=` (the server ORs them).
    fireEvent.click(within(panel).getByRole('checkbox', { name: /Herman Miller/ }))
    expect(tagsInUrl()).toEqual(['model.constructor:Vitra', 'model.constructor:Herman Miller'])
    // Unticking takes it out again.
    fireEvent.click(within(panel).getByRole('checkbox', { name: /Vitra/ }))
    expect(tagsInUrl()).toEqual(['model.constructor:Herman Miller'])
  })

  it('shows the active count on the button and capped counts as “1,000+”', async () => {
    vi.spyOn(api, 'tagFacets').mockResolvedValue(facets)
    wrap('/f/f1?tag=model.constructor:Vitra&tag=-model.status:draft')
    expect(screen.getByRole('button', { name: /^Filter/ }).textContent).toContain('2')
    const panel = await openPanel()
    // The label tree opens to its second level, OR-ing siblings.
    fireEvent.click(await within(panel).findByRole('button', { name: /Show labels under model/ }))
    expect(within(panel).getByRole('checkbox', { name: /category/ }).closest('li')!.textContent).toContain('1,000+')
    fireEvent.click(within(panel).getByRole('checkbox', { name: /category/ }))
    expect(tagsInUrl()).toContain('model.category')
  })

  it('makes a range from the min and max inputs, or one bound when the other is empty', async () => {
    vi.spyOn(api, 'tagFacets').mockResolvedValue(facets)
    wrap()
    const panel = await openPanel()
    const min = await within(panel).findByRole('spinbutton', { name: /Minimum model.width/ })
    const max = within(panel).getByRole('spinbutton', { name: /Maximum model.width/ })
    expect(min.getAttribute('placeholder')).toBe('40')
    expect(max.getAttribute('placeholder')).toBe('220')
    fireEvent.change(min, { target: { value: '10' } })
    fireEvent.change(max, { target: { value: '20' } })
    fireEvent.keyDown(max, { key: 'Enter' })
    expect(tagsInUrl()).toEqual(['model.width:10..20'])
    fireEvent.change(max, { target: { value: '' } })
    fireEvent.blur(max)
    expect(tagsInUrl()).toEqual(['model.width:>=10'])
  })

  it('removes a filter from its chip, and clears them all', async () => {
    vi.spyOn(api, 'tagFacets').mockResolvedValue(facets)
    wrap('/f/f1?tag=model.constructor:Vitra&tag=model.constructor:Herman%20Miller&tag=-model.status:draft')
    const chips = screen.getByRole('list', { name: 'Active filters' })
    // Two values of one property read as one OR group; the negation reads "not".
    expect(chips.textContent).toMatch(/Vitra\s*or\s*Herman Miller/)
    expect(within(chips).getByText('not')).toBeTruthy()
    fireEvent.click(within(chips).getByRole('button', { name: 'Remove filter model.constructor:Vitra' }))
    expect(tagsInUrl()).toEqual(['model.constructor:Herman Miller', '-model.status:draft'])
    fireEvent.click(screen.getByRole('button', { name: 'Clear filters' }))
    expect(tagsInUrl()).toEqual([])
  })

  it('narrows the facets to what the search field matches, and says when there are none', async () => {
    vi.spyOn(api, 'tagFacets').mockResolvedValue(facets)
    wrap()
    const panel = await openPanel()
    await within(panel).findByRole('checkbox', { name: /Vitra/ })
    fireEvent.change(within(panel).getByRole('searchbox', { name: 'Find a tag' }), { target: { value: 'herman' } })
    expect(within(panel).queryByRole('checkbox', { name: /Vitra/ })).toBeNull()
    expect(within(panel).getByRole('checkbox', { name: /Herman Miller/ })).toBeTruthy()
    expect(within(panel).queryByRole('spinbutton', { name: /model.width/ })).toBeNull()
  })

  it('says plainly when there are no tags, and when counts are capped', async () => {
    const get = vi.spyOn(api, 'tagFacets').mockResolvedValue({ properties: [], labels: [], total: 0, capped: false })
    wrap()
    const panel = await openPanel()
    expect(await within(panel).findByText('No tags in this folder yet')).toBeTruthy()
    get.mockResolvedValue({ ...facets, capped: true })
    cleanupAndRewrap()
    const again = await openPanel()
    expect(await within(again).findByText('Counts cover the 5,000 most recent files')).toBeTruthy()
  })

  it('keeps the total exact when only a wider set was cut short', async () => {
    vi.spyOn(api, 'tagFacets').mockResolvedValue({ ...facets, total: 1, capped: true, total_capped: false })
    wrap()
    const panel = await openPanel()
    expect(await within(panel).findByText('Counts cover the 5,000 most recent files')).toBeTruthy()
    const total = panel.querySelector('.tf-total')
    expect(total?.textContent?.replace(/\s+/g, ' ').trim()).toBe('1 item')
    expect(total?.getAttribute('title')).toBeNull()
  })
})

describe('TagFilterBar focus', () => {
  afterEach(() => vi.restoreAllMocks())

  it('moves focus to the Filter button when the last chip is removed, or all are cleared', () => {
    wrap('/f/f1?tag=status:done')
    const remove = screen.getByRole('button', { name: 'Remove filter status:done' })
    remove.focus()
    fireEvent.click(remove)
    expect(tagsInUrl()).toEqual([])
    expect(document.activeElement).toBe(screen.getByRole('button', { name: /^Filter/ }))
    cleanup()

    wrap('/f/f1?tag=status:done&tag=urgent')
    const clear = screen.getByRole('button', { name: 'Clear filters' })
    clear.focus()
    fireEvent.click(clear)
    expect(document.activeElement).toBe(screen.getByRole('button', { name: /^Filter/ }))
  })
})

function cleanupAndRewrap() {
  cleanup()
  wrap()
}

describe('TagFilterBar review fixes', () => {
  afterEach(() => vi.restoreAllMocks())

  function wrapScoped(url: string, scope: 'folder' | 'search', facetsParams: { folder_id?: string }) {
    function Scoped() {
      const [params, setParams] = useSearchParams()
      return <TagFilterBar filters={filtersFromParams(params)} onChange={(next) => setParams(withFilters(params, next))} facetsParams={facetsParams} scope={scope} />
    }
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
    return render(
      <QueryClientProvider client={qc}>
        <MemoryRouter initialEntries={[url]}>
          <Scoped />
          <Where />
        </MemoryRouter>
      </QueryClientProvider>,
    )
  }

  it('leaves a strict bound alone when a range field is only focused and left', async () => {
    vi.spyOn(api, 'tagFacets').mockResolvedValue(facets)
    wrap('/f/f1?tag=model.width:>10')
    const panel = await openPanel()
    const min = await within(panel).findByRole('spinbutton', { name: /Minimum model.width/ })
    const max = within(panel).getByRole('spinbutton', { name: /Maximum model.width/ })
    fireEvent.focus(min)
    fireEvent.blur(min)
    fireEvent.keyDown(max, { key: 'Enter' })
    fireEvent.blur(max)
    expect(tagsInUrl()).toEqual(['model.width:>10'])
  })

  it('keeps a strict bound until both fields are edited, and says so', async () => {
    vi.spyOn(api, 'tagFacets').mockResolvedValue(facets)
    wrap('/f/f1?tag=model.width:>10')
    const panel = await openPanel()
    const min = await within(panel).findByRole('spinbutton', { name: /Minimum model.width/ })
    const max = within(panel).getByRole('spinbutton', { name: /Maximum model.width/ })
    fireEvent.change(max, { target: { value: '20' } })
    fireEvent.blur(max, { relatedTarget: null })
    // ">10" has no inclusive form: rewriting it as 10..20 would change what matches.
    expect(tagsInUrl()).toEqual(['model.width:>10'])
    expect(within(panel).getByRole('note').textContent).toBe('Edit both bounds to change this range')
    fireEvent.change(min, { target: { value: '12' } })
    fireEvent.blur(min, { relatedTarget: null })
    expect(tagsInUrl()).toEqual(['model.width:12..20'])
    expect(within(panel).queryByRole('note')).toBeNull()
  })

  it('applies a range once, when focus leaves both fields', async () => {
    vi.spyOn(api, 'tagFacets').mockResolvedValue(facets)
    wrap()
    const panel = await openPanel()
    const min = await within(panel).findByRole('spinbutton', { name: /Minimum model.width/ })
    const max = within(panel).getByRole('spinbutton', { name: /Maximum model.width/ })
    fireEvent.change(min, { target: { value: '10' } })
    // Tabbing from min to max is not leaving the range.
    fireEvent.blur(min, { relatedTarget: max })
    expect(tagsInUrl()).toEqual([])
    fireEvent.change(max, { target: { value: '20' } })
    fireEvent.blur(max, { relatedTarget: null })
    expect(tagsInUrl()).toEqual(['model.width:10..20'])
  })

  it('collapses a label branch with a ticked child and says how many are ticked under it', async () => {
    vi.spyOn(api, 'tagFacets').mockResolvedValue(facets)
    wrap('/f/f1?tag=model.category')
    const panel = await openPanel()
    const twisty = await within(panel).findByRole('button', { name: /labels under model/ })
    expect(twisty.getAttribute('aria-expanded')).toBe('true')
    // The child list sits inside its parent's item.
    const child = within(panel).getByRole('checkbox', { name: /category/ })
    const parentItem = child.closest('ul')!.closest('li')!
    expect(within(parentItem).getByRole('checkbox', { name: /^model/ })).toBeTruthy()
    fireEvent.click(twisty)
    expect(twisty.getAttribute('aria-expanded')).toBe('false')
    expect(within(panel).queryByRole('checkbox', { name: /category/ })).toBeNull()
    expect(within(panel).getByText('1 selected')).toBeTruthy()
  })

  it('counts only ticked labels as selected under a collapsed branch, not excluded ones', async () => {
    vi.spyOn(api, 'tagFacets').mockResolvedValue(facets)
    wrap('/f/f1?tag=-model.category')
    const panel = await openPanel()
    const twisty = await within(panel).findByRole('button', { name: /labels under model/ })
    // Something below is active, so it opens.
    expect(twisty.getAttribute('aria-expanded')).toBe('true')
    fireEvent.click(twisty)
    expect(within(panel).queryByText(/selected/)).toBeNull()
  })

  it('words the counts of extra values by where they were counted', async () => {
    const many = Array.from({ length: 20 }, (_, i) => ({ value: `v${i}`, count: 20 - i }))
    vi.spyOn(api, 'tagFacets').mockResolvedValue({ properties: [{ name: 'maker', count: 40, values: many, numeric: false }], labels: [], total: 40, capped: false })
    vi.spyOn(api, 'tagValues').mockResolvedValue({ name: 'maker', values: [...many, { value: 'extra', count: 1 }], numeric: false })
    wrapScoped('/search?tag=x', 'search', {})
    const panel = await openPanel()
    fireEvent.click(await within(panel).findByRole('button', { name: /Show more/ }))
    const row = (await within(panel).findByRole('checkbox', { name: 'extra' })).closest('li')!
    expect(row.querySelector('.tf-n')!.getAttribute('title')).toBe('Counted across the whole drive, not only these results')
  })

  it('words them by the folder when the counts come from a folder', async () => {
    const many = Array.from({ length: 20 }, (_, i) => ({ value: `v${i}`, count: 20 - i }))
    vi.spyOn(api, 'tagFacets').mockResolvedValue({ properties: [{ name: 'maker', count: 40, values: many, numeric: false }], labels: [], total: 40, capped: false })
    vi.spyOn(api, 'tagValues').mockResolvedValue({ name: 'maker', values: [...many, { value: 'extra', count: 1 }], numeric: false })
    wrapScoped('/f/f1?tag=x', 'folder', { folder_id: 'f1' })
    const panel = await openPanel()
    fireEvent.click(await within(panel).findByRole('button', { name: /Show more/ }))
    const row = (await within(panel).findByRole('checkbox', { name: 'extra' })).closest('li')!
    expect(row.querySelector('.tf-n')!.getAttribute('title')).toBe('Counted across the whole folder, not only these results')
  })

  it('keeps values with &, #, = and spaces, and the exact form name:=>5, through the panel and the URL', async () => {
    const odd = 'A&B #1 = x'
    vi.spyOn(api, 'tagFacets').mockResolvedValue({
      properties: [
        { name: 'maker', count: 3, values: [{ value: odd, count: 3 }], numeric: false },
        { name: 'spec', count: 2, values: [{ value: '>5', count: 2 }], numeric: false },
      ],
      labels: [],
      total: 3,
      capped: false,
    })
    wrap()
    const panel = await openPanel()
    fireEvent.click(await within(panel).findByRole('checkbox', { name: odd }))
    fireEvent.click(within(panel).getByRole('checkbox', { name: '>5' }))
    expect(tagsInUrl()).toEqual([`maker:${odd}`, 'spec:=>5'])
    expect(screen.getByTestId('where').textContent).not.toContain('#')
    expect(within(panel).getByRole('checkbox', { name: odd })).toHaveProperty('checked', true)
    expect(within(panel).getByRole('checkbox', { name: '>5' })).toHaveProperty('checked', true)
    fireEvent.click(within(panel).getByRole('checkbox', { name: odd }))
    expect(tagsInUrl()).toEqual(['spec:=>5'])
    fireEvent.click(within(panel).getByRole('checkbox', { name: '>5' }))
    expect(tagsInUrl()).toEqual([])
    // Arriving from a link: the exact form is read back as the value ">5".
    cleanup()
    wrap(`/f/f1?tag=${encodeURIComponent('spec:=>5')}&tag=${encodeURIComponent(`maker:${odd}`)}`)
    const again = await openPanel()
    expect(await within(again).findByRole('checkbox', { name: '>5' })).toHaveProperty('checked', true)
    expect(within(again).getByRole('checkbox', { name: odd })).toHaveProperty('checked', true)
  })
})
