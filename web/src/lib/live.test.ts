import { afterEach, describe, expect, it, vi } from 'vitest'
import { QueryClient, QueryObserver } from '@tanstack/react-query'
import { api } from '../api/client'
import type { ChangeEvent, Me } from '../api/types'
import { keys } from '../api/queries'
import * as toasts from '../components/Toast'
import { TAG_WINDOW_MS, createChangeHandler, createInvalidator, keysForChange } from './live'

describe('live updates', () => {
  it('maps a change to the folder listing and the item', () => {
    const k = keysForChange({ type: 'file.created', node_id: 'n1', parent_id: 'p1', seq: 1 }).map((x) => JSON.stringify(x))
    expect(k).toContain(JSON.stringify(['children', 'p1']))
    expect(k).toContain(JSON.stringify(['node', 'n1']))
    expect(k).toContain(JSON.stringify(['versions', 'n1']))
  })

  it('refreshes sharing when access changes, and trash on trash events', () => {
    const a = keysForChange({ type: 'access.granted', node_id: 'n', parent_id: 'p', seq: 2 }).map((x) => JSON.stringify(x))
    expect(a).toContain(JSON.stringify(['access', 'n']))
    const t = keysForChange({ type: 'node.trashed', node_id: 'n', parent_id: 'p', seq: 3 }).map((x) => JSON.stringify(x))
    expect(t).toContain(JSON.stringify(['trash']))
  })

  it('refetches tags on screen when anything is tagged (a folder\'s tags reach everything below it)', () => {
    const k = keysForChange({ type: 'node.tagged', node_id: 'folder', parent_id: 'p', seq: 4 }).map((x) => JSON.stringify(x))
    expect(k).toContain(JSON.stringify(['node-tags']))
    expect(k).toContain(JSON.stringify(['tags']))
    expect(k).toContain(JSON.stringify(['children', 'p']))
    // Filtered listings and saved views' results, never the sidebar's list of saved views or suggestions.
    expect(k).toContain(JSON.stringify(['search']))
    expect(k).toContain(JSON.stringify(['saved-searches', 'results']))
    expect(k).not.toContain(JSON.stringify(['saved-searches']))
    expect(k).not.toContain(JSON.stringify(['tag-suggestions']))
    // A folder's tag reaches what is listed below it: the open folder's rows refresh too.
    expect(k).toContain(JSON.stringify(['children']))
    const r = keysForChange({ type: 'tags.renamed', node_id: null, parent_id: null, seq: 5 }).map((x) => JSON.stringify(x))
    expect(r).toContain(JSON.stringify(['node-tags']))
    expect(r).toContain(JSON.stringify(['children']))
  })

  it('renames, moves and trashing make "Recently opened" out of date; other changes do not', () => {
    for (const type of ['node.renamed', 'node.moved', 'node.trashed', 'node.restored', 'node.purged']) {
      expect(keysForChange({ type, node_id: 'n', parent_id: 'p', seq: 1 }).map((x) => JSON.stringify(x))).toContain(JSON.stringify(['visits']))
    }
    expect(keysForChange({ type: 'file.updated', node_id: 'n', parent_id: 'p', seq: 1 }).map((x) => JSON.stringify(x))).not.toContain(JSON.stringify(['visits']))
  })

  it('coalesces a burst of events into one invalidation per key', async () => {
    vi.useFakeTimers()
    const qc = new QueryClient()
    const spy = vi.spyOn(qc, 'invalidateQueries')
    const inv = createInvalidator(qc, 250)
    for (let i = 0; i < 200; i++) inv(['children', 'p1'])
    inv(['children', 'p2'])
    expect(spy).not.toHaveBeenCalled()
    vi.advanceTimersByTime(300)
    expect(spy).toHaveBeenCalledTimes(2)
    vi.useRealTimers()
  })
})

const ev = (type: string, seq: number, node_id: string | null = 'n', parent_id: string | null = 'p'): ChangeEvent => ({ type, node_id, parent_id, seq }) as ChangeEvent
const calledKeys = (spy: { mock: { calls: unknown[][] } }) => spy.mock.calls.map((c) => JSON.stringify((c[0] as { queryKey: unknown }).queryKey))

