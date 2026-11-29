// Where a suggestion list goes next to its field so that all of it can be
// seen: below when it fits, above when only that fits, otherwise below with
// the scroll container moved up to make room (never past the field itself).
// Pure, so the arithmetic is tested without a layout engine.

export type Span = { top: number; bottom: number }

export type Placement = {
  side: 'below' | 'above'
  /** Cap on the list's height; it scrolls inside beyond this. */
  maxHeight: number
  /** How far to scroll the container down first (0: leave it). */
  scroll: number
}

/**
 * `field` and `bounds` (the visible part of the nearest scroll container) are
 * viewport rects measured with the list laid out below the field, so a
 * container that grows with its content (a dialog) has already grown.
 * `listHeight` is the list's natural height.
 */
export function placeList(
  field: Span,
  bounds: Span,
  listHeight: number,
  { gap = 4, margin = 8, max = 240, min = 96 }: { gap?: number; margin?: number; max?: number; min?: number } = {},
): Placement {
  const want = Math.min(listHeight, max)
  const below = Math.floor(bounds.bottom - field.bottom - gap - margin)
  const above = Math.floor(field.top - bounds.top - gap - margin)
  const inView = field.top >= bounds.top && field.bottom <= bounds.bottom
  if (inView && below >= want) return { side: 'below', maxHeight: Math.min(max, below), scroll: 0 }
  if (inView && above >= want) return { side: 'above', maxHeight: Math.min(max, above), scroll: 0 }
  // A field scrolled off the top comes back down first (a negative scroll).
  if (field.top < bounds.top) {
    const scroll = Math.floor(field.top - bounds.top - margin)
    return { side: 'below', maxHeight: Math.max(Math.min(max, below - scroll), Math.min(min, want)), scroll }
  }
  // Neither side has room (or the field is under the edge): scroll the field
  // up, as far as keeps it in view.
  const room = Math.max(0, Math.floor(field.top - bounds.top - margin))
  const scroll = Math.min(want - below, room)
  return { side: 'below', maxHeight: Math.max(Math.min(max, below + scroll), Math.min(min, want)), scroll }
}

/** The visible part of the nearest ancestor that clips `el` (or the viewport). */
export function clipBounds(el: Element): { box: Span; scroller: Element | null } {
  const view = { top: 0, bottom: window.innerHeight || document.documentElement.clientHeight }
  for (let p = el.parentElement; p && p !== document.body; p = p.parentElement) {
    const oy = getComputedStyle(p).overflowY
    if (oy === 'visible' || oy === '') continue
    const r = p.getBoundingClientRect()
    return { box: { top: Math.max(r.top, view.top), bottom: Math.min(r.bottom, view.bottom) }, scroller: p }
  }
  return { box: view, scroller: null }
}
