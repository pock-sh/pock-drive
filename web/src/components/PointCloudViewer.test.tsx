import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { act, cleanup, fireEvent, render as renderView, screen } from '@testing-library/react'
import PointCloudViewer from './PointCloudViewer'

const f = vi.hoisted(() => ({
  init: vi.fn(), dispose: vi.fn(), render: vi.fn(), edl: vi.fn(), pipeline: vi.fn(),
  probe: vi.fn(), open: vi.fn(), configure: vi.fn(), update: vi.fn(), sourceDispose: vi.fn(),
  bounds: { min: [0, 0, 0], max: [10, 10, 10] }, format: 'las',
  camera: null as any, controls: null as any, ticks: new Map<number, FrameRequestCallback>(), next: 0,
}))
vi.mock('three/webgpu', async importOriginal => {
  const actual = await importOriginal<typeof import('three/webgpu')>()
  return { ...actual, WebGPURenderer: class {
    domElement = document.createElement('canvas')
    backend = { isWebGPUBackend: true }
    init = f.init; dispose = f.dispose; render = f.render
    setPixelRatio() {} getPixelRatio() { return 1 } setSize() {}
  }, RenderPipeline: class { constructor() { f.pipeline() } render = f.render; dispose() {} } }
})
vi.mock('three/addons/controls/OrbitControls.js', async () => {
  const { Vector3 } = await import('three/webgpu')
  return { OrbitControls: class {
  target = new Vector3(); callbacks: Record<string, () => void> = {}; autoRotate = false
  constructor(camera: unknown) { f.camera = camera; f.controls = this }
  addEventListener(name: string, callback: () => void) { this.callbacks[name] = callback }
  update() { return this.autoRotate } dispose() {}
} } })
vi.mock('pointcloud-web', async importOriginal => ({ ...await importOriginal<typeof import('pointcloud-web')>(), probe: f.probe, open: f.open }))
vi.mock('pointcloud-three', async () => {
  const { Mesh, BoxGeometry, MeshBasicMaterial } = await import('three/webgpu')
  return { defaultPointBudget: () => 3000000, createEDL: f.edl, loadSplats: async () => Object.assign(new Mesh(new BoxGeometry(), new MeshBasicMaterial()), { dispose() {} }) }
})
vi.mock('../lib/pointcloudIO', () => ({ pointCloudIO: () => ({ source: {}, read: async () => new TextEncoder().encode(f.format === 'las' ? 'LASF' : 'splat'), readWhole: async () => new Uint8Array(32) }) }))
vi.mock('../lib/pointcloudScene', async importOriginal => ({ ...await importOriginal<typeof import('../lib/pointcloudScene')>(), ProgressiveCloud: class {
  stats = { visiblePoints: 5 }; previous = null; count = 5; bounds = f.bounds
  configure = f.configure; update = f.update; add() {} setSource() {} needsFrame() { return false } dispose() {}
} }))

const flush = async () => { await act(async () => { for (let i = 0; i < 20; i++) await Promise.resolve() }) }
const tick = async () => {
  await act(async () => { const pending = [...f.ticks.values()]; f.ticks.clear(); pending.forEach(callback => callback(performance.now())) })
}
const source = () => ({ info: { format: 'las', pointCount: 5, bounds: f.bounds }, root: { pointCount: 5, children: async () => [] }, dispose: f.sourceDispose })
beforeEach(() => {
  vi.clearAllMocks(); f.ticks.clear(); f.format = 'las'; f.camera = f.controls = null
  f.init.mockResolvedValue(undefined); f.edl.mockReturnValue({ dispose() {} })
  f.probe.mockResolvedValue({ format: 'las', pointCount: 5, bounds: f.bounds, attributes: ['rgb'] })
  f.open.mockResolvedValue(source())
  vi.stubGlobal('requestAnimationFrame', (callback: FrameRequestCallback) => { f.ticks.set(++f.next, callback); return f.next })
  vi.stubGlobal('cancelAnimationFrame', (id: number) => f.ticks.delete(id))
})
afterEach(() => { cleanup(); vi.useRealTimers(); vi.unstubAllGlobals() })

it('awaits renderer initialization before controls, pipelines or rendering', async () => {
  let ready!: () => void
  f.init.mockReturnValue(new Promise<void>(resolve => { ready = resolve }))
  renderView(<PointCloudViewer name="cloud.las" url="/cloud" bytes={100} />)
  await flush()
  expect(f.init).toHaveBeenCalledOnce(); expect(f.controls).toBeNull(); expect(f.pipeline).not.toHaveBeenCalled(); expect(f.render).not.toHaveBeenCalled()
  ready(); await flush(); await tick()
  expect(f.controls).not.toBeNull(); expect(f.render).toHaveBeenCalled()
})

