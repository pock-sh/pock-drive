// A pure keyboard/mouse selection model for ordered lists (Finder semantics).
//
// - click: select only that item, set anchor + focus
// - cmd/ctrl-click: toggle that item, move anchor + focus to it
// - shift-click: select the range anchor..item (replacing the selection; with
//   cmd/ctrl it is added to the existing selection); anchor stays put
// - arrows: move focus; with shift, extend the range from the anchor
// - selectAll / clear

export interface Selection {
  readonly selected: ReadonlySet<string>
  readonly anchor: string | null
  readonly focus: string | null
}

export const emptySelection: Selection = { selected: new Set(), anchor: null, focus: null }

export interface Modifiers {
  shift?: boolean
  /** cmd on macOS, ctrl elsewhere */
  toggle?: boolean
}

function range(ids: readonly string[], a: string, b: string): string[] {
  const i = ids.indexOf(a)
  const j = ids.indexOf(b)
  if (i < 0 || j < 0) return j >= 0 ? [b] : []
  const [lo, hi] = i <= j ? [i, j] : [j, i]
  return ids.slice(lo, hi + 1)
}

export function clickSelect(s: Selection, ids: readonly string[], id: string, mod: Modifiers = {}): Selection {
  if (mod.shift) {
    const anchor = s.anchor && ids.includes(s.anchor) ? s.anchor : id
    const r = range(ids, anchor, id)
    const selected = new Set(mod.toggle ? [...s.selected, ...r] : r)
    return { selected, anchor, focus: id }
  }
  if (mod.toggle) {
    const selected = new Set(s.selected)
    if (selected.has(id)) selected.delete(id)
    else selected.add(id)
    return { selected, anchor: id, focus: id }
  }
  return { selected: new Set([id]), anchor: id, focus: id }
}

/** Move focus by `delta` rows (or to an absolute index with `to`). */
export function moveFocus(
  s: Selection,
  ids: readonly string[],
  delta: number,
  mod: Modifiers & { to?: 'start' | 'end' } = {},
): Selection {
  if (ids.length === 0) return s
  let idx: number
  const cur = s.focus ? ids.indexOf(s.focus) : -1
  if (mod.to === 'start') idx = 0
  else if (mod.to === 'end') idx = ids.length - 1
  else if (cur < 0) idx = delta >= 0 ? 0 : ids.length - 1
  else idx = Math.min(ids.length - 1, Math.max(0, cur + delta))
  const id = ids[idx]!
  if (mod.shift) {
    const anchor = s.anchor && ids.includes(s.anchor) ? s.anchor : (s.focus ?? id)
    return { selected: new Set(range(ids, anchor, id)), anchor, focus: id }
  }
  if (mod.toggle) {
    // cmd+arrow moves focus without changing selection
    return { ...s, focus: id }
  }
  return { selected: new Set([id]), anchor: id, focus: id }
}

export function selectAll(ids: readonly string[], s: Selection = emptySelection): Selection {
  return { selected: new Set(ids), anchor: s.anchor ?? ids[0] ?? null, focus: s.focus ?? ids[0] ?? null }
}

export function clearSelection(s: Selection): Selection {
  return { selected: new Set(), anchor: s.focus, focus: s.focus }
}

export function selectOnly(id: string): Selection {
  return { selected: new Set([id]), anchor: id, focus: id }
}

/** Drop ids that left the list (deleted, moved) and keep focus valid. */
export function reconcile(s: Selection, ids: readonly string[]): Selection {
  const present = new Set(ids)
  let changed = false
  const selected = new Set<string>()
  for (const id of s.selected) {
    if (present.has(id)) selected.add(id)
    else changed = true
  }
  const anchor = s.anchor && present.has(s.anchor) ? s.anchor : null
  const focus = s.focus && present.has(s.focus) ? s.focus : null
  if (!changed && anchor === s.anchor && focus === s.focus) return s
  return { selected, anchor, focus }
}

/** Ordered list of selected ids, in list order. */
export function selectedInOrder(s: Selection, ids: readonly string[]): string[] {
  return ids.filter((id) => s.selected.has(id))
}
