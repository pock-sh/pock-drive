import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import {
  COMBO_CLOSED,
  NO_FILTERS,
  addDays,
  addRecent,
  comboReducer,
  createLatestRequest,
  dateLabel,
  filtersFromParams,
  filtersToParams,
  hasFilters,
  highlightParts,
  highlightStem,
  hitPath,
  localMidnightIso,
  presetOf,
  presetRange,
  readRecent,
  removeRecent,
  searchApiQuery,
} from './search'

describe('filters <-> URL', () => {
  it('round-trips every filter, in a canonical order', () => {
    const p = new URLSearchParams('q=level 3&type=drawing,pdf,DRAWING,nope&modified_after=2026-10-01&modified_before=2026-10-21&owner=me&folder=f1')
    const f = filtersFromParams(p)
    expect(f).toEqual({ types: ['pdf', 'drawing'], after: '2026-10-01', before: '2026-10-21', owner: 'me', folder: 'f1' })
    expect(filtersToParams('level 3', f).toString()).toBe('q=level+3&type=pdf%2Cdrawing&modified_after=2026-10-01&modified_before=2026-10-21&owner=me&folder=f1')
    expect(filtersFromParams(filtersToParams('x', f))).toEqual(f)
  })

  it('drops unknown types and malformed or impossible dates (the server would refuse them)', () => {
    const f = filtersFromParams(new URLSearchParams('type=pdf,,foo&modified_after=2026-02-30&modified_before=yesterday'))
    expect(f).toEqual({ ...NO_FILTERS, types: ['pdf'] })
  })

  it('leaves out what isn’t set', () => {
    expect(filtersToParams('  ', NO_FILTERS).toString()).toBe('')
    expect(filtersToParams('a', { ...NO_FILTERS, folder: 'f' }).toString()).toBe('q=a&folder=f')
  })

  it('a folder alone isn’t enough to browse (the server answers 422)', () => {
    expect(hasFilters({ ...NO_FILTERS, folder: 'f' })).toBe(false)
    expect(hasFilters({ ...NO_FILTERS, types: ['image'] })).toBe(true)
    expect(hasFilters({ ...NO_FILTERS, owner: 'me' })).toBe(true)
    expect(hasFilters({ ...NO_FILTERS, before: '2026-01-01' })).toBe(true)
  })

  it('maps to the API with local-midnight timestamps and the live box’s quick flag', () => {
    const f = { types: ['pdf', 'image'] as const, after: '2026-10-20', before: null, owner: 'me', folder: 'f1' }
    expect(searchApiQuery('  plan ', { ...f, types: [...f.types] }, { quick: true })).toEqual({
      q: 'plan',
      quick: 1,
      type: 'pdf,image',
      modified_after: new Date(2026, 9, 20).toISOString(),
      modified_before: undefined,
      owner: 'me',
      folder_id: 'f1',
      limit: undefined,
    })
    expect(searchApiQuery('', NO_FILTERS)).toMatchObject({ q: undefined, quick: undefined, type: undefined })
    expect(localMidnightIso('2026-01-31')).toBe(new Date(2026, 0, 31).toISOString())
  })
})

describe('date presets', () => {
  const now = new Date(2026, 9, 26, 15, 30) // Mon 26 Oct 2026, mid-afternoon local

  it('ranges include today and start at local midnight', () => {
    expect(presetRange('any', now)).toEqual({ after: null, before: null })
    expect(presetRange('today', now)).toEqual({ after: '2026-10-26', before: null })
    expect(presetRange('7d', now)).toEqual({ after: '2026-10-20', before: null })
    expect(presetRange('30d', now)).toEqual({ after: '2026-09-27', before: null })
    expect(presetRange('year', now)).toEqual({ after: '2026-01-01', before: null })
  })

  it('recognises a preset from its range, else calls it custom', () => {
    expect(presetOf(null, null, now)).toBe('any')
    expect(presetOf('2026-10-20', null, now)).toBe('7d')
    expect(presetOf('2026-10-20', null, new Date(2026, 9, 27))).toBe('custom') // a shared link, a day later
    expect(presetOf('2026-10-01', '2026-10-10', now)).toBe('custom')
  })

  it('adds days across month and year ends', () => {
    expect(addDays('2026-01-01', -1)).toBe('2025-12-31')
    expect(addDays('2026-02-28', 1)).toBe('2026-03-01')
    expect(addDays('2024-02-28', 1)).toBe('2024-02-29')
  })

  it('labels custom ranges with an inclusive end', () => {
    expect(dateLabel('2026-10-20', null, now)).toBe('Last 7 days')
    const label = dateLabel('2026-10-01', '2026-10-11', now)
    expect(label).toContain('1')
    expect(label).toContain('10')
    expect(label).not.toContain('11')
    expect(dateLabel(null, '2026-10-11', now)).toMatch(/^Before /)
  })
})

