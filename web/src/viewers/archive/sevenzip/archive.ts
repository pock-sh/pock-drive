import { formatBytes } from '../../../lib/format'
import { BLOB_SAVE_MAX_BYTES, checkDeclaredSize, DOWNLOAD_ARCHIVE, EntryError, guardedSink, type ExtractOptions } from '../extract'
import type { RangeReader } from '../range'
import { ArchiveError, type ArchiveHandle, type ArchiveIndex } from '../types'
import type { Region, SzResult } from './core'
import { decoderWorker, JobError, runJob, type MakeWorker } from './host'
import { parseSlt, type SzEntry } from './listing'
import { walkRar } from './rar'

// 7z and RAR, through the 7-Zip decoder in a worker (core.ts, host.ts).
// Listing reads only headers: a 7z's header block at the end (its start
// header says where), a RAR's headers by hopping (rar.ts). Unpacking one
// entry fetches the bytes it needs — its own data, or its solid block up to
// it — in one range request where the listing tells where they are, else as
// the decoder asks for them.
//
// The decoder is 7-Zip (sevenzip-wasm, LGPL 2.1 with the unRAR restriction;
// web/THIRD_PARTY_NOTICES.md). Its RAR code comes from unRAR and may not be
// used to develop a RAR (WinRAR) compatible archiver: this only reads RAR.

/** The decoder's heap never grows past this. */
export const MAX_HEAP = 1024 * 1024 * 1024
/** Entries whose method declares a larger dictionary (or PPMd model) aren't unpacked. */
export const MAX_DICTIONARY = 256 * 1024 * 1024
/** At most this much of the archive is held for one entry (the decoder reads from memory). */
export const MAX_RESIDENT = 512 * 1024 * 1024
/** A 7z header block larger than this isn't read. */
const MAX_HEADER = 64 * 1024 * 1024
const LIST_BUDGET_MS = 60_000

const SPLIT = `This is one part of an archive split into several files (volumes). Parts can’t be opened on their own: download them all and open the first on your computer.`

export interface SevenZipDeps {
  make: MakeWorker
}

function summary(r: SzResult): string {
  const lines = [...r.err, ...r.out].filter((l) => /error|can ?not|unexpected|unsupported|wrong|crc|warning/i.test(l))
  return lines.slice(0, 3).join(' ').slice(0, 240)
}

function entryErrorFrom(r: SzResult): EntryError {
  const text = [...r.out, ...r.err].join('\n')
  if (/CRC Failed/i.test(text)) return new EntryError('crc', 'This entry’s checksum (CRC) doesn’t match: it is damaged, so it isn’t shown.')
  if (/Wrong password|encrypted/i.test(text)) return new EntryError('encrypted', `This entry is encrypted, so this viewer can’t open it (there is no password prompt here). ${DOWNLOAD_ARCHIVE}`)
  if (/Unsupported Method/i.test(text)) return new EntryError('unsupported', `This entry uses a compression method this viewer can’t unpack. ${DOWNLOAD_ARCHIVE}`)
  if (/No files to process/i.test(text)) return new EntryError('inconsistent', 'This entry couldn’t be picked out of the archive on its own (its stored name doesn’t match its listed one).')
  if (/allocate|memory/i.test(text)) return new EntryError('memory', `Unpacking this entry needs more memory than this viewer allows. ${DOWNLOAD_ARCHIVE}`)
  return new EntryError('damaged', `This entry couldn’t be unpacked: the archive is damaged or cut short. ${summary(r)}`.trim())
}

function fromJob(x: unknown): unknown {
  if (!(x instanceof JobError)) return x
  switch (x.code) {
    case 'bomb':
      return new EntryError('bomb', 'This entry unpacks to more than the archive declares, so it was stopped (an archive bomb or a damaged archive).')
    case 'memory':
      return new EntryError('memory', `${x.message} ${DOWNLOAD_ARCHIVE}`)
    case 'password':
      return new EntryError('encrypted', `This entry is encrypted, so this viewer can’t open it (there is no password prompt here). ${DOWNLOAD_ARCHIVE}`)
    case 'timeout':
      return new EntryError('timeout', `${x.message} ${DOWNLOAD_ARCHIVE}`)
    default:
      return new EntryError('damaged', `This entry couldn’t be unpacked (${x.message}).`)
  }
}

