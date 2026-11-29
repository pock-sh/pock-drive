import { formatBytes } from '../../lib/format'
import { tarChecksumOk } from './detect'
import { checkDeclaredSize, DOWNLOAD_ARCHIVE, EntryError, guardedSink, type ExtractOptions } from './extract'
import { splitEntryName } from './names'
import type { RangeReader } from './range'
import { ArchiveError, type ArchiveEntry, type ArchiveHandle, type ArchiveIndex } from './types'
import { HopReader } from './window'
import { MAX_ENTRIES } from './zip'

// tar: 512-byte headers, each followed by its data padded to 512 bytes; no
// index. Read here: ustar and v7 headers, GNU long names and links (L, K),
// PAX extended headers (x, g), base-256 sizes. Sparse files are listed, never
// unpacked; links, devices and pipes are listed as what they are.
//
// A plain .tar is listed by range reads hopping from header to header
// (window.ts); a compressed one (gzip.ts) by streaming it through the same
// parser, skipping file bodies. Both use TarWalker for what a header means.

export const BLOCK = 512
/** A long name or PAX header larger than this is refused (they are a few hundred bytes in practice). */
export const MAX_META_BYTES = 1024 * 1024

export interface TarEntry extends ArchiveEntry {
  /** Where its header starts, and its data, in the (uncompressed) tar stream. */
  headerOffset: number
  dataOffset: number
  /** Bytes of the compressed file read by the time its data ended (sequential formats; for the "this will be slow" note). */
  scanEnd?: number
}

const pad = (n: number) => Math.ceil(n / BLOCK) * BLOCK

const utf8 = new TextDecoder('utf-8', { fatal: true })
const latin1 = new TextDecoder('latin1')
/** Names are bytes: UTF-8 when they are valid UTF-8, else Latin-1 (older archives). */
function decodeName(b: Uint8Array): string {
  try {
    return utf8.decode(b)
  } catch {
    return latin1.decode(b)
  }
}
const cstr = (b: Uint8Array) => {
  const z = b.indexOf(0)
  return z < 0 ? b : b.subarray(0, z)
}

/** An octal field, or GNU base-256 (high bit set) for large values. */
export function tarNumber(f: Uint8Array): number {
  if (f[0]! & 0x80) {
    if (f[0] === 0xff) return NaN // negative
    let v = f[0]! & 0x3f
    for (let i = 1; i < f.length; i++) {
      v = v * 256 + f[i]!
      if (v > Number.MAX_SAFE_INTEGER) return NaN
    }
    return v
  }
  const s = latin1.decode(cstr(f)).trim()
  if (s === '') return 0
  return /^[0-7]+$/.test(s) ? parseInt(s, 8) : NaN
}

function parsePax(data: Uint8Array, into: Map<string, string>) {
  let p = 0
  while (p < data.length) {
    if (data[p] === 0) break
    const sp = data.indexOf(0x20, p)
    if (sp < 0 || sp - p > 20) throw new ArchiveError('inconsistent', 'An extended (PAX) header in this archive is malformed.')
    const len = parseInt(latin1.decode(data.subarray(p, sp)), 10)
    if (!Number.isFinite(len) || len <= sp - p || p + len > data.length || data[p + len - 1] !== 0x0a) throw new ArchiveError('inconsistent', 'An extended (PAX) header in this archive is malformed.')
    const rec = data.subarray(sp + 1, p + len - 1)
    const eq = rec.indexOf(0x3d)
    if (eq > 0) {
      const key = latin1.decode(rec.subarray(0, eq))
      const value = decodeName(rec.subarray(eq + 1))
      if (value === '') into.delete(key)
      else into.set(key, value)
    }
    p += len
  }
}

type Step = { data: number; meta: boolean; extended: boolean } | null

/**
 * What tar headers mean, one at a time, in order. Hands back how many data
 * bytes follow each header and whether they are metadata it wants to read
 * (long names, PAX records); collects the entries.
 */
export class TarWalker {
  readonly entries: TarEntry[] = []
  private pax = new Map<string, string>()
  private globalPax = new Map<string, string>()
  private longName: string | null = null
  private longLink: string | null = null
  private pending: { type: string } | null = null
  private seen = new Set<string>()
  totalSize = 0

