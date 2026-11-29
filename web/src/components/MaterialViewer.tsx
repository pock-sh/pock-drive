// The material previewer: a library material package (a `.usdz` holding materials and no geometry) shown on a
// sphere, rounded cube, ball on a block or plane resting on the ground, lit by a studio, a clear sky or an overcast
// sky: each an image-based light plus a shadow-casting key light, exposed so an 18% grey ball looks the same in all
// three (lib/materialPreview.ts CALIBRATION). A tile with a size in mm is box-projected at that size. Its materials come
// from a provider (lib/materialProvider.ts): today the package's own manifest, approximating OpenPBR with three's
// physical material, because the pinned rosetta can't open these packages. Drawn like the 3D viewer (three's
// WebGPURenderer, its WebGL 2 backend without WebGPU; sRGB out, neutral tone mapping). Loaded on demand; draws only
// when something changes.

import { useEffect, useMemo, useReducer, useRef, useState } from 'react'
import {
  DirectionalLight,
  Group,
  Mesh,
  MeshBasicNodeMaterial,
  NeutralToneMapping,
  Object3D,
  PerspectiveCamera,
  PlaneGeometry,
  PMREMGenerator,
  Scene,
  ShadowNodeMaterial,
  Spherical,
  SphereGeometry,
  SRGBColorSpace,
  Vector3,
  VSMShadowMap,
  WebGPURenderer,
  type BufferGeometry,
  type Material,
} from 'three/webgpu'
import { float, length, smoothstep, uniform, uv, vec3 } from 'three/tsl'
import { OrbitControls } from 'three/examples/jsm/controls/OrbitControls.js'
import { RoundedBoxGeometry } from 'three/examples/jsm/geometries/RoundedBoxGeometry.js'
import { formatTile, mapRows, qualityTiers, tierLabel, type PackageMaterial } from '../lib/materialManifest'
import type { ByteSource, PackageProbe } from '../lib/materialSource'
import { manifestProvider, type BuiltMaterial, type MaterialProvider } from '../lib/materialProvider'
import { buildEnvironment, type BuiltEnvironment } from '../lib/materialEnvironments'
import { STEP_UP_TIER, readDeviceHints, shownSlot, stepUpTier, textureBudget } from '../lib/materialLoad'
import {
  DEFAULT_SIZE,
  ENVIRONMENTS,
  EV_RANGE,
  INITIAL_ENV,
  SHAPE_BOUNDS,
  SHAPES,
  SIZES,
  envReducer,
  exposureFor,
  keyLight,
  rotateY,
  scaleNote,
  tileMetres,
  type EnvId,
  type EnvState,
  type Shape,
  type Tiling2,
} from '../lib/materialPreview'
import { formatBytes } from '../lib/format'
import { Icon } from './Icon'
import { IconButton, Segmented, Select, Spinner, Switch } from './ui'

/** The package to show. Kept by the caller for as long as it's the same file: a new object reads the package again. */
export interface MaterialPackageFile {
  name: string
  size: number
  /** The file's bytes, read in ranges (lib/materialSource.ts). */
  source: ByteSource
  /** Its root layer and zip directory, as Preview's probe read them (nothing is read twice). */
  probe: PackageProbe
  downloadHref?: string
}

/** `failed`: nothing can be shown (no 3D in this browser, or the package can't be read). */
type Phase = { at: 'loading'; label: string } | { at: 'ready' } | { at: 'failed'; message: string; code?: string; retry: boolean }

/** A material that didn't load, shown over the last good one with Retry. */
interface BuildError {
  name: string
  message: string
  code?: string
}

/** Pixels the cards cover at the sides and the bar at the bottom: the object is framed in what's left. */
interface Layout {
  left: number
  right: number
  bottom: number
}

interface Stage {
  setMesh(shape: Shape, size: number): void
  setMaterial(m: Material): void
  setEnv(env: EnvState): void
  setLayout(l: Layout): void
  reset(): void
}

/** The cards' widths with their margins (CSS .material-info, .material-panel) and the bar's height. */
const INFO_PX = 268
const PANEL_PX = 264
const BAR_PX = 60
/** Below these pane widths a card starts closed (the bar opens it). */
const INFO_MIN = 900
const PANEL_MIN = 720
/** A replaced material is freed this long after (it may still be on the frame being drawn). */
const RETIRE_MS = 500

