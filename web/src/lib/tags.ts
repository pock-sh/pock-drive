// Tags: `name`
// or `name:value`. The rules mirror api/internal/core/tags_syntax.go so the
// input can say what's wrong before the server does.

export type TagRef = { name: string; value?: string }

const MAX_NAME = 120
const MAX_SEGMENTS = 8
const MAX_SEGMENT = 40
const MAX_VALUE = 200
const SEGMENT = /^[a-z0-9][a-z0-9_-]*$/
// Go's unicode.IsControl: C0, DEL and C1.
// eslint-disable-next-line no-control-regex
const CONTROL = /[\u0000-\u001f\u007f-\u009f]/
// Go's unicode.IsSpace (what strings.TrimSpace trims): unlike String.trim it
// includes U+0085 and leaves U+FEFF alone.
const SPACE = '[\\t\\n\\v\\f\\r \\u0085\\u00a0\\u1680\\u2000-\\u200a\\u2028\\u2029\\u202f\\u205f\\u3000]'
const EDGE_SPACE = new RegExp(`^${SPACE}+|${SPACE}+$`, 'g')
// eslint-disable-next-line no-control-regex
const NON_ASCII = /[^\u0000-\u007f]/
const NUMBER = /^-?[0-9]+(\.[0-9]+)?$/

/** strings.TrimSpace. */
export function goTrim(s: string): string {
  return s.replace(EDGE_SPACE, '')
}

export function isTagError(r: TagRef | { error: string }): r is { error: string } {
  return 'error' in r
}

const SEGMENT_RULE = 'tag name segments use a-z, 0-9, _ and - and start with a letter or digit'

function parseName(s: string): string | { error: string } {
  const trimmed = goTrim(s)
  if (!trimmed) return { error: 'tag name is empty' }
  // Only ASCII can pass the segment rule, and on ASCII toLowerCase is Go's
  // strings.ToLower; refusing the rest first keeps `İ` a plain error.
  if (NON_ASCII.test(trimmed)) return { error: SEGMENT_RULE }
  const name = trimmed.toLowerCase()
  if (name.length > MAX_NAME) return { error: 'tag name is longer than 120 characters' }
  const segs = name.split('.')
  if (segs.length > MAX_SEGMENTS) return { error: 'tag name has more than 8 segments' }
  for (const seg of segs) {
    if (seg.length > MAX_SEGMENT) return { error: 'tag name segment is longer than 40 characters' }
    if (!SEGMENT.test(seg)) return { error: SEGMENT_RULE }
  }
  return name
}

/** Normalises `name` or `name:value`. Only the first colon splits, so values may hold colons, dots and spaces. */
export function parseTag(s: string): TagRef | { error: string } {
  const i = s.indexOf(':')
  const name = parseName(i < 0 ? s : s.slice(0, i))
  if (typeof name !== 'string') return name
  if (i < 0) return { name }
  const value = goTrim(s.slice(i + 1))
  if (!value) return { error: 'tag value is empty' }
  if ([...value].length > MAX_VALUE) return { error: 'tag value is longer than 200 characters' }
  if (CONTROL.test(value)) return { error: 'tag value has a control character' }
  return { name, value }
}

export function formatTag(t: TagRef): string {
  return t.value === undefined || t.value === '' ? t.name : `${t.name}:${t.value}`
}

/**
 * Groups by top-level namespace for headings: the first segment of the name,
 * so `model.size` and `status:review` (a one-word property) both have one.
 * Namespaces A–Z, then plain one-word labels (`urgent`, key ''); own tags
 * before inherited ones within a group, otherwise in input order.
 */
export function groupByNamespace<T extends { name: string; value?: string; inherited_from?: unknown }>(tags: T[]): [string, T[]][] {
  const groups = new Map<string, T[]>()
  for (const t of tags) {
    const plain = !t.name.includes('.') && (t.value === undefined || t.value === '')
    const ns = plain ? '' : t.name.split('.')[0]!
    const g = groups.get(ns)
    if (g) g.push(t)
    else groups.set(ns, [t])
  }
  const own = (t: T) => (t.inherited_from ? 1 : 0)
  return [...groups.entries()]
    .sort(([a], [b]) => (a === b ? 0 : a === '' ? 1 : b === '' ? -1 : a < b ? -1 : 1))
    .map(([ns, list]): [string, T[]] => [ns, [...list].sort((x, y) => own(x) - own(y))])
}

/** Filters live in the URL as repeated `?tag=`, so a filtered view is a link. */
export function filtersFromParams(p: URLSearchParams): string[] {
  return p.getAll('tag')
}

/**
 * The filter for exactly this tag. A label filters as itself (it and what's
 * below it); a property value that the filter syntax would read as `*`, a
 * comparison or a range is escaped with `=` (`spec:=>5` is the value `>5`).
 */
