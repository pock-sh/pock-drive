import { deflateRawSync } from 'node:zlib'
import { describe, expect, it, vi } from 'vitest'
import { EntryError, entryRefusal, extractEntry, extractToBlob, extractToWritable, zipHandle } from './extract'
import { buildZip, crcOf, memoryReader, type FixtureEntry } from './testZip'
import { readZipIndex } from './zip'

// Archives of 100,000 entries are built in memory: give them room on a busy machine.
vi.setConfig({ testTimeout: 30_000 })

async function open(entries: FixtureEntry[], which = 0, opts: Parameters<typeof extractEntry>[4] = {}) {
  const data = buildZip(entries)
  const r = memoryReader(data)
  const z = await readZipIndex(r)
  r.calls.length = 0
  const got: Uint8Array[] = []
  const result = await extractEntry(r, z, z.entries[which]!, (c) => void got.push(c), opts).then(
    () => null,
    (e: unknown) => e,
  )
  const bytes = new Uint8Array(got.reduce((n, c) => n + c.length, 0))
  let at = 0
  for (const c of got) {
    bytes.set(c, at)
    at += c.length
  }
  return { error: result as EntryError | null, bytes, calls: r.calls, entry: z.entries[which]! }
}

const text = (b: Uint8Array) => new TextDecoder().decode(b)

describe('extractEntry: one entry, inflated in the browser and checked', () => {
  it('stored and deflated entries come out byte for byte', async () => {
    const body = 'The quick brown fox. '.repeat(500)
    expect(text((await open([{ name: 'a.txt', data: body }])).bytes)).toBe(body)
    expect(text((await open([{ name: 'a.txt', data: body, method: 8 }])).bytes)).toBe(body)
  })

  it('reads just the local header and the entry’s own bytes', async () => {
    const { calls, entry } = await open([{ name: 'first.bin', data: 'x'.repeat(5000) }, { name: 'b.txt', data: 'hello', method: 8 }], 1)
    expect(calls).toHaveLength(2)
    expect(calls[0]![1] - calls[0]![0]).toBe(30)
    expect(calls[1]![1] - calls[1]![0]).toBe(entry.compressedSize)
  })

  it('entries written with data descriptors (sizes after the data) open from the directory’s sizes', async () => {
    const { error, bytes } = await open([{ name: 's.bin', data: 'stream '.repeat(300), method: 8, dataDescriptor: true }, { name: 'next.txt', data: 'n' }])
    expect(error).toBeNull()
    expect(text(bytes)).toBe('stream '.repeat(300))
  })

  it('a CRC mismatch is refused', async () => {
    const { error } = await open([{ name: 'a.txt', data: 'hello', crc: 12345 }])
    expect(error).toBeInstanceOf(EntryError)
    expect(error!.code).toBe('crc')
  })

  it('a bomb (declared 1 KB, inflates to 100 MB) is stopped at the first chunk past 1 KB', async () => {
    const huge = new Uint8Array(100 * 1024 * 1024)
    const raw = new Uint8Array(deflateRawSync(huge))
    const t0 = performance.now()
    const { error, bytes } = await open([{ name: 'bomb.bin', method: 8, raw, size: 1024, crc: crcOf(huge.subarray(0, 1024)) }])
    expect(error!.code).toBe('bomb')
    expect(bytes.length).toBeLessThanOrEqual(1024)
    expect(performance.now() - t0).toBeLessThan(5000)
  })

  it('encrypted entries and unsupported methods are refused before any byte is read, saying why', async () => {
    const enc = await open([{ name: 'secret.txt', data: 'x', encrypted: true }])
    expect(enc.error!.code).toBe('encrypted')
    expect(enc.error!.message).toMatch(/encrypted/)
    expect(enc.calls).toHaveLength(0)
    for (const [method, name] of [
      [9, 'Deflate64'],
      [12, 'bzip2'],
      [14, 'LZMA'],
      [93, 'Zstandard'],
    ] as const) {
      const u = await open([{ name: 'x.bin', method, raw: new Uint8Array(8), size: 8 }])
      expect(u.error!.code).toBe('unsupported')
      expect(u.error!.message).toContain(name)
      expect(u.calls).toHaveLength(0)
    }
  })

  it('a local header that says encrypted when the directory didn’t is refused', async () => {
    const data = buildZip([{ name: 'a.txt', data: 'hello' }])
    data[6] = data[6]! | 1 // local header flags
    const r = memoryReader(data)
    const z = await readZipIndex(r)
    await expect(extractEntry(r, z, z.entries[0]!, () => {})).rejects.toMatchObject({ code: 'encrypted' })
  })

  it('lying offsets are refused: header not where the directory says', async () => {
    const data = buildZip([{ name: 'a.txt', data: 'hello' }, { name: 'b.txt', data: 'world', localOffset: 3 }])
    const r = memoryReader(data)
    const z = await readZipIndex(r)
    // b.txt overlaps a.txt: flagged in the listing, refused here.
    expect(entryRefusal(z.entries[1]!)?.code).toBe('inconsistent')
    await expect(extractEntry(r, z, z.entries[1]!, () => {})).rejects.toMatchObject({ code: 'inconsistent' })
  })

  it('damaged or truncated compressed data is an error, not a short file', async () => {
    const full = new Uint8Array(deflateRawSync(new TextEncoder().encode('abcdefgh'.repeat(4000))))
    const cut = full.slice(0, Math.floor(full.length / 2))
    const { error } = await open([{ name: 'cut.txt', method: 8, raw: cut, size: 32000, crc: 1 }])
    expect(error!.code).toBe('damaged')
  })

  it('refuses entries over the size limit without reading them', async () => {
    const { error, calls } = await open([{ name: 'big.txt', data: 'x'.repeat(5000) }], 0, { maxBytes: 1000 })
    expect(error!.code).toBe('too-large')
    expect(calls).toHaveLength(0)
  })

  it('stops when the viewer closes', async () => {
    const ac = new AbortController()
    const data = buildZip([{ name: 'a.bin', data: new Uint8Array(4 * 1024 * 1024) }])
    const r = memoryReader(data, 1024)
    const z = await readZipIndex(r)
    let n = 0
    const p = extractEntry(r, z, z.entries[0]!, () => {
      if (++n === 3) ac.abort()
    }, { signal: ac.signal })
    await expect(p).rejects.toThrow()
    expect(n).toBeLessThan(10)
  })

  it('to a Blob of the given type, and to a file that is discarded on failure', async () => {
    const data = buildZip([{ name: 'a.txt', data: 'hello', method: 8 }, { name: 'bad.txt', data: 'oops', crc: 7 }])
    const r = memoryReader(data)
    const z = await readZipIndex(r)
    const blob = await extractToBlob(zipHandle(r, z), z.entries[0]!, 'text/plain')
    expect(blob.type).toBe('text/plain')
    // jsdom's Blob has no .text(): read it the old way.
    const read = await new Promise<string>((ok) => {
      const fr = new FileReader()
      fr.onload = () => ok(String(fr.result))
      fr.readAsText(blob)
    })
    expect(read).toBe('hello')
    const log: string[] = []
    const w = { write: async () => void log.push('write'), close: async () => void log.push('close'), abort: async () => void log.push('abort') }
    await expect(extractToWritable(zipHandle(r, z), z.entries[1]!, w)).rejects.toMatchObject({ code: 'crc' })
    expect(log).toEqual(['write', 'abort'])
    log.length = 0
    await extractToWritable(zipHandle(r, z), z.entries[0]!, w)
    expect(log).toEqual(['write', 'close'])
  })
})
