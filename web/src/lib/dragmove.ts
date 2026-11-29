// Dragging items onto a folder to move them.
//
// Internal drags carry NODE_DRAG_TYPE (never "Files"), so the upload drop
// handlers ignore them and these ignore OS file drags. During dragover the
// browser only exposes the types, not the data, so the dragged nodes also
// live in a tiny store that drop targets anywhere in the app can read.
import { createContext } from 'react'
import type { DriveNode, NodeCan } from '../api/types'
import { plural } from './format'
import { treeLocked, treeRefusal } from './managedTree'
import type { Selection } from './selection'

export const NODE_DRAG_TYPE = 'application/x-pock-nodes'

/** Does this drag carry items from the list (vs. files from the OS)? */
export function isNodeDrag(e: { dataTransfer: DataTransfer | null }): boolean {
  const types = e.dataTransfer?.types
  return !!types && Array.from(types).includes(NODE_DRAG_TYPE)
}

/** What a drag picks up: the selection if the item is in it, else just the item. */
export function dragSet(selection: Selection, nodes: readonly DriveNode[], underId: string): DriveNode[] {
  if (!selection.selected.has(underId)) {
    const n = nodes.find((x) => x.id === underId)
    return n ? [n] : []
  }
  return nodes.filter((n) => selection.selected.has(n.id))
}

export function dragLabel(items: readonly Pick<DriveNode, 'name'>[]): string {
  return items.length === 1 ? `“${items[0]!.name}”` : plural(items.length, 'item')
}

export interface DropTarget {
  id: string
  name: string
  /** Unknown (not loaded yet) means "let the server decide". */
  can?: Pick<NodeCan, 'upload'>
  /** Folder ids above the target, as far as the client knows. */
  ancestors?: readonly string[]
  /** Why nothing can go in (a managed folder the caller can't override), when known. */
  refusal?: string | null
}

export type DropVerdict = { ok: true; label: string } | { ok: false; reason: string }

/** Dragging moves; holding Alt/Option makes shortcuts instead (read live on every dragover). */
export type DropMode = 'move' | 'shortcut'

export function dropMode(e: { altKey: boolean }): DropMode {
  return e.altKey ? 'shortcut' : 'move'
}

/** The drop effect (and so the cursor) for a verdict. */
export function dropEffectFor(mode: DropMode, verdict: DropVerdict): 'move' | 'link' | 'none' {
  if (!verdict.ok) return 'none'
  return mode === 'shortcut' ? 'link' : 'move'
}

export function judgeNodeDrop(items: readonly DriveNode[], target: DropTarget, mode: DropMode): DropVerdict {
  return mode === 'shortcut' ? judgeShortcutDrop(items, target) : judgeDrop(items, target)
}

/**
 * Making shortcuts only needs upload on the destination. Self/descendant and
 * "already there" don't matter (a shortcut next to its original gets a free
 * name); a broken shortcut has nothing to point at.
 */
export function judgeShortcutDrop(items: readonly DriveNode[], target: DropTarget): DropVerdict {
  if (items.length === 0) return { ok: false, reason: 'Nothing to link' }
  if (items.some((n) => n.kind === 'shortcut' && !n.target)) return { ok: false, reason: 'Can’t make a shortcut to an unavailable original' }
  // Almost always a drop that went nowhere; a folder holding a shortcut to itself is never wanted.
  if (items.some((n) => n.id === target.id)) return { ok: false, reason: 'Can’t put a shortcut to a folder inside itself' }
  if (target.refusal) return { ok: false, reason: target.refusal }
  if (target.can && !target.can.upload) return { ok: false, reason: `You can’t add to ${target.name}` }
  return { ok: true, label: items.length === 1 ? `Create shortcut in ${target.name}` : `Create ${items.length} shortcuts in ${target.name}` }
}

export function judgeDrop(items: readonly DriveNode[], target: DropTarget): DropVerdict {
  if (items.length === 0) return { ok: false, reason: 'Nothing to move' }
  const ids = new Set(items.map((n) => n.id))
  if (ids.has(target.id)) return { ok: false, reason: 'Can’t move a folder into itself' }
  if (target.ancestors?.some((a) => ids.has(a))) return { ok: false, reason: 'Can’t move a folder into a folder inside it' }
  if (items.every((n) => n.parent_id === target.id)) return { ok: false, reason: `Already in ${target.name}` }
  if (items.some((n) => n.sealed || !n.can.delete)) {
    return { ok: false, reason: items.length === 1 ? `You can’t move ${dragLabel(items)}` : 'You can’t move some of these items' }
  }
  const locked = items.find(treeLocked)
  if (locked) return { ok: false, reason: treeRefusal(locked)! }
  if (target.refusal) return { ok: false, reason: target.refusal }
  if (target.can && !target.can.upload) return { ok: false, reason: `You can’t add to ${target.name}` }
  return { ok: true, label: `Move ${dragLabel(items)} to ${target.name} (hold ${altKeyName()} for a shortcut)` }
}

function altKeyName() {
  return typeof navigator !== 'undefined' && /Mac|iPhone|iPad/.test(navigator.platform || navigator.userAgent) ? '⌥' : 'Alt'
}

// --- the drag in progress -------------------------------------------------

let current: readonly DriveNode[] | null = null
const listeners = new Set<() => void>()

export const nodeDrag = {
  get: () => current,
  subscribe(fn: () => void) {
    listeners.add(fn)
    return () => {
      listeners.delete(fn)
    }
  },
  set(items: readonly DriveNode[] | null) {
    current = items
    for (const l of listeners) l()
  },
}

/** Fill the DataTransfer, set a "3 items" ghost and remember what's dragged. */
export function beginNodeDrag(dt: DataTransfer, items: readonly DriveNode[]) {
  // Move, or link with Alt held (shortcuts).
  dt.effectAllowed = 'all'
  dt.setData(NODE_DRAG_TYPE, JSON.stringify(items.map((n) => n.id)))
  // Other apps get the names; never "Files", or the upload handlers would claim it.
  dt.setData('text/plain', items.map((n) => n.name).join('\n'))
  if (typeof document !== 'undefined' && typeof dt.setDragImage === 'function') {
    const ghost = document.createElement('div')
    ghost.className = 'drag-ghost'
    ghost.textContent = items.length === 1 ? items[0]!.name : plural(items.length, 'item')
    document.body.appendChild(ghost)
    dt.setDragImage(ghost, -10, -10)
    // The browser snapshots it synchronously; it only has to exist for this event.
    setTimeout(() => ghost.remove(), 0)
  }
  nodeDrag.set(items)
}

export function endNodeDrag() {
  if (current) nodeDrag.set(null)
}

/** What's under the pointer during a move, for highlighting targets the list doesn't render (breadcrumbs). */
export interface MoveHover {
  id: string
  ok: boolean
}
export const MoveHoverContext = createContext<MoveHover | null>(null)
