import { constants, gzipSync, inflateRawSync } from 'node:zlib'
import { afterAll, beforeAll, describe, expect, it, vi } from 'vitest'
import { EntryError } from './extract'
import { ASK_ABOVE_BYTES, cachedListing, gunzipTo, gzHandle, listGz, listTarGz, SCAN_LIMITS, tarGzHandle, type ScanLimits } from './gzip'
import { openArchive } from './open'
import type { RangeReader } from './range'
import { buildTar, unpack } from './testTar'
import { memoryReader } from './testZip'

const enc = new TextEncoder()

/**
 * A gzip decoder that behaves as the standard says ('gzip' takes exactly one
 * member; bytes after it are an error), and hands output on as soon as it
 * has it. Node's own DecompressionStream reads several members in a row, so
 * without this the member splitting in gzip.ts would go untested.
 */
class StrictGunzip {
  readonly readable: ReadableStream<Uint8Array>
  readonly writable: WritableStream<Uint8Array>
  constructor(format: string) {
    if (format !== 'gzip') throw new TypeError(format)
    let all = new Uint8Array(0)
    let sent = 0
    let ctl!: ReadableStreamDefaultController<Uint8Array>
    this.readable = new ReadableStream({ start: (c) => void (ctl = c) })
    const step = (final: boolean) => {
      if (all.length < 10) {
        if (final) throw new TypeError('cut short')
        return
      }
      if (all[0] !== 0x1f || all[1] !== 0x8b) throw new TypeError('not gzip')
      let h = 10
      if (all[3]! & 8) h = all.indexOf(0, h) + 1 // FNAME
      if (h === 0) return
      const body = all.subarray(h)
      const r = inflateRawSync(body, { finishFlush: final ? constants.Z_FINISH : constants.Z_SYNC_FLUSH, info: true }) as unknown as { buffer: Buffer; engine: { bytesWritten: number } }
      const used = r.engine.bytesWritten
      if (used < body.length && body.length > used + 8) throw new TypeError('junk after the gzip member')
      if (r.buffer.length > sent) {
        ctl.enqueue(new Uint8Array(r.buffer.subarray(sent)))
        sent = r.buffer.length
      }
      if (final && body.length !== used + 8) throw new TypeError('trailer missing')
    }
    this.writable = new WritableStream({
      write(chunk) {
        const next = new Uint8Array(all.length + chunk.length)
        next.set(all)
        next.set(chunk, all.length)
        all = next
        try {
          step(false)
        } catch (x) {
          ctl.error(x)
          throw x
        }
      },
      close() {
        try {
          step(true)
        } catch (x) {
          ctl.error(x)
          throw x
        }
        ctl.close()
      },
      abort: (x) => ctl.error(x),
    })
  }
}

const collect = async (gz: Uint8Array, chunk = 7) => {
  const parts: Uint8Array[] = []
  await gunzipTo(memoryReader(gz, chunk).stream(0, gz.length), (c) => void parts.push(c))
  return new TextDecoder().decode(Buffer.concat(parts))
}

