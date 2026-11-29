import type { ExtractOptions } from './extract'
import type { ArchiveEntry, ArchiveHandle } from './types'

// Builds tar archives in tests, byte by byte, so every header case is made
// on purpose (ustar, GNU long names, PAX, sparse, links, base-256 sizes).

export interface TarFixture {
  name: string
  data?: Uint8Array | string
  /** tar type flag: '0' file, '5' folder, '1' hard link, '2' symlink, '3' device, 'S' GNU sparse… */
  type?: string
  link?: string
  /** Header size field, when it should differ from the data (sparse, or a lie). */
  size?: number
  mtime?: number
  /** Precede the entry with a GNU long-name header (and long-link, for links). */
  gnuLong?: boolean
  /** PAX records for an 'x' header in front of the entry. */
  pax?: Record<string, string>
  /** Put the name's start in the ustar prefix field. */
  prefix?: string
  /** Write the size in GNU base-256. */
  base256?: boolean
  /** Spoil the header checksum. */
  badChecksum?: boolean
}

const enc = new TextEncoder()
const bytes = (d: Uint8Array | string | undefined) => (typeof d === 'string' ? enc.encode(d) : (d ?? new Uint8Array(0)))

function octal(n: number, width: number): string {
  return `${n.toString(8).padStart(width - 1, '0')}\0`
}

export function tarHeader(f: { name: string; type: string; size: number; link?: string; mtime?: number; prefix?: string; base256?: boolean; badChecksum?: boolean }): Uint8Array {
  const h = new Uint8Array(512)
  const put = (s: string | Uint8Array, at: number, max: number) => h.set((typeof s === 'string' ? enc.encode(s) : s).subarray(0, max), at)
  put(f.name, 0, 100)
  put(octal(0o644, 8), 100, 8)
  put(octal(0, 8), 108, 8)
  put(octal(0, 8), 116, 8)
  if (f.base256) {
    h[124] = 0x80
    let v = f.size
    for (let i = 135; i > 124; i--) {
      h[i] = v % 256
      v = Math.floor(v / 256)
    }
  } else put(octal(f.size, 12), 124, 12)
  put(octal(f.mtime ?? 1700000000, 12), 136, 12)
  h.fill(0x20, 148, 156)
  h[156] = f.type.charCodeAt(0)
  if (f.link) put(f.link, 157, 100)
  put('ustar\0', 257, 6)
  put('00', 263, 2)
  if (f.prefix) put(f.prefix, 345, 155)
  let sum = 0
  for (const b of h) sum += b
  if (f.badChecksum) sum += 1
  put(`${sum.toString(8).padStart(6, '0')}\0 `, 148, 8)
  return h
}

const padTo = (b: Uint8Array) => {
  const out = new Uint8Array(Math.ceil(b.length / 512) * 512)
  out.set(b)
  return out
}

function paxBody(records: Record<string, string>): Uint8Array {
  let s = ''
  for (const [k, v] of Object.entries(records)) {
    const rest = ` ${k}=${v}\n`
    let len = enc.encode(rest).length + 1
    while (String(len).length + enc.encode(rest).length !== len) len++
    s += `${len}${rest}`
  }
  return enc.encode(s)
}

export function buildTar(entries: TarFixture[], opts: { end?: boolean } = {}): Uint8Array {
  const parts: Uint8Array[] = []
  for (const f of entries) {
    const data = bytes(f.data)
    const type = f.type ?? '0'
    if (f.gnuLong) {
      const n = enc.encode(`${f.name}\0`)
      parts.push(tarHeader({ name: '././@LongLink', type: 'L', size: n.length }), padTo(n))
      if (f.link) {
        const l = enc.encode(`${f.link}\0`)
        parts.push(tarHeader({ name: '././@LongLink', type: 'K', size: l.length }), padTo(l))
      }
    }
    if (f.pax) {
      const body = paxBody(f.pax)
      parts.push(tarHeader({ name: 'PaxHeader', type: 'x', size: body.length }), padTo(body))
    }
    parts.push(tarHeader({ name: f.gnuLong ? f.name.slice(0, 99) : f.name, type, size: f.size ?? data.length, link: f.gnuLong ? undefined : f.link, mtime: f.mtime, prefix: f.prefix, base256: f.base256, badChecksum: f.badChecksum }))
    if (data.length) parts.push(padTo(data))
  }
  if (opts.end !== false) parts.push(new Uint8Array(1024))
  const out = new Uint8Array(parts.reduce((n, p) => n + p.length, 0))
  let at = 0
  for (const p of parts) {
    out.set(p, at)
    at += p.length
  }
  return out
}

/** An entry's bytes as text (jsdom's Blob can't be read back, so the chunks are collected). */
export async function unpack(h: ArchiveHandle, e: ArchiveEntry, opts: ExtractOptions = {}): Promise<string> {
  const parts: Uint8Array[] = []
  await h.extract(e, (c) => void parts.push(c), opts)
  return new TextDecoder().decode(Buffer.concat(parts))
}