  constructor(private readonly compressed: boolean) {}

  /** One header block at `offset` (in the tar stream). Null at the end of the archive. */
  header(block: Uint8Array, offset: number): Step {
    if (block.every((b) => b === 0)) return null
    if (!tarChecksumOk(block)) {
      if (this.entries.length === 0 && offset === 0) throw new ArchiveError('not-archive', 'This file doesn’t start with a tar header.')
      throw new ArchiveError('inconsistent', `The header at byte ${offset.toLocaleString('en')} of the tar stream is damaged (its checksum doesn’t add up).`)
    }
    const type = block[156] === 0 ? '0' : String.fromCharCode(block[156]!)
    const size = tarNumber(block.subarray(124, 136))
    if (!Number.isFinite(size) || size < 0) throw new ArchiveError('inconsistent', `The header at byte ${offset.toLocaleString('en')} has an impossible size.`)
    if (type === 'L' || type === 'K' || type === 'x' || type === 'g') {
      if (size > MAX_META_BYTES) throw new ArchiveError('inconsistent', 'This archive has a name or extended header larger than 1 MB, so it isn’t listed.')
      this.pending = { type }
      return { data: size, meta: true, extended: false }
    }
    if (type === 'M') throw new ArchiveError('unsupported', 'This is one part of a multi-volume tar archive. Parts can’t be opened on their own: download them all and join them on your computer.')
    if (type === 'V') {
      this.reset()
      return { data: size, meta: false, extended: false }
    }
    if (this.entries.length >= MAX_ENTRIES) throw new ArchiveError('too-large', `This archive has more than ${MAX_ENTRIES.toLocaleString('en')} entries, more than this viewer lists.`)

    const posix = block[257] === 0x75 && block[262] === 0 // "ustar\0"
    const rawName = decodeName(cstr(block.subarray(0, 100)))
    const prefix = posix ? decodeName(cstr(block.subarray(345, 500))) : ''
    let name = this.pax.get('path') ?? this.longName ?? (prefix ? `${prefix}/${rawName}` : rawName)
    const linkTarget = this.pax.get('linkpath') ?? this.longLink ?? decodeName(cstr(block.subarray(157, 257)))
    const paxSize = this.pax.get('size')
    let dataSize = paxSize !== undefined && /^\d+$/.test(paxSize) ? Number(paxSize) : size

    const kind: TarEntry['kind'] = type === '5' || type === 'D' ? 'dir' : type === '1' ? 'hardlink' : type === '2' ? 'symlink' : type === '3' || type === '4' ? 'device' : type === '6' ? 'other' : type === '0' || type === '7' || type === 'S' ? 'file' : 'other'
    // Links, devices, pipes and folders carry no data here (a hard link may, in some PAX archives).
    if (kind === 'symlink' || kind === 'device' || (kind === 'other' && type === '6') || type === '5') dataSize = 0
    const sparse = type === 'S' || this.pax.has('GNU.sparse.major') || this.pax.has('GNU.sparse.map') || this.pax.has('GNU.sparse.size')
    if (sparse && this.pax.has('GNU.sparse.name')) name = this.pax.get('GNU.sparse.name')!
    const realSize = sparse ? Number(this.pax.get('GNU.sparse.realsize') ?? this.pax.get('GNU.sparse.size') ?? (type === 'S' ? tarNumber(block.subarray(483, 495)) : dataSize)) : dataSize

    const split = splitEntryName(kind === 'dir' && !/[/\\]$/.test(name) ? `${name}/` : name)
    const mtimePax = this.pax.get('mtime')
    const secs = mtimePax !== undefined ? Number(mtimePax) : tarNumber(block.subarray(136, 148))
    const modified = Number.isFinite(secs) && secs > 0 && secs < 32503680000 ? new Date(secs * 1000) : null
    const e: TarEntry = {
      index: this.entries.length,
      name,
      segments: split.segments,
      isDir: kind === 'dir',
      unsafe: split.unsafe,
      kind,
      linkTarget: kind === 'symlink' || kind === 'hardlink' ? linkTarget : undefined,
      methodName: this.compressed ? 'gzip' : 'Stored',
      encrypted: false,
      compressedSize: this.compressed || kind !== 'file' ? null : dataSize,
      size: kind === 'file' ? (Number.isFinite(realSize) ? realSize : dataSize) : 0,
      modified,
      problems: [],
      headerOffset: offset,
      dataOffset: offset + BLOCK,
    }
    if (sparse) e.refusal = { code: 'unsupported', message: `This is a sparse file (stored with its empty stretches left out), which this viewer doesn’t rebuild. ${DOWNLOAD_ARCHIVE}` }
    if (kind === 'other' && type !== '6') e.refusal = { code: 'unsupported', message: `This entry is of a kind (tar type “${type}”) this viewer doesn’t open.` }
    if (!e.isDir) {
      const key = split.segments.join('/')
      if (this.seen.has(key)) e.problems.push('duplicate')
      this.seen.add(key)
      this.totalSize += e.size
    }
    this.entries.push(e)
    this.reset()
    // Old GNU sparse headers can be followed by extension blocks before the data.
    return { data: dataSize, meta: false, extended: type === 'S' && block[482] !== 0 }
  }