for (const strict of [true, false]) {
  describe(`gzip members (${strict ? 'a one-member decoder, as browsers have' : 'Node’s decoder'})`, () => {
    beforeAll(() => void (strict && vi.stubGlobal('DecompressionStream', StrictGunzip)))
    afterAll(() => void vi.unstubAllGlobals())

    it('one member', async () => {
      expect(await collect(gzipSync('hello world'))).toBe('hello world')
    })

    it('several members, joined, in any chunking', async () => {
      const gz = Buffer.concat([gzipSync('first, '), gzipSync('second, '), gzipSync('x'.repeat(50_000)), gzipSync('')])
      for (const chunk of [1, 3, 64, 1 << 20]) expect(await collect(gz, chunk)).toBe(`first, second, ${'x'.repeat(50_000)}`)
    })

    it('the member marker inside compressed data is not taken for a new member', async () => {
      // Stored (level 0) data shows its bytes as they are, marker included.
      const tricky = Buffer.concat([Buffer.from('ab'), Buffer.from([0x1f, 0x8b, 8, 0]), Buffer.alloc(40, 1)])
      expect(Buffer.from(enc.encode(await collect(Buffer.concat([gzipSync(tricky, { level: 0 }), gzipSync('end')]), 5))).equals(Buffer.concat([Buffer.from(new TextEncoder().encode(new TextDecoder().decode(tricky))), Buffer.from('end')]))).toBe(true)
    })

    it('damaged data or a cut-short stream is an error', async () => {
      const gz = gzipSync('x'.repeat(1000))
      await expect(collect(gz.subarray(0, gz.length - 5))).rejects.toMatchObject({ code: 'inconsistent' })
      const bad = Buffer.from(gz)
      bad[bad.length - 6]! ^= 0xff
      await expect(collect(bad)).rejects.toMatchObject({ code: 'inconsistent' })
    })

    describe('a crafted file full of member look-alikes is stopped, with a clear message', () => {
      // Stored data whose every 24 bytes end in a fake trailer promising 4 GiB of output, then a
      // member header: each look-alike waits for output that never comes before it is ruled out.
      const unit = Buffer.from([...Buffer.alloc(12, 0x61), 1, 2, 3, 4, 0x00, 0xff, 0xff, 0xff, 0x1f, 0x8b, 8, 0])
      const crafted = (n: number) => gzipSync(Buffer.concat(Array.from({ length: n }, () => unit)), { level: 0 })
      const scan = (gz: Uint8Array, limits: Partial<ScanLimits>) =>
        gunzipTo(memoryReader(gz, 4096).stream(0, gz.length), () => {}, { limits })

      it('by count of look-alikes', async () => {
        const err = await scan(crafted(200), { maxFalseHeaders: 50 }).catch((x: unknown) => x)
        expect(err).toMatchObject({ code: 'unsupported' })
        expect((err as Error).message).toMatch(/more than 50 places that look like the start of a new compressed part/)
        expect((err as Error).message).toMatch(/Download it/)
      })

      it('by time spent ruling them out', async () => {
        const began = Date.now()
        const err = await scan(crafted(5000), { maxFalseHeaders: 1e9, maxCheckMs: 100 }).catch((x: unknown) => x)
        expect(err).toMatchObject({ code: 'unsupported' })
        expect((err as Error).message).toMatch(/too many places that look like the start/)
        expect(Date.now() - began).toBeLessThan(5_000)
      })

      it('by count of real members; an ordinary file is within every bound', async () => {
        const many = Buffer.concat(Array.from({ length: 10 }, (_, i) => gzipSync(`part ${i};`)))
        await expect(scan(many, { maxMembers: 3 })).rejects.toMatchObject({ code: 'unsupported' })
        expect(await collect(many)).toBe(Array.from({ length: 10 }, (_, i) => `part ${i};`).join(''))
        expect(SCAN_LIMITS.maxFalseHeaders).toBeGreaterThanOrEqual(1000)
        expect(SCAN_LIMITS.maxCheckMs).toBeLessThanOrEqual(10_000)
      })
    })
  })
}