export function filterForTag(tag: string): string {
  const i = tag.indexOf(':')
  if (i < 0) return tag
  const value = tag.slice(i + 1)
  const range = value.indexOf('..')
  const looksSpecial = value === '*' || /^[<>=]/.test(value) || (range >= 0 && NUMBER.test(goTrim(value.slice(0, range))))
  return looksSpecial ? `${tag.slice(0, i)}:=${value}` : tag
}

/** The drive filtered by exactly `tag`: the top level, or the given folder. */
export function tagHref(tag: string, folderId?: string): string {
  const qs = new URLSearchParams([['tag', filterForTag(tag)]]).toString()
  return `${folderId ? `/f/${encodeURIComponent(folderId)}` : '/'}?${qs}`
}

/** A copy of `p` whose filters are exactly `filters`, in that order; other params stay. */
export function withFilters(p: URLSearchParams, filters: readonly string[]): URLSearchParams {
  const out = new URLSearchParams()
  for (const [k, v] of p) if (k !== 'tag') out.append(k, v)
  for (const f of filters) out.append('tag', f)
  return out
}

/** One filter, read the way core.ParseTagFilter reads it (`=` escapes a value that looks like a pattern). */
export type FilterRef = {
  neg: boolean
  name: string
  op: 'under' | 'eq' | 'any' | 'range' | 'ge' | 'le' | 'gt' | 'lt'
  value?: string
  a?: number
  b?: number
}

const COMPARE: [string, FilterRef['op']][] = [
  ['>=', 'ge'],
  ['<=', 'le'],
  ['>', 'gt'],
  ['<', 'lt'],
]

function num(s: string): number | null {
  const t = goTrim(s)
  return NUMBER.test(t) ? Number(t) : null
}

/** Reads a filter string; null when the server would refuse it. */
export function parseFilter(f: string): FilterRef | null {
  let s = goTrim(f)
  const neg = s.startsWith('-')
  if (neg) s = s.slice(1)
  const i = s.indexOf(':')
  const name = parseTag(i < 0 ? s : s.slice(0, i))
  if (isTagError(name)) return null
  if (i < 0) return { neg, name: name.name, op: 'under' }
  const val = goTrim(s.slice(i + 1))
  if (!val) return null
  if (val.startsWith('=')) {
    const v = goTrim(val.slice(1))
    return v ? { neg, name: name.name, op: 'eq', value: v } : null
  }
  if (val === '*') return { neg, name: name.name, op: 'any' }
  for (const [prefix, op] of COMPARE) {
    if (val.startsWith(prefix)) {
      const a = num(val.slice(prefix.length))
      return a === null ? null : { neg, name: name.name, op, a }
    }
  }
  const r = val.indexOf('..')
  if (r >= 0 && num(val.slice(0, r)) !== null) {
    const a = num(val.slice(0, r))!
    const b = num(val.slice(r + 2))
    return b === null ? null : { neg, name: name.name, op: 'range', a: Math.min(a, b), b: Math.max(a, b) }
  }
  return { neg, name: name.name, op: 'eq', value: val }
}

/**
 * The group a filter belongs to, as core.TagFilterGroup has it: a label's
 * parent name (a top-level label is its own group), a property's name.
 * Positives in one group are OR-ed; groups and negatives are AND-ed.
 */
export function filterGroup(f: FilterRef): string {
  if (f.op === 'under') {
    const i = f.name.lastIndexOf('.')
    if (i >= 0) return f.name.slice(0, i)
  }
  return f.name
}

/** Is `f` exactly "this property has this value" (case-insensitive, as the server compares)? */
export function isValueFilter(f: FilterRef, name: string, value: string): boolean {
  return f.op === 'eq' && f.name === name && f.value?.toLowerCase() === value.toLowerCase()
}

/** The range filter for a property: `a..b`, or `>=a` / `<=b` when one side is empty; null when both are. */
export function rangeFilter(name: string, min: number | null, max: number | null): string | null {
  if (min === null && max === null) return null
  if (min !== null && max !== null) return `${name}:${Math.min(min, max)}..${Math.max(min, max)}`
  return min !== null ? `${name}:>=${min}` : `${name}:<=${max}`
}

/** A numeric filter's bounds, for the min/max inputs. */
export function rangeOf(f: FilterRef): { min: number | null; max: number | null } | null {
  switch (f.op) {
    case 'range':
      return { min: f.a!, max: f.b! }
    case 'ge':
    case 'gt':
      return { min: f.a!, max: null }
    case 'le':
    case 'lt':
      return { min: null, max: f.a! }
    default:
      return null
  }
}

/** What a filter asks for, in words: "Vitra", "10–20", "≥ 10", "any value". Labels give their leaf. */
export function filterValueText(f: FilterRef): string {
  switch (f.op) {
    case 'under':
      return f.name.slice(f.name.lastIndexOf('.') + 1)
    case 'eq':
      return f.value ?? ''
    case 'any':
      return 'any value'
    case 'range':
      return `${f.a}–${f.b}`
    case 'ge':
      return `≥ ${f.a}`
    case 'le':
      return `≤ ${f.a}`
    case 'gt':
      return `> ${f.a}`
    case 'lt':
      return `< ${f.a}`
  }
}
