// @vitest-environment node
import { readFileSync } from 'node:fs'
import { describe, expect, it } from 'vitest'
import { EntryError } from '../extract'
import { openArchive } from '../open'
import { buildTar, unpack } from '../testTar'
import { memoryReader } from '../testZip'
import type { ArchiveHandle } from '../types'
import { openSevenZip } from './archive'
import { Regions, runSevenZip, SzError } from './core'
import { methodDictionary, parseSlt } from './listing'
import { inProcessWorkers, compiledModule, factory } from './testWorker'

// 7z and RAR through the real decoder (sevenzip-wasm), on small committed
// fixtures (fixtures/README.md says how each was made or where it is from).

const fixture = (name: string) => new Uint8Array(readFileSync(new URL(`../fixtures/${name}`, import.meta.url)))

async function open(name: string, workers = inProcessWorkers()) {
  const bytes = fixture(name)
  const reader = memoryReader(bytes)
  const r = await openArchive(reader, { name, key: name, sevenZip: (rd, f, head, o) => openSevenZip(rd, f, head, o, { make: workers.make }) })
  if (!('handle' in r)) throw new Error('asked to confirm')
  return { handle: r.handle, reader, workers, bytes }
}
const byName = (h: ArchiveHandle, n: string) => h.index.entries.find((e) => e.name === n)!

describe('7z', () => {
  it('lists from the start header and the header block at the end, without reading file data', async () => {
    const { handle, reader, bytes } = await open('plain.7z')
    expect(handle.index.label).toBe('7Z')
    expect(handle.index.entries.filter((e) => !e.isDir).map((e) => e.name).sort()).toEqual(['a.txt', 'sub/b.txt'])
    expect(byName(handle, 'a.txt').size).toBe(6)
    expect(byName(handle, 'a.txt').modified?.toISOString()).toMatch(/^2020-01-0/)
    // The head (one read: the file is small) and nothing else for the listing.
    expect(reader.calls.length).toBeLessThanOrEqual(2)
    expect(reader.calls.every(([a, b]) => a === 0 || b === bytes.length)).toBe(true)
  })

  it('unpacks one entry and checks it (size and CRC, by the decoder)', async () => {
    const { handle } = await open('plain.7z')
    expect(await unpack(handle, byName(handle, 'sub/b.txt'))).toBe('bravo bravo bravo\n')
    expect(await unpack(handle, byName(handle, 'a.txt'))).toBe('alpha\n')
  })

  it('solid: the archive says so, and later entries need the block before them', async () => {
    const { handle } = await open('solid.7z')
    expect(handle.index.solid).toBe(true)
    expect(byName(handle, 'c.txt').compressedSize === null || byName(handle, 'a.txt').compressedSize === null).toBe(true)
    expect(await unpack(handle, byName(handle, 'c.txt'))).toBe('charlie '.repeat(200))
  })

  it('a damaged entry fails its CRC check', async () => {
    const bytes = fixture('plain.7z')
    // Flip a byte in the first file's packed data (just after the 32-byte start header).
    const bad = bytes.slice()
    bad[33]! ^= 0x55
    const w = inProcessWorkers()
    const r = await openArchive(memoryReader(bad), { name: 'bad.7z', key: 'bad', sevenZip: (rd, f, head, o) => openSevenZip(rd, f, head, o, { make: w.make }) })
    if (!('handle' in r)) throw new Error('confirm')
    const errs = await Promise.all(r.handle.index.entries.filter((e) => !e.isDir).map((e) => unpack(r.handle, e).then(() => null, (x: unknown) => x)))
    expect(errs.some((x) => x instanceof EntryError && /crc|damaged/.test(x.code))).toBe(true)
  })

  it('encrypted entries are listed and refused with a reason; encrypted names refuse the archive', async () => {
    const { handle } = await open('encrypted.7z')
    const a = byName(handle, 'a.txt')
    expect(a.encrypted).toBe(true)
    await expect(unpack(handle, a)).rejects.toMatchObject({ code: 'encrypted' })
    await expect(open('encrypted-names.7z')).rejects.toMatchObject({ code: 'encrypted' })
  })

  it('symbolic links are listed as links, never unpacked', async () => {
    const { handle } = await open('link.7z')
    const l = byName(handle, 'link-to-a')
    expect(l.kind).toBe('symlink')
    await expect(unpack(handle, l)).rejects.toMatchObject({ code: 'link' })
  })

  it('a bomb (more output than declared) is stopped at the declared size', async () => {
    const bytes = fixture('solid.7z')
    const job = { op: 'extract' as const, ext: '7z' as const, size: bytes.length, path: 'c.txt', maxOut: 100, maxHeap: 1 << 30 }
    await expect(runSevenZip(factory, compiledModule, job, new Regions([{ start: 0, bytes }]), { need: async () => [], out: () => {} })).rejects.toMatchObject({ code: 'bomb' })
  })

  it('the heap cap: a decoder that wants more memory fails cleanly', async () => {
    // A 7z whose method declares a 1 GiB dictionary (fixtures/README.md): the decoder asks for it.
    const bytes = fixture('huge-dictionary.7z')
    const job = { op: 'extract' as const, ext: '7z' as const, size: bytes.length, path: 'a.txt', maxOut: 6, maxHeap: 256 * 1024 * 1024 }
    const err = await runSevenZip(factory, compiledModule, job, new Regions([{ start: 0, bytes }]), { need: async () => [], out: () => {} }).catch((x: unknown) => x)
    expect(err).toBeInstanceOf(SzError)
    expect((err as SzError).code).toBe('memory')
  })

  it('a dictionary over the cap is refused from the listing, before any unpacking', async () => {
    const { handle, workers } = await open('huge-dictionary.7z')
    const a = byName(handle, 'a.txt')
    expect(a.refusal?.code).toBe('too-large')
    const before = workers.stats.workers
    await expect(unpack(handle, a)).rejects.toMatchObject({ code: 'too-large' })
    expect(workers.stats.workers).toBe(before)
  })

  it('missing bytes are asked for, then the run starts again', async () => {
    const bytes = fixture('plain.7z')
    const asked: [number, number][] = []
    const job = { op: 'list' as const, ext: '7z' as const, size: bytes.length, maxOut: 0, maxHeap: 1 << 30 }
    const res = await runSevenZip(factory, compiledModule, job, new Regions([{ start: 0, bytes: bytes.slice(0, 32) }]), {
      need: async (s, e) => {
        asked.push([s, e])
        return [{ start: s, bytes: bytes.slice(s, e) }]
      },
      out: () => {},
    })
    expect(res.exitCode).toBe(0)
    expect(asked.length).toBeGreaterThan(0)
  })

  it('a split archive (.7z.001) is refused with a reason', async () => {
    const bytes = fixture('plain.7z')
    await expect(openArchive(memoryReader(bytes), { name: 'set.7z.001', key: 's', sevenZip: (rd, f, head, o) => openSevenZip(rd, f, head, o, { make: inProcessWorkers().make }) })).rejects.toMatchObject({ code: 'unsupported' })
  })
})