describe('.tar.gz: listed by streaming it once', () => {
  const tar = buildTar([
    { name: 'dir/', type: '5' },
    { name: 'dir/a.txt', data: 'alpha' },
    { name: 'dir/link', type: '2', link: 'a.txt' },
    { name: 'big.bin', data: new Uint8Array(300_000).map((_, i) => i % 251) },
    { name: 'z.txt', data: 'last one' },
  ])

  it('lists every entry and unpacks one by reading up to it', async () => {
    const gz = gzipSync(tar)
    const r = memoryReader(gz)
    const scans: number[] = []
    const index = await listTarGz(r, { onScan: (n) => scans.push(n) })
    expect(index.entries.map((e) => `${e.kind}:${e.name}`)).toEqual(['dir:dir/', 'file:dir/a.txt', 'symlink:dir/link', 'file:big.bin', 'file:z.txt'])
    expect(index.access).toBe('sequential')
    expect(index.entries[1]!.compressedSize).toBeNull()
    expect(scans.at(-1)).toBe(gz.length)
    // One streaming request for the whole file.
    expect(r.calls).toEqual([[0, gz.length]])
    const h = tarGzHandle(memoryReader(gz), index)
    expect(await unpack(h, index.entries[4]!)).toBe('last one')
    expect(await unpack(h, index.entries[1]!)).toBe('alpha')
  })

  it('a tar.gz made of several gzip members (concatenated)', async () => {
    const half = 512 * 3
    const gz = Buffer.concat([gzipSync(tar.subarray(0, half)), gzipSync(tar.subarray(half))])
    const index = await listTarGz(memoryReader(gz))
    expect(index.entries).toHaveLength(5)
    expect(await unpack(tarGzHandle(memoryReader(gz), index), index.entries[4]!)).toBe('last one')
  })

  it('stops reading once the entry is out, and can be cancelled', async () => {
    const gz = gzipSync(tar)
    const index = await listTarGz(memoryReader(gz))
    const ac = new AbortController()
    ac.abort()
    await expect(unpack(tarGzHandle(memoryReader(gz), index), index.entries[4]!, { signal: ac.signal })).rejects.toBeTruthy()
    // Cancelled while listing: nothing is kept.
    const slow = memoryReader(gzipSync(buildTar([{ name: 'a', data: new Uint8Array(2_000_000).map(() => Math.random() * 256) }])), 4096)
    const stop = new AbortController()
    const p = listTarGz(slow, { key: 'cancelled', signal: stop.signal, onScan: (n) => n > 50_000 && stop.abort() })
    await expect(p).rejects.toBeTruthy()
    expect(cachedListing('cancelled')).toBeNull()
  })

  it('keeps the listing for the session, by file version', async () => {
    const gz = gzipSync(tar)
    await listTarGz(memoryReader(gz), { key: 'file-1@v1' })
    const r = memoryReader(gz)
    const again = await openArchive(r, { name: 'x.tar.gz', key: 'file-1@v1' })
    expect('handle' in again && again.handle.index.entries).toHaveLength(5)
    // Only the first bytes were read to tell the format.
    expect(r.calls.length).toBe(1)
  })

  it('a kept listing is never applied to another version of the file', async () => {
    const v1 = gzipSync(tar)
    const v2 = gzipSync(buildTar([{ name: 'new.txt', data: 'the owner uploaded this since' }]))
    await listTarGz(memoryReader(v1), { key: 'file-2:v1' })
    // The new version has its own key: listed afresh from its own bytes.
    const fresh = await openArchive(memoryReader(v2), { name: 'x.tar.gz', key: 'file-2:v2' })
    expect('handle' in fresh && fresh.handle.index.entries.map((e) => e.name)).toEqual(['new.txt'])
    expect('handle' in fresh && (await unpack(fresh.handle, fresh.handle.index.entries[0]!))).toBe('the owner uploaded this since')
    // A key that doesn't name the version (or is stale) still can't apply v1's listing to bytes of another size.
    const stale = await openArchive(memoryReader(v2), { name: 'x.tar.gz', key: 'file-2:v1' })
    expect('handle' in stale && stale.handle.index.entries.map((e) => e.name)).toEqual(['new.txt'])
  })

  it('asks before reading all of a large one', async () => {
    const gz = gzipSync(tar)
    const big: RangeReader = { ...memoryReader(gz), size: ASK_ABOVE_BYTES + 1, read: async (s, e) => gz.slice(s, Math.min(e, gz.length)) }
    const r = await openArchive(big, { name: 'huge.tar.gz', key: 'huge' })
    expect(r).toEqual({ confirm: { bytes: ASK_ABOVE_BYTES + 1, label: 'TAR.GZ' } })
    const small = await openArchive(memoryReader(gz), { name: 'small.tgz', key: 'small' })
    expect('handle' in small).toBe(true)
  })

  it('a .tar.gz whose inside isn’t a tar opens as one compressed file', async () => {
    const gz = gzipSync('plain text, not a tar')
    const r = await openArchive(memoryReader(gz), { name: 'notes.tar.gz', key: 'nt' })
    expect('handle' in r && r.handle.index.format).toBe('gz')
  })
})

describe('.gz of one file: a one-entry archive', () => {
  it('named from its header, sized from its trailer, unpacked by streaming', async () => {
    const data = enc.encode('log line\n'.repeat(1000))
    const gz = gzipSync(data)
    // Store a name (FNAME) in the header, as gzip(1) does.
    const named = Buffer.concat([Buffer.from([0x1f, 0x8b, 8, 8, 0, 0, 0, 0, 0, 3]), Buffer.from('server.log\0'), gz.subarray(10)])
    const index = await listGz(memoryReader(named), named.subarray(0, 4096), 'download.gz')
    expect(index.entries[0]!.name).toBe('server.log')
    expect(index.entries[0]!.size).toBe(data.length)
    expect(index.label).toBe('GZIP')
    expect(await unpack(gzHandle(memoryReader(named), index), index.entries[0]!)).toBe('log line\n'.repeat(1000))
  })

  it('a bomb is stopped at the cap', async () => {
    const gz = gzipSync(new Uint8Array(5_000_000))
    const index = await listGz(memoryReader(gz), gz.subarray(0, 4096), 'zeros.gz')
    const err = await unpack(gzHandle(memoryReader(gz), index), index.entries[0]!, { maxBytes: 1_000_000 }).catch((x: unknown) => x)
    expect(err).toBeInstanceOf(EntryError)
    expect((err as EntryError).code).toBe('too-large')
  })
})
