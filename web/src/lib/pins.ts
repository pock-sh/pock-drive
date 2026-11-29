// Pinned folders: the person's own shortcuts in the sidebar (GET /pins).
// Pins are private to the person and kept by id, so a renamed or moved
// folder keeps its pin. Changes are optimistic in the query cache, roll back
// on failure, and pin/unpin offer Undo.
import { useEffect, useMemo } from 'react'
import { useQuery, useQueryClient, type QueryClient } from '@tanstack/react-query'
import { api, errorMessage, isApiError } from '../api/client'
import { keys } from '../api/queries'
import type { ChangeEvent, DriveNode, PathSegment } from '../api/types'
import { toast } from '../components/Toast'

/** A pin as GET /pins lists it: the folder now, with the folders above it (unreadable ones are "…" with no id). */
export type PinnedNode = DriveNode & { path?: PathSegment[]; location?: PathSegment | null }

/** What the pins query caches. `hidden`: pins kept but not listed (trashed, or no longer shared with you). */
export interface PinList {
  items: PinnedNode[]
  hidden: number
}

/** Move `id` to sit before `beforeId` (null: to the end). Unknown ids leave the order alone. */
export function reorderIds(ids: readonly string[], id: string, beforeId: string | null): string[] {
  if (!ids.includes(id) || id === beforeId) return [...ids]
  const rest = ids.filter((x) => x !== id)
  const at = beforeId === null ? rest.length : rest.indexOf(beforeId)
  if (at < 0) return [...ids]
  return [...rest.slice(0, at), id, ...rest.slice(at)]
}

/** Move `id` one place up (-1) or down (+1), for Alt+arrow. */
export function nudgeId(ids: readonly string[], id: string, delta: -1 | 1): string[] {
  const i = ids.indexOf(id)
  const j = i + delta
  if (i < 0 || j < 0 || j >= ids.length) return [...ids]
  const out = [...ids]
  ;[out[i], out[j]] = [out[j]!, out[i]!]
  return out
}

/** Nodes in the order of `ids`; ones not listed keep their place after them (as the server does). */
export function applyOrder<T extends { id: string }>(items: readonly T[], ids: readonly string[]): T[] {
  const pos = new Map(ids.map((id, i) => [id, i]))
  const listed = items.filter((n) => pos.has(n.id)).sort((a, b) => pos.get(a.id)! - pos.get(b.id)!)
  return [...listed, ...items.filter((n) => !pos.has(n.id))]
}

/**
 * Put `item` back into `items` where it was in `oldOrder`: after the nearest
 * folder that was before it and is still there, else before the nearest one
 * that was after it, else at the end. Already there: unchanged.
 */
export function placeBack<T extends { id: string }>(items: readonly T[], item: T, oldOrder: readonly string[]): T[] {
  if (items.some((n) => n.id === item.id)) return [...items]
  const at = oldOrder.indexOf(item.id)
  const index = (id: string | undefined) => (id === undefined ? -1 : items.findIndex((n) => n.id === id))
  if (at >= 0) {
    for (let i = at - 1; i >= 0; i--) {
      const j = index(oldOrder[i])
      if (j >= 0) return [...items.slice(0, j + 1), item, ...items.slice(j + 1)]
    }
    for (let i = at + 1; i < oldOrder.length; i++) {
      const j = index(oldOrder[i])
      if (j >= 0) return [...items.slice(0, j), item, ...items.slice(j)]
    }
  }
  return [...items, item]
}

/** Can this folder be pinned at all? (Not files, not the drive root, not trashed.) */
export function pinnable(n: Pick<DriveNode, 'kind' | 'parent_id' | 'trashed_at' | 'generated'>) {
  // Generated folders have no pins of their own (the server doesn't keep them).
  return n.kind === 'folder' && !!n.parent_id && !n.trashed_at && !n.generated
}

/** What Shift+P pins or unpins in a folder view: the highlighted folder, else the open one (null: neither can be pinned). */
export function pinKeyTarget<T extends Pick<DriveNode, 'kind' | 'parent_id' | 'trashed_at' | 'generated'>>(highlighted: T | null | undefined, open: T | null | undefined): T | null {
  if (highlighted && pinnable(highlighted)) return highlighted
  return open && pinnable(open) ? open : null
}

/** The cached pins, whichever shape they were stored in (older code stored the bare list). */
export function readPinList(data: unknown): PinList | null {
  if (Array.isArray(data)) return { items: data as PinnedNode[], hidden: 0 }
  if (data && typeof data === 'object' && Array.isArray((data as PinList).items)) {
    const d = data as PinList
    return { items: d.items, hidden: d.hidden ?? 0 }
  }
  return null
}