describe('highlightParts', () => {
  const marks = (text: string, q: string) => highlightParts(text, q).filter((_, i) => i % 2 === 1)

  it('marks every word, case-insensitively, keeping the text intact', () => {
    const parts = highlightParts('Level 3 Plan - LEVEL 4.pdf', 'level plan')
    expect(parts.join('')).toBe('Level 3 Plan - LEVEL 4.pdf')
    expect(marks('Level 3 Plan - LEVEL 4.pdf', 'level plan')).toEqual(['Level', 'Plan', 'LEVEL'])
  })

  it('takes regex-special characters literally', () => {
    expect(marks('a+b (draft) [v2] $5 ^x c:\\dir a.b axb', 'a+b (draft) [v2] $5 ^x c:\\dir a.b')).toEqual(['a+b', '(draft)', '[v2]', '$5', '^x', 'c:\\dir', 'a.b'])
    expect(() => highlightParts('x', '( [ * ? \\ -')).not.toThrow()
    expect(marks('plan-v2 / 3', 'plan-v2 /')).toEqual(['plan-v2'])
  })

  it('skips stop words and never marks a fragment inside a word', () => {
    const text = 'The minutes record that the chillers will be installed in the plant room.'
    expect(marks(text, 'what was decided in the meeting')).toEqual([])
    expect(marks('minutes.txt', 'what was decided in the meeting')).toEqual([])
    expect(marks(text, 'in the plant')).toEqual(['plant'])
    expect(marks('Reinstalled pump', 'installed')).toEqual([])
  })

  it('marks other forms of a word, whole, from the start of the word', () => {
    expect(marks('Meetings and the meeting minutes', 'meeting')).toEqual(['Meetings', 'meeting'])
    expect(marks('Fire_Report_Collins.pdf, reports', 'reports')).toEqual(['Report', 'reports'])
    expect(marks('The meeting decided; decides later', 'what was decided in the meeting')).toEqual(['meeting', 'decided', 'decides'])
    expect(marks('Planned plan planning', 'planned')).toEqual(['Planned', 'plan', 'planning'])
    expect(marks('Glass glazing', 'glass')).toEqual(['Glass'])
    const parts = highlightParts('Minutes - Design meeting 14 Oct.docx', 'design meetings')
    expect(parts.join('')).toBe('Minutes - Design meeting 14 Oct.docx')
  })

  it('codes and numbers stay literal', () => {
    expect(marks('RFI-042 at C/7; RFI-0421', 'rfi-042 c/7')).toEqual(['RFI-042', 'C/7', 'RFI-0421'])
    expect(marks('Invoice_Project_0042.pdf P0042', 'invoice 0042')).toEqual(['Invoice', '0042'])
  })

  it('stems lightly', () => {
    expect(['reports', 'meetings', 'policies', 'boxes', 'glass', 'status', 'planned', 'installed', 'added', 'rfi-042'].map(highlightStem)).toEqual([
      'report', 'meeting', 'polic', 'box', 'glass', 'status', 'plan', 'install', 'add', 'rfi-042',
    ])
  })

  it('prefers the longest word where words overlap', () => {
    expect(marks('Planning plan', 'plan planning')).toEqual(['Planning', 'plan'])
  })

  it('no words: the text as one part', () => {
    expect(highlightParts('Anything', '   ')).toEqual(['Anything'])
  })
})

describe('createLatestRequest (debounce + latest wins)', () => {
  beforeEach(() => vi.useFakeTimers())
  afterEach(() => vi.useRealTimers())

  function setup() {
    const pending: { q: string; signal: AbortSignal; resolve: (v: string) => void; reject: (e: unknown) => void }[] = []
    const onResult = vi.fn()
    const onError = vi.fn()
    const s = createLatestRequest<string, string>({
      delay: 120,
      key: (q) => q,
      run: (q, signal) => new Promise((resolve, reject) => pending.push({ q, signal, resolve, reject })),
      onResult,
      onError,
    })
    return { s, pending, onResult, onError }
  }

  it('waits for a pause in typing and sends only the last query', () => {
    const { s, pending } = setup()
    s.update('p')
    vi.advanceTimersByTime(60)
    s.update('pl')
    vi.advanceTimersByTime(60)
    s.update('pla')
    expect(pending).toHaveLength(0)
    vi.advanceTimersByTime(120)
    expect(pending.map((p) => p.q)).toEqual(['pla'])
  })

  it('aborts the request in flight and never delivers an out-of-order answer', async () => {
    const { s, pending, onResult } = setup()
    s.update('pl')
    vi.advanceTimersByTime(120)
    s.update('plan')
    vi.advanceTimersByTime(120)
    expect(pending[0]!.signal.aborted).toBe(true)
    // The newer answer arrives first, then the stale one.
    pending[1]!.resolve('plan results')
    pending[0]!.resolve('pl results')
    await vi.runAllTimersAsync()
    expect(onResult.mock.calls).toEqual([['plan', 'plan results']])
  })

  it('ignores answers after cancel (box cleared or closed), errors only for the latest', async () => {
    const { s, pending, onResult, onError } = setup()
    s.update('a')
    vi.advanceTimersByTime(120)
    s.cancel()
    pending[0]!.resolve('late')
    s.update('b')
    vi.advanceTimersByTime(120)
    pending[1]!.reject(new Error('down'))
    await vi.runAllTimersAsync()
    expect(onResult).not.toHaveBeenCalled()
    expect(onError).toHaveBeenCalledTimes(1)
    expect(onError.mock.calls[0]![0]).toBe('b')
  })
})