describe('live updates: filtered listings and tag events', () => {
  afterEach(() => vi.useRealTimers())

  it('refreshes a filtered listing after ordinary file events, in the slower window', () => {
    vi.useFakeTimers()
    const qc = new QueryClient()
    const spy = vi.spyOn(qc, 'invalidateQueries')
    const on = createChangeHandler(qc)
    on(ev('node.trashed', 1))
    on(ev('file.updated', 2))
    vi.advanceTimersByTime(300)
    // The folder listing refreshes at once; the flat (search) listing waits for the window.
    expect(calledKeys(spy)).toContain(JSON.stringify(['children', 'p']))
    expect(calledKeys(spy)).not.toContain(JSON.stringify(['search', 'pages']))
    vi.advanceTimersByTime(TAG_WINDOW_MS)
    expect(calledKeys(spy).filter((k) => k === JSON.stringify(['search', 'pages']))).toHaveLength(1)
  })

  it('coalesces a steady stream of tag events into one refresh per 2 s window, leaving the saved-search list and suggestions alone', () => {
    vi.useFakeTimers()
    const qc = new QueryClient()
    const spy = vi.spyOn(qc, 'invalidateQueries')
    const on = createChangeHandler(qc)
    // A model tagging files through MCP: an event every 100 ms.
    for (let i = 0; i < 19; i++) {
      on(ev('node.tagged', i, `n${i}`, 'p'))
      vi.advanceTimersByTime(100)
    }
    expect(spy).not.toHaveBeenCalled()
    vi.advanceTimersByTime(TAG_WINDOW_MS - 1900)
    const first = calledKeys(spy)
    expect(first.filter((k) => k === JSON.stringify(['search']))).toHaveLength(1)
    expect(first).toContain(JSON.stringify(['saved-searches', 'results']))
    expect(first).toContain(JSON.stringify(['node-tags']))
    expect(first).not.toContain(JSON.stringify(['saved-searches']))
    expect(first).not.toContain(JSON.stringify(['tag-suggestions']))
    spy.mockClear()
    for (let i = 0; i < 25; i++) {
      on(ev('node.untagged', 100 + i, `n${i}`, 'p'))
      vi.advanceTimersByTime(100)
    }
    // 2.5 s of events: one window flushed, the next still open.
    expect(calledKeys(spy).filter((k) => k === JSON.stringify(['search']))).toHaveLength(1)
  })

  it('never restarts a multi-page load that is still in flight: it refreshes once it has settled', async () => {
    vi.useFakeTimers()
    const qc = new QueryClient()
    let calls = 0
    let release: (() => void) | null = null
    const obs = new QueryObserver(qc, {
      queryKey: ['search', 'pages', { tag: ['status:draft'] }],
      queryFn: () => {
        calls++
        return new Promise<string>((resolve) => {
          release = () => resolve(`page ${calls}`)
        })
      },
      staleTime: 30_000,
    })
    const unsub = obs.subscribe(() => {})
    expect(calls).toBe(1)
    const on = createChangeHandler(qc)
    on(ev('node.tagged', 1))
    await vi.advanceTimersByTimeAsync(TAG_WINDOW_MS + 10)
    // Still loading: not cancelled and started again.
    expect(calls).toBe(1)
    release!()
    await vi.advanceTimersByTimeAsync(0)
    expect(obs.getCurrentResult().data).toBe('page 1')
    // The next window refreshes it, once.
    await vi.advanceTimersByTimeAsync(TAG_WINDOW_MS + 10)
    expect(calls).toBe(2)
    release!()
    await vi.advanceTimersByTimeAsync(TAG_WINDOW_MS * 2)
    expect(calls).toBe(2)
    unsub()
  })

  describe('restored notices', () => {
    afterEach(() => vi.useRealTimers())
    function setup() {
      vi.useFakeTimers()
      const toast = vi.spyOn(toasts, 'toast').mockReturnValue(1)
      const qc = new QueryClient()
      qc.setQueryData<Me>(keys.me, { user: { id: 'me' }, root_id: 'r' } as Me)
      qc.setQueryData(keys.node('n1'), { node: { id: 'n1', name: 'Tower.rvt' }, path: [] })
      return { toast, qc, handle: createChangeHandler(qc) }
    }

    it('tells the person who asked for a restore, and only them', () => {
      const { toast, handle } = setup()
      handle({ type: 'archive.restored', node_id: 'n1', parent_id: 'p', seq: 1, for: 'someone-else' })
      vi.advanceTimersByTime(500)
      expect(toast).not.toHaveBeenCalled()
      handle({ type: 'archive.restored', node_id: 'n1', parent_id: 'p', seq: 2, for: 'me' })
      vi.advanceTimersByTime(500)
      expect(toast).toHaveBeenCalledTimes(1)
      expect(toast).toHaveBeenCalledWith('“Tower.rvt” is restored and ready to open.')
      toast.mockRestore()
    })

    it('says many restores once, with a count and no lookup per file, and still refreshes once', () => {
      const { toast, qc, handle } = setup()
      const node = vi.spyOn(api, 'node')
      const invalidate = vi.spyOn(qc, 'invalidateQueries')
      for (let i = 0; i < 300; i++) handle({ type: 'archive.restored', node_id: `f${i}`, parent_id: 'p', seq: i, for: 'me' })
      vi.advanceTimersByTime(500)
      expect(toast).toHaveBeenCalledTimes(1)
      expect(toast).toHaveBeenCalledWith('300 files are restored and ready to open.')
      expect(node).not.toHaveBeenCalled()
      // The folder's listing is refreshed once for the burst, not once per file.
      expect(invalidate.mock.calls.filter((c) => JSON.stringify(c[0]?.queryKey) === JSON.stringify(keys.children('p'))).length).toBe(1)
      toast.mockRestore()
    })
  })
})