  /** The data of the metadata header just stepped over. */
  meta(data: Uint8Array) {
    const t = this.pending?.type
    this.pending = null
    if (t === 'L') this.longName = decodeName(cstr(data))
    else if (t === 'K') this.longLink = decodeName(cstr(data))
    else if (t === 'x') parsePax(data, this.pax)
    else if (t === 'g') parsePax(data, this.globalPax)
  }

  private reset() {
    this.pax = new Map()
    this.longName = null
    this.longLink = null
  }
}

/** A GNU sparse extension block: is another one after it? */
const moreExtensions = (block: Uint8Array) => block[504] !== 0

/** A plain .tar, listed by hopping from header to header with range reads. */
export async function listTar(reader: RangeReader, opts: { signal?: AbortSignal } = {}): Promise<{ entries: TarEntry[]; totalSize: number; requests: number }> {
  const hop = new HopReader(reader, opts.signal)
  const walker = new TarWalker(false)
  let at = 0
  while (at + BLOCK <= reader.size) {
    const step = walker.header(await hop.bytes(at, BLOCK), at)
    if (!step) break
    let next = at + BLOCK
    if (step.extended) {
      for (let more = true; more; next += BLOCK) {
        if (next + BLOCK > reader.size) throw new ArchiveError('inconsistent', 'The archive ends inside a header.')
        more = moreExtensions(await hop.bytes(next, BLOCK))
      }
      walker.entries[walker.entries.length - 1]!.dataOffset = next
    }
    if (step.meta) walker.meta(await hop.bytes(next, step.data))
    next += pad(step.data)
    if (next > reader.size) {
      // Cut short: the last entry's data runs past the end of the file.
      const last = walker.entries[walker.entries.length - 1]
      if (last && !step.meta) last.problems.push('bad-offset')
      break
    }
    at = next
  }
  return { entries: walker.entries, totalSize: walker.totalSize, requests: hop.requests }
}

type Want = (e: TarEntry) => boolean

/**
 * The same parser over a stream (a decompressed .tar.gz): headers are
 * walked, bodies skipped, with constant memory. `want` picks one entry whose
 * body goes to `onData`; parsing stops after it.
 */
export class TarStream {
  private buf = new Uint8Array(BLOCK)
  private fill = 0
  private state: 'header' | 'meta' | 'skip' | 'take' | 'ext' | 'end' = 'header'
  private left = 0
  private padLeft = 0
  private meta: Uint8Array | null = null
  private pos = 0
  done = false
  taken: TarEntry | null = null

  constructor(
    readonly walker: TarWalker,
    private readonly want?: Want,
    private readonly onData?: (chunk: Uint8Array) => Promise<void>,
  ) {}

