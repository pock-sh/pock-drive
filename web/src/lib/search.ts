// Search: filters and their URL form, date presets, query highlighting, the
// live box's request guard, keyboard model and recent searches. All pure
// (or storage only), so the page and the box stay thin.
import type { SearchQuery } from '../api/client'
import type { IconName } from '../components/Icon'

// --- types the server filters by --------------------------------------------

export const SEARCH_TYPES = ['folder', 'image', 'pdf', 'document', 'spreadsheet', 'presentation', 'drawing', 'model', 'video', 'audio', 'archive'] as const
export type SearchType = (typeof SEARCH_TYPES)[number]

export const SEARCH_TYPE_INFO: Record<SearchType, { label: string; icon: IconName }> = {
  folder: { label: 'Folders', icon: 'folder' },
  image: { label: 'Images', icon: 'image' },
  pdf: { label: 'PDFs', icon: 'doc' },
  document: { label: 'Documents', icon: 'text' },
  spreadsheet: { label: 'Spreadsheets', icon: 'sheet' },
  presentation: { label: 'Presentations', icon: 'slides' },
  drawing: { label: 'Drawings (CAD)', icon: 'ruler' },
  model: { label: '3D models', icon: 'cube' },
  video: { label: 'Videos', icon: 'play' },
  audio: { label: 'Audio', icon: 'music' },
  archive: { label: 'Archives', icon: 'archive' },
}

function isSearchType(t: string): t is SearchType {
  return (SEARCH_TYPES as readonly string[]).includes(t)
}

// --- filters <-> URL ---------------------------------------------------------

export interface SearchFilters {
  types: SearchType[]
  /** Local dates (YYYY-MM-DD): modified on or after `after`, and before (not on) `before`. */
  after: string | null
  before: string | null
  /** 'me' or a user id. */
  owner: string | null
  folder: string | null
}

export const NO_FILTERS: SearchFilters = { types: [], after: null, before: null, owner: null, folder: null }

const DATE_RE = /^\d{4}-\d{2}-\d{2}$/

function validDate(v: string | null): string | null {
  if (!v || !DATE_RE.test(v)) return null
  const [y, m, d] = v.split('-').map(Number) as [number, number, number]
  const dt = new Date(y, m - 1, d)
  return dt.getFullYear() === y && dt.getMonth() === m - 1 && dt.getDate() === d ? v : null
}

/**
 * The URL is the source of truth: `?q=&type=pdf,drawing&modified_after=&modified_before=&owner=me&folder=`.
 * Unknown types and malformed dates are dropped rather than sent (the server would 422).
 */
export function filtersFromParams(p: URLSearchParams): SearchFilters {
  const types = new Set(
    (p.get('type') ?? '')
      .split(',')
      .map((t) => t.trim().toLowerCase())
      .filter(isSearchType),
  )
  return {
    // Canonical order, so the same filters always make the same URL (and cache key).
    types: SEARCH_TYPES.filter((t) => types.has(t)),
    after: validDate(p.get('modified_after')),
    before: validDate(p.get('modified_before')),
    owner: p.get('owner') || null,
    folder: p.get('folder') || null,
  }
}

export function filtersToParams(q: string, f: SearchFilters): URLSearchParams {
  const p = new URLSearchParams()
  const query = q.trim()
  if (query) p.set('q', query)
  if (f.types.length) p.set('type', SEARCH_TYPES.filter((t) => f.types.includes(t)).join(','))
  if (f.after) p.set('modified_after', f.after)
  if (f.before) p.set('modified_before', f.before)
  if (f.owner) p.set('owner', f.owner)
  if (f.folder) p.set('folder', f.folder)
  return p
}

/** Filters that let the server answer without words (a folder alone isn't one: that's just the folder). */
export function hasFilters(f: SearchFilters) {
  return f.types.length > 0 || !!f.after || !!f.before || !!f.owner
}

/** Local midnight as RFC 3339, so "today" means the person's today, not UTC's. */
export function localMidnightIso(date: string): string {
  const [y, m, d] = date.split('-').map(Number) as [number, number, number]
  return new Date(y, m - 1, d).toISOString()
}

