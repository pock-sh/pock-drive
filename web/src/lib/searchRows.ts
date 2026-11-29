// The search box's dropdown as rows: what it shows, in which group, and
// which row Enter opens before anyone presses an arrow. Pure, so the box
// stays thin and the rules are tested here (searchRows.test.ts).
//
// Before typing: what you opened recently, then your recent searches.
// Typing: Folders, Files (names), Inside files (contents, once typing
// pauses), then "Search everything". Names rank as the server ranks them
// (docs/search.md, "Names above contents"); items you pinned or opened that
// match by name show at once, before the server answers.
import type { DriveNode, PathSegment, SearchHit, SearchSnippet } from '../api/types'

export type Section = 'recent' | 'folders' | 'files' | 'content'

export const SECTION_LABEL: Record<Section, string> = {
  recent: 'Recently opened',
  folders: 'Folders',
  files: 'Files',
  content: 'Inside files',
}

export interface NodeRow {
  kind: 'node'
  section: Section
  node: DriveNode
  path: PathSegment[]
  location?: { id: string; name: string } | null
  snippet?: SearchSnippet
  /** Name class, as the server's: 5 exact, 4 prefix, 3 words, 2 contains, 1 near, 0 none. */
  cls: number
  pinned: boolean
  recent: boolean
}

export type Row = NodeRow | { kind: 'query'; q: string } | { kind: 'all' }

/** An item from the person's own lists (pins, recently opened). */
export type LocalNode = DriveNode & { path?: PathSegment[]; location?: PathSegment | null; frecency?: number }

export const NAME_CLASS: Record<NonNullable<SearchHit['name_match']>, number> = { exact: 5, prefix: 4, words: 3, contains: 2, partial: 1, typo: 1, tag: 1 }

/**
 * The box's timing, and its first-result budget. Names: asked 120 ms after
 * typing pauses; the server answers a name search in under 150 ms at 120k
 * files (TestScale), so names show within ~300 ms. Your own pinned and
 * opened items that match show at once (no request). Contents: asked once
 * typing has paused 250 ms with 3 or more characters; the server waits at
 * most 400 ms for the query's embedding, so they follow within ~800 ms.
 * Every new keystroke cancels the requests in flight (SearchBox.test.tsx).
 */
export const NAMES_DELAY = 120
export const CONTENT_DELAY = 250
export const CONTENT_MIN_CHARS = 3

export const MAX_FOLDERS = 5
export const MAX_FILES = 5
export const MAX_CONTENT = 3
export const MAX_RECENT = 6

// Letters NFD doesn't take apart (the server's fold table has them too).
const EXTRA_FOLD: Record<string, string> = { ø: 'o', đ: 'd', ł: 'l', ħ: 'h', ŧ: 't', ı: 'i', æ: 'ae', œ: 'oe', ß: 'ss' }

/** Lower case, accents off: "Café Mjölnir" → "cafe mjolnir". */
export function foldName(s: string): string {
  return s
    .toLowerCase()
    .normalize('NFD')
    .replace(/\p{M}+/gu, '')
    .replace(/[øđłħŧıæœß]/g, (c) => EXTRA_FOLD[c] ?? c)
}

/** As the server compares names: folded, a file's extension off, punctuation runs one space. */
export function normName(name: string, kind: string): string {
  const base = kind === 'file' ? name.replace(/\.[^.]*$/, '') : name
  return foldName(base)
    .replace(/[^\p{L}\p{N}]+/gu, ' ')
    .trim()
}

/** How a name matches what was typed (the server's classes, without its stemming). */
export function nameClass(q: string, name: string, kind: string): number {
  const nq = normName(q, 'folder')
  if (!nq) return 0
  const nn = normName(name, kind)
  if (nn === nq) return 5
  if (nn.startsWith(nq)) return 4
  const words = nq.split(' ')
  const parts = nn.split(' ')
  if (words.every((w) => parts.some((p) => p.startsWith(w)))) return 3
  if (words.every((w) => nn.includes(w))) return 2
  return 0
}

/** "Drive › Projects › Avengers Tower", the last few folders when it's long. */
export function pathLabel(path: readonly PathSegment[] | undefined, keep = 3): string {
  if (!path || path.length === 0) return ''
  const names = path.map((s) => s.name)
  return names.length > keep ? ['…', ...names.slice(-keep)].join(' › ') : names.join(' › ')
}

