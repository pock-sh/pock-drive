import { formatBytes } from '../../lib/format'
import { crc32Update } from './crc32'
import { visibleName } from './names'
import type { RangeReader } from './range'
import type { ArchiveEntry, ArchiveHandle, ArchiveIndex } from './types'
import { parseLocalHeader, ZipError, type ZipEntry, type ZipIndex } from './zip'

// One entry out of an archive: its local header, then exactly its compressed
// bytes, inflated in the browser (DecompressionStream 'deflate-raw'; stored
// entries pass through). Output is capped at the size the directory declares
// (a zip bomb stops at the first chunk past it) and checked against the
// declared size and CRC-32 at the end. Nothing here recurses into archives.

/** The most an entry may inflate to for a preview in the page. */
export const PREVIEW_MAX_BYTES = 200 * 1024 * 1024
/** The most an entry may inflate to when saved without the File System Access API (it is held in memory first). */
export const BLOB_SAVE_MAX_BYTES = 512 * 1024 * 1024

export type EntryErrorCode = 'encrypted' | 'unsupported' | 'inconsistent' | 'too-large' | 'bomb' | 'crc' | 'damaged' | 'directory' | 'link' | 'memory' | 'timeout'

export class EntryError extends Error {
  constructor(
    readonly code: EntryErrorCode,
    message: string,
  ) {
    super(message)
    this.name = 'EntryError'
  }
}

/** An entry whose size isn't known exactly (a .gz: its trailer holds the size modulo 4 GiB) stops here at most. */
export const MAX_APPROX_BYTES = 16 * 1024 * 1024 * 1024

export const DOWNLOAD_ARCHIVE = 'Download the archive to open it with another program.'

function isZipEntry(e: ArchiveEntry): e is ZipEntry {
  return 'localOffset' in e
}

/** Why an entry can't be opened here, before any byte is read; null when it can be tried. Same rules for every format. */
export function entryRefusal(e: ArchiveEntry): EntryError | null {
  if (e.isDir) return new EntryError('directory', 'This is a folder.')
  if (e.kind === 'symlink' || e.kind === 'hardlink') {
    const what = e.kind === 'symlink' ? 'a symbolic link' : 'a hard link'
    const to = e.linkTarget ? ` to “${visibleName(e.linkTarget)}”` : ''
    return new EntryError('link', `This is ${what}${to}. Links are listed as they are, never followed or unpacked.`)
  }
  if (e.kind !== 'file') return new EntryError('unsupported', 'This is a special file (a device or a pipe), not data: there is nothing to unpack.')
  if (e.encrypted) return new EntryError('encrypted', `This entry is encrypted, so this viewer can’t open it (there is no password prompt here). ${DOWNLOAD_ARCHIVE}`)
  if (isZipEntry(e) && e.method !== 0 && e.method !== 8) return new EntryError('unsupported', `This entry uses ${e.methodName} compression, which this viewer can’t open. ${DOWNLOAD_ARCHIVE}`)
  if (e.refusal) return new EntryError(e.refusal.code, e.refusal.message)
  if (e.problems.includes('overlap') || e.problems.includes('bad-offset')) return new EntryError('inconsistent', 'This entry’s data overlaps another entry or lies outside the archive, so it isn’t opened.')
  if (e.problems.includes('impossible-size')) return new EntryError('inconsistent', 'This entry’s sizes can’t both be true, so it isn’t opened.')
  return null
}

export interface ExtractOptions {
  signal?: AbortSignal
  /** Refuse entries declared larger than this (before reading), and stop any that unpack past it. */
  maxBytes?: number
  onProgress?: (done: number, total: number) => void
  /** Sequential formats: how much of the archive has been read on the way to the entry. */
  onScan?: (read: number, total: number) => void
}

/** The declared-size check every format starts with. */
export function checkDeclaredSize(e: ArchiveEntry, opts: ExtractOptions): void {
  const refused = entryRefusal(e)
  if (refused) throw refused
  if (opts.maxBytes !== undefined && !e.approxSize && e.size > opts.maxBytes) throw new EntryError('too-large', `This entry is ${formatBytes(e.size)}, more than this browser can open here (${formatBytes(opts.maxBytes)}).`)
}

/**
 * A sink that holds an entry to its declared size: a chunk past it stops the
 * entry as a bomb, and finish() checks every declared byte arrived. With an
 * approximate size (.gz) the caller's cap applies, and never more than MAX_APPROX_BYTES.
 */
export function guardedSink(e: ArchiveEntry, sink: (chunk: Uint8Array) => void | Promise<void>, opts: ExtractOptions) {
  let done = 0
  const cap = e.approxSize ? Math.min(opts.maxBytes ?? MAX_APPROX_BYTES, MAX_APPROX_BYTES) : e.size
  return {
    get done() {
      return done
    },
    async push(chunk: Uint8Array) {
      if (done + chunk.length > cap) {
        if (e.approxSize) throw new EntryError('too-large', `This entry unpacks to more than ${formatBytes(cap)}, more than this browser can open here.`)
        throw new EntryError('bomb', `This entry unpacks to more than the ${formatBytes(e.size)} the archive declares, so it was stopped (an archive bomb or a damaged archive).`)
      }
      done += chunk.length
      await sink(chunk)
      opts.onProgress?.(done, e.approxSize ? Math.max(done, e.size) : e.size)
    },
    finish() {
      if (!e.approxSize && done !== e.size) throw new EntryError('damaged', `This entry holds ${formatBytes(done)}, not the ${formatBytes(e.size)} the archive declares: it is damaged.`)
    },
  }
}

