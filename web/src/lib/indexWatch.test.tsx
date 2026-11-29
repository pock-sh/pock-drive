import { afterEach, describe, expect, it, vi } from 'vitest'
import { act, renderHook } from '@testing-library/react'
import { QueryClient, QueryClientProvider, useInfiniteQuery } from '@tanstack/react-query'
import type { ReactNode } from 'react'
import { api } from '../api/client'
import { flatten, keys, useChildren } from '../api/queries'
import type { DriveNode, IndexState, Page } from '../api/types'
import { indexingIds, useIndexWatch } from './indexWatch'
import { uniqueHits } from './search'

const PAGE = 500
const TOTAL = 3000

function file(i: number, state: IndexState | ''): DriveNode {
  return { id: `n${i}`, name: `t${String(i).padStart(5, '0')}.png`, kind: 'file', parent_id: 'f', index_state: state } as DriveNode
}

function wrapper(qc: QueryClient) {
  return ({ children }: { children: ReactNode }) => <QueryClientProvider client={qc}>{children}</QueryClientProvider>
}

describe('indexingIds', () => {
  it('collects files search is still reading, pending first, at most one batch', () => {
    const nodes = [file(1, 'indexed'), file(2, 'deferred'), file(3, 'pending'), { ...file(4, ''), kind: 'folder' } as DriveNode]
    expect(indexingIds(nodes)).toEqual({ ids: ['n3', 'n2'], pending: 1, deferred: 1 })
    const many = Array.from({ length: 700 }, (_, i) => file(i, 'pending'))
    expect(indexingIds(many).ids).toHaveLength(500)
    expect(indexingIds(many).pending).toBe(700)
  })

  it('checks low-priority files as rarely as deferred ones, and never files nobody asked to process', () => {
    const nodes = [file(1, 'low_priority'), file(2, 'not_processed'), file(3, 'pending')]
    expect(indexingIds(nodes)).toEqual({ ids: ['n3', 'n1'], pending: 1, deferred: 1 })
  })
})

describe('a big folder while its files are being indexed', () => {
  afterEach(() => {
    vi.useRealTimers()
    vi.restoreAllMocks()
  })

  it('never re-lists the folder on a timer; polls only the indexing rows and updates them', async () => {
    vi.useFakeTimers()
    // 3,000 files, every one still being read.
    const state = new Map<string, IndexState>(Array.from({ length: TOTAL }, (_, i) => [`n${i}`, 'pending' as IndexState]))
    const children = vi.spyOn(api, 'children').mockImplementation(async (_id, q) => {
      const start = q.cursor ? Number(q.cursor) : 0
      const items = Array.from({ length: PAGE }, (_, k) => file(start + k, state.get(`n${start + k}`)!))
      const next = start + PAGE < TOTAL ? String(start + PAGE) : null
      return { items, next_cursor: next } as Page<DriveNode>
    })
    const polls: string[][] = []
    vi.spyOn(api, 'indexStates').mockImplementation(async (ids: string[]) => {
      polls.push(ids)
      return { items: ids.map((id) => ({ id, index_state: state.get(id)!, indexed: state.get(id) === 'indexed' ? ('semantic' as const) : ('pending' as const) })) }
    })
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
    const { result } = renderHook(
      () => {
        const c = useChildren('f', 'name', 'asc')
        const nodes = flatten(c.data)
        return { c, nodes, watch: useIndexWatch(nodes) }
      },
      { wrapper: wrapper(qc) },
    )
    await act(() => vi.advanceTimersByTimeAsync(10))
    expect(result.current.nodes).toHaveLength(PAGE) // only the first page: nothing scrolled
    expect(result.current.watch.pending).toBe(PAGE)

    // A minute of indexing: no full listing again, only small polls of the rows on screen.
    await act(() => vi.advanceTimersByTimeAsync(60_000))
    expect(children).toHaveBeenCalledTimes(1)
    expect(polls.length).toBeGreaterThanOrEqual(5)
    expect(polls.every((ids) => ids.length <= PAGE && ids.every((id) => Number(id.slice(1)) < PAGE))).toBe(true)

    // A file finishes indexing: its row updates without a re-list.
    state.set('n7', 'indexed')
    await act(() => vi.advanceTimersByTimeAsync(6_000))
    expect(result.current.nodes.find((n) => n.id === 'n7')?.index_state).toBe('indexed')
    expect(result.current.watch.pending).toBe(PAGE - 1)
    expect(children).toHaveBeenCalledTimes(1)
  })
})

describe('a filtered (flat) listing while its files are being indexed', () => {
  afterEach(() => {
    vi.useRealTimers()
    vi.restoreAllMocks()
  })

  it('updates the index dots of the matches without searching again', async () => {
    vi.useFakeTimers()
    const state = new Map<string, IndexState>(Array.from({ length: 50 }, (_, i) => [`n${i}`, 'pending' as IndexState]))
    const search = vi.spyOn(api, 'search').mockImplementation(async () => ({
      items: Array.from({ length: 50 }, (_, i) => ({ node: file(i, state.get(`n${i}`)!), score: 1, match: 'filter' as const, snippets: [] })),
      next_cursor: null,
    }) as unknown as Awaited<ReturnType<typeof api.search>>)
    vi.spyOn(api, 'indexStates').mockImplementation(async (ids: string[]) => ({
      items: ids.map((id) => ({ id, index_state: state.get(id)!, indexed: state.get(id) === 'indexed' ? ('semantic' as const) : ('pending' as const) })),
    }))
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
    const query = { folder_id: 'f', tag: ['model.category.chair'], limit: 100 }
    const { result } = renderHook(
      () => {
        // As FolderPage's filtered listing: search's browse, paged.
        const res = useInfiniteQuery({
          queryKey: keys.searchPages(query),
          queryFn: ({ pageParam }) => api.search({ ...query, cursor: pageParam ?? undefined }),
          initialPageParam: null as string | null,
          getNextPageParam: (last) => last.next_cursor ?? undefined,
          staleTime: 30_000,
        })
        const nodes = uniqueHits(res.data?.pages).map((h) => h.node)
        return { nodes, watch: useIndexWatch(nodes) }
      },
      { wrapper: wrapper(qc) },
    )
    await act(() => vi.advanceTimersByTimeAsync(10))
    expect(result.current.watch.pending).toBe(50)

    state.set('n7', 'indexed')
    await act(() => vi.advanceTimersByTimeAsync(6_000))
    expect(result.current.nodes.find((n) => n.id === 'n7')?.index_state).toBe('indexed')
    expect(result.current.watch.pending).toBe(49)
    expect(search).toHaveBeenCalledTimes(1)
  })
})
