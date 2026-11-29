import { afterEach, describe, expect, it, vi } from 'vitest'
import { act, renderHook, waitFor } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import type { ReactNode } from 'react'
import { ApiError, api } from '../api/client'
import { keys } from '../api/queries'
import type { DriveNode } from '../api/types'
import * as toasts from '../components/Toast'
import { applyOrder, nudgeId, pinKeyTarget, pinnable, pinPlace, pinsTouchedBy, readPinList, reorderIds, sharedNames, usePinActions, usePins, type PinnedNode } from './pins'

const ids = ['a', 'b', 'c', 'd']

describe('pin order helpers', () => {
  it('moves an id before another, or to the end', () => {
    expect(reorderIds(ids, 'd', 'a')).toEqual(['d', 'a', 'b', 'c'])
    expect(reorderIds(ids, 'a', 'c')).toEqual(['b', 'a', 'c', 'd'])
    expect(reorderIds(ids, 'b', null)).toEqual(['a', 'c', 'd', 'b'])
    expect(reorderIds(ids, 'b', 'b')).toEqual(ids)
    expect(reorderIds(ids, 'zz', 'a')).toEqual(ids)
  })

  it('nudges one place, stopping at the ends', () => {
    expect(nudgeId(ids, 'b', -1)).toEqual(['b', 'a', 'c', 'd'])
    expect(nudgeId(ids, 'b', 1)).toEqual(['a', 'c', 'b', 'd'])
    expect(nudgeId(ids, 'a', -1)).toEqual(ids)
    expect(nudgeId(ids, 'd', 1)).toEqual(ids)
  })

  it('applies an order, keeping unlisted items after the listed ones', () => {
    const items = ids.map((id) => ({ id }))
    expect(applyOrder(items, ['c', 'a']).map((n) => n.id)).toEqual(['c', 'a', 'b', 'd'])
  })

  it('pins folders only, never the root or trash', () => {
    expect(pinnable({ kind: 'folder', parent_id: 'r', trashed_at: null })).toBe(true)
    expect(pinnable({ kind: 'folder', parent_id: null, trashed_at: null })).toBe(false)
    expect(pinnable({ kind: 'file', parent_id: 'r', trashed_at: null })).toBe(false)
    expect(pinnable({ kind: 'folder', parent_id: 'r', trashed_at: '2026-10-01' })).toBe(false)
  })
})

function folder(id: string): DriveNode {
  return { id, name: id, kind: 'folder', parent_id: 'root' } as DriveNode
}

function wrapper(qc: QueryClient) {
  return ({ children }: { children: ReactNode }) => <QueryClientProvider client={qc}>{children}</QueryClientProvider>
}

