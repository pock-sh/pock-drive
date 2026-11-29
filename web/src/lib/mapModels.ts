// 3D models on the drive's map: a MapLibre custom layer that draws the
// worker's GLB copies with three.js, in the map's own WebGL context, at true
// size (glTF is in metres, Y up) where someone placed them. Part of the
// GeoMap chunk: nobody downloads it until a map is on screen.

import {
  Box3,
  Camera,
  DirectionalLight,
  Matrix4,
  Mesh,
  NeutralToneMapping,
  PMREMGenerator,
  Scene,
  SRGBColorSpace,
  Vector3,
  WebGLRenderer,
  type Material,
  type Object3D,
  type Texture,
} from 'three'
import { RoomEnvironment } from 'three/examples/jsm/environments/RoomEnvironment.js'
import { DRACOLoader } from 'three/examples/jsm/loaders/DRACOLoader.js'
import { GLTFLoader, type GLTF } from 'three/examples/jsm/loaders/GLTFLoader.js'
import { MeshoptDecoder } from 'three/examples/jsm/libs/meshopt_decoder.module.js'
import { MercatorCoordinate, type CustomLayerInterface, type CustomRenderMethodInput, type Map as MlMap } from 'maplibre-gl'

/** How a model sits on the map. Alt is metres above the ground. */
export interface Placement {
  lat: number
  lon: number
  alt?: number | null
  heading?: number | null
  scale?: number | null
  anchor?: 'center' | 'origin' | '' | null
}

export interface MapModel {
  id: string
  placement: Placement
  /** The GLB's (CORS-readable) URL. */
  resolve: (signal: AbortSignal) => Promise<string>
}

/** What a loaded model measures, in its own units (x by z on the ground, y tall). */
export interface ModelInfo {
  size: [number, number, number]
}

const DRACO_PATH = '/vendor/draco/'

/**
 * The matrix from a model's own coordinates (glTF: metres, Y up, -Z its
 * front) to MapLibre's mercator world (0..1, y down, z up in mercator
 * units): `offset` (in model units) moves the anchor point to 0,0,0, then
 * scale, stand it up, turn it clockwise by heading, and put it at lat/lon.
 */
export function placementMatrix(p: Placement, offset: Vector3 = new Vector3()): Matrix4 {
  const at = MercatorCoordinate.fromLngLat([p.lon, p.lat], p.alt ?? 0)
  const m = at.meterInMercatorCoordinateUnits()
  const scale = p.scale && p.scale > 0 ? p.scale : 1
  const heading = ((p.heading ?? 0) * Math.PI) / 180
  return new Matrix4()
    .makeTranslation(at.x, at.y, at.z)
    .scale(new Vector3(m, -m, m)) // metres; y north
    .multiply(new Matrix4().makeRotationZ(-heading)) // clockwise from north
    .multiply(new Matrix4().makeRotationX(Math.PI / 2)) // Y up → Z up, -Z front → north
    .multiply(new Matrix4().makeScale(scale, scale, scale))
    .multiply(new Matrix4().makeTranslation(offset.x, offset.y, offset.z))
}

/** The offset that puts a model's anchor at 0,0,0: the middle of its base, or its own origin. */
export function anchorOffset(box: Box3, anchor: Placement['anchor']): Vector3 {
  if (anchor === 'origin' || box.isEmpty()) return new Vector3()
  const c = box.getCenter(new Vector3())
  return new Vector3(-c.x, -box.min.y, -c.z)
}

interface Loaded {
  model: MapModel
  root: Object3D | null
  box: Box3 | null
  abort: AbortController
  failed?: boolean
}

/**
 * The layer. `set` says which models to draw (by id; a changed placement
 * only moves one, a new id loads it). `onInfo` hears when one has loaded, or
 * failed (null).
 */
export class ModelLayer implements CustomLayerInterface {
  readonly id: string
  readonly type = 'custom' as const
  readonly renderingMode = '3d' as const
  onInfo?: (id: string, info: ModelInfo | null) => void

  private map: MlMap | null = null
  private renderer: WebGLRenderer | null = null
  private scene = new Scene()
  private camera = new Camera()
  private env: Texture | null = null
  private models = new Map<string, Loaded>()
  private loader: GLTFLoader | null = null

  constructor(id = 'models') {
    this.id = id
    // Soft sky light plus a low sun, so walls facing different ways read apart.
    const sun = new DirectionalLight(0xffffff, 2.2)
    sun.position.set(0.5, 0.8, 0.35) // in the model's own frame (Y up)
    this.scene.add(sun)
    this.scene.environmentIntensity = 0.45
  }

