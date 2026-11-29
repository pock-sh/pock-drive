import { describe, expect, it } from 'vitest'
import { detectPointCloud, pointCloudBudget, pointCloudPlan, retainedPointCount, startPointCloudRun } from './pointcloud'
import { rendererFor } from './preview'
import { SPLAT_MAX_POINTS, splatCount } from './pointcloudSplats'
import type { ViewerRun } from './viewer'

const encode = (text: string) => new TextEncoder().encode(text)
function las(copc = false, compressed = false) {
  const b = new Uint8Array(589), v = new DataView(b.buffer)
  b.set(encode('LASF')); v.setUint16(94, 375, true); v.setUint32(100, copc ? 1 : 0, true); b[104] = compressed ? 0x86 : 3
  if (copc) { b.set(encode('copc'), 377); v.setUint16(393, 1, true); v.setUint16(395, 160, true) }
  return b
}

describe('point cloud detection and routing', () => {
  it.each(['E57', 'LAS', 'LAZ', 'PLY', 'splat', 'spz', 'ksplat'])('routes %s into Preview', ext => {
    expect(rendererFor('file', 'application/octet-stream', `file.${ext}`)).toBe('pointcloud')
    expect(detectPointCloud(`file.${ext}`)).not.toBeNull()
  })
  it('recognizes compound COPC names and ignores folders', () => {
    expect(detectPointCloud('survey.COPC.LAZ')).toEqual({ kind: 'points', format: 'copc' })
    expect(rendererFor('folder', '', 'survey.e57')).toBe('none')
  })
  it('prefers magic, reads LAS compression and validates the COPC info VLR', () => {
    expect(detectPointCloud('wrong.ply', encode('ASTM-E57more'))?.format).toBe('e57')
    expect(detectPointCloud('wrong.copc.laz', las())?.format).toBe('las')
    expect(detectPointCloud('unknown', las(false, true))?.format).toBe('laz')
    expect(detectPointCloud('plain.laz', las(true, true))?.format).toBe('copc')
    const invalid = las(true, true); invalid[393] = 2
    expect(detectPointCloud('file.laz', invalid)?.format).toBe('laz')
    expect(detectPointCloud('bad.e57', encode('not E57'))).toBeNull()
  })
  it('only inspects PLY header attributes, including Gaussian PLY', () => {
    expect(detectPointCloud('a.ply', encode('ply\nformat ascii 1.0\nelement vertex 1\nproperty float x\nend_header\nproperty float packed_rotation'))?.kind).toBe('points')
    const props = ['scale_0', 'scale_1', 'scale_2', 'rot_0', 'rot_1', 'rot_2', 'rot_3', 'opacity']
    expect(detectPointCloud('a.ply', encode(`ply\r\nformat ascii 1.0\r\nelement vertex 1\r\n${props.map(p => `property float ${p}`).join('\r\n')}\r\nend_header\r\n`))?.kind).toBe('splats')
    expect(() => detectPointCloud('a.ply', encode('ply\n'))).toThrow('header')
  })
})

