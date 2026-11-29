import { describe, expect, it, vi } from 'vitest'
import { buildZip, memoryReader, sparseReader } from './testZip'
import { MAX_ENTRIES, TAIL_BYTES, ZipError, readZipIndex, type ZipIndex } from './zip'

// Archives of 100,000 entries are built in memory: give them room on a busy machine.
vi.setConfig({ testTimeout: 30_000 })

const list = (data: Uint8Array) => readZipIndex(memoryReader(data))
async function refusal(p: Promise<ZipIndex>): Promise<ZipError> {
  try {
    await p
  } catch (e) {
    if (e instanceof ZipError) return e
    throw e
  }
  throw new Error('expected a refusal')
}

describe('readZipIndex: what is in an archive, from its end and its directory', () => {
  it('lists stored and deflated entries with sizes, CRC, method and dates', async () => {
    const z = await list(
      buildZip([
        { name: 'readme.txt', data: 'hello' },
        { name: 'scene/', data: '' },
        { name: 'scene/big.txt', data: 'x'.repeat(10_000), method: 8 },
      ]),
    )
    expect(z.entries.map((e) => [e.name, e.isDir, e.method, e.size])).toEqual([
      ['readme.txt', false, 0, 5],
      ['scene/', true, 0, 0],
      ['scene/big.txt', false, 8, 10_000],
    ])
    const big = z.entries[2]!
    expect(big.compressedSize).toBeLessThan(200)
    expect(big.modified?.getFullYear()).toBe(2024)
    expect(big.modified?.getMonth()).toBe(4)
    expect(big.modified?.getDate()).toBe(17)
    expect(big.modified?.getHours()).toBe(13)
    expect(big.modified?.getMinutes()).toBe(45)
    expect(big.problems).toEqual([])
    expect(z.totalSize).toBe(10_005)
    expect(z.zip64).toBe(false)
  })

  it('reads a small archive in a single range request', async () => {
    const r = memoryReader(buildZip([{ name: 'a.txt', data: 'a' }]))
    await readZipIndex(r)
    expect(r.calls).toHaveLength(1)
  })

  it('an empty archive lists nothing', async () => {
    const z = await list(buildZip([]))
    expect(z.entries).toEqual([])
    expect(z.totalSize).toBe(0)
  })

  it('reads the archive comment, and is not fooled by a signature inside it', async () => {
    const fake = new Uint8Array([0x50, 0x4b, 0x05, 0x06, ...new Array(18).fill(0)])
    const comment = new Uint8Array([...new TextEncoder().encode('Built by a tool '), ...fake, ...new TextEncoder().encode(' end')])
    const z = await list(buildZip([{ name: 'a.txt', data: 'a' }], { comment }))
    expect(z.entries).toHaveLength(1)
    expect(z.comment.startsWith('Built by a tool')).toBe(true)
  })

  it('uses the central directory sizes for entries written with data descriptors', async () => {
    const z = await list(buildZip([{ name: 'streamed.bin', data: 'abcdef'.repeat(100), method: 8, dataDescriptor: true }]))
    expect(z.entries[0]!.size).toBe(600)
    expect(z.entries[0]!.dataDescriptor).toBe(true)
    expect(z.entries[0]!.crc32).not.toBe(0)
  })

  it('decodes UTF-8 names (flagged or not) and code page 437 names', async () => {
    const cp437 = new Uint8Array([0x82, 0x74, 0x82, 0x2e, 0x74, 0x78, 0x74]) // "été.txt" in code page 437 (not valid UTF-8)
    const z = await list(
      buildZip([
        { name: 'Ünïcode/naïve café.txt', data: '1' },
        { name: new TextEncoder().encode('日本語.txt'), utf8Flag: false, data: '2' },
        { name: cp437, utf8Flag: false, data: '3' },
        { name: new Uint8Array([0xff, 0xfe, 0x41]), utf8Flag: true, data: '4' },
      ]),
    )
    expect(z.entries.map((e) => e.name)).toEqual(['Ünïcode/naïve café.txt', '日本語.txt', 'été.txt','\ufffd\ufffdA'])
  })

  it('ZIP64: sizes and offsets from the ZIP64 extra fields and end records', async () => {
    const z = await list(buildZip([{ name: 'a.bin', data: 'aaaa', zip64: true }, { name: 'b.bin', data: 'bb', zip64: true, method: 8 }], { zip64: true }))
    expect(z.zip64).toBe(true)
    expect(z.entries.map((e) => [e.name, e.size])).toEqual([
      ['a.bin', 4],
      ['b.bin', 2],
    ])
    expect(z.entries[1]!.localOffset).toBeGreaterThan(0)
  })

  it('ZIP64 over 4 GiB: a synthesised 6 GiB archive is listed in three small reads', async () => {
    // The archive's directory and end records, placed at the end of a 6 GiB file of zeros.
    const GiB = 1024 ** 3
    const size = 6 * GiB
    const entries = Array.from({ length: 3000 }, (_, i) => ({ name: `part/${String(i).padStart(5, '0')}.bin`, data: '', zip64: true, size: 2 * 1024 * 1024, compressedSize: 2 * 1024 * 1024, localOffset: i * (2 * 1024 * 1024 + 100), crc: 1 }))
    const built = buildZip(entries, { zip64: true })
    // Rebase: the directory starts where the data would end, at 5.9 GiB.
    const shifted = rebase(built, size)
    const r = sparseReader(size, shifted)
    const z = await readZipIndex(r)
    expect(z.entries).toHaveLength(3000)
    expect(z.zip64).toBe(true)
    expect(z.entries[2999]!.localOffset).toBe(2999 * (2 * 1024 * 1024 + 100))
    expect(z.totalSize).toBe(3000 * 2 * 1024 * 1024)
    // The end (64 KiB) and the directory: two requests, nothing near the size of the data.
    expect(r.calls.length).toBeLessThanOrEqual(3)
    const cd = z.centralDirectorySize
    for (const [s, e] of r.calls) expect(e - s).toBeLessThanOrEqual(Math.max(TAIL_BYTES, cd))
    expect(r.calls.reduce((n, [s, e]) => n + e - s, 0)).toBeLessThan(TAIL_BYTES + cd + 1024)
  })

  it('a listing costs a handful of bounded reads even for 100,000 entries (ZIP64: more than 65,535)', async () => {
    const data = buildZip(Array.from({ length: 100_000 }, (_, i) => ({ name: `f/${i}.txt` })), { zip64: true })
    const r = memoryReader(data)
    const t0 = performance.now()
    const z = await readZipIndex(r)
    const ms = performance.now() - t0
    expect(z.entries).toHaveLength(100_000)
    expect(r.calls.length).toBeLessThanOrEqual(3)
    for (const [s, e] of r.calls) expect(e - s).toBeLessThanOrEqual(Math.max(TAIL_BYTES, z.centralDirectorySize))
    // Generous for a loaded CI machine; typically well under a second.
    expect(ms).toBeLessThan(5000)
  })

  it('flags encrypted entries and unsupported methods, by name', async () => {
    const z = await list(
      buildZip([
        { name: 'secret.txt', data: 'x', encrypted: true },
        { name: 'd64.bin', method: 9, raw: new Uint8Array(4), size: 10 },
        { name: 'b.bin', method: 12, raw: new Uint8Array(4), size: 10 },
        { name: 'l.bin', method: 14, raw: new Uint8Array(4), size: 10 },
        { name: 'z.bin', method: 93, raw: new Uint8Array(4), size: 10 },
        { name: 'aes.bin', method: 99, raw: new Uint8Array(4), size: 10 },
      ]),
    )
    expect(z.entries[0]!.encrypted).toBe(true)
    expect(z.entries.map((e) => e.methodName)).toEqual(['Stored', 'Deflate64', 'bzip2', 'LZMA', 'Zstandard', 'AES encryption'])
    expect(z.entries[5]!.encrypted).toBe(true)
  })

  it('names with "..", absolute paths, backslashes and control characters are flagged and split safely', async () => {
    const z = await list(
      buildZip([
        { name: '../../etc/passwd', data: 'x' },
        { name: '/abs/file.txt', data: 'x' },
        { name: 'C:\\win\\file.txt', data: 'x' },
        { name: 'bell\u0007.txt', data: 'x' },
      ]),
    )
    expect(z.entries.map((e) => e.unsafe !== null)).toEqual([true, true, true, true])
    expect(z.entries[2]!.segments).toEqual(['C:', 'win', 'file.txt'])
  })

  it('flags duplicate names', async () => {
    const z = await list(buildZip([{ name: 'a.txt', data: '1' }, { name: 'a.txt', data: '2' }, { name: 'b.txt', data: '3' }]))
    expect(z.entries.map((e) => e.problems.includes('duplicate'))).toEqual([true, true, false])
  })

  it('flags entries whose data overlaps another or points past the data area (lying offsets)', async () => {
    const z = await list(
      buildZip([
        { name: 'a.txt', data: 'aaaa' },
        { name: 'b.txt', data: 'bbbb', localOffset: 0 }, // same bytes as a.txt
        { name: 'c.txt', data: 'cccc', localOffset: 10_000_000 },
      ]),
    )
    expect(z.entries[0]!.problems).toContain('overlap')
    expect(z.entries[1]!.problems).toContain('overlap')
    expect(z.entries[2]!.problems).toContain('bad-offset')
  })

  it('flags sizes no deflate stream can reach, and stored entries whose sizes disagree', async () => {
    const z = await list(
      buildZip([
        { name: 'bomb.bin', method: 8, data: 'x', size: 50 * 1024 ** 3 },
        { name: 'stored.bin', data: 'abc', size: 5 },
        { name: 'fine.bin', method: 8, data: 'y'.repeat(1000) },
      ]),
    )
    expect(z.entries[0]!.problems).toContain('impossible-size')
    expect(z.entries[1]!.problems).toContain('impossible-size')
    expect(z.entries[2]!.problems).toEqual([])
  })

  it('refuses what is not a zip, or a zip cut short', async () => {
    expect((await refusal(list(new TextEncoder().encode('just some text, not an archive at all')))).code).toBe('not-zip')
    expect((await refusal(list(new Uint8Array(0)))).code).toBe('not-zip')
    const whole = buildZip([{ name: 'a.txt', data: 'a'.repeat(100) }, { name: 'b.txt', data: 'b' }])
    // The end is gone: nothing to read the directory from.
    expect((await refusal(list(whole.slice(0, whole.length - 10)))).code).toBe('not-zip')
    // The beginning is gone: the directory points outside the file.
    expect((await refusal(list(whole.slice(40)))).code).toBe('inconsistent')
  })

  it('refuses an entry count that disagrees with the directory', async () => {
    const e = await refusal(list(buildZip([{ name: 'a.txt', data: 'a' }], { entryCount: 3 })))
    expect(e.code).toBe('inconsistent')
  })

  it('refuses archives with more entries than it shows', async () => {
    // Declared only: the count is checked before the directory is read.
    const tail = buildZip([], { entryCount: MAX_ENTRIES + 1, zip64: true })
    const e = await refusal(readZipIndex(sparseReader(tail.length, tail)))
    expect(e.code).toBe('too-large')
  })

  it('stops when asked to', async () => {
    const ac = new AbortController()
    ac.abort()
    await expect(readZipIndex(memoryReader(buildZip([{ name: 'a', data: 'a' }])), { signal: ac.signal })).rejects.toThrow()
  })
})

/** Moves an archive's directory and end records to the end of a file `size` long (offsets inside are absolute already). */
function rebase(built: Uint8Array, size: number): Uint8Array {
  // Find the classic end record and the ZIP64 records; rewrite the directory offset to size - tail.
  const v = new DataView(built.buffer, built.byteOffset, built.byteLength)
  let eocd = built.length - 22
  while (v.getUint32(eocd, true) !== 0x06054b50) eocd--
  const loc = eocd - 20
  const z64 = Number(v.getBigUint64(loc + 8, true))
  const cdSize = Number(v.getBigUint64(z64 + 40, true))
  const cdOffset = Number(v.getBigUint64(z64 + 48, true))
  const tail = built.slice(cdOffset)
  const tv = new DataView(tail.buffer)
  const newCd = size - tail.length
  const shift = newCd - cdOffset
  tv.setBigUint64(z64 - cdOffset + 48, BigInt(newCd), true)
  tv.setBigUint64(loc - cdOffset + 8, BigInt(z64 + shift), true)
  void cdSize
  return tail
}
