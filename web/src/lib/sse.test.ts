import { describe, expect, it, vi } from 'vitest'
import { backoffDelay, connectStream, type EventSourceLike } from './sse'

class FakeSource implements EventSourceLike {
  static all: FakeSource[] = []
  onopen: ((ev: Event) => void) | null = null
  onerror: ((ev: Event) => void) | null = null
  closed = false
  listeners = new Map<string, ((ev: MessageEvent) => void)[]>()
  constructor(public url: string) {
    FakeSource.all.push(this)
  }
  addEventListener(type: string, l: (ev: MessageEvent) => void) {
    this.listeners.set(type, [...(this.listeners.get(type) ?? []), l])
  }
  close() {
    this.closed = true
  }
  open() {
    this.onopen?.(new Event('open'))
  }
  fail() {
    this.onerror?.(new Event('error'))
  }
  emit(type: string, data: string) {
    for (const l of this.listeners.get(type) ?? []) l(new MessageEvent(type, { data }))
  }
}

function setup(random = () => 1) {
  FakeSource.all = []
  const timers: { fn: () => void; ms: number }[] = []
  const onChange = vi.fn()
  const onReconnect = vi.fn()
  const states: string[] = []
  const h = connectStream({
    url: '/api/v1/stream',
    onChange,
    onReconnect,
    onState: (s) => states.push(s),
    createSource: (u) => new FakeSource(u),
    backoff: { baseMs: 1000, maxMs: 30_000, random },
    setTimer: (fn, ms) => {
      timers.push({ fn, ms })
      return timers.length
    },
    clearTimer: () => {},
  })
  const fire = () => timers.shift()!.fn()
  return { h, timers, onChange, onReconnect, states, fire }
}

describe('backoffDelay', () => {
  it('doubles from base and caps at max, with 50–100% jitter', () => {
    expect([0, 1, 2, 3, 4, 5, 6].map((a) => backoffDelay(a, { random: () => 1 }))).toEqual([1000, 2000, 4000, 8000, 16000, 30000, 30000])
    expect(backoffDelay(2, { random: () => 0 })).toBe(2000)
  })
})

describe('connectStream', () => {
  it('delivers parsed change events and ignores junk', () => {
    const { onChange } = setup()
    const src = FakeSource.all[0]!
    src.open()
    src.emit('change', JSON.stringify({ type: 'file.created', node_id: 'n', parent_id: 'p', seq: 3 }))
    src.emit('change', 'not json')
    src.emit('change', JSON.stringify({ nope: true }))
    expect(onChange).toHaveBeenCalledTimes(1)
    expect(onChange.mock.calls[0]![0]).toMatchObject({ type: 'file.created', parent_id: 'p' })
  })

  it('reconnects with growing backoff and resets after a healthy open', () => {
    const { timers, fire, onReconnect, states } = setup()
    FakeSource.all[0]!.open()
    FakeSource.all[0]!.fail()
    expect(FakeSource.all[0]!.closed).toBe(true)
    expect(timers.map((t) => t.ms)).toEqual([1000])
    fire()
    FakeSource.all[1]!.fail()
    expect(timers.map((t) => t.ms)).toEqual([2000])
    fire()
    FakeSource.all[2]!.fail()
    expect(timers.map((t) => t.ms)).toEqual([4000])
    fire()
    FakeSource.all[3]!.open()
    expect(onReconnect).toHaveBeenCalledTimes(1)
    FakeSource.all[3]!.fail()
    expect(timers.map((t) => t.ms)).toEqual([1000]) // reset
    expect(states).toContain('reconnecting')
    expect(states.at(-1)).toBe('reconnecting')
  })

  it('does not call onReconnect on the first open', () => {
    const { onReconnect } = setup()
    FakeSource.all[0]!.open()
    expect(onReconnect).not.toHaveBeenCalled()
  })

  it('ignores events from a stale source and stops after close()', () => {
    const { h, timers, onChange } = setup()
    const first = FakeSource.all[0]!
    first.fail()
    first.emit('change', JSON.stringify({ type: 'x', node_id: null, parent_id: null, seq: 1 }))
    expect(onChange).not.toHaveBeenCalled()
    h.close()
    expect(h.state).toBe('closed')
    timers.shift()?.fn()
    expect(FakeSource.all).toHaveLength(1)
  })

  it('hands transform.run events to onTransform, and drops malformed ones', () => {
    FakeSource.all = []
    const onTransform = vi.fn()
    connectStream({ url: '/api/v1/stream', onChange: () => {}, onTransform, createSource: (u) => new FakeSource(u), setTimer: () => 0, clearTimer: () => {} })
    const src = FakeSource.all[0]!
    src.open()
    src.emit('transform.run', JSON.stringify({ item_id: 'i', binding_id: 'b', path: 'preview/a.jpg', state: 'building' }))
    src.emit('transform.run', 'not json')
    src.emit('transform.run', JSON.stringify({ state: 'built' }))
    expect(onTransform).toHaveBeenCalledTimes(1)
    expect(onTransform.mock.calls[0]![0]).toMatchObject({ path: 'preview/a.jpg', state: 'building' })
  })
})
