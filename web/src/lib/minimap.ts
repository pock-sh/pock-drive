// The encoder appends a large-size MP4 uuid box. Image offsets are relative to the end of its JSON.
const MiB = 1024 * 1024
const decode = new TextDecoder()
type Reader = (start: number, length: number, signal: AbortSignal) => Promise<Uint8Array<ArrayBuffer>>
export interface Plan {
  name: string; mime: string; sha256: string; offset: number; length: number
  width: number; height: number; m: number[]; height_min: number | null; height_max: number | null
}
export interface CameraPath {
  fps: number; rows: number[][]; x: number; y: number; z: number; heading: number
  plans: Plan[]; image: (plan: Plan, signal: AbortSignal) => Promise<Blob>
}
const text = (bytes: Uint8Array, from: number, to: number) => decode.decode(bytes.subarray(from, to))
const view = (bytes: Uint8Array) => new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength)

export function videoRangeReader(src: string, fetcher: typeof fetch = fetch): Reader {
  return async (start, length, signal) => {
    const end = start + length - 1
    const response = await fetcher(src, { headers: { Range: `bytes=${start}-${end}` }, signal })
    const body = response.body
    const contentRange = response.headers.get('content-range')
    if (response.status !== 206 || !body || (contentRange && !contentRange.startsWith(`bytes ${start}-${end}/`))) {
      await body?.cancel()
      throw new Error('Video range unavailable')
    }
    const result = new Uint8Array(length)
    const stream = body.getReader()
    let received = 0
    try {
      while (received < length) {
        const { value, done } = await stream.read()
        if (done || value.length > length - received) throw new Error('Invalid video range')
        result.set(value, received)
        received += value.length
      }
      return result
    } finally { await stream.cancel() }
  }
}

function validPlan(p: Plan, available: number) {
  return p && ['image/png', 'image/jpeg', 'image/webp'].includes(p.mime) &&
    typeof p.name === 'string' && typeof p.sha256 === 'string' && /^[a-f\d]{64}$/i.test(p.sha256) &&
    Number.isSafeInteger(p.offset) && p.offset >= 0 && Number.isSafeInteger(p.length) && p.length > 0 &&
    p.length <= 16 * MiB && p.offset + p.length <= available &&
    Number.isSafeInteger(p.width) && p.width > 0 && Number.isSafeInteger(p.height) && p.height > 0 &&
    Array.isArray(p.m) && p.m.length === 6 && p.m.every(Number.isFinite) &&
    [p.height_min, p.height_max].every(v => v === null || Number.isFinite(v))
}

export async function readCameraPath(size: number, read: Reader, signal: AbortSignal): Promise<CameraPath | null> {
  if (!Number.isSafeInteger(size) || size < 60) return null
  const footer = await read(size - 16, 16, signal)
  if (text(footer, 0, 8) !== 'OLSYNMM1') return null
  const boxSize = Number(view(footer).getBigUint64(8))
  if (boxSize < 60 || boxSize > Math.min(size, 64 * MiB)) return null
  const start = size - boxSize
  const header = await read(start, 44, signal)
  if (view(header).getUint32(0) !== 1 || text(header, 4, 8) !== 'uuid' ||
    Number(view(header).getBigUint64(8)) !== boxSize || text(header, 16, 40) !== 'olsyn-minimap-v1OLSYNMM1') return null
  const length = view(header).getUint32(40)
  if (!length || length > Math.min(16 * MiB, boxSize - 60)) return null
  const m = JSON.parse(decode.decode(await read(start + 44, length, signal)))
  if (m?.version !== 1 || !Number.isFinite(m.fps) || m.fps <= 0 ||
      !Array.isArray(m.track?.columns) || !Array.isArray(m.track.rows) || !m.track.rows.length) return null
  const [x, y, z, heading] = ['x', 'y', 'z', 'heading_deg'].map(col => m.track.columns.indexOf(col))
  if ([x, y, z].includes(-1) || !m.track.rows.every((row: unknown) =>
    Array.isArray(row) && [x, y, z].every(index => Number.isFinite(row[index])))) return null
  const plans: Plan[] = Array.isArray(m.maps) && m.maps.length <= 32 ? m.maps.filter((p: Plan) => validPlan(p, boxSize - 60 - length)) : []
  return { fps: m.fps, rows: m.track.rows, x, y, z, heading, plans,
    async image(plan, abort) {
      const bytes = await read(start + 44 + length + plan.offset, plan.length, abort)
      const digest = new Uint8Array(await crypto.subtle.digest('SHA-256', bytes))
      const hex = Array.from(digest, n => n.toString(16).padStart(2, '0')).join('')
      if (hex !== plan.sha256.toLowerCase()) throw new Error('Invalid floor plan')
      return new Blob([bytes], { type: plan.mime })
    },
  }
}

export function cameraPose(path: CameraPath, time: number) {
  const frame = Math.min(path.rows.length - 1, Math.max(0, Math.floor(time * path.fps + 1e-6)))
  const row = path.rows[frame]
  const height = row[path.z]
  const plan = path.plans.find(p => (p.height_min === null || height >= p.height_min) && (p.height_max === null || height < p.height_max))
  return { x: row[path.x], y: row[path.y], heading: row[path.heading], plan }
}
