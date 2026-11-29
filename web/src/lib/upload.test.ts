import { describe, expect, it, vi } from 'vitest'
import { ApiError } from '../api/client'
import type { CompletedPart, UploadInit, UploadPartUrl } from '../api/types'
import {
  fingerprint,
  partLayout,
  PutError,
  retryDelay,
  summarize,
  UploadManager,
  type CheckRequest,
  type CheckState,
  type InitRequest,
  type PutOptions,
  type UploadTransport,
} from './upload'

const MiB = 1024 * 1024

function blob(size: number, lastModified = 1761470000000) {
  // Avoid allocating real bytes: a Blob's slice only needs size bookkeeping.
  return { size, lastModified, type: 'application/pdf', slice: (a: number, b: number) => ({ size: b - a, start: a, end: b }) } as unknown as Blob
}

const flush = async (n = 30) => {
  for (let i = 0; i < n; i++) await Promise.resolve()
  await new Promise((r) => setTimeout(r, 0))
}

interface ServerUpload {
  id: string
  req: InitRequest
  method: 'single' | 'multipart'
  partSize: number
  count: number
  stored: Map<number, { size: number; etag: string }>
  done: boolean
}

/** Behaves like the drive API + S3: resumes by fingerprint, signs URLs that
 *  can expire, and completes from storage's own part list. */
class FakeServer implements UploadTransport {
  uploads: ServerUpload[] = []
  initCalls: InitRequest[] = []
  urlCalls: number[][] = []
  puts: { url: string; size: number; start?: number }[] = []
  completed: { id: string; parts?: CompletedPart[] }[] = []
  aborted: string[] = []
  inflight = 0
  maxInflight = 0
  firstBatch = 32
  delayMs = 0
  expired = new Set<string>()
  /** Return an error to fail a PUT before it lands. */
  failPut: (url: string, n: number) => Error | null = () => null
  failComplete: () => Error | null = () => null
  initImpl?: (req: InitRequest) => Promise<UploadInit> | null

  private url(u: ServerUpload, n: number) {
    return `https://s3/${u.id}/part/${n}?sig=${this.urlCalls.length}.${Math.random().toString(36).slice(2, 6)}`
  }

  private ticket(u: ServerUpload, resumed: boolean): UploadInit {
    if (u.method === 'single') return { upload_id: u.id, method: 'single', url: `https://s3/${u.id}/one?sig=${this.initCalls.length}`, headers: { 'Content-Type': 'application/pdf', 'If-None-Match': '*' }, resumed }
    const missing = Array.from({ length: u.count }, (_, i) => i + 1).filter((n) => !u.stored.has(n))
    return {
      upload_id: u.id,
      method: 'multipart',
      part_size: u.partSize,
      part_count: u.count,
      parts: missing.slice(0, this.firstBatch).map((n) => ({ number: n, url: this.url(u, n) })),
      uploaded: [...u.stored.entries()].map(([number, p]) => ({ number, etag: p.etag, size: p.size })),
      resumed,
    }
  }

  init = async (req: InitRequest) => {
    this.initCalls.push(req)
    const custom = this.initImpl?.(req)
    if (custom) return custom
    const prior = this.uploads.find((u) => !u.done && !this.aborted.includes(u.id) && u.req.fingerprint === req.fingerprint && u.req.parentId === req.parentId)
    if (prior) return this.ticket(prior, true)
    const partSize = 16 * MiB
    const u: ServerUpload = {
      id: `up${this.uploads.length + 1}`,
      req,
      method: req.size > 32 * MiB ? 'multipart' : 'single',
      partSize,
      count: Math.max(1, Math.ceil(req.size / partSize)),
      stored: new Map(),
      done: false,
    }
    this.uploads.push(u)
    return this.ticket(u, false)
  }

  partUrls = async (init: UploadInit, numbers: number[]): Promise<UploadPartUrl[]> => {
    this.urlCalls.push(numbers)
    const u = this.uploads.find((x) => x.id === init.upload_id)!
    return numbers.map((n) => ({ number: n, url: this.url(u, n) }))
  }

  complete = async (init: UploadInit, parts?: CompletedPart[]) => {
    const err = this.failComplete()
    if (err) throw err
    const u = this.uploads.find((x) => x.id === init.upload_id)!
    if (this.aborted.includes(u.id)) throw new ApiError(404, 'not_found', 'not found')
    if (u.done) return { id: `node-${u.id}` } // completing twice gets the same node back
    if (u.method === 'multipart') {
      const missing = Array.from({ length: u.count }, (_, i) => i + 1).filter((n) => !u.stored.has(n))
      if (missing.length) throw new ApiError(409, 'upload_incomplete', `${missing.length} of ${u.count} parts are missing (first: [${missing.slice(0, 5).join(' ')}])`)
    }
    u.done = true
    this.completed.push({ id: u.id, parts })
    return { id: `node-${u.id}` }
  }