/** Each shape's parts at size 1, resting on y = 0 (SHAPE_BOUNDS describes them). */
function shapeParts(shape: Shape): BufferGeometry[] {
  switch (shape) {
    case 'sphere':
      return [new SphereGeometry(0.5, 160, 80).translate(0, 0.5, 0)]
    case 'cube':
      return [new RoundedBoxGeometry(1, 1, 1, 6, 0.06).translate(0, 0.5, 0)]
    case 'ball':
      return [new RoundedBoxGeometry(1, 0.5, 1, 6, 0.05).translate(0, 0.25, 0), new SphereGeometry(0.32, 128, 64).translate(0, 0.62, 0)]
    case 'plane':
      return [new PlaneGeometry(1, 1).rotateX(-Math.PI / 2).translate(0, 0.002, 0)]
  }
}

/** Where the camera starts, from the object: slightly above; the cube and ball at three-quarters; the plane from above. */
const VIEW_DIRECTION: Record<Shape, Vector3> = {
  sphere: new Vector3(0, 0.32, 1),
  cube: new Vector3(0.75, 0.5, 1),
  ball: new Vector3(0.6, 0.42, 1),
  plane: new Vector3(0, 1.1, 1),
}

/**
 * `onOpenAsModel`: when the package can't be read at all, the failure card offers the 3D viewer (Preview's own path for
 * a `.usdz`) as well as the download.
 */
