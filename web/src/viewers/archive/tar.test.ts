import { describe, expect, it } from 'vitest'
import { detectFormat } from './detect'
import { EntryError, extractToBlob } from './extract'
import { safeDownloadName } from './names'
import { openArchive } from './open'
import { listTar, tarHandle, tarNumber } from './tar'
import { buildTar, tarHeader, unpack } from './testTar'
import { buildZip, memoryReader } from './testZip'
import { ArchiveError } from './types'


describe('telling the format from the first bytes', () => {
  const tar = buildTar([{ name: 'a.txt', data: 'hi' }])
  it('magic bytes first, the name second', () => {
    expect(detectFormat(tar, 'notes.bin')).toEqual({ format: 'tar' })
    expect(detectFormat(buildZip([{ name: 'a', data: 'x' }]), 'a.tar')).toEqual({ format: 'zip' })
    expect(detectFormat(new Uint8Array([0x37, 0x7a, 0xbc, 0xaf, 0x27, 0x1c, 0, 4]), 'x.zip')).toEqual({ format: '7z' })
    expect(detectFormat(new Uint8Array([0x52, 0x61, 0x72, 0x21, 0x1a, 7, 1, 0]), 'x')).toEqual({ format: 'rar' })
    expect(detectFormat(new Uint8Array([0x52, 0x61, 0x72, 0x21, 0x1a, 7, 0]), 'x')).toEqual({ format: 'rar' })
    expect(detectFormat(new Uint8Array([0x1f, 0x8b, 8, 0, 0, 0, 0, 0, 0, 3]), 'logs.tgz')).toEqual({ format: 'tar.gz' })
    expect(detectFormat(new Uint8Array([0x1f, 0x8b, 8, 0, 0, 0, 0, 0, 0, 3]), 'server.log.gz')).toEqual({ format: 'gz' })
    expect(detectFormat(new TextEncoder().encode('just text'), 'readme.txt')).toBeNull()
  })
  it('formats it can’t read are named, with the reason', () => {
    for (const [head, name] of [
      [[0x42, 0x5a, 0x68, 0x39], 'a.tar.bz2'],
      [[0xfd, 0x37, 0x7a, 0x58, 0x5a, 0], 'a.tar.xz'],
      [[0x28, 0xb5, 0x2f, 0xfd], 'a.tar.zst'],
    ] as const) {
      const d = detectFormat(new Uint8Array(head), name)
      expect(d && 'unsupported' in d).toBe(true)
    }
  })
  it('a v7 tar (no ustar magic) only by its name and a valid checksum', () => {
    const h = tarHeader({ name: 'old.txt', type: '0', size: 0 })
    h.fill(0, 257, 265)
    // Recompute the checksum without the magic.
    h.fill(0x20, 148, 156)
    let sum = 0
    for (const b of h) sum += b
    h.set(new TextEncoder().encode(`${sum.toString(8).padStart(6, '0')}\0 `), 148)
    expect(detectFormat(h, 'old.tar')).toEqual({ format: 'tar' })
    expect(detectFormat(h, 'old.bin')).toBeNull()
  })
})