describe('comboReducer (keyboard model)', () => {
  const open = { open: true, active: -1 }
  it('↓ from the box goes to the first row, wraps through the box', () => {
    let s = comboReducer(open, { type: 'move', delta: 1, count: 3 })
    expect(s.active).toBe(0)
    s = comboReducer(s, { type: 'move', delta: 1, count: 3 })
    s = comboReducer(s, { type: 'move', delta: 1, count: 3 })
    expect(s.active).toBe(2)
    s = comboReducer(s, { type: 'move', delta: 1, count: 3 })
    expect(s.active).toBe(-1)
    s = comboReducer(s, { type: 'move', delta: -1, count: 3 })
    expect(s.active).toBe(2)
  })
  it('opens a closed list with ↓ on the first row, ↑ on the last', () => {
    expect(comboReducer(COMBO_CLOSED, { type: 'move', delta: 1, count: 4 })).toEqual({ open: true, active: 0, moved: true })
    expect(comboReducer(COMBO_CLOSED, { type: 'move', delta: -1, count: 4 })).toEqual({ open: true, active: 3, moved: true })
  })
  it('until an arrow is pressed, ↑/↓ start from the pre-selected row; after, from the highlight', () => {
    // Typed, the box pre-selects row 2: ↓ goes to 3, ↑ to 1.
    expect(comboReducer(open, { type: 'move', delta: 1, count: 5, from: 2 })).toEqual({ open: true, active: 3, moved: true })
    expect(comboReducer(open, { type: 'move', delta: -1, count: 5, from: 2 }).active).toBe(1)
    // Once moved, the pre-selection no longer counts.
    expect(comboReducer({ open: true, active: 0, moved: true }, { type: 'move', delta: 1, count: 5, from: 2 }).active).toBe(1)
    // Typing again hands the highlight back to the pre-selection.
    expect(comboReducer({ open: true, active: 4, moved: true }, { type: 'typed' }).moved).toBeUndefined()
  })
  it('typing reopens and un-highlights; no rows means nothing to highlight', () => {
    expect(comboReducer({ open: false, active: 2 }, { type: 'typed' })).toEqual(open)
    expect(comboReducer(open, { type: 'move', delta: 1, count: 0 })).toEqual(open)
  })
  it('hover highlights, close resets, edges jump', () => {
    expect(comboReducer(open, { type: 'hover', index: 4 }).active).toBe(4)
    expect(comboReducer({ open: true, active: 3 }, { type: 'close' })).toEqual(COMBO_CLOSED)
    expect(comboReducer(open, { type: 'edge', to: 'last', count: 5 }).active).toBe(4)
    expect(comboReducer({ open: true, active: 3 }, { type: 'open' }).active).toBe(3)
  })
})

describe('recent searches', () => {
  beforeEach(() => localStorage.clear())
  it('keeps five, newest first, without repeats (ignoring case), per person', () => {
    for (const q of ['a', 'b', 'c', 'd', 'e', 'f']) addRecent('u1', q)
    expect(readRecent('u1')).toEqual(['f', 'e', 'd', 'c', 'b'])
    expect(addRecent('u1', ' C ')).toEqual(['C', 'f', 'e', 'd', 'b'])
    expect(readRecent('u2')).toEqual([])
    expect(removeRecent('u1', 'e')).toEqual(['C', 'f', 'd', 'b'])
  })
  it('survives broken or unavailable storage', () => {
    localStorage.setItem('drive.recentSearches.u1', '{not json')
    expect(readRecent('u1')).toEqual([])
    const spy = vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => {
      throw new Error('quota')
    })
    expect(addRecent('u1', 'x')).toEqual(['x'])
    spy.mockRestore()
  })
})

describe('hitPath', () => {
  const root = 'root'
  it('folders open inside; the drive root is /', () => {
    expect(hitPath({ node: { id: 'f', kind: 'folder', parent_id: 'p' } }, root)).toBe('/f/f')
    expect(hitPath({ node: { id: 'root', kind: 'folder', parent_id: null } }, root)).toBe('/')
  })
  it('files preview (live box) or select (results page) in their folder', () => {
    const hit = { node: { id: 'x', kind: 'file', parent_id: 'p' }, location: { id: 'p' } }
    expect(hitPath(hit, root)).toBe('/f/p?preview=x')
    expect(hitPath(hit, root, { open: 'select', at: 'page=3' })).toBe('/f/p?sel=x&at=page%3D3')
    expect(hitPath({ ...hit, location: { id: 'root' } }, root)).toBe('/?preview=x')
  })
  it('without a readable folder, the item’s own link', () => {
    expect(hitPath({ node: { id: 'x', kind: 'file', parent_id: 'p' } }, root)).toBe('/n/x')
    expect(hitPath({ node: { id: 'x', kind: 'file', parent_id: 'p' } }, root, { open: 'select', at: 't=42' })).toBe('/n/x#t=42')
  })
})
