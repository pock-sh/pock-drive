// Discovery: a file's search index state, how alike two files are, saved
// searches <-> the search page's filters, and links into a file at a page.
// Pure, so the components stay thin.
import type { DriveNode, IndexState, SavedSearch, SavedSearchInput } from '../api/types'
import { locatorFragment, plural } from './format'
import { SEARCH_TYPES, SEARCH_TYPE_INFO, filtersToParams, localDate, type SearchFilters, type SearchType } from './search'
import { filterValueText, parseFilter, withFilters } from './tags'

// --- index state -------------------------------------------------------------

export type IndexTone = 'good' | 'quiet' | 'busy' | 'warn' | 'danger'

export interface IndexInfo {
  state: IndexState
  /** The details pane line: "Indexed for search · 14 passages". */
  label: string
  /** The tooltip: what it means and what happens next. */
  detail: string
  tone: IndexTone
  /** Worth a dot in the file list. Done (or never-to-be) states stay unmarked. */
  flag: boolean
}

/** The older coarse field, for an API without index_state. */
function fromIndexed(n: DriveNode): IndexState {
  switch (n.indexed) {
    case 'pending':
      return 'pending'
    case 'semantic':
      return 'indexed'
    case 'text':
      return 'failed'
    default:
      return 'skipped'
  }
}

const isImage = (n: DriveNode) => (n.mime ?? '').startsWith('image/')

/** What search knows of a file, in words; null for folders and shortcuts. */
export function indexInfo(n: DriveNode): IndexInfo | null {
  if (n.kind !== 'file') return null
  const state = n.index_state ?? fromIndexed(n)
  switch (state) {
    case 'indexed': {
      const p = n.index_passages
      const what = p ? plural(p, 'passage') : isImage(n) ? 'by what it shows' : ''
      return {
        state,
        label: what ? `Indexed for search · ${what}` : 'Indexed for search',
        detail: 'Search finds this file by its name, the words inside it and what they mean. Ask a folder can quote it.',
        tone: 'good',
        flag: false,
      }
    }
    case 'name_only':
      return {
        state,
        label: 'Searchable by name only',
        detail: 'Search can’t read inside this file (a scan, a drawing, video, an archive, or a file too large to read), so it finds it by its name.',
        tone: 'quiet',
        flag: false,
      }
    case 'pending':
      return {
        state,
        label: 'Waiting to index',
        detail: 'It’s being read for search. New files usually take under a minute.',
        tone: 'busy',
        flag: true,
      }
    case 'deferred':
      return {
        state,
        label: 'Waiting to index',
        detail: 'Search’s indexer is unavailable right now. This file is queued and will be indexed when it’s back; nothing to do.',
        tone: 'warn',
        flag: true,
      }
    case 'low_priority':
      return {
        state,
        label: 'Processed when the drive is quiet',
        detail:
          'Its uploader asked for this file to wait behind everything else. Previews and search inside it come when the drive is idle; opening it moves it up.',
        tone: 'quiet',
        flag: false,
      }
    case 'not_processed':
      return {
        state,
        label: 'Not processed yet',
        detail:
          'Its uploader asked the drive not to process this file until someone needs it. Open it to make its preview; it’s found by its name until then.',
        tone: 'quiet',
        flag: false,
      }
    case 'skipped':
      return {
        state,
        label: 'Not indexed',
        detail: 'Search doesn’t read this kind of file (video, audio, archives). It still finds it by its name.',
        tone: 'quiet',
        flag: false,
      }
    case 'failed':
      return {
        state,
        label: 'Couldn’t index',
        detail: 'Search couldn’t read this file, so it’s found by its name only. Uploading it again tries again.',
        tone: 'danger',
        flag: true,
      }
  }
}

/** A file whose processing its uploader deferred or skipped, still waiting. */
export function waitsForProcessing(n: DriveNode): boolean {
  return n.kind === 'file' && (n.index_state === 'low_priority' || n.index_state === 'not_processed')
}

// --- how alike ---------------------------------------------------------------

/** Cosine of content vectors, in words people use: never the raw number. */
export function matchStrength(similarity: number): 'Strong' | 'Related' {
  return similarity >= 0.9 ? 'Strong' : 'Related'
}

/** The folder part of a result's path: "/Drive/Projects/CBUS/Spec.pdf" → "Drive / Projects / CBUS". */
export function folderOfPath(path: string): string {
  const parts = path.split('/').filter(Boolean)
  return parts.slice(0, -1).join(' / ')
}

// --- saved searches <-> search filters ---------------------------------------

export interface SaveDraft {
  body: SavedSearchInput
  /** Filters a saved search can't keep, said so the person isn't surprised. */
  dropped: string[]
}

function daysSince(date: string, now: Date): number {
  const [y, m, d] = date.split('-').map(Number) as [number, number, number]
  const start = new Date(y, m - 1, d).getTime()
  const today = new Date(now.getFullYear(), now.getMonth(), now.getDate()).getTime()
  return Math.max(1, Math.round((today - start) / 86_400_000) + 1)
}