describe('RAR (fixtures from libarchive’s test suite)', () => {
  it('RAR 5 stored: listed by hopping headers, unpacked', async () => {
    const { handle } = await open('libarchive-rar5_stored.rar')
    expect(handle.index.label).toBe('RAR 5')
    const files = handle.index.entries.filter((e) => e.kind === 'file')
    expect(files.length).toBeGreaterThan(0)
    const text = await unpack(handle, files[0]!)
    expect(text.length).toBe(files[0]!.size)
  })

  it('RAR 4: files, folders and a symbolic link', async () => {
    const { handle } = await open('libarchive-rar.rar')
    expect(handle.index.label).toBe('RAR 4')
    const kinds = new Set(handle.index.entries.map((e) => e.kind))
    expect(kinds.has('file')).toBe(true)
    expect(kinds.has('dir')).toBe(true)
    expect(kinds.has('symlink')).toBe(true)
    const f = handle.index.entries.find((e) => e.kind === 'file' && e.size > 0)!
    expect((await unpack(handle, f)).length).toBe(f.size)
  })

  it('RAR 5 links: listed as links, never unpacked', async () => {
    for (const name of ['libarchive-rar5_symlink.rar', 'libarchive-rar5_hardlink.rar']) {
      const { handle } = await open(name)
      const link = handle.index.entries.find((e) => e.kind === 'symlink' || e.kind === 'hardlink')
      expect(link, name).toBeTruthy()
      await expect(unpack(handle, link!)).rejects.toMatchObject({ code: 'link' })
    }
  })

  it('RAR 5 solid: flagged solid; every entry unpacks in order', async () => {
    const { handle } = await open('libarchive-rar5_multiple_files_solid.rar')
    expect(handle.index.solid).toBe(true)
    const files = handle.index.entries.filter((e) => e.kind === 'file')
    expect(files.length).toBeGreaterThan(1)
    for (const f of [files[files.length - 1]!, files[0]!]) {
      const parts: Uint8Array[] = []
      await handle.extract(f, (c) => void parts.push(c))
      expect(parts.reduce((n, c) => n + c.length, 0)).toBe(f.size)
    }
  })

  it('encrypted entries are refused; encrypted headers refuse the archive', async () => {
    const { handle } = await open('libarchive-rar5_encrypted.rar')
    const enc = handle.index.entries.filter((e) => e.encrypted)
    expect(enc.length).toBeGreaterThan(0)
    await expect(unpack(handle, enc[0]!)).rejects.toMatchObject({ code: 'encrypted' })
    await expect(open('libarchive-rar_encryption_header.rar')).rejects.toMatchObject({ code: 'encrypted' })
  })

  it('a volume of a multi-part archive is refused (by its name, and by its header flag)', async () => {
    const bytes = fixture('libarchive-rar5_stored.rar')
    const w = inProcessWorkers()
    const opener = { sevenZip: (rd: Parameters<typeof openSevenZip>[0], f: '7z' | 'rar', head: Uint8Array, o: { signal?: AbortSignal; name: string }) => openSevenZip(rd, f, head, o, { make: w.make }) }
    await expect(openArchive(memoryReader(bytes), { name: 'set.part1.rar', key: 'p', ...opener })).rejects.toMatchObject({ code: 'unsupported' })
    // Set the "volume" flag in the main archive header (and fix its CRC).
    const vol = rar5WithVolumeFlag(bytes)
    await expect(openArchive(memoryReader(vol), { name: 'one.rar', key: 'v', ...opener })).rejects.toMatchObject({ code: 'unsupported' })
    expect(w.stats.workers).toBe(0)
  })
})

