import { describe, expect, it, vi } from 'vitest'
import { ReadError, httpRangeReader } from './range'

const data = Uint8Array.from({ length: 1000 }, (_, i) => i & 0xff)

/** A fake object store: answers Range requests from `data`, and counts them. */
function store(opts: { ignoreRanges?: boolean; expireFirst?: boolean; short?: boolean } = {}) {
  const calls: { url: string; range: string | null; credentials?: RequestCredentials }[] = []
  let expired = !!opts.expireFirst
  const cancelled: string[] = []
  const f = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = String(input)
    // Read from the plain object the reader passes (this test environment's Headers drops Range).
    const range = (init?.headers as Record<string, string> | undefined)?.Range ?? null
    calls.push({ url, range, credentials: init?.credentials })
    const body = (b: Uint8Array) =>
      new ReadableStream<Uint8Array>({
        start(c) {
          c.enqueue(b)
          c.close()
        },
        cancel() {
          cancelled.push(url)
        },
      })
    if (expired && url.includes('v1')) {
      expired = false
      return new Response('expired', { status: 403 })
    }
    if (opts.ignoreRanges || !range) return new Response(body(data), { status: 200 })
    const [, s, e] = /bytes=(\d+)-(\d+)/.exec(range)!
    const slice = data.slice(Number(s), Number(e) + 1)
    return new Response(body(opts.short ? slice.slice(0, 3) : slice), { status: 206, headers: { 'Content-Range': `bytes ${s}-${e}/${data.length}` } })
  })
  return { f: f as unknown as typeof fetch, calls, cancelled }
}

describe('httpRangeReader: parts of a file through its signed URL', () => {
  it('asks for exactly the bytes wanted, on the signed URL, without cookies', async () => {
    const s = store()
    let n = 0
    const r = httpRangeReader({ size: 1000, src: '/api/v1/nodes/n1/content', resolveSrc: async () => `https://store.test/obj?v${++n}` }, { fetch: s.f })
    expect(Array.from(await r.read(10, 14))).toEqual([10, 11, 12, 13])
    expect(Array.from(await r.read(996, 1000))).toEqual([228, 229, 230, 231])
    expect(s.calls.map((c) => c.range)).toEqual(['bytes=10-13', 'bytes=996-999'])
    expect(s.calls[0]!.credentials).toBe('omit')
    // One signed URL for both.
    expect(n).toBe(1)
  })

  it('falls back to the same-origin route, with cookies, when there is no signed URL', async () => {
    const s = store()
    const r = httpRangeReader({ size: 1000, src: '/api/v1/links/t/content' }, { fetch: s.f })
    await r.read(0, 4)
    expect(s.calls[0]).toMatchObject({ url: '/api/v1/links/t/content', credentials: 'same-origin' })
  })

  it('refreshes an expired signed URL once and retries', async () => {
    const s = store({ expireFirst: true })
    let n = 0
    const r = httpRangeReader({ size: 1000, src: '/c', resolveSrc: async () => `https://store.test/obj?v${++n}` }, { fetch: s.f })
    expect(Array.from(await r.read(0, 2))).toEqual([0, 1])
    expect(s.calls.map((c) => c.url)).toEqual(['https://store.test/obj?v1', 'https://store.test/obj?v2'])
  })

  it('asks for a fresh URL once the old one is a few minutes old', async () => {
    const s = store()
    let n = 0
    let now = 0
    const r = httpRangeReader({ size: 1000, src: '/c', resolveSrc: async () => `https://store.test/obj?u${++n}` }, { fetch: s.f, now: () => now })
    await r.read(0, 2)
    now += 5 * 60_000
    await r.read(0, 2)
    expect(n).toBe(2)
  })

  it('refuses (and stops) a whole-file answer to a partial request', async () => {
    const s = store({ ignoreRanges: true })
    const r = httpRangeReader({ size: 1000, src: '/c', resolveSrc: async () => 'https://store.test/obj' }, { fetch: s.f })
    const e = await r.read(10, 20).catch((x: unknown) => x)
    expect(e).toBeInstanceOf(ReadError)
    expect((e as ReadError).code).toBe('no-ranges')
    expect(s.cancelled).toHaveLength(1)
  })

  it('a short answer is an error, not silently fewer bytes', async () => {
    const s = store({ short: true })
    const r = httpRangeReader({ size: 1000, src: '/c', resolveSrc: async () => 'https://store.test/obj' }, { fetch: s.f })
    await expect(r.read(10, 20)).rejects.toMatchObject({ code: 'short' })
  })

  it('never asks outside the file', async () => {
    const s = store()
    const r = httpRangeReader({ size: 1000, src: '/c' }, { fetch: s.f })
    await expect(r.read(990, 1001)).rejects.toBeInstanceOf(ReadError)
    expect(s.calls).toHaveLength(0)
  })

  it('streams a range no longer than asked', async () => {
    const s = store()
    const r = httpRangeReader({ size: 1000, src: '/c', resolveSrc: async () => 'https://store.test/obj' }, { fetch: s.f })
    const chunks: number[] = []
    const reader = r.stream(100, 105).getReader()
    for (;;) {
      const { done, value } = await reader.read()
      if (done) break
      chunks.push(...value)
    }
    expect(chunks).toEqual([100, 101, 102, 103, 104])
  })
})
