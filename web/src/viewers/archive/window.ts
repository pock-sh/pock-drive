import type { RangeReader } from './range'
import { ArchiveError } from './types'

// Range reads for formats whose headers are spread through the file (tar,
// RAR): hop from header to header without reading what lies between, in
// windows that grow while headers are close together (many small files: a
// few large reads) and shrink again when the next header is far away (large
// files: one small read each). The number of requests is capped.

/** The first read past a jump. */
export const WINDOW_MIN = 64 * 1024
/** Windows grow to this while headers are dense. */
export const WINDOW_MAX = 8 * 1024 * 1024
/** More requests than this to list one archive and it is refused (download it instead). */
export const MAX_LIST_REQUESTS = 4096

export class HopReader {
  private start = 0
  private buf: Uint8Array = new Uint8Array(0)
  private size = WINDOW_MIN
  requests = 0
  bytesRead = 0

  constructor(
    private readonly reader: RangeReader,
    private readonly signal?: AbortSignal,
    private readonly maxRequests = MAX_LIST_REQUESTS,
  ) {}

  /** Exactly `len` bytes at `at` (fewer only at the end of the file). */
  async bytes(at: number, len: number): Promise<Uint8Array> {
    const end = Math.min(this.reader.size, at + len)
    if (at >= this.start && end <= this.start + this.buf.length) return this.buf.subarray(at - this.start, end - this.start)
    // Dense when the next read starts within a window of the last one: grow; a jump starts small again.
    const lastEnd = this.start + this.buf.length
    this.size = this.buf.length > 0 && at >= this.start && at - lastEnd < this.size ? Math.min(WINDOW_MAX, this.size * 2) : WINDOW_MIN
    if (++this.requests > this.maxRequests) throw new ArchiveError('too-large', `Listing this archive would take more than ${this.maxRequests} requests (it holds a great many entries spread through the file). Download it to open it on your computer.`)
    const want = Math.min(this.reader.size, at + Math.max(len, this.size))
    this.buf = await this.reader.read(at, want, this.signal)
    this.start = at
    this.bytesRead += this.buf.length
    return this.buf.subarray(0, end - at)
  }
}

/** A reader that answers reads inside the first bytes (already read to tell the format) from memory. */
export function withHead(reader: RangeReader, head: Uint8Array): RangeReader {
  return {
    size: reader.size,
    read: (start, end, signal) => (end <= head.length ? Promise.resolve(head.slice(start, end)) : reader.read(start, end, signal)),
    stream: (start, end, signal) => reader.stream(start, end, signal),
  }
}
