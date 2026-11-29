import { crc32 } from '../crc32'
import type { RangeReader } from '../range'
import { ArchiveError } from '../types'
import { HopReader } from '../window'
import { MAX_ENTRIES } from '../zip'
import type { Region } from './core'

// RAR keeps a header in front of each file, so a listing hops from header to
// header with range reads (never reading file data) and hands the decoder
// just those headers. The walk also finds what is refused before the decoder
// starts: encrypted headers, and archives that are one volume of several.
// RAR 5: https://www.rarlab.com/technote.htm; RAR 4: the same note's older
// format (unrar's headers.hpp).

export interface RarFile {
  dataStart: number
  dataSize: number
  /** Unpacked with the dictionary of the files before it (solid). */
  solid: boolean
}

export interface RarWalk {
  version: 4 | 5
  solid: boolean
  volume: boolean
  encryptedHeaders: boolean
  regions: Region[]
  files: RarFile[]
  requests: number
}

const MAX_HEADER = 2 * 1024 * 1024
const bad = (what: string) => new ArchiveError('inconsistent', `This RAR archive’s ${what} is damaged, so it isn’t listed.`)

function vint(b: Uint8Array, p: number): [number, number] {
  let v = 0
  let mul = 1
  for (let i = 0; i < 10 && p + i < b.length; i++) {
    const byte = b[p + i]!
    v += (byte & 0x7f) * mul
    if (v > Number.MAX_SAFE_INTEGER) throw bad('header')
    mul *= 128
    if (!(byte & 0x80)) return [v, p + i + 1]
  }
  throw bad('header')
}

export async function walkRar(reader: RangeReader, head: Uint8Array, signal?: AbortSignal): Promise<RarWalk> {
  const v5 = head[6] === 1
  const hop = new HopReader(reader, signal)
  const w: RarWalk = { version: v5 ? 5 : 4, solid: false, volume: false, encryptedHeaders: false, regions: [{ start: 0, bytes: head.slice(0, v5 ? 8 : 7) }], files: [], requests: 0 }
  let p = v5 ? 8 : 7
  let blocks = 0
  while (p < reader.size) {
    if (++blocks > MAX_ENTRIES * 2) throw new ArchiveError('too-large', `This archive has more than ${MAX_ENTRIES.toLocaleString('en')} entries, more than this viewer lists.`)
    const done = v5 ? await step5() : await step4()
    if (done) break
  }
  w.requests = hop.requests
  return w

  async function header(at: number, len: number): Promise<Uint8Array> {
    if (len > MAX_HEADER || at + len > reader.size) throw bad('header')
    const b = (await hop.bytes(at, len)).slice()
    w.regions.push({ start: at, bytes: b })
    return b
  }

  async function step5(): Promise<boolean> {
    const pre = await hop.bytes(p, Math.min(16, reader.size - p))
    const [size, afterSize] = vint(pre, 4)
    const total = afterSize + size
    const b = await header(p, total)
    if (crc32(b.subarray(4)) !== new DataView(b.buffer).getUint32(0, true)) throw bad('header')
    let q = afterSize
    let type: number, flags: number
    ;[type, q] = vint(b, q)
    ;[flags, q] = vint(b, q)
    if (flags & 1) q = vint(b, q)[1] // extra area size
    let data = 0
    if (flags & 2) [data, q] = vint(b, q)
    if (flags & 0x18) w.volume = true // continues from / in another volume
    const next = p + total + data
    if (type === 1) {
      const [arc] = vint(b, q)
      if (arc & 1) w.volume = true
      if (arc & 4) w.solid = true
    } else if (type === 2) {
      let fileFlags: number
      ;[fileFlags, q] = vint(b, q)
      q = vint(b, q)[1] // unpacked size
      q = vint(b, q)[1] // attributes
      if (fileFlags & 2) q += 4
      if (fileFlags & 4) q += 4
      const [comp] = vint(b, q)
      if (w.files.length >= MAX_ENTRIES) throw new ArchiveError('too-large', `This archive has more than ${MAX_ENTRIES.toLocaleString('en')} entries, more than this viewer lists.`)
      w.files.push({ dataStart: p + total, dataSize: data, solid: (comp & 0x40) !== 0 })
    } else if (type === 4) {
      w.encryptedHeaders = true
      return true
    } else if (type === 5) {
      const [end] = vint(b, q)
      if (end & 1) w.volume = true
      return true
    }
    if (next > reader.size) throw bad('data')
    p = next
    return false
  }

  async function step4(): Promise<boolean> {
    const base = await hop.bytes(p, Math.min(7, reader.size - p))
    if (base.length < 7) return true
    const dv = new DataView(base.buffer, base.byteOffset, 7)
    const type = base[2]!
    const flags = dv.getUint16(3, true)
    const size = dv.getUint16(5, true)
    if (size < 7) throw bad('header')
    const b = await header(p, size)
    const hv = new DataView(b.buffer)
    if ((type === 0x73 || type === 0x74 || type === 0x7a) && (crc32(b.subarray(2)) & 0xffff) !== hv.getUint16(0, true)) throw bad('header')
    let data = 0
    if (type === 0x74 || type === 0x7a) {
      if (size < 32) throw bad('header')
      data = hv.getUint32(7, true) + (flags & 0x100 && size >= 40 ? hv.getUint32(32, true) * 4294967296 : 0)
    } else if (flags & 0x8000) {
      if (size < 11) throw bad('header')
      data = hv.getUint32(7, true)
    }
    if (type === 0x73) {
      if (flags & 1) w.volume = true
      if (flags & 8) w.solid = true
      if (flags & 0x80) {
        w.encryptedHeaders = true
        return true
      }
    } else if (type === 0x74) {
      if (flags & 3) w.volume = true
      if (w.files.length >= MAX_ENTRIES) throw new ArchiveError('too-large', `This archive has more than ${MAX_ENTRIES.toLocaleString('en')} entries, more than this viewer lists.`)
      w.files.push({ dataStart: p + size, dataSize: data, solid: (flags & 0x10) !== 0 })
    } else if (type === 0x7b) {
      if (flags & 1) w.volume = true
      return true
    }
    const next = p + size + data
    if (next > reader.size) throw bad('data')
    p = next
    return false
  }
}
