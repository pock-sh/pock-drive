import { afterEach, describe, expect, it, vi } from 'vitest'
import type { SzJob } from './core'
import { JobError, runJob, type WorkerLike } from './host'

// The page's side of a decoder job, with a scripted worker: the watchdog,
// cancelling, and answering the decoder's requests for bytes.

const job: SzJob = { op: 'extract', ext: '7z', size: 100, path: 'a', maxOut: 10, maxHeap: 1 << 20 }

function fakeWorker(script: (w: WorkerLike, send: (data: unknown) => void, got: unknown[]) => void) {
  const got: unknown[] = []
  const state = { terminated: 0 }
  const w: WorkerLike = {
    onmessage: null,
    onerror: null,
    terminate: () => void state.terminated++,
    postMessage(m) {
      got.push(m)
      if ((m as { type: string }).type === 'job') script(w, (data) => w.onmessage?.({ data } as MessageEvent), got)
    },
  }
  return { make: () => w, state, got }
}

afterEach(() => void vi.useRealTimers())

describe('runJob', () => {
  it('a decoder that never finishes is terminated by the watchdog', async () => {
    vi.useFakeTimers()
    const f = fakeWorker(() => {
      // Busy forever: never answers.
    })
    const p = runJob(f.make, job, { regions: [], fetch: async () => ({ start: 0, bytes: new Uint8Array() }), budgetMs: 5000 })
    const caught = p.catch((x: unknown) => x)
    await vi.advanceTimersByTimeAsync(5001)
    const err = await caught
    expect(err).toBeInstanceOf(JobError)
    expect((err as JobError).code).toBe('timeout')
    expect(f.state.terminated).toBe(1)
  })

  it('cancelling terminates the worker at once', async () => {
    const f = fakeWorker(() => {})
    const ac = new AbortController()
    const p = runJob(f.make, job, { regions: [], fetch: async () => ({ start: 0, bytes: new Uint8Array() }), budgetMs: 60_000, signal: ac.signal })
    ac.abort()
    await expect(p).rejects.toMatchObject({ name: 'AbortError' })
    expect(f.state.terminated).toBe(1)
  })

  it('answers requests for bytes, passes output on in order, and stops the worker when done', async () => {
    const asked: [number, number][] = []
    const f = fakeWorker((_w, send, got) => {
      send({ type: 'need', start: 40, end: 50 })
      const wait = setInterval(() => {
        const answer = got.find((m) => (m as { type: string }).type === 'regions')
        if (!answer) return
        clearInterval(wait)
        send({ type: 'chunk', bytes: new Uint8Array([1, 2]) })
        send({ type: 'chunk', bytes: new Uint8Array([3]) })
        send({ type: 'done', result: { exitCode: 0, out: [], err: [], written: 3 } })
      }, 1)
    })
    const out: number[] = []
    const res = await runJob(f.make, job, {
      regions: [{ start: 0, bytes: new Uint8Array(32) }],
      fetch: async (s, e) => {
        asked.push([s, e])
        return { start: s, bytes: new Uint8Array(e - s) }
      },
      onChunk: async (c) => {
        // A slow sink: order is kept anyway.
        await new Promise((r) => setTimeout(r, c.length === 2 ? 5 : 0))
        out.push(...c)
      },
      budgetMs: 10_000,
    })
    expect(res.written).toBe(3)
    expect(asked).toEqual([[40, 50]])
    expect(out).toEqual([1, 2, 3])
    expect(f.state.terminated).toBe(1)
  })

  it('a decoder error comes back with its code; a crash as a failure', async () => {
    const f = fakeWorker((_w, send) => send({ type: 'error', code: 'bomb', message: 'too much' }))
    await expect(runJob(f.make, job, { regions: [], fetch: async () => ({ start: 0, bytes: new Uint8Array() }), budgetMs: 1000 })).rejects.toMatchObject({ code: 'bomb' })
    const g = fakeWorker((w) => w.onerror?.(new Event('error')))
    await expect(runJob(g.make, job, { regions: [], fetch: async () => ({ start: 0, bytes: new Uint8Array() }), budgetMs: 1000 })).rejects.toMatchObject({ code: 'failed' })
    expect(g.state.terminated).toBe(1)
  })

  it('a sink that fails (a bomb caught on the page) stops the worker', async () => {
    const f = fakeWorker((_w, send) => {
      send({ type: 'chunk', bytes: new Uint8Array(5) })
      setTimeout(() => send({ type: 'done', result: { exitCode: 0, out: [], err: [], written: 5 } }), 5)
    })
    await expect(
      runJob(f.make, job, {
        regions: [],
        fetch: async () => ({ start: 0, bytes: new Uint8Array() }),
        onChunk: () => {
          throw new Error('over the declared size')
        },
        budgetMs: 1000,
      }),
    ).rejects.toThrow('over the declared size')
    expect(f.state.terminated).toBe(1)
  })
})