/** The pin list query: null where the server has no pins (404), so the UI renders nothing. */
function pinsQuery() {
  return {
    queryKey: keys.pins,
    queryFn: async ({ signal }: { signal: AbortSignal }): Promise<PinList | null> => {
      try {
        const r = await api.pins(signal)
        return { items: r.items, hidden: r.hidden ?? 0 }
      } catch (e) {
        if (isApiError(e) && e.status === 404) return null
        throw e
      }
    },
    staleTime: 60_000,
    // A pin added on another device shows when you come back to this tab.
    refetchOnWindowFocus: 'always' as const,
  }
}

// Other tabs of the drive (same browser, same person): a tab that has
// finished changing pins says so, and the others fetch the list again, even
// side by side where neither gains focus.
const PIN_CHANNEL = 'pock-drive-pins'
const channels = new WeakMap<QueryClient, { users: number; channel: BroadcastChannel }>()

function useOtherTabs(qc: QueryClient) {
  useEffect(() => {
    let c = channels.get(qc)
    if (!c) {
      if (typeof BroadcastChannel === 'undefined') return
      const channel = new BroadcastChannel(PIN_CHANNEL)
      channel.onmessage = () => void qc.invalidateQueries({ queryKey: keys.pins })
      channels.set(qc, (c = { users: 0, channel }))
    }
    const mine = c
    mine.users++
    return () => {
      if (--mine.users === 0) {
        mine.channel.close()
        channels.delete(qc)
      }
    }
  }, [qc])
}

/** Tell the drive's other tabs the pins changed (a message never reaches its own channel). */
function tellOtherTabs(qc: QueryClient) {
  try {
    channels.get(qc)?.channel.postMessage('pins')
  } catch {
    // closed meanwhile: nobody to tell
  }
}

/** The person's pinned folders in order, or null where the server has no pins. */
export function usePins() {
  const qc = useQueryClient()
  useOtherTabs(qc)
  return useQuery({ ...pinsQuery(), select: (d: PinList | null) => readPinList(d)?.items ?? null })
}

/** The pins with the count of hidden ones. */
export function usePinList() {
  const qc = useQueryClient()
  useOtherTabs(qc)
  return useQuery({ ...pinsQuery(), select: (d: PinList | null) => readPinList(d) })
}

/** "Drive › Projects › Avengers Tower › Models": the pin's full place, for a tooltip. */
export function pinPlace(n: PinnedNode): string {
  return [...(n.path ?? []).map((s) => s.name), n.name].join(' › ')
}

/** Names that more than one pin shares (case-insensitive): those pins show their parent too. */
export function sharedNames(items: readonly Pick<PinnedNode, 'name'>[]): Set<string> {
  const seen = new Set<string>()
  const twice = new Set<string>()
  for (const n of items) {
    const k = n.name.toLocaleLowerCase()
    if (seen.has(k)) twice.add(k)
    seen.add(k)
  }
  return twice
}

/** The parent's name to tell two same-named pins apart; null when it can't be shown. */
export function pinParentName(n: PinnedNode): string | null {
  return n.location?.name ?? null
}

/**
 * Does this change touch what the sidebar shows for pins? The pinned folder
 * itself or a folder above it (renamed, moved, trashed, access changed), or,
 * while some pins are hidden, anything coming back (restored, shared again).
 */
export function pinsTouchedBy(data: unknown, e: ChangeEvent): boolean {
  const list = readPinList(data)
  if (!list || !e.node_id) return false
  const id = e.node_id
  if (list.items.some((n) => n.id === id || n.path?.some((s) => s.id === id))) return true
  return list.hidden > 0 && (e.type === 'node.restored' || e.type.startsWith('access.') || e.type === 'node.unrestricted')
}

function plural(n: number, one: string, many: string) {
  return `${n} ${n === 1 ? one : many}`
}

export function usePinActions() {
  const qc = useQueryClient()
  return useMemo(() => pinActions(qc), [qc])
}

/** Pin writes of one query client: sent one at a time, in the order made. */
const writeQueues = new WeakMap<QueryClient, { tail: Promise<unknown>; pending: number }>()

type Change = (list: PinList) => PinList