  abort = async (init: UploadInit) => {
    this.aborted.push(init.upload_id)
  }

  put = async (url: string, body: Blob, opts: PutOptions): Promise<{ etag: string | null }> => {
    this.inflight++
    this.maxInflight = Math.max(this.maxInflight, this.inflight)
    this.puts.push({ url, size: body.size, start: (body as unknown as { start?: number }).start })
    try {
      await (this.delayMs ? new Promise((r) => setTimeout(r, this.delayMs)) : Promise.resolve())
      if (opts.signal.aborted) throw new Error('aborted')
      const sig = url.split('?')[0]!
      if (this.expired.has(url)) throw new PutError(403, 'Storage rejected the upload (403).')
      const m = /\/(up\d+)\/(part\/(\d+)|one)/.exec(sig)!
      const n = m[3] ? Number(m[3]) : 1
      const err = this.failPut(url, n)
      if (err) throw err
      opts.onProgress?.(body.size)
      const u = this.uploads.find((x) => x.id === m[1])!
      // S3 answers NoSuchUpload (404) once a multipart upload is completed or aborted.
      if (u.method === 'multipart' && (u.done || this.aborted.includes(u.id))) throw new PutError(404, 'Storage rejected the upload (404).')
      const etag = `"e${n}"`
      u.stored.set(n, { size: body.size, etag })
      return { etag }
    } finally {
      this.inflight--
    }
  }
}

const fast = { sleep: async () => {}, isOnline: () => true }

describe('partLayout', () => {
  it('covers the file with the server’s part size and a short last part', () => {
    const l = partLayout({ upload_id: 'u', method: 'multipart', part_size: 16 * MiB, part_count: 3 }, 40 * MiB)
    expect([1, 2, 3].map((n) => l.range(n))).toEqual([
      [0, 16 * MiB],
      [16 * MiB, 32 * MiB],
      [32 * MiB, 40 * MiB],
    ])
  })

  it('handles the scaled part sizes of very large files', () => {
    const size = 5 * 1024 * 1024 * MiB // 5 TiB
    const l = partLayout({ upload_id: 'u', method: 'multipart', part_size: 525 * MiB, part_count: 9987 }, size)
    expect(l.range(9987)[1]).toBe(size)
  })

  it('rejects a plan that can’t cover the file', () => {
    expect(() => partLayout({ upload_id: 'u', method: 'multipart', part_size: 16 * MiB, part_count: 2 }, 48 * MiB)).toThrow(/doesn’t fit/)
    expect(() => partLayout({ upload_id: 'u', method: 'multipart', part_size: 16 * MiB, part_count: 4 }, 40 * MiB)).toThrow(/doesn’t fit/)
  })
})

describe('fingerprint', () => {
  it('identifies a file by name, size and modified time', () => {
    expect(fingerprint(blob(10, 5), 'a.pdf', 't1')).toBe('v1|a.pdf|10|5')
    expect(fingerprint(blob(10, 5), 'a.pdf', 't2')).toBe(fingerprint(blob(10, 5), 'a.pdf', 't1'))
    expect(fingerprint({ size: 10 } as Blob, 'a.pdf', 't1')).toBe('v1|a.pdf|10|task:t1')
  })
})

describe('retryDelay', () => {
  it('grows exponentially with jitter and caps', () => {
    expect(retryDelay(0, 500, 8000, () => 1)).toBe(500)
    expect(retryDelay(0, 500, 8000, () => 0)).toBe(250)
    expect(retryDelay(3, 500, 8000, () => 1)).toBe(4000)
    expect(retryDelay(10, 500, 8000, () => 1)).toBe(8000)
  })
})

