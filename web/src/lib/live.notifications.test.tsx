import { afterEach, describe, expect, it, vi } from 'vitest'
import { act, renderHook } from '@testing-library/react'
import { QueryClient, QueryObserver } from '@tanstack/react-query'
import { notifyKeys } from '../api/notifications'
import { useLiveUpdates } from './live'

// A stand-in for the browser's EventSource: the test sends the frames.
class FakeSource {
  static last: FakeSource | null = null
  onopen: (() => void) | null = null
  onerror: (() => void) | null = null
  private listeners = new Map<string, ((ev: MessageEvent) => void)[]>()
  constructor() {
    FakeSource.last = this
  }
  addEventListener(type: string, fn: (ev: MessageEvent) => void) {
    this.listeners.set(type, [...(this.listeners.get(type) ?? []), fn])
  }
  close() {}
  send(type: string, data = '{}') {
    for (const fn of this.listeners.get(type) ?? []) fn(new MessageEvent(type, { data }))
  }
}

describe('live stream and the bell', () => {
  afterEach(() => {
    vi.useRealTimers()
    vi.unstubAllGlobals()
  })

  it('a burst of notification frames refreshes the bell once per window, not once per frame', async () => {
    vi.useFakeTimers()
    vi.stubGlobal('EventSource', FakeSource)
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
    const count = vi.fn(async () => ({ unseen: 1, unread: 1 }))
    const list = vi.fn(async () => ({ items: [] }))
    // What an open bell has on screen: the count and the list.
    const observers = [new QueryObserver(qc, { queryKey: notifyKeys.count, queryFn: count }), new QueryObserver(qc, { queryKey: notifyKeys.list('inbox'), queryFn: list })]
    const unsubs = observers.map((o) => o.subscribe(() => {}))
    await act(async () => {
      await vi.advanceTimersByTimeAsync(0)
    })
    expect(count).toHaveBeenCalledTimes(1)
    renderHook(() => useLiveUpdates(qc, true))
    const src = FakeSource.last!
    act(() => src.onopen?.())

    // 500 files through an upload link: a frame each.
    act(() => {
      for (let i = 0; i < 500; i++) src.send('notification')
    })
    await act(async () => {
      await vi.advanceTimersByTimeAsync(300)
    })
    expect(count).toHaveBeenCalledTimes(2)
    expect(list).toHaveBeenCalledTimes(2)

    // A later frame still gets through.
    act(() => src.send('notification'))
    await act(async () => {
      await vi.advanceTimersByTimeAsync(300)
    })
    expect(count).toHaveBeenCalledTimes(3)
    unsubs.forEach((u) => u())
  })
})