  /** Feed the next bytes; resolves once they are dealt with. */
  async push(chunk: Uint8Array): Promise<void> {
    let p = 0
    while (p < chunk.length && !this.done) {
      if (this.state === 'header' || this.state === 'ext') {
        const n = Math.min(BLOCK - this.fill, chunk.length - p)
        this.buf.set(chunk.subarray(p, p + n), this.fill)
        this.fill += n
        p += n
        if (this.fill < BLOCK) continue
        this.fill = 0
        const at = this.pos
        this.pos += BLOCK
        if (this.state === 'ext') {
          if (!moreExtensions(this.buf)) this.afterHeader(this.left, false)
          continue
        }
        const step = this.walker.header(this.buf, at)
        if (!step) {
          this.state = 'end'
          this.done = true
          break
        }
        if (step.extended) {
          this.state = 'ext'
          this.left = step.data
          continue
        }
        this.afterHeader(step.data, step.meta)
        continue
      }
      // Data (or its padding).
      if (this.left > 0) {
        const n = Math.min(this.left, chunk.length - p)
        const piece = chunk.subarray(p, p + n)
        if (this.state === 'meta') this.meta!.set(piece, this.meta!.length - this.left)
        else if (this.state === 'take') await this.onData?.(piece)
        this.left -= n
        this.pos += n
        p += n
        if (this.left > 0) continue
        if (this.state === 'meta') {
          this.walker.meta(this.meta!)
          this.meta = null
        }
        if (this.state === 'take') {
          this.done = true
          break
        }
      }
      if (this.padLeft > 0) {
        const n = Math.min(this.padLeft, chunk.length - p)
        this.padLeft -= n
        this.pos += n
        p += n
        if (this.padLeft > 0) continue
      }
      this.state = 'header'
    }
  }

  private afterHeader(data: number, meta: boolean) {
    const last = this.walker.entries[this.walker.entries.length - 1]
    if (!meta && last) last.dataOffset = this.pos
    this.left = data
    this.padLeft = pad(data) - data
    if (meta) {
      this.state = 'meta'
      this.meta = new Uint8Array(data)
    } else if (last && this.want?.(last)) {
      this.state = 'take'
      this.taken = last
      if (data === 0) this.done = true
    } else this.state = 'skip'
    if (data === 0 && !this.done) {
      if (meta) {
        this.walker.meta(this.meta!)
        this.meta = null
      }
      this.state = 'header'
    }
  }

  /** The stream ended: was that a sensible place? */
  end(): void {
    if (this.done) return
    if (this.state === 'header' && this.fill === 0) return
    // Shorter than one header: not a tar at all.
    if (this.pos === 0) throw new ArchiveError('not-archive', 'This doesn’t hold a tar archive.')
    // Cut short inside a header or a body.
    const last = this.walker.entries[this.walker.entries.length - 1]
    if (last && (this.state === 'skip' || this.state === 'take')) last.problems.push('bad-offset')
    else throw new ArchiveError('inconsistent', 'The archive ends inside a header: it is cut short.')
  }
}

/** A plain .tar behind the common handle: each entry is read on its own with one range request. */
export function tarHandle(reader: RangeReader, entries: TarEntry[], totalSize: number): ArchiveHandle {
  const index: ArchiveIndex<TarEntry> = { format: 'tar', label: 'TAR', entries, comment: '', totalSize, fileSize: reader.size, access: 'random', solid: false }
  return {
    index,
    slowNote: () => null,
    withReader: (r) => tarHandle(r, entries, totalSize),
    async extract(entry, sink, opts: ExtractOptions = {}) {
      const e = entry as TarEntry
      checkDeclaredSize(e, opts)
      if (e.dataOffset + e.size > reader.size) throw new EntryError('inconsistent', `This entry’s data runs past the end of the archive (${formatBytes(reader.size)}): it is cut short.`)
      const guard = guardedSink(e, sink, opts)
      const r = reader.stream(e.dataOffset, e.dataOffset + e.size, opts.signal).getReader()
      try {
        for (;;) {
          const { done, value } = await r.read()
          if (done) break
          await guard.push(value)
        }
      } catch (x) {
        void r.cancel().catch(() => {})
        throw x
      }
      guard.finish()
    },
  }
}
