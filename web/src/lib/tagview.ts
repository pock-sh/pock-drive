import type { DriveNode, Tag, TagRule, TagsIn } from '../api/types'

// Tag columns, sorting and grouping over a listing. Every node
// carries its effective tags, own first; for a property the server has
// already applied shadowing, so a node shows its own value(s) or the
// nearest folder's, never both.

/** A saved search keeps at most this many columns. */
export const MAX_COLUMNS = 12
/** Grouping and the board load pages until this many nodes, then stop and say so. */
export const GROUP_LIMIT = 1000
/** The group key of nodes without the property. */
export const NO_VALUE = ''

export type ListSortKey = 'name' | 'updated' | 'size' | `tag:${string}`

export function tagSortKey(name: string): ListSortKey {
  return `tag:${name}`
}

/** The values a node has for a property, own first (as the server returns them). */
export function valuesOf(n: DriveNode, name: string): Tag[] {
  return (n.tags ?? []).filter((t) => t.name === name && t.value !== undefined)
}

/** Property names on these nodes (labels have no value and make no column), A–Z. */
export function propertyNames(nodes: readonly DriveNode[]): string[] {
  const names = new Set<string>()
  for (const n of nodes) for (const t of n.tags ?? []) if (t.value !== undefined) names.add(t.name)
  return [...names].sort()
}

/** Every value of this property on these nodes is a number: the column aligns right. */
export function isNumeric(nodes: readonly DriveNode[], name: string): boolean {
  let any = false
  for (const n of nodes) {
    for (const t of valuesOf(n, name)) {
      if (t.num === undefined) return false
      any = true
    }
  }
  return any
}

/** No tag columns, so none are numeric: one shared set, so memoised rows don't re-render for nothing. */
export const NO_NUMERIC: ReadonlySet<string> = new Set()

/** The tag columns whose values are all numbers here (they align right). */
export function numericColumns(nodes: readonly DriveNode[], columns: readonly string[]): ReadonlySet<string> {
  if (columns.length === 0) return NO_NUMERIC
  return new Set(columns.filter((c) => isNumeric(nodes, c)))
}

const text = new Intl.Collator(undefined, { sensitivity: 'base', numeric: true })

/** As the server sorts: numbers numerically, then text. */
export function compareValues(a: Tag, b: Tag): number {
  if (a.num !== undefined && b.num !== undefined) return a.num - b.num
  if (a.num !== undefined) return -1
  if (b.num !== undefined) return 1
  return text.compare(a.value ?? '', b.value ?? '')
}

/** Sorted by a property's first value; nodes without it stay last either way, in their order. */
export function sortByTag(nodes: readonly DriveNode[], name: string, order: 'asc' | 'desc'): DriveNode[] {
  const keyed = nodes.map((n, i) => ({ n, i, v: valuesOf(n, name)[0] }))
  keyed.sort((a, b) => {
    if (!a.v || !b.v) return a.v ? -1 : b.v ? 1 : a.i - b.i
    const c = compareValues(a.v, b.v)
    return (order === 'asc' ? c : -c) || a.i - b.i
  })
  return keyed.map((k) => k.n)
}

export interface TagGroup {
  /** lower(value), as the server compares values; NO_VALUE for the rest. */
  key: string
  /** The value as first seen, or null for "No value". */
  value: string | null
  /** A tag carrying the value, for showing and ordering it. */
  tag?: Tag
  nodes: DriveNode[]
}

/**
 * Sections per value of a property, ordered as values sort, "No value" last.
 * A node with several values is listed under each of them, so a section's
 * count matches the facets; the copies are one node for selection.
 * `extra` adds empty sections for values known elsewhere (the board's drop targets).
 */
export function groupByTag(nodes: readonly DriveNode[], name: string, extra: readonly string[] = []): TagGroup[] {
  const groups = new Map<string, TagGroup>()
  const none: TagGroup = { key: NO_VALUE, value: null, nodes: [] }
  for (const n of nodes) {
    const vals = valuesOf(n, name)
    if (vals.length === 0) {
      none.nodes.push(n)
      continue
    }
    const mine = new Set<string>()
    for (const v of vals) {
      const key = v.value!.toLowerCase()
      if (mine.has(key)) continue
      mine.add(key)
      let g = groups.get(key)
      if (!g) groups.set(key, (g = { key, value: v.value!, tag: v, nodes: [] }))
      g.nodes.push(n)
    }
  }
  for (const value of extra) {
    const key = value.toLowerCase()
    if (!key || groups.has(key)) continue
    const num = Number(value)
    const tag: Tag = { tag: `${name}:${value}`, name, value, num: value.trim() && Number.isFinite(num) ? num : undefined, source: 'person', at: '' }
    groups.set(key, { key, value, tag, nodes: [] })
  }
  const out = [...groups.values()].sort((a, b) => compareValues(a.tag!, b.tag!))
  out.push(none)
  return out
}