function listFailure(x: unknown): unknown {
  if (!(x instanceof JobError)) return x
  if (x.code === 'password') return new ArchiveError('encrypted', `This archive’s names are encrypted: it needs a password, which this viewer doesn’t ask for. ${DOWNLOAD_ARCHIVE}`)
  if (x.code === 'timeout') return new ArchiveError('timeout', `Listing took longer than ${LIST_BUDGET_MS / 1000} seconds and was stopped. ${DOWNLOAD_ARCHIVE}`)
  if (x.code === 'memory') return new ArchiveError('too-large', `${x.message} ${DOWNLOAD_ARCHIVE}`)
  return new ArchiveError('inconsistent', `The archive couldn’t be listed (${x.message}).`)
}

/** Fetches what the decoder asks for, in windows that grow, within a budget of bytes held. */
function fetcher(reader: RangeReader, signal: AbortSignal | undefined, first: number, held: number) {
  let window = first
  let total = held
  return async (start: number, end: number): Promise<Region> => {
    const want = Math.min(reader.size, Math.max(end, start + window))
    window = Math.min(window * 2, 64 * 1024 * 1024)
    total += want - start
    if (total > MAX_RESIDENT) throw new JobError('memory', `Unpacking this needs more than ${formatBytes(MAX_RESIDENT)} of the archive in memory.`)
    return { start, bytes: await reader.read(start, want, signal) }
  }
}

