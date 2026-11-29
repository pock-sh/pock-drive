import type { ExtractOptions } from './extract'
import type { RangeReader } from './range'

// One model for every archive format the viewer reads: the listing (entries
// the tree, filter and plans work from) and a handle that unpacks one entry.
// zip.ts, tar.ts, gzip.ts and sevenzip/ each implement it; nothing above this
// layer knows which format it is looking at, beyond the label it shows.

/** Something about one entry that doesn't add up: it is listed, but not opened. */
export type EntryProblem = 'duplicate' | 'overlap' | 'bad-offset' | 'impossible-size'

/** Links, devices and pipes are listed as what they are; only files are ever unpacked. */
export type EntryKind = 'file' | 'dir' | 'symlink' | 'hardlink' | 'device' | 'other'

export interface ArchiveEntry {
  index: number
  /** The stored name, decoded (may hold anything: show it through names.visibleName). */
  name: string
  /** Folders and file name, split on / and \ (empty and "." segments dropped). */
  segments: string[]
  isDir: boolean
  /** Why the name is suspicious, or null. */
  unsafe: string | null
  kind: EntryKind
  /** Where a link points (shown, never followed). */
  linkTarget?: string
  methodName: string
  encrypted: boolean
  /** Bytes stored, where the format says per entry (null: inside a solid block or a compressed stream). */
  compressedSize: number | null
  size: number
  /** The size is the format's best guess (a .gz trailer), not a promise: unpacking is capped, not checked against it. */
  approxSize?: boolean
  modified: Date | null
  problems: EntryProblem[]
  /** Why this entry can't be unpacked here, decided while listing (a sparse file, a dictionary too large…). */
  refusal?: { code: 'unsupported' | 'too-large' | 'inconsistent'; message: string }
}

export type FormatId = 'zip' | 'tar' | 'tar.gz' | 'gz' | '7z' | 'rar'

export interface ArchiveIndex<E extends ArchiveEntry = ArchiveEntry> {
  format: FormatId
  /** As the header shows it: ZIP, ZIP64, TAR, TAR.GZ, GZIP, 7Z, RAR 5… */
  label: string
  entries: E[]
  comment: string
  /** Sum of the files' sizes. */
  totalSize: number
  fileSize: number
  /** random: an entry is read on its own; sequential: getting to an entry means reading the archive up to it. */
  access: 'random' | 'sequential'
  /** Entries share compressed blocks: one is unpacked after the ones before it in its block. */
  solid: boolean
}

export interface ArchiveHandle {
  readonly index: ArchiveIndex
  /**
   * Unpack one entry, handing each chunk to `sink` in order. Resolves once
   * every byte arrived and the format's checks passed (size, CRC where it has
   * one); otherwise throws an EntryError (or the abort) and stops reading.
   */
  extract(e: ArchiveEntry, sink: (chunk: Uint8Array) => void | Promise<void>, opts?: ExtractOptions): Promise<void>
  /** Said before an entry is opened when getting to it means reading much more than the entry; null when it doesn't. */
  slowNote(e: ArchiveEntry): string | null
  /** The same archive read through another reader (a download URL, so a save is recorded as a download). */
  withReader(reader: RangeReader): ArchiveHandle
}

export type ArchiveErrorCode = 'not-archive' | 'inconsistent' | 'too-large' | 'unsupported' | 'encrypted' | 'timeout'

/** The archive as a whole can't be listed. */
export class ArchiveError extends Error {
  constructor(
    readonly code: ArchiveErrorCode,
    message: string,
  ) {
    super(message)
    this.name = 'ArchiveError'
  }
}