  onAdd(map: MlMap, gl: WebGL2RenderingContext | WebGLRenderingContext) {
    this.map = map
    const r = new WebGLRenderer({ canvas: map.getCanvas(), context: gl as WebGL2RenderingContext, antialias: true })
    r.autoClear = false
    r.outputColorSpace = SRGBColorSpace
    r.toneMapping = NeutralToneMapping
    this.renderer = r
    const pmrem = new PMREMGenerator(r)
    this.env = pmrem.fromScene(new RoomEnvironment(), 0.04).texture
    pmrem.dispose()
    this.scene.environment = this.env
    this.loader = new GLTFLoader().setDRACOLoader(new DRACOLoader().setDecoderPath(DRACO_PATH)).setMeshoptDecoder(MeshoptDecoder)
    for (const l of this.models.values()) if (!l.root && !l.failed) this.load(l)
  }

  onRemove() {
    for (const l of this.models.values()) this.drop(l)
    this.models.clear()
    this.env?.dispose()
    this.renderer?.dispose()
    this.renderer = null
    this.map = null
  }

  set(models: MapModel[]) {
    const want = new Map(models.map((m) => [m.id, m]))
    for (const [id, l] of this.models) {
      if (!want.has(id)) {
        this.drop(l)
        this.models.delete(id)
      }
    }
    for (const m of models) {
      const l = this.models.get(m.id)
      if (l) l.model = m
      else {
        const fresh: Loaded = { model: m, root: null, box: null, abort: new AbortController() }
        this.models.set(m.id, fresh)
        if (this.renderer) this.load(fresh)
      }
    }
    this.map?.triggerRepaint()
  }

  info(id: string): ModelInfo | null {
    const b = this.models.get(id)?.box
    if (!b || b.isEmpty()) return null
    const s = b.getSize(new Vector3())
    return { size: [s.x, s.y, s.z] }
  }

  render(_gl: WebGL2RenderingContext | WebGLRenderingContext, options: CustomRenderMethodInput) {
    const r = this.renderer
    if (!r) return
    const view = new Matrix4().fromArray(options.defaultProjectionData.mainMatrix as ArrayLike<number> as number[])
    for (const l of this.models.values()) {
      if (!l.root || !l.box) continue
      const p = l.model.placement
      this.camera.projectionMatrix = view.clone().multiply(placementMatrix(p, anchorOffset(l.box, p.anchor)))
      this.camera.projectionMatrixInverse.copy(this.camera.projectionMatrix).invert()
      l.root.visible = true
      for (const o of this.models.values()) if (o !== l && o.root) o.root.visible = false
      r.resetState()
      r.render(this.scene, this.camera)
    }
  }

  private load(l: Loaded) {
    const loader = this.loader!
    void (async () => {
      try {
        const url = await l.model.resolve(l.abort.signal)
        const res = await fetch(url, { signal: l.abort.signal })
        if (!res.ok) throw new Error(`HTTP ${res.status}`)
        const buf = await res.arrayBuffer()
        const gltf = await new Promise<GLTF>((ok, fail) => loader.parse(buf, '', ok, fail))
        if (l.abort.signal.aborted || this.models.get(l.model.id) !== l) return dispose(gltf.scene)
        l.root = gltf.scene
        l.box = new Box3().setFromObject(gltf.scene)
        this.scene.add(gltf.scene)
        this.map?.triggerRepaint()
        this.onInfo?.(l.model.id, this.info(l.model.id))
      } catch {
        if (l.abort.signal.aborted) return
        l.failed = true
        this.onInfo?.(l.model.id, null)
      }
    })()
  }

  private drop(l: Loaded) {
    l.abort.abort()
    if (l.root) {
      this.scene.remove(l.root)
      dispose(l.root)
    }
  }
}

function dispose(root: Object3D) {
  root.traverse((o) => {
    if (!(o instanceof Mesh)) return
    o.geometry.dispose()
    const ms: Material[] = Array.isArray(o.material) ? o.material : [o.material]
    for (const m of ms) {
      for (const v of Object.values(m)) if (v && typeof v === 'object' && 'isTexture' in v) (v as Texture).dispose()
      m.dispose()
    }
  })
}

/** A zoom that shows a model of this many metres across in about `share` of a map `px` wide (tilted views need room). */
export function zoomToFit(lat: number, metres: number, px: number, share = 0.25): number {
  const mpp = Math.max(metres, 1) / Math.max(px * share, 1)
  const z = Math.log2((156543.03392 * Math.cos((lat * Math.PI) / 180)) / mpp)
  return Math.min(19.5, Math.max(13, z))
}