describe('device plans', () => {
  const budget = { maxPoints: 3_000_000, autoPoints: 1_000_000 }
  it('uses the library device defaults', () => {
    expect(pointCloudBudget(null).maxPoints).toBe(3_000_000)
    expect(pointCloudBudget({ deviceMemory: 4 }).maxPoints).toBe(1_000_000)
    expect(pointCloudBudget({ userAgent: 'Macintosh', maxTouchPoints: 5 }).maxPoints).toBe(1_000_000)
  })
  it.each([
    [500_000, 'auto', 'Opening'], [2_000_000, 'ask', 'may take a moment'], [50_000_000, 'sample', 'sample of up to'],
  ])('plans %i points as %s with a human reason', (pointCount, mode, reason) => {
    const plan = pointCloudPlan({ format: 'e57', pointCount: Number(pointCount) }, budget)
    expect(plan.mode).toBe(mode); expect(plan.reason).toContain(reason)
  })
  it('asks for unknown counts, refuses unsampleable over-budget sources, and bounds decoded memory', () => {
    expect(pointCloudPlan({ format: 'ply' }, budget).reason).toContain('unknown')
    expect(pointCloudPlan({ format: 'e57', pointCount: 50_000_000 }, { ...budget, allowSampling: false }).mode).toBe('too_large')
    expect(pointCloudPlan({ format: 'e57', pointCount: 50_000_000 }, { ...budget, allowSampling: false }).reason).toContain('Download')
    expect(pointCloudPlan({ format: 'las', pointCount: 1000 }, { ...budget, maxBytes: 1280, bytesPerPoint: 128 }).maxPoints).toBe(10)
  })
  it('never rejects COPC by total file size/count', () => {
    const plan = pointCloudPlan({ format: 'copc', pointCount: 10_000_000_000 }, { ...budget, maxBytes: 1 })
    expect(plan.mode).toBe('auto'); expect(plan.maxPoints).toBe(3_000_000); expect(plan.reason).toContain('as you move')
  })
})

it('records the live run so probe, progressive paint and completion become visible', () => {
  const page = window as unknown as { __driveViewer?: { runs: ViewerRun[] } }
  delete page.__driveViewer
  const run = startPointCloudRun('cloud.copc.laz', 3_000_000)
  expect(Math.abs(Date.now() - run.startedAt)).toBeLessThan(1000)
  Object.assign(run, { format: 'copc', points: 1065, firstPointsMs: 10, sampled: false, completeMs: 30, bytesFetched: 500 })
  const recorded = (window as unknown as { __driveViewer: { runs: ViewerRun[] } }).__driveViewer
  expect(recorded.runs).toEqual([run])
  expect(recorded.runs[0]).toMatchObject({ path: 'native', pointBudget: 3_000_000, points: 1065, completeMs: 30 })
  delete page.__driveViewer
})

it('bounds splat counts before invoking the loader', async () => {
  expect(await splatCount(new Uint8Array(64), 'splat')).toBe(2)
  await expect(splatCount(encode(`ply\nformat ascii 1.0\nelement vertex ${SPLAT_MAX_POINTS + 1}\nend_header\n`), 'ply')).rejects.toThrow('too large')
})

it('plans the desktop Union Station decode separately from visible LOD points', () => {
  expect(pointCloudPlan({ format: 'e57', pointCount: 6_356_395 }, pointCloudBudget(null)))
    .toMatchObject({ mode: 'sample', maxPoints: 3_000_000 })
})

it('counts retained flat octree points without loading buffers or walking COPC', async () => {
  const { vi } = await import('vitest')
  const bounds = { min: [0, 0, 0] as [number, number, number], max: [1, 1, 1] as [number, number, number] }
  const child = { id: 'child', level: 1, bounds, pointCount: 200, children: async () => [] }
  const children = vi.fn(async () => [child])
  const source = { info: { format: 'e57' as const, pointCount: 1000, bounds, spacing: 1, attributes: [] }, root: { ...child, id: 'root', level: 0, pointCount: 100, children }, load: vi.fn(), dispose() {} }
  expect(await retainedPointCount(source)).toBe(300)
  expect(source.load).not.toHaveBeenCalled()
  children.mockClear()
  expect(await retainedPointCount({ ...source, info: { ...source.info, format: 'copc' } })).toBeUndefined()
  expect(children).not.toHaveBeenCalled()
})

it('routes face-bearing PLY to a mesh, but keeps zero-face and vertex-only PLY as points', () => {
  for (const count of [0, 1, 200]) {
    const header = `ply\r\nformat binary_little_endian 1.0\r\nelement vertex 10\r\nelement face ${count}\r\nproperty list uchar int vertex_indices\r\nend_header\r\n`
    expect(detectPointCloud('cloud.ply', encode(header))?.kind).toBe(count > 0 ? 'mesh' : 'points')
  }
})