/** The API's query for a search. */
export function searchApiQuery(q: string, f: SearchFilters, opts: { quick?: boolean; lite?: boolean; groupFolders?: boolean; limit?: number; all?: boolean } = {}): SearchQuery {
  return {
    q: q.trim() || undefined,
    quick: opts.quick ? (1 as const) : undefined,
    lite: opts.lite ? (1 as const) : undefined,
    group: opts.groupFolders ? ('folders' as const) : undefined,
    all: opts.all ? (1 as const) : undefined,
    type: f.types.length ? f.types.join(',') : undefined,
    modified_after: f.after ? localMidnightIso(f.after) : undefined,
    modified_before: f.before ? localMidnightIso(f.before) : undefined,
    owner: f.owner ?? undefined,
    folder_id: f.folder ?? undefined,
    limit: opts.limit,
  }
}

// --- date presets ------------------------------------------------------------

export type DatePreset = 'any' | 'today' | '7d' | '30d' | 'year' | 'custom'

export const DATE_PRESET_LABEL: Record<DatePreset, string> = {
  any: 'Any time',
  today: 'Today',
  '7d': 'Last 7 days',
  '30d': 'Last 30 days',
  year: 'This year',
  custom: 'Custom range…',
}

export function localDate(d: Date): string {
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`
}

export function addDays(date: string, days: number): string {
  const [y, m, d] = date.split('-').map(Number) as [number, number, number]
  return localDate(new Date(y, m - 1, d + days))
}

/** The `after`/`before` a preset means today. "Last 7 days" includes today. */
export function presetRange(preset: Exclude<DatePreset, 'custom'>, now = new Date()): { after: string | null; before: string | null } {
  const today = localDate(now)
  switch (preset) {
    case 'any':
      return { after: null, before: null }
    case 'today':
      return { after: today, before: null }
    case '7d':
      return { after: addDays(today, -6), before: null }
    case '30d':
      return { after: addDays(today, -29), before: null }
    case 'year':
      return { after: `${now.getFullYear()}-01-01`, before: null }
  }
}

/** Which preset a range is (a shared link from last week reads as a custom range). */
export function presetOf(after: string | null, before: string | null, now = new Date()): DatePreset {
  for (const p of ['any', 'today', '7d', '30d', 'year'] as const) {
    const r = presetRange(p, now)
    if (r.after === after && r.before === before) return p
  }
  return 'custom'
}

const fmtDay = (date: string) => {
  const [y, m, d] = date.split('-').map(Number) as [number, number, number]
  return new Date(y, m - 1, d).toLocaleDateString(undefined, { day: 'numeric', month: 'short', year: 'numeric' })
}

/** Chip text: a preset's name, or the range with an inclusive end ("before" is exclusive). */
export function dateLabel(after: string | null, before: string | null, now = new Date()): string {
  const p = presetOf(after, before, now)
  if (p !== 'custom') return DATE_PRESET_LABEL[p]
  if (after && before) return `${fmtDay(after)} – ${fmtDay(addDays(before, -1))}`
  if (after) return `Since ${fmtDay(after)}`
  return `Before ${fmtDay(before!)}`
}

// --- highlighting -----------------------------------------------------------

// Only syntax characters: in a /u regex, escaping anything else ("\-") is an error.
const escapeRe = (s: string) => s.replace(/[.*+?^${}()|[\]\\/]/g, '\\$&')

// Words the server's English text search ignores (PostgreSQL's english
// stoplist) plus the question words it drops (core.questionStop): marking
// them lights up every "the" and "in" in a passage.
const STOPWORDS = new Set(
  `a about above after again against all am an and any are as at be because been before being below between both but by
  can could did do does doing down during each few find for from further give had has have having he her here hers
  herself him himself his how i if in into is it its itself just list me more most my myself no nor not now of off on
  once only or other our ours ourselves out over own please s same she should show so some such t tell than that the
  their theirs them themselves then there these they this those through to too under until up us very was we were what
  when where which while who whom why will with would you your yours yourself yourselves`.split(/\s+/),
)

/**
 * The part of a query word other forms of it share, so "reports" marks
 * "report" and "meeting" marks "meetings": a light English stemmer (plural,
 * -ed, -ing, a doubled final consonant), never shorter than three letters.
 * Words with anything but letters are kept as typed ("rfi-042", "c/7").
 */
export function highlightStem(w: string): string {
  if (!/^\p{L}+$/u.test(w)) return w
  let s = w
  const cut = (n: number) => (s.length - n >= 3 ? s.slice(0, -n) : s)
  if (s.endsWith('ies')) s = cut(3)
  else if (/(ss|us|is)$/.test(s)) {
    /* glass, status, analysis: not plurals */
  } else if (/(s|x|z|ch|sh)es$/.test(s)) s = cut(2)
  else if (s.endsWith('s')) s = cut(1)
  else if (s.endsWith('ing')) s = cut(3)
  else if (s.endsWith('ed')) s = cut(2)
  if (s !== w && /([b-df-hj-kmnp-rtv-z])\1$/.test(s) && s.length > 3) s = s.slice(0, -1) // planned → plan, not install → instal
  return s
}

// A letter or digit: what a word is made of. A match must start where the
// text's word starts and runs on to the end of that word.
const WORD = '[\\p{L}\\p{N}]'

/**
 * Split text around the query's telling words, case-insensitively: odd entries
 * are matches. Stop words and bare punctuation are skipped; a word matches at
 * the start of a word in the text, in any form sharing its stem ("report" →
 * "Reports", "meeting" → "meetings"), and the whole of that word is marked,
 * never a fragment inside one ("in" never lights up "minutes"). Words are
 * otherwise taken literally ("a+b", "(1)", "[draft]" included), longest first.
 */
export function highlightParts(text: string, q: string): string[] {
  const words = [
    ...new Set(
      q
        .toLowerCase()
        .split(/\s+/)
        .filter((w) => /[\p{L}\p{N}]/u.test(w) && !STOPWORDS.has(w))
        .map(highlightStem),
    ),
  ].sort((a, b) => b.length - a.length)
  if (words.length === 0 || !text) return [text]
  return text.split(new RegExp(`((?<!${WORD})(?:${words.map(escapeRe).join('|')})${WORD}*)`, 'giu'))
}

// --- the live box -----------------------------------------------------------

/**
 * Debounced "latest wins" requests: every update cancels the pending timer and
 * aborts the request in flight, and a result is only delivered if it answers
 * the most recent query (a slow early response never overwrites a later one).
 */
export function createLatestRequest<Q, R>(opts: {
  delay: number
  key: (q: Q) => string
  run: (q: Q, signal: AbortSignal) => Promise<R>
  onResult: (q: Q, r: R) => void
  onError?: (q: Q, e: unknown) => void
}) {
  let timer: ReturnType<typeof setTimeout> | undefined
  let ctrl: AbortController | null = null
  let latest: string | null = null
  const cancel = () => {
    latest = null
    clearTimeout(timer)
    ctrl?.abort()
    ctrl = null
  }
  return {
    update(q: Q) {
      cancel()
      const k = opts.key(q)
      latest = k
      timer = setTimeout(() => {
        const c = new AbortController()
        ctrl = c
        const current = () => !c.signal.aborted && latest === k
        opts.run(q, c.signal).then(
          (r) => current() && opts.onResult(q, r),
          (e) => current() && opts.onError?.(q, e),
        )
      }, opts.delay)
    },
    cancel,
  }
}

/**
 * The dropdown's highlighted row: -1 is the text box itself. `moved`: the
 * person chose a row (arrows, hover) since they last typed; until then the
 * box may pre-select its best row, which ↑/↓ start from (`from`).
 */
export interface ComboState {
  open: boolean
  active: number
  moved?: boolean
}

export type ComboAction =
  | { type: 'open' }
  | { type: 'close' }
  | { type: 'typed' }
  | { type: 'move'; delta: 1 | -1; count: number; from?: number }
  | { type: 'edge'; to: 'first' | 'last'; count: number }
  | { type: 'hover'; index: number }

export const COMBO_CLOSED: ComboState = { open: false, active: -1 }

/** ↑/↓ cycle through the rows and back to the box; typing un-highlights; opening with ↓ lands on the first row. */
export function comboReducer(s: ComboState, a: ComboAction): ComboState {
  switch (a.type) {
    case 'open':
      return s.open ? s : { open: true, active: -1 }
    case 'close':
      return COMBO_CLOSED
    case 'typed':
      return { open: true, active: -1 }
    case 'hover':
      return { ...s, active: a.index, moved: true }
    case 'edge':
      return a.count === 0 ? { open: true, active: -1 } : { open: true, active: a.to === 'first' ? 0 : a.count - 1, moved: true }
    case 'move': {
      if (a.count === 0) return { open: true, active: -1 }
      if (!s.open) return { open: true, active: a.delta === 1 ? 0 : a.count - 1, moved: true }
      // -1 (the box) sits between the last row and the first.
      const span = a.count + 1
      const at = s.moved ? s.active : (a.from ?? s.active)
      const next = ((at + 1 + a.delta + span) % span) - 1
      return { open: true, active: next, moved: true }
    }
  }
}

// --- recent searches (per person, this browser) -----------------------------

const RECENT_MAX = 5
const recentKey = (userId: string) => `drive.recentSearches.${userId}`

export function readRecent(userId: string): string[] {
  try {
    const raw = localStorage.getItem(recentKey(userId))
    const list: unknown = raw ? JSON.parse(raw) : []
    return Array.isArray(list) ? list.filter((x): x is string => typeof x === 'string').slice(0, RECENT_MAX) : []
  } catch {
    return []
  }
}

function writeRecent(userId: string, list: string[]) {
  try {
    localStorage.setItem(recentKey(userId), JSON.stringify(list))
  } catch {
    // Private mode or full storage: recents are a convenience.
  }
}

/** Newest first, no repeats (ignoring case), at most five. */
export function addRecent(userId: string, q: string): string[] {
  const v = q.trim()
  if (!v) return readRecent(userId)
  const next = [v, ...readRecent(userId).filter((x) => x.toLowerCase() !== v.toLowerCase())].slice(0, RECENT_MAX)
  writeRecent(userId, next)
  return next
}

export function removeRecent(userId: string, q: string): string[] {
  const next = readRecent(userId).filter((x) => x !== q)
  writeRecent(userId, next)
  return next
}

// --- paged results ----------------------------------------------------------

/**
 * The hits of every loaded page, each node once. A browse pages by offset,
 * so a file that arrives between pages shifts the next page by one and
 * repeats a hit already shown (and React would see the same key twice).
 */
export function uniqueHits<H extends { node: { id: string } }>(pages: readonly { items: readonly H[] }[] | undefined): H[] {
  const seen = new Set<string>()
  const out: H[] = []
  for (const p of pages ?? []) {
    for (const h of p.items) {
      if (seen.has(h.node.id)) continue
      seen.add(h.node.id)
      out.push(h)
    }
  }
  return out
}

// --- opening a hit ----------------------------------------------------------

/**
 * Where a hit opens. Folders go inside; files open in their folder, previewed
 * (the live box) or selected with details (the results page, maybe at a
 * snippet's locator). Without a readable folder, the item's own link decides.
 */
export function hitPath(
  hit: { node: { id: string; kind: string; parent_id: string | null }; location?: { id: string } | null },
  rootId: string,
  opts: { open: 'preview' | 'select'; at?: string } = { open: 'preview' },
): string {
  const n = hit.node
  const folderPath = (id: string) => (id === rootId ? '/' : `/f/${id}`)
  if (n.kind === 'folder') return folderPath(n.id)
  const parent = hit.location?.id ?? null
  // The item's own link keeps the locator as its fragment.
  if (!parent) return `/n/${n.id}${opts.at ? `#${opts.at}` : ''}`
  const p = new URLSearchParams(opts.open === 'preview' ? { preview: n.id } : { sel: n.id })
  if (opts.at) p.set('at', opts.at)
  return `${folderPath(parent)}?${p}`
}
