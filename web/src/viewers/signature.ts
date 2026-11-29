import type { Signature } from '../extensions/types'
import type { MediaSource } from './source'

// A file's signature from its first 100 bytes (docs/roadmap/00-overview.md §4.3):
// for SQLite, the 16-byte magic "SQLite format 3\0", user_version (big-endian
// int32 at offset 60) and application_id (big-endian int32 at offset 68).

export const SIGNATURE_BYTES = 100

const SQLITE_MAGIC = 'SQLite format 3\0'

/** The signature in a file's first bytes, or null when they say nothing we know. */
export function parseSignature(head: Uint8Array): Signature | null {
  if (head.length < SIGNATURE_BYTES) return null
  for (let i = 0; i < SQLITE_MAGIC.length; i++) if (head[i] !== SQLITE_MAGIC.charCodeAt(i)) return null
  const view = new DataView(head.buffer, head.byteOffset, head.byteLength)
  const user_version = view.getInt32(60, false)
  const application_id = view.getInt32(68, false)
  const sig: Signature = { format: 'sqlite', application_id, user_version }
  const letters = [68, 69, 70, 71].map((o) => head[o]!)
  if (application_id !== 0 && letters.every((b) => b >= 0x20 && b <= 0x7e)) sig.app = String.fromCharCode(...letters)
  return sig
}

/** Past this the read gives up and the file opens as if it had no signature. */
export const SNIFF_TIMEOUT_MS = 3000

const sniffed = new Map<string, Promise<Signature | null>>()

/**
 * Read a file's first bytes through the same permission-checked signed URL its
 * preview uses (one Range read), at most once per file version per page load.
 * Any failure (no Range, a refusal, a timeout) is "nothing recognised".
 */
export function sniffSignature(s: MediaSource): Promise<Signature | null> {
  const known = sniffed.get(s.id)
  if (known) return known
  const p = readHead(s).catch(() => null)
  sniffed.set(s.id, p)
  // A failure isn't remembered: the next open tries again.
  void p.then((sig) => sig === null && sniffed.delete(s.id))
  return p
}

async function readHead(s: MediaSource): Promise<Signature | null> {
  if (s.size < SIGNATURE_BYTES) return null
  const abort = new AbortController()
  const timer = setTimeout(() => abort.abort(), SNIFF_TIMEOUT_MS)
  try {
    const url = s.resolveSrc ? await s.resolveSrc(abort.signal) : s.src
    const r = await fetch(url, { signal: abort.signal, credentials: url === s.src ? 'same-origin' : 'omit', headers: { Range: `bytes=0-${SIGNATURE_BYTES - 1}` } })
    if (!r.ok) return null
    return parseSignature(await firstBytes(r, SIGNATURE_BYTES))
  } finally {
    clearTimeout(timer)
    abort.abort()
  }
}

/** The first n bytes of a response, without reading the rest if the server ignored the range. */
async function firstBytes(r: Response, n: number): Promise<Uint8Array> {
  if (!r.body) return new Uint8Array(await r.arrayBuffer()).slice(0, n)
  const reader = r.body.getReader()
  const out = new Uint8Array(n)
  let got = 0
  while (got < n) {
    const { done, value } = await reader.read()
    if (done || !value) break
    const take = Math.min(value.length, n - got)
    out.set(value.subarray(0, take), got)
    got += take
  }
  void reader.cancel().catch(() => {})
  return out.subarray(0, got)
}

/** Forget what was read (sign-out, tests). */
export function forgetSignatures(): void {
  sniffed.clear()
}