/**
 * The search page's words and filters as a saved search. Dates become
 * "modified in the last N days" counted from today, so the search stays live
 * ("last 7 days" means the last 7 days whenever it's opened); an end date
 * can't be kept.
 */
export function draftFromSearch(q: string, f: SearchFilters, now = new Date(), tags: readonly string[] = []): SaveDraft {
  const body: SavedSearchInput = { q: q.trim() }
  if (tags.length) body.tags = [...tags]
  const dropped: string[] = []
  if (f.types.length) body.type = [...f.types]
  if (f.after) body.modified_within_days = Math.min(3660, daysSince(f.after, now))
  if (f.before) dropped.push('the end date')
  if (f.owner) body.owner = f.owner
  if (f.folder) body.folder_id = f.folder
  return { body, dropped }
}

/** "Vitra, Herman Miller, not draft": tag filters in words, the first few. */
export function tagsSummary(tags: readonly string[], max = 3): string {
  const words = tags.slice(0, max).map((t) => {
    const f = parseFilter(t)
    if (!f) return t
    return f.neg ? `not ${filterValueText(f)}` : filterValueText(f)
  })
  return words.join(', ') + (tags.length > max ? ` and ${tags.length - max} more` : '')
}

/** A name to start from: the words, else the filters. */
export function suggestName(q: string, f: SearchFilters, tags: readonly string[] = []): string {
  const words = q.trim()
  if (words) return words.length > 60 ? `${words.slice(0, 59)}…` : words
  const types = f.types.map((t) => SEARCH_TYPE_INFO[t].label).join(', ')
  const tagged = tags.length ? tagsSummary(tags, 2) : ''
  return [types, tagged].filter(Boolean).join(' · ').slice(0, 200) || 'My search'
}

/** The search page URL that runs a saved search (to see or refine it there). */
export function searchUrlFor(s: SavedSearch, now = new Date()): string {
  const types = SEARCH_TYPES.filter((t) => s.type.includes(t)) as SearchType[]
  let after: string | null = null
  if (s.modified_within_days) {
    const d = new Date(now.getFullYear(), now.getMonth(), now.getDate() - (s.modified_within_days - 1))
    after = localDate(d)
  }
  const p = withFilters(filtersToParams(s.q, { types, after, before: null, owner: s.owner, folder: s.folder?.id ?? null }), s.tags ?? [])
  return `/search?${p}`
}

/** "PDFs, Drawings · Last 7 days · by me · in CBUS": what a saved search looks for. */
export function describeSaved(s: SavedSearch): string {
  const types = s.type.filter((t): t is SearchType => (SEARCH_TYPES as readonly string[]).includes(t))
  const days = s.modified_within_days
  const parts = [
    s.q ? `“${s.q}”` : '',
    types.map((t) => SEARCH_TYPE_INFO[t].label).join(', '),
    days ? (days === 1 ? 'Today' : `Last ${days} days`) : '',
    s.owner === 'me' ? 'Created by me' : s.owner_user ? `Created by ${s.owner_user.name}` : '',
    s.tags?.length ? `Tagged ${tagsSummary(s.tags, 2)}` : '',
    s.folder ? `in ${s.folder.name}` : '',
  ]
  return parts.filter(Boolean).join(' · ') || 'Everything'
}

// --- links into a file ---------------------------------------------------------

/** A positive page number from ?page=, else null. */
export function parsePage(v: string | null | undefined): number | null {
  if (!v || !/^\d+$/.test(v)) return null
  const n = Number(v)
  return n >= 1 && n <= 100_000 ? n : null
}

/**
 * Where in a file a stable link points: "#page=3" or "#t=83" (seconds), or
 * the older ?page=3. Anything else is ignored.
 */
export function linkLocator(search: string, hash: string): string | null {
  const frag = hash.replace(/^#/, '')
  if (/^(page=[1-9]\d{0,5}|t=\d{1,6}(\.\d+)?)$/.test(frag)) return frag
  const page = parsePage(new URLSearchParams(search).get('page'))
  return page ? `page=${page}` : null
}

/**
 * The query that opens a file over its folder: the preview, or at a locator,
 * the file selected and its preview opened there (?sel=&at=page=N or t=S, the
 * folder view's deep link).
 */
export function openFileQuery(id: string, at: string | null): string {
  const p = new URLSearchParams(at ? { sel: id, at } : { preview: id })
  return `?${p}`
}

/** In-app link for a passage: its file's stable link, at its page or moment when there is one. */
export function passageHref(p: { node_id: string; page?: number; locator?: Record<string, unknown> }): string {
  const at = p.page ? `page=${p.page}` : locatorFragment(p.locator)
  return `/n/${encodeURIComponent(p.node_id)}${at ? `#${at}` : ''}`
}