/** Pin, unpin, reorder and clean up, on a query client (usePinActions in components). */
export function pinActions(qc: QueryClient) {
  const get = (): PinList => readPinList(qc.getQueryData(keys.pins)) ?? { items: [], hidden: 0 }
  const change = (f: Change) => qc.setQueryData(keys.pins, f(get()))
  // Each change shows at once and its request queues behind the earlier
  // ones. A refusal applies the change's inverse to the list as it is NOW
  // (never a copy taken before), so later changes survive it; the list is
  // fetched again once no write is left.
  const optimistic = async (apply: Change, revert: Change, call: () => Promise<unknown>, failMessage: (e: unknown) => string) => {
    await qc.cancelQueries({ queryKey: keys.pins })
    change(apply)
    let q = writeQueues.get(qc)
    if (!q) writeQueues.set(qc, (q = { tail: Promise.resolve(), pending: 0 }))
    q.pending++
    const run = q.tail.then(call)
    q.tail = run.catch(() => {})
    try {
      await run
      return true
    } catch (e) {
      change(revert)
      toast(failMessage(e), { tone: 'danger' })
      return false
    } finally {
      if (--q.pending === 0) {
        void qc.invalidateQueries({ queryKey: keys.pins })
        tellOtherTabs(qc)
      }
    }
  }

  const without = (id: string): Change => (l) => ({ ...l, items: l.items.filter((n) => n.id !== id) })
  const pinQuiet = (node: DriveNode) => {
    if (get().items.some((n) => n.id === node.id)) return Promise.resolve(true)
    return optimistic(
      (l) => (l.items.some((n) => n.id === node.id) ? l : { ...l, items: [...l.items, node] }),
      without(node.id),
      () => api.pin(node.id),
      (e) => {
        if (isApiError(e) && e.status === 422) return e.message && e.message !== 'Unprocessable Entity' ? e.message : 'You can pin up to 50 folders.'
        if (isApiError(e) && e.status === 404) return `You can’t pin “${node.name}”.`
        return `Couldn’t pin “${node.name}”. ${errorMessage(e)}`
      },
    )
  }
  const unpinQuiet = (node: Pick<DriveNode, 'id' | 'name'>) => {
    const order = get().items.map((n) => n.id)
    const was = get().items.find((n) => n.id === node.id)
    return optimistic(
      without(node.id),
      (l) => (was ? { ...l, items: placeBack(l.items, was, order) } : l),
      () => api.unpin(node.id),
      (e) => `Couldn’t unpin “${node.name}”. ${errorMessage(e)}`,
    )
  }
  const reorderQuiet = (ids: string[], failMessage: (e: unknown) => string) => {
    const list = get()
    const next = applyOrder(list.items, ids)
    if (next.every((n, i) => n.id === list.items[i]?.id)) return Promise.resolve(true)
    const old = list.items.map((n) => n.id)
    return optimistic(
      (l) => ({ ...l, items: applyOrder(l.items, ids) }),
      (l) => ({ ...l, items: applyOrder(l.items, old) }),
      () => api.reorderPins(next.map((n) => n.id)),
      failMessage,
    )
  }

  const pin = async (node: DriveNode) => {
    if (get().items.some((n) => n.id === node.id)) return true
    const ok = await pinQuiet(node)
    if (ok) toast(`Pinned “${node.name}” to the sidebar`, { action: { label: 'Undo', onClick: () => void unpinQuiet(node) } })
    return ok
  }
  const unpin = async (node: Pick<DriveNode, 'id' | 'name'>) => {
    const order = get().items.map((n) => n.id)
    const was = get().items.find((n) => n.id === node.id)
    const ok = await unpinQuiet(node)
    if (ok && was) {
      // Undo puts it back where it was among the pins there are NOW, not at the end.
      const undo = async () => {
        if (!(await pinQuiet(was))) return
        const ids = placeBack(
          get().items.filter((n) => n.id !== was.id),
          was,
          order,
        ).map((n) => n.id)
        await reorderQuiet(ids, (e) => `Couldn’t restore the pin’s place. ${errorMessage(e)}`)
      }
      toast(`Unpinned “${node.name}”`, { action: { label: 'Undo', onClick: () => void undo() } })
    }
    return ok
  }
  const reorder = (ids: string[]) => reorderQuiet(ids, (e) => `Couldn’t reorder pinned folders. ${errorMessage(e)}`)
  /** Remove the pins that are unavailable now. Can't be undone: the server never says which they were. */
  const dropHidden = async () => {
    const hidden = get().hidden
    const ok = await optimistic(
      (l) => ({ ...l, hidden: 0 }),
      (l) => ({ ...l, hidden: Math.max(l.hidden, hidden) }),
      () => api.dropHiddenPins(),
      (e) => `Couldn’t remove unavailable pins. ${errorMessage(e)}`,
    )
    if (ok && hidden) toast(`Removed ${plural(hidden, 'unavailable pin', 'unavailable pins')}`)
    return ok
  }
  return {
    pin,
    unpin,
    reorder,
    dropHidden,
    toggle: (node: DriveNode, pinned: boolean) => (pinned ? unpin(node) : pin(node)),
  }
}

/** Pinned state for one folder; `available` is false until pins load or when the server has none. */
export function usePinned(id: string | undefined) {
  const q = usePins()
  return { available: Array.isArray(q.data), pinned: !!id && !!q.data?.some((n) => n.id === id) }
}
