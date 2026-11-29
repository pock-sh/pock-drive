// Rubber-band (marquee) selection over the virtualised file list.
//
// Rows that are scrolled out of view aren't in the DOM, so hits come from the
// list's geometry, not from measuring elements. Everything here is in content
// coordinates: x/y from the scroller's top-left corner, including scroll.
import type { Selection } from './selection'

export interface Point {
  x: number
  y: number
}

export interface Rect {
  left: number
  top: number
  right: number
  bottom: number
}

/** The rectangle spanned by two corners, whichever way the drag went. */
export function rectFrom(a: Point, b: Point): Rect {
  return { left: Math.min(a.x, b.x), top: Math.min(a.y, b.y), right: Math.max(a.x, b.x), bottom: Math.max(a.y, b.y) }
}

/** Overlap with positive area (touching edges don't count). */
export function intersects(a: Rect, b: Rect): boolean {
  return a.left < b.right && b.left < a.right && a.top < b.bottom && b.top < a.bottom
}

export type ListGeometry =
  | {
      view: 'list'
      /** Content y of the first row (below the sticky header). */
      top: number
      rowH: number
      /** Horizontal inset of rows from each side. */
      inset: number
      width: number
    }
  | {
      view: 'grid'
      top: number
      cols: number
      width: number
      padX: number
      gap: number
      cardH: number
    }

/** Content rect of item `i`. */
export function itemRect(g: ListGeometry, i: number): Rect {
  if (g.view === 'list') {
    const top = g.top + i * g.rowH
    return { left: g.inset, top, right: g.width - g.inset, bottom: top + g.rowH }
  }
  const row = Math.floor(i / g.cols)
  const col = i % g.cols
  const cardW = (g.width - 2 * g.padX - (g.cols - 1) * g.gap) / g.cols
  const left = g.padX + col * (cardW + g.gap)
  const top = g.top + row * (g.cardH + g.gap)
  return { left, top, right: left + cardW, bottom: top + g.cardH }
}

/** Indices of the `count` items the rectangle touches, in order. Only the rows it spans are checked. */
export function hitTest(rect: Rect, g: ListGeometry, count: number): number[] {
  if (count <= 0) return []
  const pitch = g.view === 'list' ? g.rowH : g.cardH + g.gap
  const perRow = g.view === 'list' ? 1 : g.cols
  const rows = Math.ceil(count / perRow)
  const first = Math.max(0, Math.floor((rect.top - g.top) / pitch))
  const last = Math.min(rows - 1, Math.floor((rect.bottom - g.top) / pitch))
  const out: number[] = []
  for (let r = first; r <= last; r++) {
    for (let c = 0; c < perRow; c++) {
      const i = r * perRow + c
      if (i >= count) break
      if (intersects(rect, itemRect(g, i))) out.push(i)
    }
  }
  return out
}

/**
 * The selection while dragging: the hits alone, or added to what was selected
 * when the drag started (shift / cmd / ctrl).
 */
export function marqueeSelect(base: Selection, ids: readonly string[], hits: readonly number[], additive: boolean): Selection {
  const hitIds = hits.map((i) => ids[i]!).filter(Boolean)
  const selected = new Set(additive ? [...base.selected, ...hitIds] : hitIds)
  return {
    selected,
    anchor: hitIds[0] ?? (additive ? base.anchor : null),
    focus: hitIds[hitIds.length - 1] ?? base.focus,
  }
}

/**
 * Auto-scroll speed (px per frame) for a pointer at `y` in a viewport spanning
 * `top`..`bottom` (client coordinates). Ramps up across `edge` px inside each
 * edge and is at full speed past it; 0 in the middle.
 */
export function autoScrollSpeed(y: number, top: number, bottom: number, edge = 48, max = 22): number {
  const span = Math.max(1, Math.min(edge, (bottom - top) / 3))
  if (y < top + span) return -Math.round(max * Math.min(1, (top + span - y) / span))
  if (y > bottom - span) return Math.round(max * Math.min(1, (y - (bottom - span)) / span))
  return 0
}

/** Movement (px) before a press on empty space becomes a marquee instead of a click. */
export const MARQUEE_THRESHOLD = 4

/** Don't start a marquee from these: rows/tiles, controls, inputs, the header. */
export function startsMarquee(target: Element | null): boolean {
  if (!target) return false
  return !target.closest('[data-row], button, a, input, textarea, select, label, [role="columnheader"], [contenteditable="true"]')
}