export interface RowsIn {
  q: string
  /** Name matches (quick=1), maybe answering an earlier query (`fresh` false). */
  names: SearchHit[] | null
  fresh: boolean
  /** Matches inside files (lite=1), when they answer this query. */
  content: SearchHit[] | null
  visits: readonly LocalNode[]
  pins: readonly LocalNode[]
  searches: readonly string[]
}

export interface Rows {
  rows: Row[]
  /** The row Enter opens before an arrow is pressed; -1: Enter searches everything. */
  preselect: number
}

function fromHit(h: SearchHit, section: Section, pinned: Set<string>, opened: Map<string, number>, q: string): NodeRow {
  const cls = h.name_match ? NAME_CLASS[h.name_match] : section === 'content' ? 0 : nameClass(q, h.node.name, h.node.kind)
  return {
    kind: 'node',
    section,
    node: h.node,
    path: h.path ?? [],
    location: h.location ?? null,
    snippet: section === 'content' ? h.snippets.find((s) => s.text) : undefined,
    cls,
    pinned: pinned.has(h.node.id),
    recent: opened.has(h.node.id),
  }
}

function fromLocal(n: LocalNode, section: Section, cls: number, pinned: Set<string>, opened: Map<string, number>): NodeRow {
  const { path, location, frecency: _f, ...node } = n
  return { kind: 'node', section, node: node as DriveNode, path: path ?? [], location: location?.id ? { id: location.id, name: location.name } : null, cls, pinned: pinned.has(n.id), recent: opened.has(n.id) }
}

export function buildRows(x: RowsIn): Rows {
  const q = x.q.trim()
  const pinned = new Set(x.pins.map((p) => p.id))
  const opened = new Map(x.visits.map((v, i) => [v.id, v.frecency ?? x.visits.length - i]))
  if (!q) {
    const rows: Row[] = [...x.visits.slice(0, MAX_RECENT).map((v) => fromLocal(v, 'recent', 0, pinned, opened)), ...x.searches.map((s) => ({ kind: 'query' as const, q: s }))]
    return { rows, preselect: -1 }
  }

  // Name rows: the server's, then the person's own pins and opens that match by name.
  const byId = new Map<string, { row: NodeRow; order: number; server: boolean }>()
  ;(x.names ?? []).forEach((h, i) => byId.set(h.node.id, { row: fromHit(h, h.node.kind === 'folder' ? 'folders' : 'files', pinned, opened, q), order: i, server: true }))
  for (const n of [...x.pins, ...x.visits]) {
    if (byId.has(n.id)) continue
    const cls = nameClass(q, n.name, n.kind)
    if (cls >= 3) byId.set(n.id, { row: fromLocal(n, n.kind === 'folder' ? 'folders' : 'files', cls, pinned, opened), order: 1000, server: false })
  }
  const ranked = [...byId.values()].sort(
    (a, b) => b.row.cls - a.row.cls || Number(b.row.pinned) - Number(a.row.pinned) || (opened.get(b.row.node.id) ?? 0) - (opened.get(a.row.node.id) ?? 0) || a.order - b.order,
  )
  const folders = ranked.filter((r) => r.row.section === 'folders').slice(0, MAX_FOLDERS)
  const files = ranked.filter((r) => r.row.section === 'files').slice(0, MAX_FILES)
  const shown = new Set([...folders, ...files].map((r) => r.row.node.id))
  const content = (x.content ?? [])
    .filter((h) => !shown.has(h.node.id))
    .slice(0, MAX_CONTENT)
    .map((h) => fromHit(h, 'content', pinned, opened, q))

  const rows: Row[] = [...folders.map((r) => r.row), ...files.map((r) => r.row), ...content, { kind: 'all' }]

  // Enter opens the best name when it is the one meant: an exact, prefix or
  // every-word name (folders first on a tie), or a pinned one that holds the
  // words. Server rows only count once they answer this query; the person's
  // own items count at once only when they are exact or prefix.
  let preselect = -1
  let best = -1
  const all = [...folders, ...files]
  all.forEach((r, i) => {
    const usable = r.server ? x.fresh : r.row.cls >= 4
    if (!usable) return
    const ok = r.row.cls >= 3 || (r.row.pinned && r.row.cls >= 2)
    if (!ok) return
    const score = r.row.cls * 2 + (r.row.pinned ? 1 : 0)
    if (score > best) {
      best = score
      preselect = i
    }
  })
  return { rows, preselect }
}