/**
 * Inflate one entry and hand each chunk to `sink` in order. Resolves once
 * every byte arrived and the size and CRC-32 match; otherwise throws an
 * EntryError (or the abort) and stops reading.
 */
export async function extractEntry(reader: RangeReader, index: Pick<ZipIndex, 'centralDirectoryOffset'>, e: ZipEntry, sink: (chunk: Uint8Array) => void | Promise<void>, opts: ExtractOptions = {}): Promise<void> {
  const { signal } = opts
  const refused = entryRefusal(e)
  if (refused) throw refused
  if (opts.maxBytes !== undefined && e.size > opts.maxBytes) throw new EntryError('too-large', `This entry is ${formatBytes(e.size)}, more than this browser can open here (${formatBytes(opts.maxBytes)}).`)
  const dataEnd = index.centralDirectoryOffset
  if (e.localOffset + 30 > dataEnd) throw new EntryError('inconsistent', 'This entry’s header lies outside the archive’s data, so it isn’t opened.')

  let dataOffset: number
  try {
    dataOffset = parseLocalHeader(await reader.read(e.localOffset, e.localOffset + 30, signal), e).dataOffset
  } catch (x) {
    if (x instanceof ZipError) throw new EntryError(x.code === 'unsupported' ? 'encrypted' : 'inconsistent', x.code === 'unsupported' ? `This entry is encrypted, so this viewer can’t open it. ${DOWNLOAD_ARCHIVE}` : x.message)
    throw x
  }
  if (dataOffset + e.compressedSize > dataEnd) throw new EntryError('inconsistent', 'This entry’s data runs past the archive’s data area, so it isn’t opened.')

  const raw = reader.stream(dataOffset, dataOffset + e.compressedSize, signal)
  const out = e.method === 8 ? raw.pipeThrough(new DecompressionStream('deflate-raw') as unknown as ReadableWritablePair<Uint8Array, Uint8Array>) : raw
  const r = out.getReader()
  const stop = () => void r.cancel().catch(() => {})
  signal?.addEventListener('abort', stop)
  let done = 0
  let crc = 0
  try {
    for (;;) {
      if (signal?.aborted) throw signal.reason instanceof Error ? signal.reason : new DOMException('Aborted', 'AbortError')
      let next: ReadableStreamReadResult<Uint8Array>
      try {
        next = await r.read()
      } catch (x) {
        if ((x as Error).name === 'AbortError' || signal?.aborted) throw x
        if ((x as Error).name === 'ArchiveReadError') throw x
        throw new EntryError('damaged', 'This entry’s compressed data is damaged or cut short.')
      }
      if (next.done) break
      const chunk = next.value
      if (done + chunk.length > e.size) {
        stop()
        throw new EntryError('bomb', `This entry inflates to more than the ${formatBytes(e.size)} the archive declares, so it was stopped (a zip bomb or a damaged archive).`)
      }
      done += chunk.length
      crc = crc32Update(crc, chunk)
      await sink(chunk)
      opts.onProgress?.(done, e.size)
    }
  } finally {
    signal?.removeEventListener('abort', stop)
  }
  if (done !== e.size) throw new EntryError('damaged', `This entry holds ${formatBytes(done)}, not the ${formatBytes(e.size)} the archive declares: it is damaged.`)
  if (crc !== e.crc32) throw new EntryError('crc', 'This entry’s checksum (CRC-32) doesn’t match: it is damaged, so it isn’t shown.')
}

/** A zip archive behind the common handle (random access: an entry is read on its own). */
export function zipHandle(reader: RangeReader, z: ZipIndex): ArchiveHandle {
  const index: ArchiveIndex = { format: 'zip', label: z.zip64 ? 'ZIP64' : 'ZIP', entries: z.entries, comment: z.comment, totalSize: z.totalSize, fileSize: z.fileSize, access: 'random', solid: false }
  return {
    index,
    extract: (e, sink, opts) => extractEntry(reader, z, e as ZipEntry, sink, opts),
    slowNote: () => null,
    withReader: (r) => zipHandle(r, z),
  }
}

/** An entry as a Blob of the given type (for a preview or a small download). */
export async function extractToBlob(handle: ArchiveHandle, e: ArchiveEntry, type: string, opts: ExtractOptions = {}): Promise<Blob> {
  const parts: Uint8Array[] = []
  await handle.extract(e, (c) => void parts.push(c), opts)
  return new Blob(parts as BlobPart[], { type })
}

/** Writes an entry to a file the person chose; the file is discarded (not kept half-written) on any failure. */
export async function extractToWritable(handle: ArchiveHandle, e: ArchiveEntry, w: WritableStreamLike, opts: ExtractOptions = {}): Promise<void> {
  try {
    await handle.extract(e, (c) => w.write(c), opts)
  } catch (x) {
    await w.abort().catch(() => {})
    throw x
  }
  await w.close()
}

/** What extractToWritable needs from a FileSystemWritableFileStream. */
export interface WritableStreamLike {
  write(chunk: Uint8Array): Promise<void>
  close(): Promise<void>
  abort(reason?: unknown): Promise<void>
}
