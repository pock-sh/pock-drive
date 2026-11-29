import { crc32 as zlibCrc32, deflateRawSync } from 'node:zlib'
import type { RangeReader } from './range'

// Test-only: builds zip archives byte by byte, so each test makes exactly the
// archive it needs (lying sizes, ZIP64 records, legacy names) without binary
// fixtures in the repo. Never imported by the app.

export interface FixtureEntry {
  /** A string is written as UTF-8; bytes are written as they are (legacy code pages). */
  name: string | Uint8Array
  data?: Uint8Array | string
  /** 0 stored, 8 deflate (compressed here), anything else: `raw` is written as the data. */
  method?: number
  /** The compressed bytes as written (overrides compressing `data`). */
  raw?: Uint8Array
  /** General-purpose bit 11. Default: on when the name is a string with non-ASCII characters. */
  utf8Flag?: boolean
  /** Bit 3: sizes and CRC in a descriptor after the data (zeros in the local header). */
  dataDescriptor?: boolean
  /** Bit 0 (traditional encryption). */
  encrypted?: boolean
  /** Declared values, when a test wants them to lie. */
  crc?: number
  size?: number
  compressedSize?: number
  localOffset?: number
  /** Write sizes and offset as ZIP64 extra fields (0xFFFFFFFF in the fixed fields). */
  zip64?: boolean
  /** DOS date and time words. */
  dosDate?: number
  dosTime?: number
  /** Extra central-directory fields, written after any ZIP64 field. */
  extra?: Uint8Array
}

export interface FixtureOptions {
  comment?: string | Uint8Array
  /** Write the ZIP64 end records (and 0xFFFF / 0xFFFFFFFF in the classic one). */
  zip64?: boolean
  /** Bytes before the first entry (a self-extractor stub). */
  prefix?: Uint8Array
  /** Declared entry count, when a test wants it to lie. */
  entryCount?: number
}

const enc = new TextEncoder()

function bytes(v: Uint8Array | string | undefined): Uint8Array {
  if (v === undefined) return new Uint8Array(0)
  return typeof v === 'string' ? enc.encode(v) : v
}

class Out {
  parts: Uint8Array[] = []
  length = 0
  u8(v: number) {
    this.push(Uint8Array.of(v & 0xff))
  }
  u16(v: number) {
    const b = new Uint8Array(2)
    new DataView(b.buffer).setUint16(0, v, true)
    this.push(b)
  }
  u32(v: number) {
    const b = new Uint8Array(4)
    new DataView(b.buffer).setUint32(0, v >>> 0, true)
    this.push(b)
  }
  u64(v: number) {
    const b = new Uint8Array(8)
    new DataView(b.buffer).setBigUint64(0, BigInt(v), true)
    this.push(b)
  }
  push(b: Uint8Array) {
    this.parts.push(b)
    this.length += b.length
  }
  bytes(): Uint8Array {
    const out = new Uint8Array(this.length)
    let at = 0
    for (const p of this.parts) {
      out.set(p, at)
      at += p.length
    }
    return out
  }
}

export function crcOf(data: Uint8Array): number {
  return zlibCrc32(data) >>> 0
}