describe('pin hooks', () => {
  afterEach(() => vi.restoreAllMocks())

  it('treats a 404 from the server as "no pins here" (renders nothing)', async () => {
    vi.spyOn(api, 'pins').mockRejectedValue(new ApiError(404, 'not_found', 'Not Found'))
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
    const { result } = renderHook(() => usePins(), { wrapper: wrapper(qc) })
    await waitFor(() => expect(result.current.isSuccess).toBe(true))
    expect(result.current.data).toBeNull()
  })

  it('pins optimistically and rolls back when the server refuses', async () => {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } })
    qc.setQueryData(keys.pins, [folder('a')])
    let resolve!: () => void
    vi.spyOn(api, 'pin').mockReturnValueOnce(new Promise<void>((r) => (resolve = r)))
    vi.spyOn(api, 'pins').mockResolvedValue({ items: [folder('a'), folder('b')] })
    const { result } = renderHook(() => usePinActions(), { wrapper: wrapper(qc) })

    let done!: Promise<boolean>
    act(() => {
      done = result.current.pin(folder('b'))
    })
    await waitFor(() => expect(readPinList(qc.getQueryData(keys.pins))?.items.map((n) => n.id)).toEqual(['a', 'b']))
    resolve()
    expect(await done).toBe(true)

    vi.spyOn(api, 'pin').mockRejectedValueOnce(new ApiError(422, 'invalid', 'You can pin up to 50 folders.'))
    qc.setQueryData(keys.pins, [folder('a')])
    let ok = true
    await act(async () => {
      ok = await result.current.pin(folder('c'))
    })
    expect(ok).toBe(false)
    expect(readPinList(qc.getQueryData(keys.pins))?.items.map((n) => n.id)).toEqual(['a'])
  })

  it('keeps other tabs in step: a finished change tells them, and a told tab fetches the pins again', async () => {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } })
    qc.setQueryData(keys.pins, { items: [folder('a')], hidden: 0 })
    vi.spyOn(api, 'pin').mockResolvedValue(undefined)
    const pins = vi.spyOn(api, 'pins').mockResolvedValue({ items: [folder('a'), folder('b')] })
    const { result, unmount } = renderHook(() => ({ list: usePins(), actions: usePinActions() }), { wrapper: wrapper(qc) })
    // Another tab, as the browser sees it: its own channel of the same name.
    const other = new BroadcastChannel('pock-drive-pins')
    const heard: unknown[] = []
    other.onmessage = (e) => heard.push(e.data)
    await act(async () => {
      await result.current.actions.pin(folder('b'))
    })
    await waitFor(() => expect(heard).toEqual(['pins']))
    // ...and the other way: told by another tab, this one fetches again.
    const before = pins.mock.calls.length
    other.postMessage('pins')
    await waitFor(() => expect(pins.mock.calls.length).toBeGreaterThan(before))
    other.close()
    unmount()
    act(() => toasts.dismissAll())
  })

  it('reorders optimistically and sends the full new order', async () => {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } })
    qc.setQueryData(keys.pins, [folder('a'), folder('b'), folder('c')])
    const spy = vi.spyOn(api, 'reorderPins').mockResolvedValue(undefined)
    vi.spyOn(api, 'pins').mockResolvedValue({ items: [folder('c'), folder('a'), folder('b')] })
    const { result } = renderHook(() => usePinActions(), { wrapper: wrapper(qc) })
    await act(async () => {
      await result.current.reorder(['c', 'a', 'b'])
    })
    expect(spy).toHaveBeenCalledWith(['c', 'a', 'b'])
  })
})

const pinned = (id: string, name: string, path: { id: string | null; name: string }[]): PinnedNode =>
  ({ ...folder(id), name, path, location: path[path.length - 1]?.id ? path[path.length - 1] : null }) as PinnedNode

describe('pin display helpers', () => {
  it('names the full place, and finds names two pins share', () => {
    const a = pinned('a', 'Models', [{ id: 'r', name: 'Drive' }, { id: 't', name: 'Avengers Tower' }])
    const b = pinned('b', 'models', [{ id: 'r', name: 'Drive' }, { id: null, name: '…' }])
    expect(pinPlace(a)).toBe('Drive › Avengers Tower › Models')
    expect(sharedNames([a, b, pinned('c', 'Drawings', [])])).toEqual(new Set(['models']))
  })

  it('Shift+P takes the highlighted folder, else the open one, never a file or the root', () => {
    const open = { kind: 'folder', parent_id: 'r', trashed_at: null } as DriveNode
    const sub = { kind: 'folder', parent_id: 'x', trashed_at: null } as DriveNode
    const file = { kind: 'file', parent_id: 'x', trashed_at: null } as DriveNode
    const root = { kind: 'folder', parent_id: null, trashed_at: null } as DriveNode
    expect(pinKeyTarget(sub, open)).toBe(sub)
    expect(pinKeyTarget(file, open)).toBe(open)
    expect(pinKeyTarget(null, open)).toBe(open)
    expect(pinKeyTarget(file, root)).toBeNull()
  })
})

describe('live refresh of pins', () => {
  const ev = (type: string, node_id: string | null) => ({ type, node_id, parent_id: null, seq: 1 })
  const list = { items: [pinned('m', 'Models', [{ id: 'r', name: 'Drive' }, { id: 't', name: 'Avengers Tower' }])], hidden: 0 }

  it('refreshes for the pinned folder or a folder above it, not for anything else', () => {
    expect(pinsTouchedBy(list, ev('node.renamed', 'm'))).toBe(true)
    expect(pinsTouchedBy(list, ev('node.moved', 't'))).toBe(true)
    expect(pinsTouchedBy(list, ev('node.trashed', 'other'))).toBe(false)
    expect(pinsTouchedBy(list, ev('node.renamed', null))).toBe(false)
    expect(pinsTouchedBy(null, ev('node.renamed', 'm'))).toBe(false)
  })

  it('while pins are hidden, refreshes when something may come back', () => {
    const some = { ...list, hidden: 1 }
    expect(pinsTouchedBy(some, ev('node.restored', 'x'))).toBe(true)
    expect(pinsTouchedBy(some, ev('access.granted', 'x'))).toBe(true)
    expect(pinsTouchedBy(list, ev('node.restored', 'x'))).toBe(false)
    expect(pinsTouchedBy(some, ev('file.created', 'x'))).toBe(false)
  })
})