describe('the parts underneath', () => {
  it('dictionary sizes from 7-Zip method strings', () => {
    expect(methodDictionary('LZMA2:24')).toBe(16 * 1024 * 1024)
    expect(methodDictionary('LZMA:3m')).toBe(3 * 1024 * 1024)
    expect(methodDictionary('LZMA2:12 7zAES:19')).toBe(4096)
    expect(methodDictionary('PPMD:o6:mem24')).toBe(16 * 1024 * 1024)
    expect(methodDictionary('v6:m5:1G')).toBe(1024 ** 3)
    expect(methodDictionary('Copy')).toBeNull()
  })

  it('a listing whose name repeats a key is refused; duplicates are flagged', () => {
    const head = ['--', 'Path = x.7z', 'Type = 7z', '----------']
    const ok = parseSlt([...head, 'Path = a', 'Size = 1', '', 'Path = a', 'Size = 2', ''])
    expect(ok.entries.every((e) => e.problems.includes('duplicate'))).toBe(true)
    expect(() => parseSlt([...head, 'Path = a', 'Size = 1', 'Size = 2'])).toThrow()
  })

  it('an entry whose dictionary is over the cap is refused before unpacking', async () => {
    const { handle } = await open('plain.7z')
    const e = { ...byName(handle, 'a.txt'), refusal: { code: 'too-large' as const, message: 'needs 1 GB' } }
    await expect(unpack(handle, e)).rejects.toMatchObject({ code: 'too-large' })
  })

  it('zip and tar are still opened without the decoder', async () => {
    const w = inProcessWorkers()
    const tar = buildTar([{ name: 'a.txt', data: 'x' }])
    await openArchive(memoryReader(tar), { name: 'a.tar', key: 'z', sevenZip: (rd, f, head, o) => openSevenZip(rd, f, head, o, { make: w.make }) })
    expect(w.stats.workers).toBe(0)
  })
})

/** RAR 5 with the main header's "volume" flag set (CRC fixed), from a one-volume archive. */
function rar5WithVolumeFlag(src: Uint8Array): Uint8Array {
  const b = src.slice()
  // Main header after the 8-byte signature: CRC32 (4), size vint, type vint (1), flags vint, archive flags vint.
  let p = 12
  while (b[p]! & 0x80) p++
  p++ // after size
  const start = 12
  const headerEnd = p + (b[12]! & 0x7f)
  expect(b[p]).toBe(1) // main header
  p++
  const flags = b[p]!
  p++
  if (flags & 1) while (b[p++]! & 0x80);
  b[p]! |= 1
  const crc = crc32(b.subarray(start, headerEnd))
  new DataView(b.buffer).setUint32(8, crc, true)
  return b
}

function crc32(d: Uint8Array): number {
  let c = ~0
  for (const x of d) {
    c ^= x
    for (let k = 0; k < 8; k++) c = c & 1 ? (c >>> 1) ^ 0xedb88320 : c >>> 1
  }
  return ~c >>> 0
}
