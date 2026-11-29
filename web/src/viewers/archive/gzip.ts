import { extension, formatBytes } from '../../lib/format'
import { crc32Update } from './crc32'
import { gzipStoredName } from './detect'
import { checkDeclaredSize, EntryError, guardedSink, type ExtractOptions } from './extract'
import { splitEntryName } from './names'
import type { RangeReader } from './range'
import { TarStream, TarWalker, type TarEntry } from './tar'
import { ArchiveError, type ArchiveEntry, type ArchiveHandle, type ArchiveIndex } from './types'

// gzip in the browser (DecompressionStream), as a stream with constant
// memory. The standard's 'gzip' decoder takes exactly one member and fails
// on anything after it, so members are split here: at each place the next
// one could start (1f 8b 08), the decoder has been fed everything before it,
// and the 8 bytes just fed are compared with the CRC-32 and size of what it
// produced. A match closes that member and starts the next.
//
// .tar.gz has no index: listing it means reading all of it (the viewer asks
// first above ASK_ABOVE_BYTES), and getting to one entry means reading the
// archive up to that entry. Listings are kept for the session.

/** Above this, listing a .tar.gz waits until the person says to read it all. */
export const ASK_ABOVE_BYTES = 256 * 1024 * 1024
/** A compressed stream that unpacks to more than this while being listed is stopped. */
export const MAX_STREAM_BYTES = 64 * 1024 * 1024 * 1024

/**
 * Bounds on finding where one gzip member ends and the next starts, so a
 * crafted file can't hold the visitor's tab: places that look like a member
 * header (1f 8b 08) but aren't one, the time spent ruling those out, and
 * real members.
 * Ordinary data has about one look-alike per 128 MiB of compressed bytes; a
 * BGZF file has a member per 64 KiB of output.
 */
export interface ScanLimits {
  maxFalseHeaders: number
  maxMembers: number
  maxCheckMs: number
}
export const SCAN_LIMITS: ScanLimits = { maxFalseHeaders: 1024, maxMembers: 1_000_000, maxCheckMs: 10_000 }

const scanStopped = (what: string) =>
  new ArchiveError('unsupported', `This gzip file has ${what}, more than this viewer searches through, so it stopped reading. Download it to open it on your computer.`)

const IDLE = Symbol('idle')
const WROTE: unique symbol = Symbol('wrote')
type Read = ReadableStreamReadResult<Uint8Array>

class Member {
  readonly writer: WritableStreamDefaultWriter<BufferSource>
  readonly reader: ReadableStreamDefaultReader<Uint8Array>
  private pending: Promise<Read> | null = null
  out = 0
  crc = 0
  fed = 0
  readonly tail = new Uint8Array(8)

  constructor() {
    const ds = new DecompressionStream('gzip')
    this.writer = ds.writable.getWriter()
    this.reader = ds.readable.getReader() as ReadableStreamDefaultReader<Uint8Array>
    // A read is always waiting, so the decoder never holds back for want of one.
    this.pending = this.read()
  }

  /** A read whose failure is never left unhandled (it is seen by the next drain). */
  private read(): Promise<Read> {
    const p = this.reader.read()
    p.catch(() => {})
    return p
  }

  /** Everything the decoder has produced so far, handed on in order. */
  async drain(emit: (c: Uint8Array) => Promise<void>, untilEnd = false): Promise<void> {
    for (;;) {
      this.pending ??= this.read()
      const r = untilEnd ? await this.pending : await Promise.race([this.pending, Promise.resolve(IDLE)])
      if (r === IDLE) return
      this.pending = null
      if (r.done) return
      await this.take(r.value, emit)
    }
  }