describe('UploadManager', () => {
  it('uploads a small file with one PUT and completes without parts', async () => {
    const t = new FakeServer()
    const onComplete = vi.fn()
    const m = new UploadManager(t, { ...fast, onComplete })
    m.add([{ file: blob(1000), name: 'a.pdf', parentId: 'p1' }])
    await vi.waitFor(() => expect(m.getSnapshot()[0]!.status).toBe('done'))
    expect(t.initCalls).toEqual([{ parentId: 'p1', name: 'a.pdf', size: 1000, mime: 'application/pdf', conflict: undefined, fingerprint: 'v1|a.pdf|1000|1761470000000' }])
    expect(t.puts).toHaveLength(1)
    expect(t.completed[0]!.parts).toBeUndefined()
    expect(onComplete).toHaveBeenCalledOnce()
  })

  it('uploads parts in parallel (max 4), fetching URLs in batches beyond the first', async () => {
    const t = new FakeServer()
    t.firstBatch = 3
    t.delayMs = 5
    const size = 100 * MiB // 7 parts
    const m = new UploadManager(t, fast)
    m.add([{ file: blob(size), name: 'big.mov', parentId: 'p1' }])
    await vi.waitFor(() => expect(m.getSnapshot()[0]!.status).toBe('done'))
    expect(t.puts).toHaveLength(7)
    expect(t.maxInflight).toBe(4)
    expect(t.urlCalls.flat().sort()).toEqual([4, 5, 6, 7])
    expect(t.urlCalls.length).toBeLessThanOrEqual(2)
    expect(t.puts.find((p) => p.url.includes('/part/7'))!.size).toBe(100 * MiB - 6 * 16 * MiB)
    expect(t.completed[0]!.parts).toEqual(Array.from({ length: 7 }, (_, i) => ({ number: i + 1, etag: `"e${i + 1}"` })))
    expect(m.getSnapshot()[0]!.loaded).toBe(size)
  })

  it('retries a failing part with backoff, then succeeds', async () => {
    const t = new FakeServer()
    let failures = 0
    t.failPut = (_u, n) => (n === 2 && failures++ < 2 ? new PutError(503, 'busy') : null)
    const sleep = vi.fn(async () => {})
    const m = new UploadManager(t, { ...fast, sleep })
    m.add([{ file: blob(40 * MiB), name: 'b.bin', parentId: 'p' }])
    await vi.waitFor(() => expect(m.getSnapshot()[0]!.status).toBe('done'))
    expect(sleep).toHaveBeenCalledTimes(2)
    expect(t.puts.filter((p) => p.url.includes('/part/2'))).toHaveLength(3)
  })

  it('re-signs an expired part URL instead of failing (a slow upload outlives its URLs)', async () => {
    const t = new FakeServer()
    const sleep = vi.fn(async () => {})
    let first: string | undefined
    t.failPut = (url, n) => {
      if (n === 3 && !first) {
        first = url
        return new PutError(403, 'expired')
      }
      return null
    }
    const m = new UploadManager(t, { ...fast, sleep })
    m.add([{ file: blob(48 * MiB), name: 'c.bin', parentId: 'p' }])
    await vi.waitFor(() => expect(m.getSnapshot()[0]!.status).toBe('done'))
    expect(t.urlCalls).toEqual([[3]])
    expect(sleep).not.toHaveBeenCalled()
    expect(t.initCalls).toHaveLength(1)
  })

  it('completes a create-only single PUT when storage already has the upload', async () => {
    const t = new FakeServer()
    t.failPut = () => new PutError(412, 'Already stored')
    const m = new UploadManager(t, fast)
    m.add([{ file: blob(10), name: 'saved.txt', parentId: 'p' }])
    await vi.waitFor(() => expect(m.getSnapshot()[0]!.status).toBe('done'))
    expect(t.completed).toHaveLength(1)
  })

  it('re-inits for a fresh URL when a single PUT’s URL expired', async () => {
    const t = new FakeServer()
    let n = 0
    t.failPut = () => (n++ === 0 ? new PutError(403, 'expired') : null)
    const m = new UploadManager(t, fast)
    m.add([{ file: blob(10), name: 'c.txt', parentId: 'p' }])
    await vi.waitFor(() => expect(m.getSnapshot()[0]!.status).toBe('done'))
    expect(t.initCalls).toHaveLength(2)
    expect(t.uploads).toHaveLength(1) // the same upload, resumed
  })

  it('gives up on a URL storage keeps refusing', async () => {
    const t = new FakeServer()
    t.failPut = () => new PutError(403, 'Storage rejected the upload (403).')
    const m = new UploadManager(t, fast)
    m.add([{ file: blob(10), name: 'c.txt', parentId: 'p' }])
    await vi.waitFor(() => expect(m.getSnapshot()[0]!.status).toBe('error'))
    expect(m.getSnapshot()[0]!.error).toMatch(/403/)
    expect(t.initCalls.length).toBe(4)
  })

  it('completes even when storage hides the ETag header', async () => {
    const t = new FakeServer()
    const put = t.put
    t.put = async (url, body, opts) => {
      await put(url, body, opts)
      return { etag: null }
    }
    const m = new UploadManager(t, fast)
    m.add([{ file: blob(40 * MiB), name: 'd.bin', parentId: 'p' }])
    await vi.waitFor(() => expect(m.getSnapshot()[0]!.status).toBe('done'))
    expect(t.completed[0]!.parts).toEqual([])
  })

  it('resumes on retry: init again and only the missing parts are sent', async () => {
    const t = new FakeServer()
    let broken = true
    t.failPut = (_u, n) => (n === 3 && broken ? new PutError(400, 'bad request') : null)
    const m = new UploadManager(t, { ...fast, partConcurrency: 1, maxRetries: 0 })
    const [id] = m.add([{ file: blob(48 * MiB), name: 'e.bin', parentId: 'p' }])
    await vi.waitFor(() => expect(m.getSnapshot()[0]!.status).toBe('error'))
    expect(t.puts.map((p) => p.url.split('?')[0])).toEqual(['https://s3/up1/part/1', 'https://s3/up1/part/2', 'https://s3/up1/part/3'])
    broken = false
    m.retry(id!)
    await vi.waitFor(() => expect(m.getSnapshot()[0]!.status).toBe('done'))
    expect(t.initCalls).toHaveLength(2)
    expect(m.getSnapshot()[0]!.resumed).toBe(true)
    expect(t.puts.slice(3).map((p) => p.url.split('?')[0])).toEqual(['https://s3/up1/part/3'])
  })

  it('resumes after a page reload: a new manager, the same file chosen again', async () => {
    const t = new FakeServer()
    t.failPut = (_u, n) => (n >= 2 ? new PutError(400, 'stop') : null)
    const before = new UploadManager(t, { ...fast, partConcurrency: 1, maxRetries: 0 })
    before.add([{ file: blob(40 * MiB), name: 'survey.e57', parentId: 'p' }])
    await vi.waitFor(() => expect(before.getSnapshot()[0]!.status).toBe('error'))
    t.failPut = () => null
    const after = new UploadManager(t, fast) // the reload: fresh state, same server
    after.add([{ file: blob(40 * MiB), name: 'survey.e57', parentId: 'p' }])
    await vi.waitFor(() => expect(after.getSnapshot()[0]!.status).toBe('done'))
    expect(after.getSnapshot()[0]!.resumed).toBe(true)
    expect(t.uploads).toHaveLength(1)
    expect(t.puts.filter((p) => p.url.includes('/part/1'))).toHaveLength(1)
  })

  it('goes round again when complete reports missing parts', async () => {
    const t = new FakeServer()
    const m = new UploadManager(t, fast)
    let lost = false
    t.failComplete = () => {
      if (!lost) {
        lost = true
        t.uploads[0]!.stored.delete(2) // storage lost a part
      }
      return null
    }
    m.add([{ file: blob(40 * MiB), name: 'f.bin', parentId: 'p' }])
    await vi.waitFor(() => expect(m.getSnapshot()[0]!.status).toBe('done'))
    expect(t.puts.filter((p) => p.url.includes('/part/2'))).toHaveLength(2)
    expect(t.initCalls).toHaveLength(2)
  })

  it('starts afresh when the server let the upload expire', async () => {
    const t = new FakeServer()
    let gone = true
    t.failComplete = () => {
      if (!gone) return null
      gone = false
      t.uploads[0]!.done = true // reaped: no longer resumable
      return new ApiError(410, 'upload_expired', 'this upload expired; start it again')
    }
    const m = new UploadManager(t, fast)
    m.add([{ file: blob(40 * MiB), name: 'g.bin', parentId: 'p' }])
    await vi.waitFor(() => expect(m.getSnapshot()[0]!.status).toBe('done'))
    expect(t.uploads).toHaveLength(2)
  })

  it('finishes as done when another tab completed the shared upload (part PUT 404)', async () => {
    const t = new FakeServer()
    let twin = true
    t.failPut = (_u, n) => {
      if (n !== 2 || !twin) return null
      twin = false
      // Another tab resumed the same pending upload, sent every part and completed it.
      const u = t.uploads[0]!
      for (let i = 1; i <= u.count; i++) u.stored.set(i, { size: 1, etag: `"e${i}"` })
      u.done = true
      return new PutError(404, 'Storage rejected the upload (404).')
    }
    const m = new UploadManager(t, { ...fast, partConcurrency: 1 })
    m.add([{ file: blob(40 * MiB), name: 'model.skp', parentId: 'p' }])
    await vi.waitFor(() => expect(['done', 'error']).toContain(m.getSnapshot()[0]!.status))
    expect(m.getSnapshot()[0]!.error).toBeUndefined()
    expect(m.getSnapshot()[0]!.status).toBe('done')
    expect(t.uploads).toHaveLength(1) // nothing stored twice
  })

  it('starts afresh when storage lost the multipart upload mid-way (aborted elsewhere)', async () => {
    const t = new FakeServer()
    let once = true
    t.failPut = (_u, n) => {
      if (n !== 2 || !once) return null
      once = false
      t.aborted.push(t.uploads[0]!.id) // discarded from another tab
      return new PutError(404, 'Storage rejected the upload (404).')
    }
    const m = new UploadManager(t, { ...fast, partConcurrency: 1 })
    m.add([{ file: blob(40 * MiB), name: 'model.skb', parentId: 'p' }])
    await vi.waitFor(() => expect(['done', 'error']).toContain(m.getSnapshot()[0]!.status))
    expect(m.getSnapshot()[0]!.status).toBe('done')
    expect(t.uploads).toHaveLength(2)
    expect(t.completed.map((c) => c.id)).toEqual(['up2'])
  })

  it('never drives one pending upload from two tasks: the same file added again waits for the first', async () => {
    const t = new FakeServer()
    t.delayMs = 2
    const m = new UploadManager(t, fast)
    m.add([{ file: blob(40 * MiB), name: 'x.skp', parentId: 'p' }])
    m.add([{ file: blob(40 * MiB), name: 'x.skp', parentId: 'p' }])
    await vi.waitFor(() => expect(m.getSnapshot().every((x) => x.status === 'done' || x.status === 'canceled')).toBe(true))
    expect(m.getSnapshot()).toHaveLength(1) // the second add is the same task
    expect(t.puts.filter((p) => p.url.includes('/part/1'))).toHaveLength(1)
    expect(t.completed).toHaveLength(1)
  })

  it('holds a lock per destination and file, so another tab waits instead of sharing the upload', async () => {
    const t = new FakeServer()
    const held: string[] = []
    const lock = async <T,>(key: string, fn: (waited: boolean) => Promise<T>) => {
      held.push(key)
      return fn(false)
    }
    const m = new UploadManager(t, { ...fast, lock })
    m.add([{ file: blob(40 * MiB), name: 'y.skp', parentId: 'p' }])
    await vi.waitFor(() => expect(m.getSnapshot()[0]!.status).toBe('done'))
    expect(held).toEqual([`drive-upload:p|${fingerprint(blob(40 * MiB), 'y.skp', '')}`])
  })

  /** Web Locks as another tab sees them: a key held elsewhere until release(),
   *  a wait that gives up when its signal aborts. */
  function otherTab(...held: string[]) {
    const busy = new Map<string, () => void>()
    const freed = new Map<string, Promise<void>>()
    for (const k of held) freed.set(k, new Promise<void>((r) => busy.set(k, r)))
    const waits: string[] = []
    const lock = async <T,>(key: string, fn: (waited: boolean) => Promise<T>, signal?: AbortSignal) => {
      const gate = freed.get(key)
      if (!gate) return fn(false)
      waits.push(key)
      await new Promise<void>((resolve, reject) => {
        void gate.then(resolve)
        signal?.addEventListener('abort', () => reject(new DOMException('The lock request was aborted.', 'AbortError')))
      })
      return fn(true)
    }
    return { lock, waits, release: (k: string) => busy.get(k)?.() }
  }

  it('never sends a file cancelled while it waits for another tab’s lock, and frees its place at once', async () => {
    const t = new FakeServer()
    const key = `drive-upload:p|${fingerprint(blob(40 * MiB), 'w.skp', '')}`
    const tab = otherTab(key)
    const m = new UploadManager(t, { ...fast, lock: tab.lock, fileConcurrency: 1 })
    const [id] = m.add([{ file: blob(40 * MiB), name: 'w.skp', parentId: 'p' }])
    await vi.waitFor(() => expect(tab.waits).toHaveLength(1))
    m.cancel(id!)
    // Its place is free while the other tab still holds the lock.
    m.add([{ file: blob(1000), name: 'next.pdf', parentId: 'p' }])
    await vi.waitFor(() => expect(m.getSnapshot()[1]!.status).toBe('done'))
    tab.release(key)
    await flush()
    expect(t.initCalls.map((r) => r.name)).toEqual(['next.pdf'])
    expect(m.getSnapshot()[0]!.status).toBe('canceled')
  })

  it('a file cancelled and retried while waiting is sent once, when the lock frees', async () => {
    const t = new FakeServer()
    const key = `drive-upload:p|${fingerprint(blob(40 * MiB), 'r.skp', '')}`
    const tab = otherTab(key)
    const m = new UploadManager(t, { ...fast, lock: tab.lock })
    const [id] = m.add([{ file: blob(40 * MiB), name: 'r.skp', parentId: 'p' }])
    await vi.waitFor(() => expect(tab.waits).toHaveLength(1))
    m.cancel(id!)
    m.retry(id!)
    await vi.waitFor(() => expect(tab.waits).toHaveLength(2))
    expect(m.getSnapshot()[0]!.status).toBe('uploading')
    tab.release(key)
    await vi.waitFor(() => expect(m.getSnapshot()[0]!.status).toBe('done'))
    await flush()
    expect(t.initCalls).toHaveLength(1)
    expect(t.completed).toHaveLength(1)
  })

  it('asks again after waiting for another tab: what it just finished is already here, not a conflict', async () => {
    const t = new FakeServer()
    let otherTabDone = false
    const check = vi.fn(async (files: CheckRequest[]) => files.map(() => (otherTabDone ? 'present' : 'absent') as CheckState))
    const key = `drive-upload:p|${fingerprint(blob(1000), 'twice.pdf', '')}`
    const tab = otherTab(key)
    const onComplete = vi.fn()
    const m = new UploadManager(Object.assign(t, { check }), { ...fast, lock: tab.lock, onComplete })
    m.add([{ file: blob(1000), name: 'twice.pdf', parentId: 'p', conflict: 'rename' }])
    await vi.waitFor(() => expect(tab.waits).toHaveLength(1))
    otherTabDone = true
    tab.release(key)
    await vi.waitFor(() => expect(m.getSnapshot()[0]!.status).toBe('done'))
    expect(m.getSnapshot()[0]).toMatchObject({ already: true })
    expect(t.initCalls).toHaveLength(0) // no "keep both" duplicate
    expect(onComplete).not.toHaveBeenCalled()
    expect(check).toHaveBeenCalledTimes(2)
  })

  it('does not ask again when it got the lock without waiting', async () => {
    const t = new FakeServer()
    const check = vi.fn(async (files: CheckRequest[]) => files.map(() => 'absent' as CheckState))
    const m = new UploadManager(Object.assign(t, { check }), { ...fast, lock: otherTab().lock })
    m.add([{ file: blob(1000), name: 'once.pdf', parentId: 'p' }])
    await vi.waitFor(() => expect(m.getSnapshot()[0]!.status).toBe('done'))
    expect(check).toHaveBeenCalledTimes(1)
  })

  it('waits out an offline spell without using up retries', async () => {
    const t = new FakeServer()
    let online = true
    let back: () => void = () => {}
    let failures = 0
    t.failPut = (_u, n) => {
      if (n === 2 && failures++ < 20) {
        online = false
        return new PutError(0, 'Network error while uploading.')
      }
      return null
    }
    const whenOnline = vi.fn(() => new Promise<void>((r) => (back = r)))
    const m = new UploadManager(t, { sleep: async () => {}, isOnline: () => online, whenOnline, maxRetries: 2, partConcurrency: 1 })
    m.add([{ file: blob(40 * MiB), name: 'h.bin', parentId: 'p' }])
    await vi.waitFor(() => expect(m.getSnapshot()[0]!.offline).toBe(true))
    expect(m.getSnapshot()[0]!.status).toBe('uploading')
    for (let i = 0; i < 20; i++) {
      online = true
      back()
      await flush()
    }
    await vi.waitFor(() => expect(m.getSnapshot()[0]!.status).toBe('done'))
    expect(whenOnline.mock.calls.length).toBe(20)
    expect(m.getSnapshot()[0]!.offline).toBe(false)
  })

  it('cancels (aborts) an in-flight upload and tells the server', async () => {
    const t = new FakeServer()
    t.put = (_url, _b, opts) =>
      new Promise((_resolve, reject) => {
        t.puts.push({ url: _url, size: 0 })
        opts.signal.addEventListener('abort', () => reject(new Error('aborted')))
      })
    const m = new UploadManager(t, fast)
    const [id] = m.add([{ file: blob(40 * MiB), name: 'g.bin', parentId: 'p' }])
    await vi.waitFor(() => expect(t.puts.length).toBeGreaterThan(0))
    m.cancel(id!)
    await flush()
    expect(m.getSnapshot()[0]!.status).toBe('canceled')
    expect(t.aborted).toEqual(['up1'])
    expect(t.completed).toHaveLength(0)
  })

  it('surfaces a 409 name_conflict and re-inits with the chosen mode', async () => {
    const t = new FakeServer()
    t.initImpl = (req) => (req.conflict ? null : Promise.reject(new ApiError(409, 'name_conflict', 'A file named a.pdf already exists.')))
    const m = new UploadManager(t, fast)
    const [id] = m.add([{ file: blob(5), name: 'a.pdf', parentId: 'p' }])
    await vi.waitFor(() => expect(m.getSnapshot()[0]!.status).toBe('conflict'))
    m.resolveConflict(id!, 'new_version')
    await vi.waitFor(() => expect(m.getSnapshot()[0]!.status).toBe('done'))
    expect(t.initCalls.map((c) => c.conflict)).toEqual([undefined, 'new_version'])
  })

  it('skip on conflict cancels the task', async () => {
    const t = new FakeServer()
    t.initImpl = () => Promise.reject(new ApiError(409, 'name_conflict', 'exists'))
    const m = new UploadManager(t, fast)
    m.add([
      { file: blob(5), name: 'a', parentId: 'p' },
      { file: blob(5), name: 'b', parentId: 'p' },
    ])
    await vi.waitFor(() => expect(m.getSnapshot().every((x) => x.status === 'conflict')).toBe(true))
    m.resolveAllConflicts('skip')
    expect(m.getSnapshot().map((x) => x.status)).toEqual(['canceled', 'canceled'])
  })

  it('limits concurrent files', async () => {
    const t = new FakeServer()
    const resolvers: (() => void)[] = []
    t.put = () => new Promise((r) => resolvers.push(() => r({ etag: '"1"' })))
    const m = new UploadManager(t, fast)
    const m2 = new UploadManager(t, { ...fast, fileConcurrency: 2 })
    void m
    m2.add(Array.from({ length: 5 }, (_, i) => ({ file: blob(1), name: `f${i}`, parentId: 'p' })))
    await flush()
    expect(m2.getSnapshot().filter((x) => x.status === 'uploading')).toHaveLength(2)
    expect(m2.getSnapshot().filter((x) => x.status === 'queued')).toHaveLength(3)
    expect(m2.busy()).toBe(true)
    resolvers.shift()!()
    await flush()
    expect(m2.getSnapshot().filter((x) => x.status === 'done')).toHaveLength(1)
    expect(m2.getSnapshot().filter((x) => x.status === 'uploading')).toHaveLength(2)
  })

  it('asks first which files are already there and sends only the rest', async () => {
    const t = new FakeServer()
    const asked: CheckRequest[][] = []
    const check = vi.fn(async (files: CheckRequest[]) => {
      asked.push(files)
      return files.map((f) => (f.name === 'here.pdf' ? 'present' : f.name === 'taken.pdf' ? 'different' : 'absent') as CheckState)
    })
    const onComplete = vi.fn()
    const m = new UploadManager(Object.assign(t, { check }), { ...fast, onComplete })
    m.add([
      { file: blob(1000), name: 'here.pdf', parentId: 'p1' },
      { file: blob(1000), name: 'new.pdf', parentId: 'p1' },
      { file: blob(1000), name: 'taken.pdf', parentId: 'p1' },
    ])
    await vi.waitFor(() => expect(m.busy()).toBe(false))
    expect(asked).toEqual([
      [
        { parentId: 'p1', name: 'here.pdf', size: 1000, fingerprint: 'v1|here.pdf|1000|1761470000000' },
        { parentId: 'p1', name: 'new.pdf', size: 1000, fingerprint: 'v1|new.pdf|1000|1761470000000' },
        { parentId: 'p1', name: 'taken.pdf', size: 1000, fingerprint: 'v1|taken.pdf|1000|1761470000000' },
      ],
    ])
    // Nothing is sent for the file already there; it isn't a new upload.
    expect(t.initCalls.map((r) => r.name)).toEqual(['new.pdf', 'taken.pdf'])
    const snap = m.getSnapshot()
    expect(snap[0]).toMatchObject({ status: 'done', already: true })
    expect(onComplete).toHaveBeenCalledTimes(2)
    expect(summarize(snap)).toMatchObject({ done: 2, already: 1, failed: 0, active: 0 })
  })

  it('asks in batches the API accepts: at most 1,000 files in at most 200 folders each', async () => {
    const t = new FakeServer()
    const asked: CheckRequest[][] = []
    const check = vi.fn(async (files: CheckRequest[]) => {
      asked.push(files)
      return files.map(() => 'present' as CheckState)
    })
    const m = new UploadManager(Object.assign(t, { check }), fast)
    // A deep tree: 450 folders of one file each, then 1,500 files in one folder.
    const files = [
      ...Array.from({ length: 450 }, (_, i) => ({ file: blob(10), name: `f${i}.txt`, parentId: `d${i}` })),
      ...Array.from({ length: 1500 }, (_, i) => ({ file: blob(10), name: `g${i}.txt`, parentId: 'flat' })),
    ]
    m.add(files)
    await vi.waitFor(() => expect(m.busy()).toBe(false))
    for (const batch of asked) {
      expect(batch.length).toBeLessThanOrEqual(1000)
      expect(new Set(batch.map((f) => f.parentId)).size).toBeLessThanOrEqual(200)
    }
    expect(asked.flat().map((f) => f.name)).toEqual(files.map((f) => f.name))
    expect(t.initCalls).toHaveLength(0)
  })

  it('uploads as before when the check fails', async () => {
    const t = new FakeServer()
    const check = vi.fn(async () => {
      throw new ApiError(500, 'internal', 'down')
    })
    const m = new UploadManager(Object.assign(t, { check }), fast)
    m.add([{ file: blob(1000), name: 'a.pdf', parentId: 'p1' }])
    await vi.waitFor(() => expect(m.getSnapshot()[0]!.status).toBe('done'))
    expect(m.getSnapshot()[0]!.already).toBeFalsy()
    expect(t.initCalls).toHaveLength(1)
  })

  it('summarize totals bytes across tasks', () => {
    const s = summarize([
      { id: '1', name: 'a', size: 100, mime: '', parentId: 'p', status: 'done', loaded: 100, attempts: 1 },
      { id: '2', name: 'b', size: 300, mime: '', parentId: 'p', status: 'uploading', loaded: 100, attempts: 1 },
      { id: '3', name: 'c', size: 999, mime: '', parentId: 'p', status: 'canceled', loaded: 0, attempts: 1 },
    ])
    expect(s).toMatchObject({ total: 400, loaded: 200, active: 1, done: 1, fraction: 0.5 })
  })

  it('says on the row when a file is waiting to try again after a server error, and clears it once it goes', async () => {
    const t = new FakeServer()
    const init = t.init.bind(t)
    let fails = 2
    t.init = async (r) => {
      if (fails-- > 0) throw new ApiError(500, 'internal', 'boom')
      return init(r)
    }
    let wake: () => void = () => {}
    const m = new UploadManager(t, { isOnline: () => true, sleep: () => new Promise<void>((r) => (wake = r)) })
    const [id] = m.add([{ file: blob(1000), name: 'photo-3.png', parentId: 'p1' }])
    await flush()
    expect(m.getSnapshot().find((x) => x.id === id)).toMatchObject({ status: 'uploading', retrying: true })
    wake()
    await flush()
    wake()
    await flush()
    expect(m.getSnapshot().find((x) => x.id === id)).toMatchObject({ status: 'done', retrying: false })
  })

  it('stops saying it is retrying when the tries run out', async () => {
    const t = new FakeServer()
    t.init = async () => {
      throw new ApiError(500, 'internal', 'Something went wrong.')
    }
    const m = new UploadManager(t, { ...fast, maxRetries: 2 })
    const [id] = m.add([{ file: blob(1000), name: 'photo-3.png', parentId: 'p1' }])
    await flush()
    expect(m.getSnapshot().find((x) => x.id === id)).toMatchObject({ status: 'error', retrying: false, error: 'Something went wrong.' })
  })

  it('never leaves a failed row without words (a bare 5xx over HTTP/2 has no status text)', async () => {
    const t = new FakeServer()
    t.init = async () => {
      throw new ApiError(502, 'bad_gateway', '')
    }
    const m = new UploadManager(t, { ...fast, maxRetries: 0 })
    const [id] = m.add([{ file: blob(1000), name: 'photo-3.png', parentId: 'p1' }])
    await flush()
    expect(m.getSnapshot().find((x) => x.id === id)).toMatchObject({ status: 'error', error: 'Couldn’t upload it. Try again.' })
  })
})