export async function openSevenZip(reader: RangeReader, format: '7z' | 'rar', head: Uint8Array, opts: { signal?: AbortSignal; name: string }, deps: SevenZipDeps = { make: decoderWorker }): Promise<ArchiveHandle> {
  const { signal } = opts
  if (/\.(7z\.\d{3}|part\d+\.rar|r\d\d)$/i.test(opts.name)) throw new ArchiveError('unsupported', SPLIT)
  let regions: Region[]
  let rarFiles: Awaited<ReturnType<typeof walkRar>>['files'] | null = null
  let label = '7Z'
  let solidHint = false
  if (format === '7z') {
    if (reader.size < 32 || head.length < 32) throw new ArchiveError('inconsistent', 'This 7z archive is cut short.')
    const dv = new DataView(head.buffer, head.byteOffset, 32)
    const at = 32 + Number(dv.getBigUint64(12, true))
    const len = Number(dv.getBigUint64(20, true))
    if (len === 0) return handle({ format: '7z', label, entries: [], comment: '', totalSize: 0, fileSize: reader.size, access: 'random', solid: false }, [], null)
    if (!Number.isSafeInteger(at + len) || at + len > reader.size) throw new ArchiveError('unsupported', `The end of this 7z archive is missing: it is cut short, or it is the first part of a split archive. ${DOWNLOAD_ARCHIVE}`)
    if (len > MAX_HEADER) throw new ArchiveError('too-large', `This archive’s list of files is ${formatBytes(len)}, more than this viewer reads.`)
    regions = [
      { start: 0, bytes: head.slice(0, 32) },
      { start: at, bytes: await reader.read(at, at + len, signal) },
    ]
  } else {
    const walk = await walkRar(reader, head, signal)
    if (walk.encryptedHeaders) throw new ArchiveError('encrypted', `This archive’s names are encrypted: it needs a password, which this viewer doesn’t ask for. ${DOWNLOAD_ARCHIVE}`)
    if (walk.volume) throw new ArchiveError('unsupported', SPLIT)
    regions = walk.regions
    rarFiles = walk.files
    label = walk.version === 5 ? 'RAR 5' : 'RAR 4'
    solidHint = walk.solid
  }
  const held = regions.reduce((n, r) => n + r.bytes.length, 0)
  const result = await runJob(deps.make, { op: 'list', ext: format, size: reader.size, maxOut: 0, maxHeap: MAX_HEAP }, { regions, fetch: fetcher(reader, signal, 256 * 1024, held), budgetMs: LIST_BUDGET_MS, signal }).catch((x: unknown) => {
    throw listFailure(x)
  })
  const listing = parseSlt(result.out)
  if (listing.multivolume) throw new ArchiveError('unsupported', SPLIT)
  if (result.exitCode !== 0 && listing.entries.length === 0) throw new ArchiveError('inconsistent', `The archive couldn’t be listed. ${summary(result)}`.trim())

  for (const e of listing.entries) {
    if (e.problems.includes('duplicate')) e.refusal = { code: 'inconsistent', message: `Another entry in this archive has the same name, so this one can’t be picked out on its own. ${DOWNLOAD_ARCHIVE}` }
    else if (e.dictionary !== null && e.dictionary > MAX_DICTIONARY) e.refusal = { code: 'too-large', message: `This entry’s compression needs ${formatBytes(e.dictionary)} of memory, more than this viewer allows (${formatBytes(MAX_DICTIONARY)}). ${DOWNLOAD_ARCHIVE}` }
    else if (e.size > BLOB_SAVE_MAX_BYTES) e.refusal = { code: 'too-large', message: `This entry is ${formatBytes(e.size)}: entries of 7z and RAR archives over ${formatBytes(BLOB_SAVE_MAX_BYTES)} aren’t unpacked in the browser. ${DOWNLOAD_ARCHIVE}` }
  }
  const totalSize = listing.entries.reduce((n, e) => n + e.size, 0)
  const index: ArchiveIndex<SzEntry> = { format, label, entries: listing.entries, comment: '', totalSize, fileSize: reader.size, access: 'random', solid: listing.solid || solidHint }
  return handle(index, regions, rarFiles)

  function handle(ix: ArchiveIndex<SzEntry>, headers: Region[], files: typeof rarFiles, r: RangeReader = reader): ArchiveHandle {
    // Where each entry's bytes are, and how much is unpacked before it (solid), from what the listing says.
    const spans = new Map<number, { start: number; end: number; before: number }>()
    if (format === '7z') {
      const packed = new Map<number, number>()
      for (const e of ix.entries) if (e.block !== null && !packed.has(e.block) && e.compressedSize !== null) packed.set(e.block, e.compressedSize)
      const starts = new Map<number, number>()
      let pos = 32
      for (let b = 0; packed.has(b); b++) {
        starts.set(b, pos)
        pos += packed.get(b)!
      }
      const before = new Map<number, number>()
      for (const e of ix.entries) {
        if (e.block === null || !starts.has(e.block)) continue
        const s = starts.get(e.block)!
        spans.set(e.index, { start: s, end: s + packed.get(e.block)!, before: before.get(e.block) ?? 0 })
        before.set(e.block, (before.get(e.block) ?? 0) + e.size)
      }
    } else if (files && files.length === ix.entries.length) {
      for (let i = 0; i < files.length; i++) {
        let j = i
        while (j > 0 && files[j]!.solid) j--
        let before = 0
        for (let k = j; k < i; k++) before += ix.entries[k]!.size
        spans.set(i, { start: files[j]!.dataStart, end: files[i]!.dataStart + files[i]!.dataSize, before })
      }
    }
    return {
      index: ix,
      withReader: (other) => handle(ix, headers, files, other),
      slowNote(e) {
        const before = spans.get(e.index)?.before ?? 0
        if (before < 8 * 1024 * 1024) return null
        return `This archive is solid: opening this entry means unpacking the ${formatBytes(before)} stored before it first.`
      },
      async extract(entry, sink, o: ExtractOptions = {}) {
        const e = entry as SzEntry
        checkDeclaredSize(e, o)
        const span = spans.get(e.index)
        if (span && span.end - span.start > MAX_RESIDENT) throw new EntryError('too-large', `Unpacking this entry needs ${formatBytes(span.end - span.start)} of the archive in memory, more than this viewer allows. ${DOWNLOAD_ARCHIVE}`)
        const job: Region[] = [...headers]
        if (span && span.end > span.start) {
          // The entry's bytes (or its solid block up to it), in one request, with progress.
          const parts: Uint8Array[] = []
          let got = 0
          const s = r.stream(span.start, span.end, o.signal).getReader()
          for (;;) {
            const { done, value } = await s.read()
            if (done) break
            parts.push(value)
            got += value.length
            o.onScan?.(got, span.end - span.start)
          }
          const bytes = new Uint8Array(got)
          let at = 0
          for (const p of parts) {
            bytes.set(p, at)
            at += p.length
          }
          job.push({ start: span.start, bytes })
        }
        const guard = guardedSink(e, sink, o)
        const work = (span?.before ?? 0) + e.size + (span ? span.end - span.start : 0)
        const budgetMs = Math.min(20 * 60_000, 30_000 + (work / (2 * 1024 * 1024)) * 1000)
        const held = job.reduce((n, x) => n + x.bytes.length, 0)
        let result: SzResult
        try {
          result = await runJob(deps.make, { op: 'extract', ext: format, size: r.size, path: e.path, maxOut: e.size, maxHeap: MAX_HEAP }, { regions: job, fetch: fetcher(r, o.signal, 1024 * 1024, held), onChunk: (c) => guard.push(c), budgetMs, signal: o.signal })
        } catch (x) {
          throw fromJob(x)
        }
        if (result.exitCode !== 0) throw entryErrorFrom(result)
        if (result.written === 0 && e.size > 0) throw entryErrorFrom({ ...result, out: [...result.out, 'No files to process'] })
        guard.finish()
      },
    }
  }
}
