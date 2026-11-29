import { crc32 } from './crc32'
import { decodeZipText, splitEntryName } from './names'
import type { RangeReader } from './range'
import type { ArchiveEntry, EntryProblem } from './types'

// The zip central directory, read from the end of the file with range reads:
// the last 64 KiB (end record, comment, ZIP64 locator and usually the ZIP64
// end record), then the directory itself in one read (16 MiB chunks above
// that). Every number is checked against the file before it is used; what
// doesn't add up is refused (whole archive) or flagged (one entry).
// APPNOTE.TXT 6.3.10 is the reference.

/** The end of the file read first: the end record, a maximal comment, and the ZIP64 records before it. */
export const TAIL_BYTES = 65_536 + 1024
/** More entries than this are refused (the directory alone would be ~20 MB). */
export const MAX_ENTRIES = 250_000
/** A larger central directory is refused. */
export const MAX_DIRECTORY_BYTES = 64 * 1024 * 1024
const DIRECTORY_CHUNK = 16 * 1024 * 1024
/** Deflate can't expand more than ~1032:1; a declared size beyond this is a lie. */
const DEFLATE_MAX_RATIO = 1032

const SIG_LOCAL = 0x04034b50
const SIG_CENTRAL = 0x02014b50
const SIG_END = 0x06054b50
const SIG_END64 = 0x06064b50
const SIG_LOCATOR64 = 0x07064b50

export type ZipErrorCode = 'not-zip' | 'inconsistent' | 'too-large' | 'unsupported'

export class ZipError extends Error {
  constructor(
    readonly code: ZipErrorCode,
    message: string,
  ) {
    super(message)
    this.name = 'ZipError'
  }
}

export type { EntryProblem }

export interface ZipEntry extends ArchiveEntry {
  method: number
  dataDescriptor: boolean
  utf8: boolean
  crc32: number
  compressedSize: number
  /** Where the entry's local header starts. */
  localOffset: number
  /** The stored name's length in bytes (the local header repeats it). */
  nameBytes: number
}

export interface ZipIndex {
  entries: ZipEntry[]
  comment: string
  zip64: boolean
  /** Sum of the files' uncompressed sizes. */
  totalSize: number
  fileSize: number
  centralDirectoryOffset: number
  centralDirectorySize: number
}

const METHODS: Record<number, string> = {
  0: 'Stored',
  1: 'Shrink',
  6: 'Implode',
  8: 'Deflate',
  9: 'Deflate64',
  12: 'bzip2',
  14: 'LZMA',
  19: 'LZ77',
  93: 'Zstandard',
  94: 'MP3',
  95: 'XZ',
  96: 'JPEG',
  97: 'WavPack',
  98: 'PPMd',
  99: 'AES encryption',
}

export function methodName(m: number): string {
  return METHODS[m] ?? `method ${m}`
}

const view = (b: Uint8Array) => new DataView(b.buffer, b.byteOffset, b.byteLength)

function u64(v: DataView, at: number): number {
  const n = v.getBigUint64(at, true)
  if (n > BigInt(Number.MAX_SAFE_INTEGER)) throw new ZipError('inconsistent', 'The archive gives a size or offset too large to be real.')
  return Number(n)
}

function checkAbort(signal?: AbortSignal) {
  if (signal?.aborted) throw signal.reason instanceof Error ? signal.reason : new DOMException('Aborted', 'AbortError')
}

const NOT_ZIP = 'This file has no zip directory at its end: it isn’t a zip archive, or it was cut short.'
const INCONSISTENT = 'The archive’s directory doesn’t line up with the file, so it isn’t read (it may be damaged or truncated).'