  async feed(bytes: Uint8Array, emit: (c: Uint8Array) => Promise<void>) {
    if (bytes.length === 0) return
    await this.whileTaking(this.writer.write(bytes as Uint8Array<ArrayBuffer>), emit)
    if (bytes.length >= 8) this.tail.set(bytes.subarray(bytes.length - 8))
    else {
      this.tail.copyWithin(0, bytes.length)
      this.tail.set(bytes, 8 - bytes.length)
    }
    this.fed += bytes.length
    await this.drain(emit)
  }

  /**
   * Output is taken while a write or the close is under way: a decoder may not
   * finish either until its output is read (Node's doesn't, past 16 KB).
   */
  private async whileTaking(op: Promise<void>, emit: (c: Uint8Array) => Promise<void>) {
    const settled: Promise<typeof WROTE> = op.then(() => WROTE)
    settled.catch(() => {})
    for (;;) {
      this.pending ??= this.read()
      const r = await Promise.race([this.pending, settled])
      if (r === WROTE) return
      this.pending = null
      if (r.done) return void (await settled)
      await this.take(r.value, emit)
    }
  }

  private async take(c: Uint8Array, emit: (c: Uint8Array) => Promise<void>) {
    this.out += c.length
    this.crc = crc32Update(this.crc, c)
    await emit(c)
  }

  /** The 8 bytes just fed are this member's trailer. */
  trailerMatches(): boolean {
    const v = new DataView(this.tail.buffer)
    return v.getUint32(0, true) === this.crc >>> 0 && v.getUint32(4, true) === this.out % 4294967296
  }

  /**
   * Whether the bytes fed so far end this member. Browsers hand output on
   * before a write resolves; Node a tick or so later, so this waits while
   * output is still arriving, up to the size the trailer would give.
   */
  async endsHere(emit: (c: Uint8Array) => Promise<void>): Promise<boolean> {
    const size = new DataView(this.tail.buffer).getUint32(4, true)
    for (let idle = 0; ; ) {
      if (this.trailerMatches()) return true
      // All the output the size says is here and it doesn't match: not the end. Short of it: wait while it may still come.
      if (this.out % 4294967296 >= size || idle >= 20) return false
      const before = this.out
      await new Promise((r) => setTimeout(r, 0))
      await this.drain(emit)
      idle = this.out === before ? idle + 1 : 0
    }
  }

  async finish(emit: (c: Uint8Array) => Promise<void>) {
    await this.whileTaking(this.writer.close(), emit)
    await this.drain(emit, true)
    // Checked here too, not only by the decoder: a damaged trailer is never let through.
    if (!this.trailerMatches()) throw damaged()
  }
}

const damaged = () => new ArchiveError('inconsistent', 'The compressed data is damaged or cut short.')

/**
 * Decompress a gzip stream (one or more members) and hand each chunk to
 * `emit` in order. `onRead` reports compressed bytes consumed.
 */