function ownTag(name: string, value: string): Tag {
  const num = Number(value)
  return { tag: `${name}:${value}`, name, value, num: value.trim() && Number.isFinite(num) ? num : undefined, source: 'person', at: new Date().toISOString() }
}

/** `name:value` split at the first colon. */
function splitTag(t: string): { name: string; value: string } {
  const i = t.indexOf(':')
  return { name: t.slice(0, i), value: t.slice(i + 1) }
}

/**
 * The node as it will be once `body` is applied to its `name` values: `set`
 * replaces every value (an inherited one too: an own value shadows it),
 * `remove` drops own values, `add` adds own values. Own tags come first, as
 * the server returns them.
 */
export function patchTags(n: DriveNode, name: string, body: TagsIn): DriveNode {
  let tags = n.tags ?? []
  if (body.set?.length) tags = [...body.set.map((t) => ownTag(name, splitTag(t).value)), ...tags.filter((t) => t.name !== name || t.value === undefined)]
  if (body.remove?.length) {
    const gone = new Set(body.remove.map((t) => splitTag(t).value.toLowerCase()))
    tags = tags.filter((t) => t.name !== name || t.value === undefined || !!t.inherited_from || !gone.has(t.value.toLowerCase()))
  }
  if (body.add?.length) {
    const own = tags.filter((t) => !t.inherited_from)
    tags = [...own, ...body.add.map((t) => ownTag(name, splitTag(t).value)), ...tags.filter((t) => !!t.inherited_from)]
  }
  return { ...n, tags }
}

/** Does the namespace rule covering `name` (longest prefix, as core.ruleFor) say it holds one value? */
export function isSingle(rules: readonly TagRule[], name: string): boolean {
  let best: TagRule | null = null
  for (const r of rules) {
    if ((name === r.prefix || name.startsWith(`${r.prefix}.`)) && (!best || r.prefix.length > best.prefix.length)) best = r
  }
  return !!best?.single
}

export type MovePlan = { body: TagsIn } | { inheritedFrom: { name?: string } } | null

/**
 * What moving one listing of a node from the section `from` (a group key) to
 * the value `to` (null: "No value") writes. With several own values only
 * the moved one changes (`remove` + `add`), so the others survive; with one,
 * or an inherited value, or a `single` name, `set`. "No value" removes just
 * that value, and can't take an inherited one. null: nothing to write.
 */
export function planMove(n: DriveNode, name: string, from: string, to: string | null, single: boolean): MovePlan {
  const toKey = to === null ? NO_VALUE : to.toLowerCase()
  if (toKey === from) return null
  const vals = valuesOf(n, name)
  const own = vals.filter((t) => !t.inherited_from)
  const moved = from === NO_VALUE ? undefined : vals.find((t) => t.value!.toLowerCase() === from)
  if (to === null) {
    if (!moved) return null
    if (moved.inherited_from) return { inheritedFrom: moved.inherited_from }
    return { body: { remove: [moved.tag] } }
  }
  const set = `${name}:${to}`
  if (single || !moved || moved.inherited_from || own.length <= 1) return { body: { set: [set] } }
  // Already has the target value too: only the moved one goes.
  if (own.some((t) => t.value!.toLowerCase() === toKey)) return { body: { remove: [moved.tag] } }
  return { body: { remove: [moved.tag], add: [set] } }
}

// --- remembered per folder -----------------------------------------------------

function read(key: string): string | null {
  try {
    return localStorage.getItem(key)
  } catch {
    return null
  }
}

function write(key: string, value: string | null) {
  try {
    if (value === null) localStorage.removeItem(key)
    else localStorage.setItem(key, value)
  } catch {
    // Private windows and blocked storage: the choice lasts until reload.
  }
}

/** `drive.cols.<folderId|search>`: the tag columns chosen there. */
export function readColumns(scope: string): string[] {
  try {
    const v: unknown = JSON.parse(read(`drive.cols.${scope}`) ?? '[]')
    return Array.isArray(v) ? v.filter((x): x is string => typeof x === 'string').slice(0, MAX_COLUMNS) : []
  } catch {
    return []
  }
}

export function writeColumns(scope: string, cols: readonly string[]) {
  write(`drive.cols.${scope}`, cols.length ? JSON.stringify(cols) : null)
}

/** `drive.group.<folderId|search>`: the property grouped by there ('' none). */
export function readGroupBy(scope: string): string {
  return read(`drive.group.${scope}`) ?? ''
}

export function writeGroupBy(scope: string, name: string) {
  write(`drive.group.${scope}`, name || null)
}
