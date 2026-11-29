import type { SplatFormat } from './pointcloud'

// Splats have no LOD/sampling API. Bound encoded input, decoded count, and expanded SPZ before three parses it.
export const SPLAT_MAX_BYTES = 32 * 1024 * 1024
export const SPLAT_MAX_POINTS = 250_000
export const SPLAT_LIMIT_REASON = 'This splat file is too large for this preview. This device opens up to 250,000 splats and 32 MB. Download it to see everything.'

export async function splatCount(bytes: Uint8Array, format: SplatFormat): Promise<number> {
  if (bytes.length > SPLAT_MAX_BYTES) throw new Error(SPLAT_LIMIT_REASON)
  let header = bytes
  if (format === 'spz' && bytes[0] === 0x1f && bytes[1] === 0x8b) {
    const reader = new Blob([new Uint8Array(bytes)]).stream().pipeThrough(new DecompressionStream('gzip')).getReader()
    let total = 0
    const prefix = new Uint8Array(16)
    try {
      while (true) {
        const { done, value } = await reader.read()
        if (done) break
        if (total < 16) prefix.set(value.subarray(0, 16 - total), total)
        total += value.length
        if (total > 64 * 1024 * 1024) throw new Error(SPLAT_LIMIT_REASON)
        if (total >= 16 && new DataView(prefix.buffer).getUint32(8, true) > SPLAT_MAX_POINTS) throw new Error(SPLAT_LIMIT_REASON)
      }
      if (total < 16) throw new Error('This SPZ header is incomplete.')
      header = prefix
    } finally { await reader.cancel() }
  }
  const view = new DataView(header.buffer, header.byteOffset, header.byteLength)
  const count = format === 'splat' ? bytes.length / 32
    : format === 'ply' ? Number(/^element vertex (\d+)\s*$/m.exec(new TextDecoder().decode(bytes.subarray(0, 65536)))?.[1])
    : format === 'ksplat' ? view.getUint32(16, true) : view.getUint32(8, true)
  if (!Number.isSafeInteger(count) || count <= 0) throw new Error('This file has no readable splats.')
  if (count > SPLAT_MAX_POINTS) throw new Error(SPLAT_LIMIT_REASON)
  return count
}