export async function gunzipTo(input: ReadableStream<Uint8Array>, emit: (c: Uint8Array) => Promise<void> | void, opts: { signal?: AbortSignal; onRead?: (n: number) => void; stop?: () => boolean; limits?: Partial<ScanLimits> } = {}): Promise<void> {
  const limits = { ...SCAN_LIMITS, ...opts.limits }
  let falseHeaders = 0
  let members = 0
  let checkMs = 0
  const reader = input.getReader()
  const out = async (c: Uint8Array) => void (await emit(c))
  let member = null as Member | null
  let carry: Uint8Array = new Uint8Array(0)
  let read = 0
  const feed = async (b: Uint8Array) => {
    member ??= new Member()
    await member.feed(b, out)
  }
  try {
    for (;;) {
      if (opts.signal?.aborted) throw opts.signal.reason instanceof Error ? opts.signal.reason : new DOMException('Aborted', 'AbortError')
      if (opts.stop?.()) return
      const next = await reader.read()
      if (next.done) break
      read += next.value.length
      opts.onRead?.(read)
      const buf = carry.length ? concat(carry, next.value) : next.value
      // Hold back the last 3 bytes: a member header could start there.
      const limit = buf.length - 3
      let from = 0
      for (let p = 0; p < limit; p++) {
        if (buf[p] !== 0x1f || buf[p + 1] !== 0x8b || buf[p + 2] !== 8 || buf[p + 3]! & 0xe0) continue
        // A member is 20 bytes at least; the one being read may not have been fed anything yet.
        if ((member?.fed ?? 0) + (p - from) < 20) continue
        await feed(buf.subarray(from, p))
        from = p
        const began = performance.now()
        if (!(await member!.endsHere(out))) {
          // Time is counted on look-alikes only: deciding one can wait for output its fake trailer promises.
          checkMs += performance.now() - began
          if (checkMs > limits.maxCheckMs) throw scanStopped('too many places that look like the start of a new compressed part')
          if (++falseHeaders > limits.maxFalseHeaders) throw scanStopped(`more than ${limits.maxFalseHeaders} places that look like the start of a new compressed part but aren’t`)
          continue
        }
        await member!.finish(out)
        member = null
        if (++members > limits.maxMembers) throw scanStopped(`more than ${limits.maxMembers} compressed parts`)
        if (opts.stop?.()) return
      }
      if (limit > from) await feed(buf.subarray(from, limit))
      carry = buf.slice(Math.max(from, limit))
    }
    if (carry.length) await feed(carry)
    if (!member) throw damaged()
    await (member as Member).finish(out)
    member = null
  } catch (x) {
    if (x instanceof TypeError) throw damaged()
    throw x
  } finally {
    // Stopped early (the entry wanted is out), failed, or done: let go of both ends.
    void reader.cancel().catch(() => {})
    if (member) void (member as Member).writer.abort().catch(() => {})
  }
}

function concat(a: Uint8Array, b: Uint8Array): Uint8Array {
  const c = new Uint8Array(a.length + b.length)
  c.set(a)
  c.set(b, a.length)
  return c
}

// --- the listing cache ----------------------------------------------------------

const cache = new Map<string, ArchiveIndex<TarEntry>>()
const CACHE_MAX = 4

/** A listing that cost reading the whole archive, kept for this page session (by file version). */
export function cachedListing(key: string): ArchiveIndex<TarEntry> | null {
  const hit = cache.get(key)
  if (!hit) return null
  cache.delete(key)
  cache.set(key, hit)
  return hit
}

function remember(key: string, index: ArchiveIndex<TarEntry>) {
  cache.set(key, index)
  while (cache.size > CACHE_MAX) cache.delete(cache.keys().next().value!)
}

// --- .tar.gz ------------------------------------------------------------------------

/** List a .tar.gz by reading all of it; bodies are skipped. */
export async function listTarGz(reader: RangeReader, opts: { key?: string; signal?: AbortSignal; onScan?: (read: number, total: number) => void } = {}): Promise<ArchiveIndex<TarEntry>> {
  const walker = new TarWalker(true)
  const tar = new TarStream(walker)
  let read = 0
  let unpacked = 0
  let lastEntries = 0
  await gunzipTo(
    reader.stream(0, reader.size, opts.signal),
    async (c) => {
      unpacked += c.length
      if (unpacked > MAX_STREAM_BYTES) throw new ArchiveError('too-large', `This archive unpacks to more than ${formatBytes(MAX_STREAM_BYTES)}, more than this viewer reads through.`)
      await tar.push(c)
      // Where each entry's data ended, in compressed bytes read: for the "this will be slow" note.
      for (; lastEntries < walker.entries.length; lastEntries++) walker.entries[lastEntries]!.scanEnd = read
    },
    {
      signal: opts.signal,
      onRead: (n) => {
        read = n
        opts.onScan?.(n, reader.size)
      },
      stop: () => tar.done,
    },
  )
  tar.end()
  const index: ArchiveIndex<TarEntry> = { format: 'tar.gz', label: 'TAR.GZ', entries: walker.entries, comment: '', totalSize: walker.totalSize, fileSize: reader.size, access: 'sequential', solid: true }
  if (opts.key) remember(opts.key, index)
  return index
}

