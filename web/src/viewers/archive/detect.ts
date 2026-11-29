import { extension } from '../../lib/format'
import type { FormatId } from './types'

// Which archive format a file is: by its first bytes, then by its name. The
// name only decides between readings of the same bytes (a .gz holding a tar
// or a single file) or where the bytes don't say (a zip with a prefix).

/** Read first, to tell the format (a tar header's magic sits at byte 257). */
export const HEAD_BYTES = 4096

export type Detected = { format: FormatId } | { unsupported: string; reason: string } | null

const startsWith = (b: Uint8Array, sig: number[], at = 0) => b.length >= at + sig.length && sig.every((v, i) => b[at + i] === v)

const ZIP_EXTS = new Set(['zip'])
const TAR_GZ_NAMES = /\.(tar\.gz|tgz|taz|tar\.z)$/i

/** A tar header: its checksum adds up (the v7 format has no magic). */
export function tarChecksumOk(block: Uint8Array): boolean {
  if (block.length < 512) return false
  const field = String.fromCharCode(...block.subarray(148, 156)).replace(/\0.*$/s, '').trim()
  if (!/^[0-7]+$/.test(field)) return false
  const stored = parseInt(field, 8)
  let unsigned = 0
  let signed = 0
  for (let i = 0; i < 512; i++) {
    const v = i >= 148 && i < 156 ? 32 : block[i]!
    unsigned += v
    signed += v > 127 ? v - 256 : v
  }
  return stored === unsigned || stored === signed
}

/** The name stored in a gzip header (FNAME), if there is one in the bytes given. */
export function gzipStoredName(b: Uint8Array): string | null {
  if (!startsWith(b, [0x1f, 0x8b, 8])) return null
  const flags = b[3]!
  let p = 10
  if (flags & 4) p += 2 + (b[10]! | (b[11]! << 8))
  if (!(flags & 8)) return null
  const end = b.indexOf(0, p)
  if (end < 0 || end - p > 1024) return null
  // Latin-1, as RFC 1952 says.
  return new TextDecoder('latin1').decode(b.subarray(p, end))
}

export function detectFormat(head: Uint8Array, fileName: string): Detected {
  const ext = extension(fileName)
  if (startsWith(head, [0x50, 0x4b, 3, 4]) || startsWith(head, [0x50, 0x4b, 5, 6]) || startsWith(head, [0x50, 0x4b, 7, 8])) return { format: 'zip' }
  if (startsWith(head, [0x37, 0x7a, 0xbc, 0xaf, 0x27, 0x1c])) return { format: '7z' }
  if (startsWith(head, [0x52, 0x61, 0x72, 0x21, 0x1a, 7, 0]) || startsWith(head, [0x52, 0x61, 0x72, 0x21, 0x1a, 7, 1, 0])) return { format: 'rar' }
  if (startsWith(head, [0x1f, 0x8b, 8])) {
    const stored = gzipStoredName(head)
    return { format: TAR_GZ_NAMES.test(fileName) || (stored !== null && /\.tar$/i.test(stored)) ? 'tar.gz' : 'gz' }
  }
  if (startsWith(head, [0x75, 0x73, 0x74, 0x61, 0x72], 257) && tarChecksumOk(head.subarray(0, 512))) return { format: 'tar' }
  if (startsWith(head, [0x42, 0x5a, 0x68])) return { unsupported: 'bzip2', reason: 'bzip2-compressed archives (.tar.bz2) aren’t opened in the browser yet.' }
  if (startsWith(head, [0xfd, 0x37, 0x7a, 0x58, 0x5a, 0])) return { unsupported: 'XZ', reason: 'XZ-compressed archives (.tar.xz) aren’t opened in the browser yet.' }
  if (startsWith(head, [0x28, 0xb5, 0x2f, 0xfd])) return { unsupported: 'Zstandard', reason: 'Zstandard-compressed archives (.tar.zst) aren’t opened in the browser yet.' }
  // No magic: a v7 tar (checksum only), or a zip with something in front of it (the zip reader looks at the end).
  if (ext === 'tar' && tarChecksumOk(head.subarray(0, 512))) return { format: 'tar' }
  if (ZIP_EXTS.has(ext)) return { format: 'zip' }
  return null
}
