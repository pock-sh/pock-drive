import { afterEach, describe, expect, it, vi } from 'vitest'
import { renderHook, waitFor } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import type { ReactNode } from 'react'
import { ApiError } from '../api/client'
import { resetVisitRecording, useRecordVisit, useVisits, visitsApi } from './visits'

function wrapper(qc: QueryClient) {
  return ({ children }: { children: ReactNode }) => <QueryClientProvider client={qc}>{children}</QueryClientProvider>
}

describe('recently opened', () => {
  afterEach(() => {
    vi.restoreAllMocks()
    resetVisitRecording()
  })

  it('records each opened item once, and nothing for none', async () => {
    const record = vi.spyOn(visitsApi, 'record').mockResolvedValue(undefined)
    const qc = new QueryClient()
    const { rerender } = renderHook(({ id }: { id: string | null }) => useRecordVisit(id), { wrapper: wrapper(qc), initialProps: { id: null as string | null } })
    expect(record).not.toHaveBeenCalled()
    rerender({ id: 'a' })
    rerender({ id: 'a' })
    rerender({ id: 'b' })
    await waitFor(() => expect(record.mock.calls.map((c) => c[0])).toEqual(['a', 'b']))
  })

  it('one opening that mounts its page twice is one visit; coming back later is another', async () => {
    const record = vi.spyOn(visitsApi, 'record').mockResolvedValue(undefined)
    let now = 1_000_000
    vi.spyOn(Date, 'now').mockImplementation(() => now)
    const qc = new QueryClient()
    // /f/<id> moving on to /drive/<path> mounts the folder page again for the same id.
    renderHook(() => useRecordVisit('a'), { wrapper: wrapper(qc) }).unmount()
    renderHook(() => useRecordVisit('a'), { wrapper: wrapper(qc) }).unmount()
    expect(record).toHaveBeenCalledTimes(1)
    now += 60_000
    renderHook(() => useRecordVisit('a'), { wrapper: wrapper(qc) }).unmount()
    expect(record).toHaveBeenCalledTimes(2)
  })

  it('a recorded visit marks the list out of date without fetching it again', async () => {
    vi.spyOn(visitsApi, 'record').mockResolvedValue(undefined)
    const list = vi.spyOn(visitsApi, 'list').mockResolvedValue({ items: [], paused: false })
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
    const { result, rerender } = renderHook(({ id }: { id: string | null }) => (useRecordVisit(id), useVisits('all', 20)), { wrapper: wrapper(qc), initialProps: { id: null as string | null } })
    await waitFor(() => expect(result.current.isSuccess).toBe(true))
    expect(list).toHaveBeenCalledTimes(1)
    rerender({ id: 'a' })
    await waitFor(() => expect(qc.getQueryState(['visits', 'all', 20])?.isInvalidated).toBe(true))
    await new Promise((r) => setTimeout(r, 20))
    expect(list).toHaveBeenCalledTimes(1)
  })

  it('asks for nothing while not enabled (the search box before it is opened)', async () => {
    const list = vi.spyOn(visitsApi, 'list').mockResolvedValue({ items: [], paused: false })
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
    const { rerender } = renderHook(({ on }: { on: boolean }) => useVisits('all', 20, { enabled: on }), { wrapper: wrapper(qc), initialProps: { on: false } })
    await new Promise((r) => setTimeout(r, 20))
    expect(list).not.toHaveBeenCalled()
    rerender({ on: true })
    await waitFor(() => expect(list).toHaveBeenCalledTimes(1))
  })

  it('treats a server without the history (404) or a token (403) as none', async () => {
    vi.spyOn(visitsApi, 'list').mockRejectedValue(new ApiError(404, 'not_found', 'Not Found'))
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
    const { result } = renderHook(() => useVisits(), { wrapper: wrapper(qc) })
    await waitFor(() => expect(result.current.isSuccess).toBe(true))
    expect(result.current.data).toBeNull()
  })
})