export default function MaterialViewer({ file, onOpenAsModel }: { file: MaterialPackageFile; onOpenAsModel?: () => void }) {
  const host = useRef<HTMLDivElement>(null)
  const stage = useRef<Stage | null>(null)
  const [phase, setPhase] = useState<Phase>({ at: 'loading', label: 'Reading the material…' })
  const [backend, setBackend] = useState<'webgpu' | 'webgl2' | null>(null)
  const [provider, setProvider] = useState<MaterialProvider | null>(null)
  /** Bumped by Retry on the failure card: the package is read again. */
  const [packageAttempt, setPackageAttempt] = useState(0)
  const [materialId, setMaterialId] = useState<string | null>(null)
  const [tier, setTier] = useState<string | null>(null)
  /** Bumped by Retry (and by picking a quality): the material is built again. */
  const [attempt, setAttempt] = useState(0)
  /** The person chose a quality: no automatic step up. */
  const pickedTier = useRef(false)
  const anisotropy = useRef(8)
  /** `asked`: the quality picked; `tier`: the one read (lower when the device's budget held it down). */
  const [built, setBuilt] = useState<{ id: string; tier: string | null; asked: string | null; result: BuiltMaterial } | null>(null)
  const [building, setBuilding] = useState(false)
  const [buildError, setBuildError] = useState<BuildError | null>(null)
  /** The automatic step up to 1k failed: 512 stays, with a note. */
  const [stepUpFailed, setStepUpFailed] = useState(false)
  /** How much texture this device decodes per material, and the tier it steps up to by itself. */
  const [budget] = useState(() => textureBudget(readDeviceHints()))
  /**
   * The material on screen: a newer one replaces it (freed after RETIRE_MS), one given up on is freed at once, and
   * all go when the viewer closes.
   */
  const [current] = useState(() => shownSlot<BuiltMaterial>(RETIRE_MS))
  /** Which material that is. */
  const shownId = useRef<string | null>(null)
  const [shape, setShape] = useState<Shape>('sphere')
  const [size, setSize] = useState<number>(DEFAULT_SIZE.sphere)
  const [tiling, setTiling] = useState<Tiling2>('real')
  const [env, dispatchEnv] = useReducer(envReducer, INITIAL_ENV)
  const [panel, setPanel] = useState(true)
  const [info, setInfo] = useState(true)
  const drag = useRef((dx: number, width: number) => dispatchEnv({ type: 'drag', dx, width }))

  const material: PackageMaterial | null = useMemo(() => provider?.materials.find((m) => m.id === materialId) ?? null, [provider, materialId])
  const tiers = useMemo(() => (material ? qualityTiers(material) : []), [material])
  const tile = material?.tiling ?? null

  // The renderer, scene and camera: once.
  useEffect(() => {
    const el = host.current
    if (!el) return
    // A narrow pane opens with the cards closed (the bar opens them): the material comes first.
    if (el.clientWidth > 0 && el.clientWidth < INFO_MIN) setInfo(false)
    if (el.clientWidth > 0 && el.clientWidth < PANEL_MIN) setPanel(false)
    let disposed = false
    let renderer: WebGPURenderer
    try {
      renderer = new WebGPURenderer({ antialias: true, alpha: true, powerPreference: 'high-performance' })
    } catch {
      setPhase({ at: 'failed', message: 'This browser can’t show 3D (WebGPU and WebGL are off or unavailable).', code: 'browser.no_3d', retry: false })
      return
    }
    renderer.setPixelRatio(Math.min(window.devicePixelRatio || 1, 2))
    renderer.outputColorSpace = SRGBColorSpace
    renderer.toneMapping = NeutralToneMapping
    renderer.shadowMap.enabled = true
    renderer.shadowMap.type = VSMShadowMap
    el.appendChild(renderer.domElement)
    const scene = new Scene()
    const camera = new PerspectiveCamera(32, 1, 0.01, 1000)
    const controls = new OrbitControls(camera, renderer.domElement)
    controls.enableDamping = true
    controls.dampingFactor = 0.12
    // Never under the ground.
    controls.maxPolarAngle = Math.PI / 2 - 0.04
    let pmrem: PMREMGenerator | null = null
    // Environments are made when first chosen and kept for this renderer; one being made isn't started twice.
    const envs = new Map<EnvId, BuiltEnvironment>()
    const making = new Set<EnvId>()
    /** An environment is on screen (nothing is drawn unlit before the first). */
    let lit = false
    const geometries = new Map<Shape, BufferGeometry[]>()
    const object = new Group()
    scene.add(object)
    let objectMaterial: Material | null = null

    // The key light (the environment's sun or main soft box), aimed at the object, casting a soft shadow.
    const key = new DirectionalLight(0xffffff, 1)
    key.castShadow = true
    key.shadow.mapSize.set(2048, 2048)
    key.shadow.blurSamples = 16
    key.shadow.bias = -0.0005
    const keyTarget = new Object3D()
    key.target = keyTarget
    scene.add(key, keyTarget)

    // The ground: a shadow catcher (only the key's shadow shows) and a soft contact shadow right under the object.
    // The catcher fades out towards its edge, which stays inside the key's shadow camera: no line on the horizon.
    const catcherMaterial = new ShadowNodeMaterial()
    const catcherOpacity = uniform(0.5)
    catcherMaterial.opacityNode = catcherOpacity.mul(float(1).sub(smoothstep(0.5, 1, length(uv().sub(0.5)).mul(2))))
    const catcher = new Mesh(new PlaneGeometry(1, 1).rotateX(-Math.PI / 2), catcherMaterial)
    catcher.receiveShadow = true
    const contactStrength = uniform(0.45)
    const contactMaterial = new MeshBasicNodeMaterial({ transparent: true, depthWrite: false })
    contactMaterial.colorNode = vec3(0)
    contactMaterial.opacityNode = float(1).sub(smoothstep(0, 1, length(uv().sub(0.5)).mul(2))).pow(2.2).mul(contactStrength)
    const contact = new Mesh(new PlaneGeometry(1, 1).rotateX(-Math.PI / 2), contactMaterial)
    contact.renderOrder = 1
    scene.add(catcher, contact)

    let ready = false
    let layout: Layout = { left: 0, right: 0, bottom: 0 }
    let view: { shape: Shape; size: number } = { shape: 'sphere', size: 1 }
    let envState: EnvState | null = null
    let pending: (() => void)[] = []

    // Drawn on demand: a frame when something changes, more only while the camera glides to rest.
    let frame = 0
    const tick = () => {
      frame = 0
      if (!ready || !lit) return
      const moving = controls.update()
      renderer.render(scene, camera)
      if (moving) invalidate()
    }
    const invalidate = () => {
      if (!frame) frame = requestAnimationFrame(tick)
    }
    controls.addEventListener('change', invalidate)

    /** The free part of the view (between the cards, above the bar), in pixels. */
    const free = () => {
      const w = el.clientWidth || 1
      const h = el.clientHeight || 1
      const left = Math.min(layout.left, w * 0.4)
      const right = Math.min(layout.right, w * 0.4)
      const bottom = Math.min(layout.bottom, h * 0.3)
      return { w, h, cx: left + (w - left - right) / 2, cy: (h - bottom) / 2, fw: w - left - right, fh: h - bottom }
    }

    const resize = () => {
      const { w, h, cx, cy } = free()
      renderer.setSize(w, h, false)
      camera.aspect = w / h
      // Shift the picture so the object sits in the middle of the free part.
      camera.setViewOffset(w, h, w / 2 - cx, h / 2 - cy, w, h)
      camera.updateProjectionMatrix()
      invalidate()
    }
    const ro = new ResizeObserver(resize)
    ro.observe(el)
    resize()

    // Shift-drag turns the environment and its key light instead of the camera; double-click resets the view.
    let turning: { x: number; id: number } | null = null
    const down = (e: PointerEvent) => {
      if (!e.shiftKey || e.button !== 0) return
      turning = { x: e.clientX, id: e.pointerId }
      controls.enabled = false
      el.setPointerCapture?.(e.pointerId)
      e.stopPropagation()
    }
    const move = (e: PointerEvent) => {
      if (!turning || e.pointerId !== turning.id) return
      drag.current(e.clientX - turning.x, el.clientWidth || 1)
      turning.x = e.clientX
    }
    const up = (e: PointerEvent) => {
      if (!turning || e.pointerId !== turning.id) return
      turning = null
      controls.enabled = true
    }
    const dblclick = () => frameView()
    // The keyboard (the view takes focus): arrows turn the camera, + and − zoom, Home resets.
    const onKey = (e: KeyboardEvent) => {
      if (e.altKey || e.ctrlKey || e.metaKey) return
      if (e.key === 'Home') {
        e.preventDefault()
        frameView()
        return
      }
      const step = Math.PI / 18
      const sph = new Spherical().setFromVector3(camera.position.clone().sub(controls.target))
      if (e.key === 'ArrowLeft') sph.theta -= step
      else if (e.key === 'ArrowRight') sph.theta += step
      else if (e.key === 'ArrowUp') sph.phi -= step / 2
      else if (e.key === 'ArrowDown') sph.phi += step / 2
      else if (e.key === '+' || e.key === '=') sph.radius /= 1.15
      else if (e.key === '-' || e.key === '_') sph.radius *= 1.15
      else return
      e.preventDefault()
      sph.phi = Math.min(Math.max(sph.phi, 0.05), controls.maxPolarAngle)
      sph.radius = Math.min(Math.max(sph.radius, controls.minDistance), controls.maxDistance)
      camera.position.setFromSpherical(sph).add(controls.target)
      controls.update()
      invalidate()
    }
    el.addEventListener('pointerdown', down, { capture: true })
    el.addEventListener('pointermove', move)
    el.addEventListener('pointerup', up)
    el.addEventListener('pointercancel', up)
    el.addEventListener('dblclick', dblclick)
    el.addEventListener('keydown', onKey)

    /** The camera at its starting place for the object: it fills the free part of the view, a little above. */
    const frameView = () => {
      const { shape, size } = view
      const bounds = SHAPE_BOUNDS[shape]
      const r = bounds.radius * size
      const target = new Vector3(0, bounds.centreY * size, 0)
      const { h, fw, fh } = free()
      const fit = (shape === 'plane' ? 0.5 : 0.4) * Math.min(fw, fh)
      const tan = Math.tan((camera.fov * Math.PI) / 360)
      const dist = Math.max(r * 1.4, (r * (h / 2)) / (tan * fit))
      camera.near = Math.max(0.005, r * 0.02)
      camera.far = dist * 60
      camera.position.copy(VIEW_DIRECTION[shape].clone().normalize().multiplyScalar(dist).add(target))
      controls.target.copy(target)
      // Never inside the object (a plane can be looked at closely, and panned).
      controls.minDistance = shape === 'plane' ? size * 0.12 : r * 1.15
      controls.maxDistance = dist * 4
      controls.enablePan = shape === 'plane'
      camera.updateProjectionMatrix()
      controls.update()
      invalidate()
    }

    /** The key light along the environment's (turned) key, its shadow covering the object and what it casts. */
    const placeKey = () => {
      if (!envState) return
      const k = keyLight(envState.id)
      const d = rotateY(k.direction, envState.rotation)
      const { shape, size } = view
      const bounds = SHAPE_BOUNDS[shape]
      const r = bounds.radius * size
      keyTarget.position.set(0, bounds.centreY * size, 0)
      key.position.set(d[0] * r * 4, bounds.centreY * size + d[1] * r * 4, d[2] * r * 4)
      key.color.setRGB(k.color[0], k.color[1], k.color[2])
      key.intensity = k.irradiance
      key.shadow.radius = k.softness
      const cam = key.shadow.camera
      cam.left = cam.bottom = -r * 4.5
      cam.right = cam.top = r * 4.5
      cam.near = r * 0.5
      cam.far = r * 10
      cam.updateProjectionMatrix()
      key.shadow.normalBias = size * 0.01
      catcherOpacity.value = k.shadow
      // No shadow of nothing: the ground shows once a material (and so the object) does.
      const ground = envState.ground && shape !== 'plane' && !!objectMaterial
      catcher.visible = contact.visible = ground
      catcher.scale.setScalar(r * 8)
      // A ball touches at a point, a cube and a block along their base.
      contact.scale.setScalar(size * (shape === 'sphere' ? 0.9 : 1.5))
      contact.position.y = size * 0.0008
      contactStrength.value = shape === 'sphere' ? 0.5 : 0.4
    }

    const api: Stage = {
      setMesh(shape, size) {
        let parts = geometries.get(shape)
        if (!parts) geometries.set(shape, (parts = shapeParts(shape)))
        object.clear()
        for (const g of parts) {
          const m = new Mesh(g, objectMaterial ?? undefined)
          m.castShadow = true
          // The ball shadows the block it sits in; a single convex shape needs no self-shadow.
          m.receiveShadow = shape === 'ball'
          object.add(m)
        }
        object.scale.setScalar(size)
        object.visible = !!objectMaterial
        view = { shape, size }
        placeKey()
        frameView()
      },
      setMaterial(m) {
        const first = !objectMaterial
        objectMaterial = m
        for (const c of object.children) (c as Mesh).material = m
        object.visible = true
        if (first) placeKey()
        invalidate()
      },
      setEnv(s) {
        if (!pmrem) return
        envState = s
        const built = envs.get(s.id)
        if (!built) {
          // Made off the first frame's path; the latest choice is shown when it's ready (the last one stays till then).
          if (making.has(s.id)) return
          making.add(s.id)
          void buildEnvironment(s.id, pmrem, () => !disposed)
            .then((b) => {
              making.delete(s.id)
              if (!b) return
              envs.set(s.id, b)
              if (envState?.id === s.id) api.setEnv(envState)
            })
            .catch((e) => {
              making.delete(s.id)
              console.warn('[drive-material] environment', s.id, e)
            })
          return
        }
        lit = true
        const turn = (s.rotation * Math.PI) / 180
        scene.environment = built.environment
        scene.environmentIntensity = 1
        scene.environmentRotation.set(0, turn, 0)
        scene.background = s.background ? built.background : null
        scene.backgroundBlurriness = s.blur
        scene.backgroundIntensity = 1
        scene.backgroundRotation.set(0, turn, 0)
        renderer.toneMappingExposure = exposureFor(s.id, s.ev)
        placeKey()
        invalidate()
      },
      setLayout(l) {
        const moved = l.left !== layout.left || l.right !== layout.right || l.bottom !== layout.bottom
        layout = l
        resize()
        if (moved) frameView()
      },
      reset() {
        frameView()
      },
    }
    // Calls before the renderer is ready wait for it.
    const queued =
      <A extends unknown[]>(f: (...a: A) => void) =>
      (...a: A) => {
        if (ready) f(...a)
        else pending.push(() => f(...a))
      }
    stage.current = { setMesh: queued(api.setMesh), setMaterial: queued(api.setMaterial), setEnv: queued(api.setEnv), setLayout: queued(api.setLayout), reset: queued(api.reset) }

    void (async () => {
      try {
        await renderer.init()
      } catch {
        if (!disposed) setPhase({ at: 'failed', message: 'This browser can’t show 3D (WebGPU and WebGL are off or unavailable).', code: 'browser.no_3d', retry: false })
        return
      }
      if (disposed) return
      pmrem = new PMREMGenerator(renderer)
      anisotropy.current = Math.max(1, Math.min(16, renderer.getMaxAnisotropy()))
      setBackend((renderer.backend as { isWebGPUBackend?: boolean }).isWebGPUBackend ? 'webgpu' : 'webgl2')
      ready = true
      for (const call of pending) call()
      pending = []
      invalidate()
    })()

    return () => {
      disposed = true
      cancelAnimationFrame(frame)
      ro.disconnect()
      el.removeEventListener('pointerdown', down, { capture: true })
      el.removeEventListener('pointermove', move)
      el.removeEventListener('pointerup', up)
      el.removeEventListener('pointercancel', up)
      el.removeEventListener('dblclick', dblclick)
      el.removeEventListener('keydown', onKey)
      controls.dispose()
      for (const e of envs.values()) e.dispose()
      for (const parts of geometries.values()) for (const g of parts) g.dispose()
      catcher.geometry.dispose()
      catcherMaterial.dispose()
      contact.geometry.dispose()
      contactMaterial.dispose()
      key.shadow.dispose()
      pmrem?.dispose()
      renderer.domElement.remove()
      renderer.dispose()
      stage.current = null
    }
  }, [])

  // The package's materials (its manifest; the probe read its zip directory). Keyed by the package's reader and probe,
  // which the caller keeps for the file: a re-render of the page reads nothing again.
  const { source, probe } = file
  useEffect(() => {
    const abort = new AbortController()
    setPhase({ at: 'loading', label: 'Reading the material…' })
    manifestProvider(source, probe, abort.signal)
      .then((p) => {
        if (abort.signal.aborted) return
        setProvider(p)
        setMaterialId(p.materials[0]!.id)
      })
      .catch((e) => {
        if (abort.signal.aborted) return
        console.warn('[drive-material] package', e)
        setPhase({ at: 'failed', message: failureMessage(e), code: (e as { code?: string }).code, retry: true })
      })
    return () => abort.abort()
  }, [source, probe, packageAttempt])

  // The chosen material at the chosen quality: the last one stays on screen until it's ready, and stays if it fails
  // (the failure shows over it, with Retry). The smallest tier comes first (quick to read), then it steps up to 1k by
  // itself unless the person picks a quality; a step up that fails stays on the smaller tier, with a note.
  useEffect(() => {
    if (!provider || !materialId) return
    // Aborted when this load is overtaken (another material, quality, retry or package) or the viewer closes: its
    // range reads stop, and whatever it made is freed (the provider's, or the slot's when it finishes anyway).
    const abort = new AbortController()
    // A step up: the same material is on screen at a smaller tier (another material that fails is an error).
    const stepUp = tier !== null && tier === budget.autoTier && !pickedTier.current && shownId.current === materialId
    setBuilding(true)
    setBuildError(null)
    if (!current.current) setPhase({ at: 'loading', label: 'Loading its textures…' })
    const m = provider.materials.find((x) => x.id === materialId)
    provider
      .build(materialId, tier, { signal: abort.signal, anisotropy: anisotropy.current, maxPixels: budget.maxPixels })
      .then((result) => {
        // Given up on: freed now, never shown. Else shown, and the one it replaces goes once the new one has drawn.
        if (!current.settle(result, !abort.signal.aborted)) return
        stage.current?.setMaterial(result.material)
        shownId.current = materialId
        setBuilt({ id: materialId, tier: result.tier !== undefined ? result.tier : tier, asked: tier, result })
        setStepUpFailed(false)
        setPhase({ at: 'ready' })
        const next = tier === null && !pickedTier.current && m ? stepUpTier(m.textures, qualityTiers(m), budget) : null
        if (next) setTier(next)
      })
      .catch((e) => {
        if (abort.signal.aborted) return
        console.warn('[drive-material] build', materialId, tier, e)
        setPhase({ at: 'ready' })
        if (stepUp && current.current) setStepUpFailed(true)
        else setBuildError({ name: m?.name ?? materialId, message: failureMessage(e), code: (e as { code?: string }).code })
      })
      .finally(() => !abort.signal.aborted && setBuilding(false))
    return () => abort.abort()
  }, [provider, materialId, tier, attempt, budget, current])

  useEffect(() => () => current.close(), [current])

  useEffect(() => stage.current?.setMesh(shape, size), [shape, size])
  useEffect(() => {
    const m = tileMetres(tile, size, tiling)
    if (!built) return
    built.result.setTileMetres(m.u, m.v)
    // Redraws with the new scale.
    stage.current?.setMaterial(built.result.material)
  }, [built, tile, size, tiling])
  useEffect(() => stage.current?.setEnv(env), [env])
  useEffect(() => stage.current?.setLayout({ left: info && material ? INFO_PX : 0, right: panel && material ? PANEL_PX : 0, bottom: BAR_PX }), [info, panel, material])

  const pickShape = (s: Shape) => {
    setShape(s)
    setSize(DEFAULT_SIZE[s])
  }
  const pickTier = (t: string) => {
    pickedTier.current = true
    setTier(t)
    // Picking the quality that failed tries it again.
    setAttempt((a) => a + 1)
  }
  const pickMaterial = (id: string) => {
    setMaterialId(id)
    setAttempt((a) => a + 1)
  }

  if (phase.at === 'failed') {
    return (
      <MaterialFailure
        message={phase.message}
        code={phase.code}
        downloadHref={file.downloadHref}
        onRetry={phase.retry ? () => setPackageAttempt((a) => a + 1) : undefined}
        onOpenAsModel={phase.code === 'browser.no_3d' ? undefined : onOpenAsModel}
      />
    )
  }

  const sizes = new Map([...(built?.result.sizes ?? new Map<string, { width: number; height: number }>()).entries()])
  const rows = material ? mapRows(material, sizes) : []
  const shownTier = built && material ? [...built.result.sizes.values()][0]?.tier ?? null : null
  const undrawn = [...(material?.unshown.map((u) => u.replace(/_/g, ' ')) ?? []), ...(built?.result.undrawn ?? [])]
  // The quality on screen (a failed or pending choice doesn't move the control until it's shown).
  const qualityShown = (built && !building ? built.tier : tier) ?? tiers[0] ?? ''

  return (
    <div className="viewer material-viewer" data-backend={backend ?? undefined}>
      <div
        ref={host}
        className="viewer-canvas"
        tabIndex={0}
        role="application"
        aria-roledescription="3D view"
        aria-label={`Material preview of ${material?.name ?? file.name}. Arrow keys turn it, plus and minus zoom, Home resets the view.`}
      />
      {phase.at === 'loading' && (
        <div className="viewer-progress" role="status">
          <Spinner size={18} />
          <span>{phase.label}</span>
        </div>
      )}
      {buildError && (
        <div className="material-error" role="alert">
          <Icon name="alert" size={16} />
          <p>
            <strong>Couldn’t load {buildError.name}.</strong> {buildError.message} {buildError.code && <code className="viewer-codes">{buildError.code}</code>}
          </p>
          <button type="button" className="btn btn-ghost btn-s" onClick={() => setAttempt((a) => a + 1)}>
            <Icon name="refresh" size={14} />
            <span>Retry</span>
          </button>
        </div>
      )}
      {material && info && (
        <section className="material-info" aria-label="Material details">
          <header>
            <strong>{material.name}</strong>
            <span className="material-badge" title="Drawn in the page from the package’s manifest, not by a full OpenPBR renderer">
              approximate
            </span>
          </header>
          <code className="material-id">{material.id}</code>
          <p className="material-shading">{provider?.shading(material)}</p>
          <dl className="material-maps">
            {rows.map((r) => (
              <div key={r.slot} className={r.present ? '' : 'is-absent'}>
                <dt>{r.label}</dt>
                <dd>{r.value}</dd>
              </div>
            ))}
            <div>
              <dt>Tile size</dt>
              <dd>{formatTile(tile) ?? 'none in the package'}</dd>
            </div>
          </dl>
          {undrawn.length > 0 && <p className="material-note">Not drawn: {undrawn.join(', ')}.</p>}
          {built && built.result.missing.length > 0 && (
            <p className="material-note is-warning">
              <Icon name="alert" size={13} /> {built.result.missing.join('; ')}.
            </p>
          )}
          {stepUpFailed && <p className="material-note">The {tierLabel(budget.autoTier ?? STEP_UP_TIER)} textures couldn’t be read: showing the smaller ones.</p>}
          {built?.result.capped && built.asked && (
            <p className="material-note">
              {tierLabel(built.asked)} is more texture than this device is given: showing {built.tier ? tierLabel(built.tier) : 'the smallest'}.
            </p>
          )}
          <p className="material-note">
            {backend === 'webgpu' ? 'WebGPU' : backend === 'webgl2' ? 'WebGL 2' : '…'} · {formatBytes(file.source.fetched)} downloaded · file {formatBytes(file.size)}
          </p>
        </section>
      )}
      {material && panel && (
        <section className="material-panel" aria-label="Preview controls">
          {provider && provider.materials.length > 1 && (
            <label className="material-field">
              <span>Material</span>
              <Select value={materialId ?? ''} onChange={(e) => pickMaterial(e.target.value)}>
                {provider.materials.map((m) => (
                  <option key={m.id} value={m.id}>
                    {m.name}
                  </option>
                ))}
              </Select>
            </label>
          )}
          <div className="material-field">
            <span>Shape</span>
            <Segmented label="Shape" value={shape} options={SHAPES} onChange={pickShape} />
          </div>
          <div className="material-field">
            <span>Size</span>
            <Segmented label="Size" value={String(size)} options={SIZES.map((s) => ({ value: String(s), label: `${s} m` }))} onChange={(v) => setSize(Number(v))} />
          </div>
          <div className="material-field">
            <span>Tiling</span>
            <Segmented
              label="Tiling"
              value={tile ? tiling : 'stretch'}
              options={[
                { value: 'real', label: 'Real size', disabled: !tile, title: tile ? `One tile is ${formatTile(tile)}` : 'The package has no tile size' },
                { value: 'stretch', label: 'Stretch once' },
              ]}
              onChange={(v) => setTiling(v as Tiling2)}
            />
          </div>
          {tiers.length > 1 && (
            <div className="material-field">
              <span>
                Quality {building && built && <Spinner size={12} />}
              </span>
              <Segmented label="Texture quality" value={qualityShown} options={tiers.map((t) => ({ value: t, label: tierLabel(t) }))} onChange={pickTier} />
            </div>
          )}
          <div className="material-field">
            <span>Light</span>
            <Segmented label="Lighting environment" value={env.id} options={ENVIRONMENTS.map((e) => ({ value: e.id, label: e.label }))} onChange={(id) => dispatchEnv({ type: 'select', id })} />
          </div>
          <label className="material-field">
            <span>
              Turn light <output>{Math.round(env.rotation)}°</output>
            </span>
            <input
              type="range"
              aria-label="Turn light"
              aria-valuetext={`${Math.round(env.rotation)} degrees`}
              min={0}
              max={360}
              step={1}
              value={env.rotation}
              onChange={(e) => dispatchEnv({ type: 'rotate', degrees: Number(e.target.value) })}
            />
          </label>
          <div className="material-field">
            <span>
              <span>Exposure</span>
              <span className="material-field-end">
                <output>{formatEv(env.ev)}</output>
                {env.ev !== 0 && (
                  <button type="button" className="material-reset" onClick={() => dispatchEnv({ type: 'exposure', ev: 0 })}>
                    Reset
                  </button>
                )}
              </span>
            </span>
            <input
              type="range"
              aria-label="Exposure"
              aria-valuetext={formatEv(env.ev)}
              min={-EV_RANGE}
              max={EV_RANGE}
              step={0.1}
              value={env.ev}
              onChange={(e) => dispatchEnv({ type: 'exposure', ev: Number(e.target.value) })}
            />
          </div>
          <div className="material-field">
            <Switch label="Ground shadow" checked={env.ground} onChange={(on) => dispatchEnv({ type: 'ground', on })} />
          </div>
          <div className="material-field">
            <Switch label="Show background" checked={env.background} onChange={(on) => dispatchEnv({ type: 'background', on })} />
          </div>
          <label className={`material-field ${env.background ? '' : 'is-disabled'}`}>
            <span>Background blur</span>
            <input
              type="range"
              aria-label="Background blur"
              min={0}
              max={1}
              step={0.05}
              value={env.blur}
              disabled={!env.background}
              onChange={(e) => dispatchEnv({ type: 'blur', value: Number(e.target.value) })}
            />
          </label>
        </section>
      )}
      {material && (
        <div className="viewer-bar">
          <span className="viewer-stats">
            {scaleNote(tile, shape, size, tile ? tiling : 'stretch')}
            {shownTier && ` · ${tierLabel(shownTier)} textures`}
          </span>
          <span className="viewer-hint">Drag or arrow keys to turn · Shift-drag to turn the light · scroll or +/− to zoom · double-click to reset</span>
          <IconButton icon="info" label="Material details" pressed={info} onClick={() => setInfo(!info)} />
          <IconButton icon="panel" label="Preview controls" pressed={panel} onClick={() => setPanel(!panel)} />
          <IconButton icon="refresh" label="Reset view" onClick={() => stage.current?.reset()} />
        </div>
      )}
    </div>
  )
}