/** List an archive. Throws ZipError when it can't be read safely. */
export async function readZipIndex(reader: RangeReader, opts: { signal?: AbortSignal; maxEntries?: number } = {}): Promise<ZipIndex> {
  const { signal } = opts
  const maxEntries = opts.maxEntries ?? MAX_ENTRIES
  const size = reader.size
  checkAbort(signal)
  if (size < 22) throw new ZipError('not-zip', NOT_ZIP)

  const tailStart = Math.max(0, size - TAIL_BYTES)
  const tail = await reader.read(tailStart, size, signal)
  checkAbort(signal)
  const tv = view(tail)

  // The end record: the last signature whose comment length reaches the end of the file exactly.
  let eocd = -1
  for (let i = tail.length - 22; i >= Math.max(0, tail.length - 22 - 65_535); i--) {
    if (tv.getUint32(i, true) !== SIG_END) continue
    if (i + 22 + tv.getUint16(i + 20, true) === tail.length) {
      eocd = i
      break
    }
  }
  if (eocd < 0) throw new ZipError('not-zip', NOT_ZIP)
  const eocdAbs = tailStart + eocd
  const commentLen = tv.getUint16(eocd + 20, true)
  const comment = decodeZipText(tail.subarray(eocd + 22, eocd + 22 + commentLen), false)

  let disk = tv.getUint16(eocd + 4, true)
  let cdDisk = tv.getUint16(eocd + 6, true)
  let onDisk = tv.getUint16(eocd + 8, true)
  let total = tv.getUint16(eocd + 10, true)
  let cdSize = tv.getUint32(eocd + 12, true)
  let cdOffset = tv.getUint32(eocd + 16, true)
  let recordsStart = eocdAbs
  let zip64 = false

  // ZIP64: a locator right before the end record points at the ZIP64 end record.
  const loc = eocd - 20
  if (loc >= 0 && tv.getUint32(loc, true) === SIG_LOCATOR64) {
    zip64 = true
    const locAbs = tailStart + loc
    const z64Abs = u64(tv, loc + 8)
    if (tv.getUint32(loc + 16, true) > 1) throw new ZipError('unsupported', 'This archive is split across several files (a spanned or split zip), which this viewer can’t read.')
    if (z64Abs + 56 > locAbs) throw new ZipError('inconsistent', INCONSISTENT)
    const rec = z64Abs >= tailStart ? tail.subarray(z64Abs - tailStart, z64Abs - tailStart + 56) : await reader.read(z64Abs, z64Abs + 56, signal)
    const rv = view(rec)
    if (rv.getUint32(0, true) !== SIG_END64) throw new ZipError('inconsistent', INCONSISTENT)
    disk = rv.getUint32(16, true)
    cdDisk = rv.getUint32(20, true)
    onDisk = u64(rv, 24)
    total = u64(rv, 32)
    cdSize = u64(rv, 40)
    cdOffset = u64(rv, 48)
    recordsStart = z64Abs
  }
  if (disk !== 0 || cdDisk !== 0 || onDisk !== total) throw new ZipError('unsupported', 'This archive is split across several files (a spanned or split zip), which this viewer can’t read.')
  if (total > maxEntries) throw new ZipError('too-large', `This archive lists ${total.toLocaleString('en')} entries; this viewer shows up to ${maxEntries.toLocaleString('en')}. Download it to look inside.`)
  if (cdOffset + cdSize !== recordsStart || cdSize < total * 46) throw new ZipError('inconsistent', INCONSISTENT)
  if (cdSize > MAX_DIRECTORY_BYTES) throw new ZipError('too-large', 'This archive’s directory is too large to read here. Download it to look inside.')

  // The directory: from the tail when it is there, else read (in chunks when very large).
  const cd = new Uint8Array(cdSize)
  const fromTail = Math.max(cdOffset, tailStart)
  if (fromTail < recordsStart) cd.set(tail.subarray(fromTail - tailStart, recordsStart - tailStart), fromTail - cdOffset)
  for (let at = cdOffset; at < fromTail; at += DIRECTORY_CHUNK) {
    const end = Math.min(fromTail, at + DIRECTORY_CHUNK)
    cd.set(await reader.read(at, end, signal), at - cdOffset)
    checkAbort(signal)
  }

  const entries = parseDirectory(cd, total, cdOffset)
  checkAbort(signal)
  let totalSize = 0
  for (const e of entries) if (!e.isDir) totalSize += e.size
  return { entries, comment, zip64, totalSize, fileSize: size, centralDirectoryOffset: cdOffset, centralDirectorySize: cdSize }
}

function dosDate(date: number, time: number): Date | null {
  const day = date & 0x1f
  const month = (date >> 5) & 0x0f
  const year = (date >> 9) + 1980
  if (day === 0 || month === 0 || month > 12) return null
  const d = new Date(year, month - 1, day, time >> 11, (time >> 5) & 0x3f, (time & 0x1f) * 2)
  return Number.isNaN(d.getTime()) ? null : d
}