describe('tar: listing by hopping from header to header', () => {
  it('ustar, GNU long names and links, PAX, prefixes, base-256 sizes', async () => {
    const long = `${'deep/'.repeat(30)}file.txt`
    const tar = buildTar([
      { name: 'docs/', type: '5' },
      { name: 'docs/a.txt', data: 'alpha' },
      { name: long, data: 'long name', gnuLong: true },
      { name: 'ignored', data: 'pax', pax: { path: 'π/ünïcödé.txt', mtime: '1600000000.5' } },
      { name: 'b.txt', prefix: 'pre/fixed', data: 'prefixed' },
      { name: 'big.txt', data: 'base256', base256: true },
    ])
    const { entries, requests } = await listTar(memoryReader(tar))
    expect(entries.map((e) => e.name)).toEqual(['docs/', 'docs/a.txt', long, 'π/ünïcödé.txt', 'pre/fixed/b.txt', 'big.txt'])
    expect(entries[0]!.isDir).toBe(true)
    expect(entries[3]!.modified?.getTime()).toBe(1600000000500)
    expect(entries[1]!.compressedSize).toBe(5)
    expect(requests).toBeLessThanOrEqual(2)
    const h = tarHandle(memoryReader(tar), entries, 0)
    expect(await unpack(h, entries[2]!)).toBe('long name')
    expect(await unpack(h, entries[3]!)).toBe('pax')
    expect(await unpack(h, entries[5]!)).toBe('base256')
  })

  it('reads one entry with one range request of exactly its bytes', async () => {
    const tar = buildTar([{ name: 'a.bin', data: new Uint8Array(70_000).fill(7) }, { name: 'b.txt', data: 'bee' }])
    const { entries } = await listTar(memoryReader(tar))
    const r = memoryReader(tar)
    await extractToBlob(tarHandle(r, entries, 0), entries[1]!, 'text/plain')
    expect(r.calls).toEqual([[entries[1]!.dataOffset, entries[1]!.dataOffset + 3]])
  })

  it('a big archive of big files costs about one small read per entry, never the bodies', async () => {
    // 40 entries of 1 MB: headers are 1 MB apart, so each is a jump.
    const tar = buildTar(Array.from({ length: 40 }, (_, i) => ({ name: `f${i}.bin`, data: new Uint8Array(1024 * 1024) })))
    const r = memoryReader(tar)
    const { entries, requests } = await listTar(r)
    expect(entries).toHaveLength(40)
    expect(requests).toBeLessThanOrEqual(41)
    const fetched = r.calls.reduce((n, [a, b]) => n + (b - a), 0)
    expect(fetched).toBeLessThan(41 * 64 * 1024)
  })

  it('links, devices and pipes are listed as what they are, never followed or unpacked', async () => {
    const tar = buildTar([
      { name: 'target.txt', data: 'secret' },
      { name: 'sym', type: '2', link: '../../etc/passwd' },
      { name: 'hard', type: '1', link: 'target.txt' },
      { name: 'dev', type: '3' },
      { name: 'fifo', type: '6' },
    ])
    const { entries } = await listTar(memoryReader(tar))
    expect(entries.map((e) => e.kind)).toEqual(['file', 'symlink', 'hardlink', 'device', 'other'])
    expect(entries[1]!.linkTarget).toBe('../../etc/passwd')
    const h = tarHandle(memoryReader(tar), entries, 0)
    for (const e of entries.slice(1)) {
      const err = await extractToBlob(h, e, 'text/plain').catch((x: unknown) => x)
      expect(err).toBeInstanceOf(EntryError)
      expect((err as EntryError).code).toMatch(/link|unsupported/)
    }
    expect(((await extractToBlob(h, entries[1]!, 'x').catch((x: unknown) => x)) as Error).message).toMatch(/never followed/)
  })

  it('hostile names: absolute, "..", control characters, duplicates are flagged', async () => {
    const tar = buildTar([
      { name: '/etc/passwd', data: 'x' },
      { name: '../../escape.sh', data: 'x' },
      { name: 'a\u0007b\nc.txt', data: 'x' },
      { name: 'same.txt', data: '1' },
      { name: 'same.txt', data: '2' },
    ])
    const { entries } = await listTar(memoryReader(tar))
    expect(entries[0]!.unsafe).toBeTruthy()
    expect(entries[1]!.unsafe).toBeTruthy()
    expect(entries[1]!.unsafe).toContain('..')
    // Saved under a name that can't climb out of the folder, the same as zip entries.
    expect(safeDownloadName(entries[1]!.segments)).toBe('escape.sh')
    expect(entries[4]!.problems).toContain('duplicate')
  })

  it('sparse files are listed with their real size, and refused with a reason', async () => {
    const tar = buildTar([
      { name: 'disk.img', type: 'S', data: 'abc', size: 3 },
      { name: 'pax-sparse', data: 'abc', pax: { 'GNU.sparse.major': '1', 'GNU.sparse.minor': '0', 'GNU.sparse.name': 'vm.img', 'GNU.sparse.realsize': '1048576' } },
      { name: 'after.txt', data: 'still here' },
    ])
    const { entries } = await listTar(memoryReader(tar))
    expect(entries.map((e) => e.name)).toEqual(['disk.img', 'vm.img', 'after.txt'])
    expect(entries[1]!.size).toBe(1048576)
    const h = tarHandle(memoryReader(tar), entries, 0)
    expect(((await extractToBlob(h, entries[1]!, 'x').catch((x: unknown) => x)) as Error).message).toMatch(/sparse/)
    expect(await unpack(h, entries[2]!)).toBe('still here')
  })

  it('a damaged or cut-short archive: refused or flagged, never read past', async () => {
    const tar = buildTar([{ name: 'a.txt', data: 'aaaa' }, { name: 'b.txt', data: 'bbbb', badChecksum: true }])
    await expect(listTar(memoryReader(tar))).rejects.toMatchObject({ code: 'inconsistent' })
    const whole = buildTar([{ name: 'a.txt', data: 'x'.repeat(2000) }], { end: false })
    const cut = whole.slice(0, 1024)
    const { entries } = await listTar(memoryReader(cut))
    expect(entries[0]!.problems).toContain('bad-offset')
    const err = await extractToBlob(tarHandle(memoryReader(cut), entries, 0), entries[0]!, 'x').catch((x: unknown) => x)
    expect(err).toBeInstanceOf(EntryError)
  })

  it('a multi-volume part is refused with the reason', async () => {
    const tar = buildTar([{ name: 'rest', type: 'M', data: 'x' }])
    await expect(listTar(memoryReader(tar))).rejects.toMatchObject({ code: 'unsupported' })
  })

  it('base-256 and octal numbers', () => {
    expect(tarNumber(new TextEncoder().encode('00000000017\0'))).toBe(15)
    expect(tarNumber(new Uint8Array([0x80, 0, 0, 0, 0, 0, 0, 1, 0, 0, 0, 0]))).toBe(2 ** 32)
    expect(tarNumber(new TextEncoder().encode('9'))).toBeNaN()
  })

  it('opens through the common entry point with the format shown', async () => {
    const tar = buildTar([{ name: 'a.txt', data: 'hi' }])
    const r = await openArchive(memoryReader(tar), { name: 'x.tar', key: 'k-tar' })
    expect('handle' in r && r.handle.index.label).toBe('TAR')
  })

  it('not an archive at all', async () => {
    await expect(openArchive(memoryReader(new TextEncoder().encode('hello there, plain text')), { name: 'a.txt', key: 'k' })).rejects.toBeInstanceOf(ArchiveError)
  })
})