/** A zip archive with these entries, written the way common tools write them. */
export function buildZip(entries: FixtureEntry[], opts: FixtureOptions = {}): Uint8Array {
  const body = new Out()
  if (opts.prefix) body.push(opts.prefix)
  const central = new Out()
  for (const e of entries) {
    const name = bytes(e.name)
    const data = bytes(e.data)
    const method = e.method ?? 0
    const raw = e.raw ?? (method === 8 ? new Uint8Array(deflateRawSync(data)) : data)
    const crc = e.crc ?? crcOf(data)
    const size = e.size ?? data.length
    const csize = e.compressedSize ?? raw.length
    const utf8 = e.utf8Flag ?? (typeof e.name === 'string' && /[^\x00-\x7f]/.test(e.name))
    const flags = (e.encrypted ? 1 : 0) | (e.dataDescriptor ? 8 : 0) | (utf8 ? 0x800 : 0)
    const offset = body.length
    const date = e.dosDate ?? ((2024 - 1980) << 9) | (5 << 5) | 17 // 2024-05-17
    const time = e.dosTime ?? (13 << 11) | (45 << 5) | 15 // 13:45:30
    const z64 = !!e.zip64
    // Local header.
    body.u32(0x04034b50)
    body.u16(z64 ? 45 : 20)
    body.u16(flags)
    body.u16(method)
    body.u16(time)
    body.u16(date)
    body.u32(e.dataDescriptor ? 0 : crc)
    body.u32(e.dataDescriptor ? 0 : z64 ? 0xffffffff : csize)
    body.u32(e.dataDescriptor ? 0 : z64 ? 0xffffffff : size)
    body.u16(name.length)
    body.u16(z64 ? 20 : 0)
    body.push(name)
    if (z64) {
      body.u16(0x0001)
      body.u16(16)
      body.u64(size)
      body.u64(csize)
    }
    body.push(raw)
    if (e.dataDescriptor) {
      body.u32(0x08074b50)
      body.u32(crc)
      if (z64) {
        body.u64(csize)
        body.u64(size)
      } else {
        body.u32(csize)
        body.u32(size)
      }
    }
    // Central directory record.
    const extra = new Out()
    if (z64) {
      extra.u16(0x0001)
      extra.u16(24)
      extra.u64(size)
      extra.u64(csize)
      extra.u64(e.localOffset ?? offset)
    }
    if (e.extra) extra.push(e.extra)
    const extraBytes = extra.bytes()
    central.u32(0x02014b50)
    central.u16(0x031e) // made by Unix, 3.0
    central.u16(z64 ? 45 : 20)
    central.u16(flags)
    central.u16(method)
    central.u16(time)
    central.u16(date)
    central.u32(crc)
    central.u32(z64 ? 0xffffffff : csize)
    central.u32(z64 ? 0xffffffff : size)
    central.u16(name.length)
    central.u16(extraBytes.length)
    central.u16(0) // comment
    central.u16(0) // disk
    central.u16(0) // internal attributes
    central.u32(0) // external attributes
    central.u32(z64 ? 0xffffffff : (e.localOffset ?? offset))
    central.push(name)
    central.push(extraBytes)
  }
  const cdOffset = body.length
  const cd = central.bytes()
  body.push(cd)
  const count = opts.entryCount ?? entries.length
  const comment = bytes(opts.comment)
  if (opts.zip64) {
    const z64At = body.length
    body.u32(0x06064b50)
    body.u64(44)
    body.u16(45)
    body.u16(45)
    body.u32(0)
    body.u32(0)
    body.u64(count)
    body.u64(count)
    body.u64(cd.length)
    body.u64(cdOffset)
    // Locator.
    body.u32(0x07064b50)
    body.u32(0)
    body.u64(z64At)
    body.u32(1)
  }
  body.u32(0x06054b50)
  body.u16(0)
  body.u16(0)
  body.u16(opts.zip64 ? 0xffff : count)
  body.u16(opts.zip64 ? 0xffff : count)
  body.u32(opts.zip64 ? 0xffffffff : cd.length)
  body.u32(opts.zip64 ? 0xffffffff : cdOffset)
  body.u16(comment.length)
  body.push(comment)
  return body.bytes()
}

export interface CountingReader extends RangeReader {
  /** Every read and stream, as [start, end). */
  calls: [number, number][]
}

/** A reader over bytes in memory that records every range asked for. */
export function memoryReader(data: Uint8Array, chunk = 64 * 1024): CountingReader {
  const calls: [number, number][] = []
  const check = (start: number, end: number) => {
    if (start < 0 || end > data.length || start > end) throw new Error(`range ${start}-${end} outside 0-${data.length}`)
    calls.push([start, end])
  }
  return {
    size: data.length,
    calls,
    async read(start, end) {
      check(start, end)
      return data.slice(start, end)
    },
    stream(start, end) {
      check(start, end)
      let at = start
      return new ReadableStream<Uint8Array>({
        pull(c) {
          if (at >= end) return c.close()
          const n = Math.min(chunk, end - at)
          c.enqueue(data.slice(at, at + n))
          at += n
        },
      })
    },
  }
}

/**
 * A reader over a file that is mostly zeros: `tail` sits at the end of a file
 * `size` bytes long. For archives far bigger than a test can hold.
 */
export function sparseReader(size: number, tail: Uint8Array): CountingReader {
  const tailStart = size - tail.length
  const calls: [number, number][] = []
  const slice = (start: number, end: number) => {
    const out = new Uint8Array(end - start)
    const from = Math.max(start, tailStart)
    if (from < end) out.set(tail.subarray(from - tailStart, end - tailStart), from - start)
    return out
  }
  return {
    size,
    calls,
    async read(start, end) {
      if (start < 0 || end > size || start > end) throw new Error('out of range')
      calls.push([start, end])
      return slice(start, end)
    },
    stream(start, end) {
      calls.push([start, end])
      const b = slice(start, end)
      return new ReadableStream({
        start(c) {
          c.enqueue(b)
          c.close()
        },
      })
    },
  }
}