export function tarGzHandle(reader: RangeReader, index: ArchiveIndex<TarEntry>): ArchiveHandle {
  return {
    index,
    withReader: (r) => tarGzHandle(r, index),
    slowNote(e) {
      const at = (e as TarEntry).scanEnd ?? reader.size
      if (at < 8 * 1024 * 1024) return null
      return `This kind of archive has no index: opening this entry means reading the archive from its start up to the entry, about ${formatBytes(at)} of ${formatBytes(reader.size)}.`
    },
    async extract(entry, sink, opts: ExtractOptions = {}) {
      const e = entry as TarEntry
      checkDeclaredSize(e, opts)
      const guard = guardedSink(e, sink, opts)
      // Walk the stream again and take this entry's body: same order, same header offset.
      const tar = new TarStream(new TarWalker(true), (t) => t.index === e.index && t.headerOffset === e.headerOffset, (c) => guard.push(c))
      await gunzipTo(
        reader.stream(0, reader.size, opts.signal),
        (c) => tar.push(c),
        { signal: opts.signal, onRead: (n) => opts.onScan?.(n, reader.size), stop: () => tar.done },
      )
      if (!tar.taken) throw new EntryError('inconsistent', 'This entry wasn’t found where the listing had it: the archive changed or is damaged.')
      guard.finish()
    },
  }
}

// --- a single gzip-compressed file ------------------------------------------------

/** A .gz of one file, as a one-entry archive: its name from the header (or the file's), its size from the trailer. */
export async function listGz(reader: RangeReader, head: Uint8Array, fileName: string, opts: { signal?: AbortSignal } = {}): Promise<ArchiveIndex> {
  if (reader.size < 18) throw new ArchiveError('inconsistent', 'This gzip file is cut short.')
  const trailer = reader.size <= head.length ? head.subarray(reader.size - 4) : await reader.read(reader.size - 4, reader.size, opts.signal)
  const isize = new DataView(trailer.buffer, trailer.byteOffset, 4).getUint32(0, true)
  const stored = gzipStoredName(head)
  const fallback = fileName.replace(/\.(gz|z)$/i, '') || 'file'
  const base = (stored ?? '').split(/[/\\]/).pop() || (extension(fileName) === 'tgz' ? fileName.replace(/\.tgz$/i, '.tar') : fallback)
  const split = splitEntryName(base)
  const e: ArchiveEntry = {
    index: 0,
    name: base,
    segments: split.segments.length ? split.segments : ['file'],
    isDir: false,
    unsafe: split.unsafe,
    kind: 'file',
    methodName: 'gzip',
    encrypted: false,
    compressedSize: reader.size,
    size: isize,
    approxSize: true,
    modified: null,
    problems: [],
  }
  return { format: 'gz', label: 'GZIP', entries: [e], comment: '', totalSize: isize, fileSize: reader.size, access: 'sequential', solid: false }
}

export function gzHandle(reader: RangeReader, index: ArchiveIndex): ArchiveHandle {
  return {
    index,
    withReader: (r) => gzHandle(r, index),
    slowNote: () => null,
    async extract(e, sink, opts: ExtractOptions = {}) {
      checkDeclaredSize(e, opts)
      const guard = guardedSink(e, sink, opts)
      try {
        await gunzipTo(reader.stream(0, reader.size, opts.signal), (c) => guard.push(c), { signal: opts.signal })
      } catch (x) {
        if (x instanceof ArchiveError && x.code === 'inconsistent') throw new EntryError('damaged', 'The compressed data is damaged or cut short (its checksum or size doesn’t match).')
        if (x instanceof ArchiveError) throw new EntryError('unsupported', x.message)
        throw x
      }
      guard.finish()
    },
  }
}