function parseDirectory(cd: Uint8Array, total: number, cdOffset: number): ZipEntry[] {
  const v = view(cd)
  const entries: ZipEntry[] = new Array(total)
  let p = 0
  for (let i = 0; i < total; i++) {
    if (p + 46 > cd.length || v.getUint32(p, true) !== SIG_CENTRAL) throw new ZipError('inconsistent', INCONSISTENT)
    const flags = v.getUint16(p + 8, true)
    const method = v.getUint16(p + 10, true)
    const time = v.getUint16(p + 12, true)
    const date = v.getUint16(p + 14, true)
    const crc = v.getUint32(p + 16, true)
    let csize = v.getUint32(p + 20, true)
    let size = v.getUint32(p + 24, true)
    const nameLen = v.getUint16(p + 28, true)
    const extraLen = v.getUint16(p + 30, true)
    const commentLen = v.getUint16(p + 32, true)
    let offset = v.getUint32(p + 42, true)
    const nameAt = p + 46
    const extraAt = nameAt + nameLen
    const next = extraAt + extraLen + commentLen
    if (next > cd.length) throw new ZipError('inconsistent', INCONSISTENT)
    const rawName = cd.subarray(nameAt, extraAt)
    const utf8 = (flags & 0x800) !== 0
    let name = decodeZipText(rawName, utf8)
    let modified = dosDate(date, time)

    // Extra fields: ZIP64 sizes and offset, a UTC modification time, a UTF-8 name.
    let q = extraAt
    const extraEnd = extraAt + extraLen
    while (q + 4 <= extraEnd) {
      const id = v.getUint16(q, true)
      const len = v.getUint16(q + 2, true)
      const d = q + 4
      if (d + len > extraEnd) break
      if (id === 0x0001) {
        let r = d
        const take = () => {
          if (r + 8 > d + len) throw new ZipError('inconsistent', INCONSISTENT)
          const n = u64(v, r)
          r += 8
          return n
        }
        if (size === 0xffffffff) size = take()
        if (csize === 0xffffffff) csize = take()
        if (offset === 0xffffffff) offset = take()
      } else if (id === 0x5455 && len >= 5 && (cd[d]! & 1) !== 0) {
        const t = new Date(v.getInt32(d + 1, true) * 1000)
        if (!Number.isNaN(t.getTime())) modified = t
      } else if (id === 0x7075 && len >= 6 && cd[d] === 1) {
        // Info-ZIP Unicode path: valid only while it still describes the stored name.
        if (v.getUint32(d + 1, true) === crc32(rawName)) name = decodeZipText(cd.subarray(d + 5, d + len), true)
      }
      q = d + len
    }

    const split = splitEntryName(name)
    entries[i] = {
      index: i,
      name,
      segments: split.segments,
      isDir: split.isDir,
      unsafe: split.unsafe,
      kind: split.isDir ? 'dir' : 'file',
      method,
      methodName: methodName(method),
      encrypted: (flags & 1) !== 0 || method === 99,
      dataDescriptor: (flags & 8) !== 0,
      utf8,
      crc32: crc,
      compressedSize: csize,
      size,
      localOffset: offset,
      nameBytes: nameLen,
      modified,
      problems: [],
    }
    p = next
  }
  if (p !== cd.length) throw new ZipError('inconsistent', INCONSISTENT)
  checkEntries(entries, cdOffset)
  return entries
}

function flag(e: ZipEntry, p: EntryProblem) {
  if (!e.problems.includes(p)) e.problems.push(p)
}

/** Offsets, sizes and names checked against each other and the data area (everything before the directory). */
function checkEntries(entries: ZipEntry[], dataEnd: number) {
  // The least room an entry's local header and data take.
  const span = (e: ZipEntry) => 30 + e.nameBytes + e.compressedSize
  for (const e of entries) {
    if (e.localOffset + span(e) > dataEnd) flag(e, 'bad-offset')
    if (!e.isDir && !e.encrypted) {
      if (e.method === 0 && e.size !== e.compressedSize) flag(e, 'impossible-size')
      if (e.method === 8 && e.size > e.compressedSize * DEFLATE_MAX_RATIO + 1024) flag(e, 'impossible-size')
    }
  }
  // Entries sharing bytes (the overlapping-file zip bomb, or plain corruption).
  const byOffset = entries.filter((e) => !e.problems.includes('bad-offset')).sort((a, b) => a.localOffset - b.localOffset)
  for (let i = 1; i < byOffset.length; i++) {
    const a = byOffset[i - 1]!
    const b = byOffset[i]!
    if (a.localOffset + span(a) > b.localOffset) {
      flag(a, 'overlap')
      flag(b, 'overlap')
    }
  }
  // The same path twice: both are listed, both are marked.
  const seen = new Map<string, ZipEntry>()
  for (const e of entries) {
    const key = `${e.isDir ? 'd' : 'f'}:${e.segments.join('/')}`
    const first = seen.get(key)
    if (first) {
      flag(first, 'duplicate')
      flag(e, 'duplicate')
    } else seen.set(key, e)
  }
}

/** Where an entry's data starts, from its local header (whose name and extra lengths may differ from the directory's). */
export function parseLocalHeader(head: Uint8Array, e: ZipEntry): { dataOffset: number } {
  const v = view(head)
  if (head.length < 30 || v.getUint32(0, true) !== SIG_LOCAL) throw new ZipError('inconsistent', 'This entry’s header isn’t where the directory says, so it isn’t opened.')
  const flags = v.getUint16(6, true)
  const method = v.getUint16(8, true)
  // The local header saying "encrypted" when the directory didn't is refused as encrypted.
  if ((flags & 1) !== 0) throw new ZipError('unsupported', 'This entry is encrypted.')
  if (method !== e.method) throw new ZipError('inconsistent', 'This entry’s header disagrees with the directory, so it isn’t opened.')
  const nameLen = v.getUint16(26, true)
  const extraLen = v.getUint16(28, true)
  return { dataOffset: e.localOffset + 30 + nameLen + extraLen }
}
