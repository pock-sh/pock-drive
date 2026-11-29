import { afterEach, describe, expect, it, vi } from 'vitest'
import { QueryClient } from '@tanstack/react-query'
import { keys } from '../api/queries'
import type { DriveNode } from '../api/types'
import { createChangeHandler } from './live'

const ev = (type: string, node_id: string) => ({ type, node_id, parent_id: 'p', seq: 1 })
const pinsRefreshed = (spy: { mock: { calls: unknown[][] } }) =>
  spy.mock.calls.some((c) => JSON.stringify((c[0] as { queryKey?: unknown } | undefined)?.queryKey) === JSON.stringify(keys.pins))

describe('live updates: pinned folders', () => {
  afterEach(() => vi.useRealTimers())

  it('refreshes pins when a colleague changes a pinned folder or one above it, and only then', () => {
    vi.useFakeTimers()
    const qc = new QueryClient()
    const models = { id: 'm', name: 'Models', kind: 'folder', path: [{ id: 'root', name: 'Drive' }, { id: 't', name: 'Avengers Tower' }] } as unknown as DriveNode
    qc.setQueryData(keys.pins, { items: [models], hidden: 0 })
    const spy = vi.spyOn(qc, 'invalidateQueries')
    const on = createChangeHandler(qc)

    on(ev('node.renamed', 'unrelated'))
    vi.advanceTimersByTime(300)
    expect(pinsRefreshed(spy)).toBe(false)

    on(ev('node.renamed', 'm'))
    vi.advanceTimersByTime(300)
    expect(pinsRefreshed(spy)).toBe(true)

    spy.mockClear()
    on(ev('node.trashed', 't'))
    vi.advanceTimersByTime(300)
    expect(pinsRefreshed(spy)).toBe(true)
  })
})