describe('pin undo and cleanup', () => {
  afterEach(() => vi.restoreAllMocks())

  it('unpin offers Undo, which puts the pin back in its old place', async () => {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } })
    qc.setQueryData(keys.pins, { items: [folder('a'), folder('b'), folder('c')], hidden: 0 })
    vi.spyOn(api, 'unpin').mockResolvedValue(undefined)
    const pin = vi.spyOn(api, 'pin').mockResolvedValue(undefined)
    const reorder = vi.spyOn(api, 'reorderPins').mockResolvedValue(undefined)
    vi.spyOn(api, 'pins').mockImplementation(() => new Promise(() => {}))
    const toast = vi.spyOn(toasts, 'toast')
    const { result } = renderHook(() => usePinActions(), { wrapper: wrapper(qc) })
    await act(async () => {
      await result.current.unpin(folder('b'))
    })
    expect(readPinList(qc.getQueryData(keys.pins))?.items.map((n) => n.id)).toEqual(['a', 'c'])
    const [message, opts] = toast.mock.calls.at(-1)!
    expect(message).toBe('Unpinned “b”')
    await act(async () => {
      opts!.action!.onClick()
      await new Promise((r) => setTimeout(r, 0))
    })
    await waitFor(() => expect(reorder).toHaveBeenCalledWith(['a', 'b', 'c']))
    expect(pin).toHaveBeenCalledWith('b')
    expect(readPinList(qc.getQueryData(keys.pins))?.items.map((n) => n.id)).toEqual(['a', 'b', 'c'])
  })

  it('pin says so with Undo; removing hidden pins clears the count', async () => {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } })
    qc.setQueryData(keys.pins, { items: [folder('a')], hidden: 2 })
    vi.spyOn(api, 'pin').mockResolvedValue(undefined)
    const unpin = vi.spyOn(api, 'unpin').mockResolvedValue(undefined)
    const drop = vi.spyOn(api, 'dropHiddenPins').mockResolvedValue({ removed: 2 })
    vi.spyOn(api, 'pins').mockImplementation(() => new Promise(() => {}))
    const toast = vi.spyOn(toasts, 'toast')
    const { result } = renderHook(() => usePinActions(), { wrapper: wrapper(qc) })
    await act(async () => {
      await result.current.pin(folder('b'))
    })
    const [message, opts] = toast.mock.calls.at(-1)!
    expect(message).toBe('Pinned “b” to the sidebar')
    await act(async () => {
      opts!.action!.onClick()
      await new Promise((r) => setTimeout(r, 0))
    })
    expect(unpin).toHaveBeenCalledWith('b')
    await act(async () => {
      await result.current.dropHidden()
    })
    expect(drop).toHaveBeenCalled()
    expect(readPinList(qc.getQueryData(keys.pins))?.hidden).toBe(0)
    expect(toast.mock.calls.at(-1)![0]).toBe('Removed 2 unavailable pins')
  })

  it('overlapping actions: a failure undoes only itself, and the server sees them in order', async () => {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } })
    qc.setQueryData(keys.pins, { items: [folder('a')], hidden: 0 })
    let refuse!: (e: unknown) => void
    const pin = vi
      .spyOn(api, 'pin')
      .mockImplementationOnce(() => new Promise<void>((_, rej) => (refuse = rej)))
      .mockResolvedValue(undefined)
    vi.spyOn(api, 'pins').mockImplementation(() => new Promise(() => {}))
    vi.spyOn(toasts, 'toast')
    const { result } = renderHook(() => usePinActions(), { wrapper: wrapper(qc) })
    let first!: Promise<boolean>
    let second!: Promise<boolean>
    await act(async () => {
      first = result.current.pin(folder('b'))
      await new Promise((r) => setTimeout(r, 0))
      second = result.current.pin(folder('c'))
      await new Promise((r) => setTimeout(r, 0))
    })
    expect(readPinList(qc.getQueryData(keys.pins))?.items.map((n) => n.id)).toEqual(['a', 'b', 'c'])
    // The second write waits for the first.
    expect(pin).toHaveBeenCalledTimes(1)
    await act(async () => {
      refuse(new ApiError(500, 'internal', 'boom'))
      expect(await first).toBe(false)
      expect(await second).toBe(true)
    })
    expect(pin.mock.calls.map((c) => c[0])).toEqual(['b', 'c'])
    // b's failure takes b away, not c with it.
    expect(readPinList(qc.getQueryData(keys.pins))?.items.map((n) => n.id)).toEqual(['a', 'c'])
  })

  it('unpin A, unpin B, undo A: A goes back in its place and the order sent has no B', async () => {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } })
    qc.setQueryData(keys.pins, { items: [folder('a'), folder('b'), folder('c')], hidden: 0 })
    vi.spyOn(api, 'unpin').mockResolvedValue(undefined)
    vi.spyOn(api, 'pin').mockResolvedValue(undefined)
    const reorder = vi.spyOn(api, 'reorderPins').mockResolvedValue(undefined)
    vi.spyOn(api, 'pins').mockImplementation(() => new Promise(() => {}))
    const toast = vi.spyOn(toasts, 'toast')
    const { result } = renderHook(() => usePinActions(), { wrapper: wrapper(qc) })
    await act(async () => {
      await result.current.unpin(folder('a'))
    })
    const undoA = toast.mock.calls.at(-1)![1]!.action!.onClick
    await act(async () => {
      await result.current.unpin(folder('b'))
    })
    await act(async () => {
      undoA()
      await new Promise((r) => setTimeout(r, 0))
    })
    await waitFor(() => expect(reorder).toHaveBeenCalled())
    expect(reorder).toHaveBeenLastCalledWith(['a', 'c'])
    expect(readPinList(qc.getQueryData(keys.pins))?.items.map((n) => n.id)).toEqual(['a', 'c'])
  })

  it('a failed unpin puts the pin back without undoing a reorder made meanwhile', async () => {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } })
    qc.setQueryData(keys.pins, { items: [folder('a'), folder('b'), folder('c')], hidden: 0 })
    let refuse!: (e: unknown) => void
    vi.spyOn(api, 'unpin').mockImplementationOnce(() => new Promise<void>((_, rej) => (refuse = rej)))
    vi.spyOn(api, 'reorderPins').mockResolvedValue(undefined)
    vi.spyOn(api, 'pins').mockImplementation(() => new Promise(() => {}))
    vi.spyOn(toasts, 'toast')
    const { result } = renderHook(() => usePinActions(), { wrapper: wrapper(qc) })
    let un!: Promise<boolean>
    let re!: Promise<boolean>
    await act(async () => {
      un = result.current.unpin(folder('b'))
      await new Promise((r) => setTimeout(r, 0))
      re = result.current.reorder(['c', 'a'])
      await new Promise((r) => setTimeout(r, 0))
    })
    expect(readPinList(qc.getQueryData(keys.pins))?.items.map((n) => n.id)).toEqual(['c', 'a'])
    await act(async () => {
      refuse(new ApiError(500, 'internal', 'boom'))
      expect(await un).toBe(false)
      await re
    })
    // b comes back after the folder that was before it; c stays first.
    expect(readPinList(qc.getQueryData(keys.pins))?.items.map((n) => n.id)).toEqual(['c', 'a', 'b'])
  })

  it('reads the list with the hidden count from the server', async () => {
    vi.spyOn(api, 'pins').mockResolvedValue({ items: [folder('a')], hidden: 3 })
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
    const { result } = renderHook(() => usePins(), { wrapper: wrapper(qc) })
    await waitFor(() => expect(result.current.data?.map((n) => n.id)).toEqual(['a']))
    expect(readPinList(qc.getQueryData(keys.pins))?.hidden).toBe(3)
  })
})