/**
 * Nothing to show: the reason, Retry when reading again may help, the 3D viewer (Preview's path for any `.usdz`) and
 * the download. (Preview's error boundary draws the same card when the previewer itself breaks.)
 */
export function MaterialFailure(props: { message: string; code?: string; downloadHref?: string; onRetry?: () => void; onOpenAsModel?: () => void }) {
  return (
    <div className="viewer viewer-gate">
      <div className="viewer-picture">
        <div className="viewer-icon">
          <Icon name="cube" size={56} strokeWidth={1.25} />
        </div>
      </div>
      <div className="viewer-gate-card" role="alert">
        <Icon name="alert" size={18} />
        <p>
          <strong>Can’t preview this material.</strong> {props.message} {props.code && <code className="viewer-codes">{props.code}</code>}
        </p>
        <div className="material-actions">
          {props.onRetry && (
            <button type="button" className="btn btn-ghost btn-s" onClick={props.onRetry}>
              <Icon name="refresh" size={15} />
              <span>Retry</span>
            </button>
          )}
          {props.onOpenAsModel && (
            <button type="button" className="btn btn-ghost btn-s" onClick={props.onOpenAsModel}>
              <Icon name="cube" size={15} />
              <span>Open in the 3D viewer</span>
            </button>
          )}
          {props.downloadHref && (
            <a className="btn btn-ghost btn-s" href={props.downloadHref} download>
              <Icon name="download" size={15} />
              <span>Download</span>
            </a>
          )}
        </div>
      </div>
    </div>
  )
}

/** "0 EV", "+0.5 EV", "−1 EV" */
function formatEv(ev: number): string {
  if (ev === 0) return '0 EV'
  return `${ev > 0 ? '+' : '−'}${Math.abs(ev)} EV`
}

function failureMessage(e: unknown): string {
  const msg = e instanceof Error ? e.message : String(e)
  return (e as { code?: unknown })?.code ? msg : `Something went wrong reading it (${msg.slice(0, 120)}).`
}
