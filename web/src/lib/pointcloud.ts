import { planPointCloud, type Format, type PointCloudBudget, type PointSource } from 'pointcloud-web'
import { defaultPointBudget } from 'pointcloud-three'
import { formatCount, recordViewerRun, type ViewerRun } from './viewer'

export type CloudFormat = 'e57' | 'las' | 'laz' | 'copc' | 'ply'
export type SplatFormat = 'ply' | 'splat' | 'spz' | 'ksplat'
export type CloudDetection = { kind: 'mesh'; format: 'ply' } | { kind: 'points'; format: CloudFormat } | { kind: 'splats'; format: SplatFormat }
const decoder = new TextDecoder()

/** Magic wins over the extension. COPC's info record is a LAS VLR, not a filename convention. */
export function detectPointCloud(name: string, bytes?: Uint8Array): CloudDetection | null {
  if (bytes) {
    const text = decoder.decode(bytes)
    if (text.startsWith('ASTM-E57')) return { kind: 'points', format: 'e57' }
    if (text.startsWith('LASF')) {
      const view = new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength)
      if (bytes.length >= 107) {
        let at = view.getUint16(94, true)
        const records = view.getUint32(100, true)
        for (let i = 0; i < records && at >= 227 && at + 54 <= bytes.length; i++) {
          const user = decoder.decode(bytes.subarray(at + 2, at + 18)).replace(/\0.*$/, '').trim()
          if (user === 'copc' && view.getUint16(at + 18, true) === 1 && view.getUint16(at + 20, true) === 160) return { kind: 'points', format: 'copc' }
          at += 54 + view.getUint16(at + 20, true)
        }
        return { kind: 'points', format: bytes[104] & 0x80 ? 'laz' : 'las' }
      }
      return { kind: 'points', format: /\.laz$/i.test(name) ? 'laz' : 'las' }
    }
    if (/^ply\r?\n/.test(text)) {
      const end = text.search(/^end_header\r?$/m)
      if (end < 0) throw new Error('This PLY header is incomplete or too long to preview.')
      const header = text.slice(0, end)
      if ([...header.matchAll(/^element\s+face\s+(\d+)\s*$/gm)].some(m => Number(m[1]) > 0)) return { kind: 'mesh', format: 'ply' }
      const properties = new Set([...header.matchAll(/^property\s+\w+\s+(\w+)\s*$/gm)].map(m => m[1]))
      const splat = ['scale_0', 'scale_1', 'scale_2', 'rot_0', 'rot_1', 'rot_2', 'rot_3', 'opacity'].every(p => properties.has(p))
      // Packed Gaussian PLY also uses packed rotation/scale attributes.
      return { kind: splat || properties.has('packed_rotation') ? 'splats' : 'points', format: 'ply' }
    }
    if (text.startsWith('NGSP')) return { kind: 'splats', format: 'spz' }
    // SPLAT and KSPLAT have no reliable magic; gzip SPZ needs its named extension.
    if (!/\.(splat|spz|ksplat)$/i.test(name)) return null
  }
  if (/\.copc\.laz$/i.test(name)) return { kind: 'points', format: 'copc' }
  const ext = name.split('.').at(-1)?.toLowerCase()
  if (['e57', 'las', 'laz', 'ply'].includes(ext ?? '')) return { kind: 'points', format: ext as CloudFormat }
  if (['splat', 'spz', 'ksplat'].includes(ext ?? '')) return { kind: 'splats', format: ext as SplatFormat }
  return null
}

/** Leave room inside the 1 GiB allowance for WASM, upload copies, EDL and the rest of drive. */
export function pointCloudBudget(nav: Parameters<typeof defaultPointBudget>[0] = typeof navigator === 'undefined' ? null : navigator): PointCloudBudget {
  return { maxPoints: defaultPointBudget(nav), autoPoints: 1_000_000, maxBytes: 384 * 1024 * 1024, bytesPerPoint: 128 }
}

export function pointCloudPlan(info: { format: Format; pointCount?: number }, budget = pointCloudBudget()) {
  const plan = planPointCloud(info, budget)
  const count = info.pointCount === undefined ? 'an unknown number of' : formatCount(info.pointCount)
  const limit = formatCount(plan.maxPoints)
  const reason = info.format === 'copc'
    ? `Points load as you move. This device shows up to ${limit} at a time.`
    : plan.mode === 'sample' ? `It has ${count} points. Showing a sample of up to ${limit} keeps this view responsive.`
    : plan.mode === 'ask' ? `It has ${count} points and may take a moment to open.`
    : plan.mode === 'too_large' ? `This device can’t open its ${count} points within the preview budget. Download it to see everything.`
    : `Opening ${count} points.`
  return { ...plan, reason }
}

/** Flat sources already hold their octree metadata; count retained points without loading buffers.
 * Never walk COPC here: its hierarchy is deliberately fetched only for the current view. */
export async function retainedPointCount(source: PointSource): Promise<number | undefined> {
  if (source.info.format === 'copc') return undefined
  let total = 0
  const pending = [source.root]
  while (pending.length) {
    const node = pending.pop()!
    total += node.pointCount
    pending.push(...await node.children())
  }
  return total
}

export interface PointCloudRun extends ViewerRun {
  adapter?: { vendor?: string; architecture?: string; device?: string; description?: string; isFallbackAdapter?: boolean }
  viewport?: { width: number; height: number; pixelRatio: number }
  deviceLost?: { reason: string; message: string; atMs: number; afterDispose: boolean }
  rangeMode?: import('./pointcloudIO').RangeMode
  /** Animation callbacks, including traversal without drawing; stable when idle. */
  animationTicks?: number
  retainedPoints?: number
  plan?: ReturnType<typeof pointCloudPlan>
}

export function startPointCloudRun(name: string, pointBudget: number): PointCloudRun {
  const run: PointCloudRun = { name, path: 'native', startedAt: Date.now(), pointBudget, frames: 0, bytesFetched: 0 }
  recordViewerRun(run)
  return run
}