it('disposes late renderer initialization after unmount without rendering', async () => {
  let ready!: () => void
  f.init.mockReturnValue(new Promise<void>(resolve => { ready = resolve }))
  const view = renderView(<PointCloudViewer name="cloud.las" url="/cloud" bytes={100} />)
  await flush(); view.unmount(); ready(); await flush()
  expect(f.dispose).toHaveBeenCalledOnce(); expect(f.render).not.toHaveBeenCalled(); expect(f.controls).toBeNull()
})

it.each(['las', 'splat'])('allocates EDL only for points (%s)', async format => {
  f.format = format
  renderView(<PointCloudViewer name={`cloud.${format}`} url="/cloud" bytes={32} />)
  await flush(); await tick()
  expect(f.edl).toHaveBeenCalledTimes(format === 'las' ? 1 : 0)
  expect(f.pipeline).toHaveBeenCalledTimes(format === 'las' ? 1 : 0)
  expect(f.render).toHaveBeenCalled()
})

it.each([[true, false], [true, true], [false, false], [false, true]])('preserves camera after open (known bounds %s, user moved %s)', async (known, moved) => {
  f.probe.mockResolvedValue({ format: 'las', pointCount: 5, bounds: f.bounds, boundsKnown: known, attributes: ['rgb'] })
  let finish!: (value: unknown) => void
  f.open.mockReturnValue(new Promise(resolve => { finish = resolve }))
  renderView(<PointCloudViewer name="cloud.las" url="/cloud" bytes={100} />)
  await flush(); await tick()
  if (moved) { f.controls.callbacks.start(); f.camera.position.set(70, 80, 90) }
  const position = f.camera.position.clone()
  finish({ ...source(), info: { ...source().info, bounds: { min: [100, 100, 100], max: [120, 120, 120] } } })
  await flush(); await tick()
  expect(f.camera.position.equals(position)).toBe(known || moved)
})

it('coalesces slider and colour changes into one rebuild and cancels pending settings on unmount', async () => {
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
  const view = renderView(<PointCloudViewer name="cloud.las" url="/cloud" bytes={100} />)
  await flush(); f.configure.mockClear()
  for (const value of [3, 4, 5]) fireEvent.change(screen.getByLabelText('Point size'), { target: { value } })
  fireEvent.change(screen.getByLabelText('Colour'), { target: { value: 'height' } })
  await act(async () => { vi.advanceTimersByTime(199) })
  expect(f.configure).not.toHaveBeenCalled()
  await act(async () => { vi.advanceTimersByTime(1) })
  expect(f.configure).toHaveBeenCalledExactlyOnceWith({ pointSize: 5, colorMode: 'height' })
  fireEvent.change(screen.getByLabelText('Point size'), { target: { value: 6 } })
  view.unmount(); vi.advanceTimersByTime(200)
  expect(f.configure).toHaveBeenCalledOnce()
})

it('stops animation when settled and wakes for controls and settings', async () => {
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
  renderView(<PointCloudViewer name="cloud.las" url="/cloud" bytes={100} />)
  await flush()
  for (let i = 0; i < 8; i++) await tick()
  expect(f.ticks.size).toBe(0)
  const calls = f.update.mock.calls.length
  await tick(); expect(f.update).toHaveBeenCalledTimes(calls)
  f.controls.callbacks.change(); expect(f.ticks.size).toBe(1)
  await tick(); expect(f.ticks.size).toBe(0)
  fireEvent.change(screen.getByLabelText('Point size'), { target: { value: 4 } })
  await act(async () => { vi.advanceTimersByTime(200) })
  expect(f.ticks.size).toBe(1)
  for (let i = 0; i < 8; i++) await tick()
  expect(f.ticks.size).toBe(0)
})

it('wakes from an idle progressive preview when decoding finishes', async () => {
  let finish!: (value: unknown) => void
  f.open.mockReturnValue(new Promise(resolve => { finish = resolve }))
  renderView(<PointCloudViewer name="cloud.las" url="/cloud" bytes={100} />)
  await flush(); await tick()
  expect(f.ticks.size).toBe(0)
  const progress = f.open.mock.calls[0][1].onProgress
  progress({}); expect(f.ticks.size).toBe(1)
  await tick(); expect(f.ticks.size).toBe(0)
  finish(source()); await flush(); expect(f.ticks.size).toBe(1)
  for (let i = 0; i < 8; i++) await tick()
  expect(f.ticks.size).toBe(0)
})

it.each(['renderer', 'open'])('reports a %s failure to the derived-image fallback', async stage => {
  const onFailure = vi.fn()
  if (stage === 'renderer') f.init.mockRejectedValue(new Error('No renderer available'))
  else f.open.mockRejectedValue(new Error('Unreadable point data'))
  renderView(<PointCloudViewer name="cloud.las" url="/cloud" bytes={100} onFailure={onFailure} />)
  await flush()
  expect(onFailure).toHaveBeenCalledExactlyOnceWith(stage === 'renderer' ? 'No renderer available' : 'Unreadable point data')
  expect(screen.getByRole('status').textContent).toContain(onFailure.mock.calls[0][0])
  expect(f.ticks.size).toBe(0)
})
