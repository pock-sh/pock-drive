// Adapted from pointcloud-web examples/shared/progressive-cloud.js and
// examples/react-vite/src/PointCloudView.tsx (b41c7f4), MIT OR Apache-2.0.
import { PerspectiveCamera, Scene, Vector3, type Renderer } from 'three/webgpu'
import { PointCloud, type PointCloudOptions } from 'pointcloud-three'
import type { Bounds, PointChunk, PointSource, Vec3 } from 'pointcloud-web'

/** Incremental previews stay on screen until the final LOD has uploaded points. */
export class ProgressiveCloud {
  current: PointCloud | null = null
  previous: PointCloud | null = null
  source?: PointSource
  count = 0
  bounds: Bounds = { min: [Infinity, Infinity, Infinity], max: [-Infinity, -Infinity, -Infinity] }
  private chunks: PointChunk[] = []
  private dirty = false
  private lastPreview = -Infinity
  private disposed = false
  constructor(private scene: Scene, private options: PointCloudOptions, private onError: (error: unknown) => void) {}

  add({ chunk }: { chunk: PointChunk }) {
    if (this.disposed || this.source || this.count >= 65536) return
    this.chunks.push(chunk)
    this.count += chunk.count
    for (let i = 0; i < chunk.count; i++) for (let a = 0; a < 3; a++) {
      const world = chunk.origin[a] + chunk.positions[i * 3 + a]
      this.bounds.min[a] = Math.min(this.bounds.min[a], world)
      this.bounds.max[a] = Math.max(this.bounds.max[a], world)
    }
    this.dirty = true
  }

  private replace(source: PointSource) {
    if (this.previous) this.current?.dispose()
    else this.previous = this.current
    // This host owns sources. Rebuilding GPU buffers for colour/size changes must not kill their workers.
    const borrowed: PointSource = { info: source.info, root: source.root, load: source.load.bind(source), dispose() {} }
    this.current = new PointCloud(borrowed, this.options)
    this.current.addEventListener('error', event => this.onError(event.error))
    this.scene.add(this.current)
  }

  configure(options: PointCloudOptions) {
    this.options = { ...this.options, ...options }
    // Free old GPU allocations before rebuilding; never retain two full clouds.
    this.current?.dispose(); this.previous?.dispose()
    this.current = this.previous = null
    if (this.source) this.replace(this.source)
    else this.dirty = this.count > 0
  }

  setSource(source: PointSource) {
    if (this.disposed) { source.dispose(); return }
    this.source = source
    this.dirty = false
    this.chunks = []
    this.replace(source)
  }

  needsFrame() {
    return this.dirty || !!this.previous || !!this.current?.stats.loading || !!this.current?.stats.hierarchyLoading || !!this.current?.stats.pendingUploads
  }

  update(camera: PerspectiveCamera, renderer: Renderer) {
    if (this.disposed) return
    if (this.dirty && performance.now() - this.lastPreview >= 500 && !this.previous) {
      this.lastPreview = performance.now(); this.dirty = false
      const origin = this.chunks[0].origin
      const chunk: PointChunk = { count: this.count, origin, positions: new Float32Array(this.count * 3), colors: new Uint8Array(this.count * 4), intensity: new Uint16Array(this.count), classification: new Uint8Array(this.count) }
      let offset = 0
      for (const part of this.chunks) {
        for (let i = 0; i < part.count; i++) {
          for (let a = 0; a < 3; a++) chunk.positions[(offset + i) * 3 + a] = part.positions[i * 3 + a] + part.origin[a] - origin[a]
          chunk.colors!.set(part.colors?.subarray(i * 4, i * 4 + 4) ?? [210, 210, 210, 255], (offset + i) * 4)
          chunk.intensity![offset + i] = part.intensity?.[i] ?? 0
          chunk.classification![offset + i] = part.classification?.[i] ?? 0
        }
        offset += part.count
      }
      const bounds = structuredClone(this.bounds)
      const root = { id: 'preview', level: 0, pointCount: chunk.count, bounds, async children() { return [] } }
      this.replace({ info: { format: 'ply', pointCount: chunk.count, bounds, attributes: ['rgb', 'intensity', 'classification'], spacing: 1 }, root, async load() { return chunk }, dispose() {} })
    }
    this.current?.update(camera, renderer)
    if (this.current && this.current.stats.visiblePoints > 0) { this.previous?.dispose(); this.previous = null }
    this.previous?.update(camera, renderer)
  }

  get stats() { return (this.previous ?? this.current)?.stats }
  dispose() {
    this.disposed = true
    try { this.current?.dispose() } finally {
      try { this.previous?.dispose() } finally { this.source?.dispose(); this.source = undefined }
      this.current = this.previous = null; this.chunks = []
    }
  }
}

export function fitCloud(camera: PerspectiveCamera, bounds: Bounds) {
  const center = new Vector3(...bounds.min).add(new Vector3(...bounds.max)).multiplyScalar(0.5)
  const radius = Math.max(0.01, new Vector3(...bounds.max).distanceTo(new Vector3(...bounds.min)) / 2)
  const vertical = camera.fov * Math.PI / 360
  const distance = radius / Math.sin(Math.min(vertical, Math.atan(Math.tan(vertical) * camera.aspect))) * 1.1
  camera.near = Math.max(0.001, distance / 1000)
  camera.far = distance * 20
  camera.updateProjectionMatrix()
  camera.position.copy(center).add(new Vector3(0.8, -0.6, 0.5).normalize().multiplyScalar(distance))
  camera.lookAt(center)
  return center
}

export function boxBounds(min: Vector3, max: Vector3): Bounds {
  return { min: min.toArray() as Vec3, max: max.toArray() as Vec3 }
}
