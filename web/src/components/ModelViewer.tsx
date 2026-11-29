// The 3D viewer. glTF/GLB opens as it is; USD and Revit open natively in the
// page with rosetta (its wasm in a Web Worker, lib/rosettaHost.ts), streamed
// into three as it's read, with referenced files fetched from the drive with
// this person's access. The worker's GLB copy (its `model` derivative) is only
// a fallback for when the native open fails, and the bar says so and why.
// Materials rosetta read with an MDL shader record are then compiled in the
// page by mdl-web and swapped in as they're ready (lib/mdlLive.ts). Drawn with
// three's WebGPURenderer (its WebGL 2 backend where WebGPU is missing), which
// MDL's TSL materials need. Loaded on demand: three.js and
// rosetta only ship to people who open a model.
// lib/viewer.ts decides what this device may open.

import { useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import {
  AnimationMixer,
  BatchedMesh,
  Box3,
  Color,
  Mesh,
  NeutralToneMapping,
  PerspectiveCamera,
  PMREMGenerator,
  Quaternion,
  Scene,
  SRGBColorSpace,
  Timer,
  Vector3,
  WebGPURenderer,
  type BufferGeometry,
  type Material,
  type Object3D,
  type Texture,
} from 'three/webgpu'
import { OrbitControls } from 'three/examples/jsm/controls/OrbitControls.js'
import { RoomEnvironment } from 'three/examples/jsm/environments/RoomEnvironment.js'
import { DRACOLoader } from 'three/examples/jsm/loaders/DRACOLoader.js'
import { GLTFLoader, type GLTF } from 'three/examples/jsm/loaders/GLTFLoader.js'
import { MeshoptDecoder } from 'three/examples/jsm/libs/meshopt_decoder.module.js'
import { SceneAdapter } from 'rosetta-three'
import type { MdlShaderRecord, Scene as RosettaScene, SceneProgress, SourceResolverSpec, UsdSceneControls } from '../../vendor/rosetta/js/src/index.js'
import { pathtraceDeviceLimits } from '@mdl-web/three/pathtrace/limits'
import { mdlUndecodable } from '../lib/mdl'
import { AS_AUTHORED, compositionKey, compositionOptions, layerEntries, primTree, type Composition, type LayerEntry, type PrimTree } from '../lib/sceneTree'
import { liveMdl, type LiveMdlReport } from '../lib/mdlLive'
import { batchedTriangles } from '../lib/batched'
import type { Tracer } from '../lib/pathtrace'
import { loadRosettaHost, loadRosettaWorkerClient } from '../lib/rosettaLoad'
import {
  IN_PAGE_CONVERT,
  NATIVE_DETAIL,
  convertAfterRefusal,
  coverageOf,
  nativeFailure,
  nativeLimits,
  nativeSupport,
  missingLayers,
  notLoaded,
  requestPath,
  SCENE_FETCHES,
  sceneFetcher,
  sceneResolver,
  streamUnsupported,
  unboundMaterialFor,
  unresolved,
  type NativeFailure,
  type ResolveLog,
  type SceneFiles,
} from '../lib/rosettaHost'
import { domeTexture, readDome, rootLights, rootLightsGate, useKitToneMapping } from '../lib/stageLights'
import { TARGET_SPP, addRunDiagnostic, firstViewOf, formatCount, formatMB, rangedRoot, recordViewerRun, viewerBudget, viewerPlan, type ViewerBudget, type ViewerPlan, type ViewerRun } from '../lib/viewer'
import { Icon } from './Icon'
import { ScenePanel, type SceneTab } from './ScenePanel'
import { Button, IconButton, Spinner } from './ui'

/** A USD or Revit file rosetta reads in the page. */
export interface NativeSource {
  /** A URL the browser can fetch the file itself from (CORS-readable). */
  url: (signal: AbortSignal) => Promise<string>
  /** Its path in rosetta's files namespace (its drive path), or null to open it alone. */
  sourcePath: (signal: AbortSignal) => Promise<string | null>
  /** The drive, for files it refers to. Absent: they're reported missing. */
  files?: (signal: AbortSignal) => Promise<SceneFiles>
  /** Sent with the file's own fetch. */
  headers?: Record<string, string>
  /**
   * A USD root over this device's whole-file budget can be read in ranges: its URL (one that answers Range) and the
   * URL space for what it refers to (rosetta's sourceResolver), or null where there's none.
   */
  ranged?: (signal: AbortSignal) => Promise<{ rootUrl: string; sourceResolver: SourceResolverSpec } | null>
}

export interface ModelSource {
  name: string
  /** Bytes the viewer will fetch first (the file; for native files, before what it refers to). */
  bytes: number
  /** The worker's triangle count, when it has one: refuses before fetching. */
  triangles?: number | null
  /**
   * A glTF the browser can fetch (CORS-readable): the file itself, or for a
   * native file the worker's GLB copy, used only when the native open fails.
   * Resolves to null when there's no copy.
   */
  resolve?: (signal: AbortSignal) => Promise<string | null>
  /** Opened natively first. */
  native?: NativeSource
  /** The glTF above stands in for a native read that wasn't tried (over budget, unreadable): the bar says why. */
  notice?: NativeFailure
  /** Already on this machine (a dropped file): nothing to download, so a big one opens without asking first. */
  local?: boolean
  downloadHref?: string
}

type Phase =
  | { at: 'plan'; plan: ViewerPlan }
  | { at: 'loading'; loaded: number; total: number; label?: string }
  | { at: 'ready'; triangles: number; meshes: number; streaming?: boolean }
  | { at: 'failed'; message: string }

/** Render is offered this long after the scene is in even if MDL hasn't settled (it re-snapshots when MDL does). */
const RENDER_SETTLE_MS = 20_000

/** USD stages, which may carry their own lights (Revit doesn't). */
const USD_FILE = /\.(usd|usda|usdc|usdz)$/i

/** Materials a run lists for the Contents view. */
const MATERIALS_LISTED = 500

/** Draco's decoder is served from our own origin (vite.config.ts, threeDecoders). */
const DRACO_PATH = '/vendor/draco/'

/** `picture` is the file's thumbnail (or the worker's preview), shown until the model opens; null for none. */
/** `onRun`: what this opening found (how it opened, why not, materials, files), as it's known; for the Contents view. */
/**
 * The GPU's own buffer limits (mdl-web's pathtraceDeviceLimits: the adapter's, capped at 2 GiB), for three's device
 * request; left empty without WebGPU (three's WebGL 2 backend) or an adapter.
 */
async function fillDeviceLimits(limits: Record<string, number>): Promise<void> {
  const gpu = (navigator as { gpu?: { requestAdapter(o?: { powerPreference?: string }): Promise<{ limits: { maxBufferSize: number; maxStorageBufferBindingSize: number } } | null> } }).gpu
  const adapter = await gpu?.requestAdapter({ powerPreference: 'high-performance' }).catch(() => null)
  if (adapter) Object.assign(limits, pathtraceDeviceLimits(adapter))
}

export default function ModelViewer({ model, picture, onRun }: { model: ModelSource; picture: ReactNode | null; onRun?: (run: ViewerRun) => void }) {
  const budget = useMemo(() => viewerBudget(), [])
  const initial = useMemo(
    () => viewerPlan(model.bytes, model.triangles, budget, !!model.native?.ranged && rangedRoot(model.name, model.bytes, budget)),
    [model.bytes, model.triangles, model.name, model.native, budget],
  )
  const [phase, setPhase] = useState<Phase>({ at: 'plan', plan: initial })
  const [opened, setOpened] = useState(initial.mode === 'auto' || (initial.mode === 'ask' && !!model.local))
  // The scene panel's composition choices: a change reopens the stage through rosetta, keeping the camera where it was.
  const [composition, setComposition] = useState<Composition>(AS_AUTHORED)
  const view = useRef<{ position: Vector3; target: Vector3 } | null>(null)
  const [panel, setPanel] = useState(false)
  const [tab, setTab] = useState<SceneTab>('prims')
  const recompose = (c: Composition) => {
    setPhase({ at: 'loading', loaded: 0, total: 0, label: 'Recomposing the stage…' })
    setComposition(c)
  }

  if (!opened || phase.at === 'failed') {
    const plan = phase.at === 'plan' ? phase.plan : null
    return (
      <div className="viewer viewer-gate">
        <div className="viewer-picture">
          {picture ?? (
            <div className="viewer-icon">
              <Icon name="cube" size={56} strokeWidth={1.25} />
            </div>
          )}
        </div>
        <div className="viewer-gate-card" role="status">
          {phase.at === 'failed' ? (
            <>
              <Icon name="alert" size={18} />
              <p>{phase.message}</p>
              {composition !== AS_AUTHORED && (
                <Button variant="primary" size="s" icon="refresh" onClick={() => recompose(AS_AUTHORED)}>
                  Open as authored
                </Button>
              )}
            </>
          ) : plan?.mode === 'too_large' ? (
            <>
              <Icon name="cube" size={18} />
              <p>
                <strong>Too big to open in the browser.</strong> {model.notice ? `${model.notice.message} Its converted copy is too big too: ` : ''}
                {plan.reason} Download it to open in a 3D app.{' '}
                <code className="viewer-codes">{[model.notice?.code, 'viewer.glb_budget'].filter(Boolean).join(' · ')}</code>
              </p>
            </>
          ) : (
            <>
              <Icon name="cube" size={18} />
              <p>
                <strong>{formatMB(model.bytes)} 3D model.</strong> Opening it downloads the whole file.
              </p>
              <Button variant="primary" size="s" icon="cube" onClick={() => setOpened(true)}>
                View in 3D
              </Button>
            </>
          )}
          {model.downloadHref && (
            <a className="btn btn-ghost btn-s" href={model.downloadHref} download>
              <Icon name="download" size={15} />
              <span>Download</span>
            </a>
          )}
        </div>
      </div>
    )
  }
  return (
    <Stage
      key={compositionKey(composition)}
      model={model}
      budget={budget}
      phase={phase}
      setPhase={setPhase}
      onRun={onRun}
      composition={composition}
      onCompose={recompose}
      view={view}
      panel={panel}
      setPanel={setPanel}
      tab={tab}
      setTab={setTab}
    />
  )
}

function Stage({
  model,
  budget,
  phase,
  setPhase,
  onRun,
  composition,
  onCompose,
  view,
  panel,
  setPanel,
  tab,
  setTab,
}: {
  model: ModelSource
  budget: ViewerBudget
  phase: Phase
  setPhase: (p: Phase) => void
  onRun?: (run: ViewerRun) => void
  /** The stage's composition choices (variants, muted sublayers, unloaded payloads). */
  composition: Composition
  onCompose: (c: Composition) => void
  /** The camera as the person left it before a recompose (the new stage keeps it). */
  view: { current: { position: Vector3; target: Vector3 } | null }
  panel: boolean
  setPanel: (on: boolean) => void
  tab: SceneTab
  setTab: (t: SceneTab) => void
}) {
  const host = useRef<HTMLDivElement>(null)
  const api = useRef<{ reset: () => void; wireframe: (on: boolean) => void; render: (on: boolean) => void; hide: (ids: ReadonlySet<string>) => void } | null>(null)
  const [wire, setWire] = useState(false)
  const [fallback, setFallback] = useState<NativeFailure | null>(model.notice ?? null)
  /** Some of a Revit project's elements aren't shown (rosetta's coverage). */
  const [partial, setPartial] = useState<string | null>(null)
  /** Referenced files the open went without, and why (verbatim refusals where there are any). */
  const [missing, setMissing] = useState<{ path: string; reason: string }[]>([])
  /** The scene panel: the streamed scene's prim tree, what the person hid, and whether the panel is open. */
  const [prims, setPrims] = useState<PrimTree | null>(null)
  const [hidden, setHidden] = useState<ReadonlySet<string>>(new Set())
  const [layers, setLayers] = useState<LayerEntry[]>([])
  /** rosetta's scene controls for a USD stage: variant sets, sublayers, payloads. */
  const [controls, setControls] = useState<UsdSceneControls | null>(null)
  // What the person hid, applied to the scene (and a new Render snapshot).
  useEffect(() => api.current?.hide(hidden), [hidden])
  const [mdl, setMdl] = useState<{ done: number; total: number; settled: boolean } | null>(null)
  const [webgpu, setWebgpu] = useState(false)
  /** Everything is in and its materials settled: Render snapshots the scene, so not before. */
  const [settled, setSettled] = useState(false)
  /** Render mode: path traced while the camera is still. */
  const [trace, setTrace] = useState<{ at: 'starting' | 'sampling' | 'done' | 'moving' | 'failed'; spp: number; reason?: string } | null>(null)
  const maxTriangles = budget.maxTriangles

  useEffect(() => {
    const el = host.current
    if (!el) return
    const abort = new AbortController()
    setPrims(null)
    setLayers([])
    // WebGPU where the browser has it, else three's WebGL 2 backend (same materials, TSL included).
    // The device's limits are filled in before init (three reads this object then): Render's buffers may need more
    // than WebGPU's defaults (a Flight-sized scene's geometry is 568 MB; the default is 256 MiB).
    const deviceLimits: Record<string, number> = {}
    let renderer: WebGPURenderer
    try {
      renderer = new WebGPURenderer({ antialias: true, alpha: true, powerPreference: 'high-performance', requiredLimits: deviceLimits })
    } catch {
      setPhase({ at: 'failed', message: 'This browser can’t show 3D (WebGPU and WebGL are off or unavailable).' })
      return
    }
    renderer.setPixelRatio(Math.min(window.devicePixelRatio || 1, 2))
    renderer.outputColorSpace = SRGBColorSpace
    renderer.toneMapping = NeutralToneMapping
    el.appendChild(renderer.domElement)

    const scene = new Scene()
    const pmrem = new PMREMGenerator(renderer)
    const room = new RoomEnvironment()
    const camera = new PerspectiveCamera(40, 1, 0.01, 1000)
    const controls = new OrbitControls(camera, renderer.domElement)
    controls.enableDamping = true
    controls.dampingFactor = 0.12
    const timer = new Timer()
    let mixer: AnimationMixer | null = null
    let root: Object3D | null = null
    let adapter: SceneAdapter | null = null
    // The prims the person hid, as applied to the adapter (rosetta-three's setNodeVisible, subtrees with them).
    let applied: ReadonlySet<string> = new Set()
    let stopMdl: (() => void) | null = null
    // Render mode: the tracer owns the renderer except while the person moves the camera.
    let tracer: Tracer | null = null
    let tracing = false
    let handedBack = false
    let dragging = false
    let traceGen = 0
    let home: { position: Vector3; target: Vector3 } | null = null
    // Once the person moves the camera, a model still streaming in doesn't take it back. A recomposed stage keeps
    // the camera the person left.
    const kept = view.current
    let touched = kept !== null
    // The stage's own DomeLight is the environment (lightStage), not the room; Render's background then is the
    // scene's (null: the dome itself) instead of the page colour.
    let domeLit = false
    let domeBackground: Color | null = null

    const started = performance.now()
    const run: ViewerRun = { name: model.name, path: model.native ? 'native' : model.notice ? 'fallback' : 'gltf', startedAt: Date.now(), failure: model.notice }
    let painted = false

    // Draw only while something moves: a still model costs nothing. invalidate is
    // the only scheduler: controls.update() emits 'change' while it moves, which
    // would otherwise queue a second tick per frame and double the renders each frame.
    let frame = 0
    /** A streamed group grew since the last frame: frame it again on the next tick (unless the person moved). */
    let refit: Object3D | null = null
    let ready = false
    const tick = () => {
      frame = 0
      if (!ready) return
      if (refit) {
        if (!touched) frameModel(refit)
        refit = null
      }
      const moving = controls.update()
      if (tracing) {
        // The tracer has the renderer until it hands it back; once the camera settles, it converges again.
        if (handedBack) renderer.render(scene, camera)
        if (moving || dragging) invalidate()
        else if (handedBack) converge()
        return
      }
      timer.update()
      if (mixer) mixer.update(timer.getDelta())
      renderer.render(scene, camera)
      run.frames = (run.frames ?? 0) + 1
      if (root && !painted) {
        painted = true
        run.firstPaintMs = Math.round(performance.now() - started)
      }
      if (moving || mixer) invalidate()
    }
    const invalidate = () => {
      if (!frame) frame = requestAnimationFrame(tick)
    }
    controls.addEventListener('change', invalidate)
    controls.addEventListener('start', () => {
      touched = true
      dragging = true
      if (tracing && tracer && !handedBack) {
        const gen = ++traceGen
        setTrace((t) => t && { ...t, at: 'moving' })
        void tracer.pause().then(() => {
          if (gen !== traceGen) return
          handedBack = true
          invalidate()
        })
      }
      invalidate()
    })
    controls.addEventListener('end', () => ((dragging = false), invalidate()))

    const converge = () => {
      if (!tracer) return
      handedBack = false
      const gen = ++traceGen
      setTrace({ at: 'sampling', spp: 0 })
      const t0 = performance.now()
      tracer
        .converge(camera, (spp) => gen === traceGen && setTrace({ at: 'sampling', spp }))
        .then((spp) => {
          if (gen !== traceGen || spp === null) return
          setTrace({ at: 'done', spp })
          run.render = { ...run.render!, spp, convergeMs: Math.round(performance.now() - t0) }
        })
        .catch(() => gen === traceGen && setTrace({ at: 'failed', spp: 0 }))
    }
    const setRender = async (on: boolean) => {
      const gen = ++traceGen
      if (!on) {
        tracing = false
        const t = tracer
        tracer = null
        setTrace(null)
        if (t) {
          await t.pause().catch(() => null)
          t.dispose()
        }
        handedBack = false
        invalidate()
        return
      }
      if (tracing || !root) return
      tracing = true
      handedBack = false
      setTrace({ at: 'starting', spp: 0 })
      try {
        const { startTracer } = await import('../lib/pathtrace')
        const sheet = getComputedStyle(el).getPropertyValue('--sheet').trim()
        const t = await startTracer(renderer, scene, domeLit ? null : room, domeLit ? domeBackground : new Color(sheet || '#f7f7f5'), camera, budget.maxAtlasBytes, domeLit)
        if (gen !== traceGen || abort.signal.aborted) return t.dispose()
        tracer = t
        run.render = { setupMs: t.setupMs, diagnostics: t.diagnostics, messages: t.messages, stats: t.stats }
        converge()
      } catch (e) {
        tracing = false
        // The scene needs a bigger GPU buffer than this device gives (mdl-web's preflight): say so, not "not available".
        const limit = e as { code?: unknown; buffer?: string; size?: number; limit?: number }
        const tooBig = limit?.code === 'pathtrace.buffer_limit'
        console.warn('[drive-viewer] Render failed', model.name, e)
        if (gen === traceGen) setTrace({ at: 'failed', spp: 0, ...(tooBig ? { reason: 'Render needs more GPU memory than this device allows' } : {}) })
        run.render = {
          setupMs: -1,
          diagnostics: tooBig ? { [`pathtrace.buffer_limit:${limit.buffer}:${limit.size}>${limit.limit}`]: 1 } : { [`render.failed:${e instanceof Error ? e.message.slice(0, 60) : 'error'}`]: 1 },
        }
        invalidate()
      }
    }

    const resize = () => {
      const w = el.clientWidth || 1
      const h = el.clientHeight || 1
      renderer.setSize(w, h, false)
      camera.aspect = w / h
      camera.updateProjectionMatrix()
      invalidate()
    }
    const ro = new ResizeObserver(resize)
    ro.observe(el)
    resize()

    const frameModel = (obj: Object3D) => {
      // A streamed scene carries its bounds (source units, cumulative): place them with the group's own
      // unit and up-axis transform rather than walking every node. Anything else is measured.
      const bounds = (obj.userData.scene as { bounds?: { min: number[]; max: number[] } | null } | undefined)?.bounds
      let box: Box3
      if (bounds) {
        obj.updateMatrixWorld(false)
        box = new Box3(new Vector3().fromArray(bounds.min), new Vector3().fromArray(bounds.max)).applyMatrix4(obj.matrixWorld)
      } else {
        obj.updateMatrixWorld(true)
        box = new Box3().setFromObject(obj)
      }
      if (box.isEmpty()) return
      const size = box.getSize(new Vector3())
      const center = box.getCenter(new Vector3())
      const radius = Math.max(size.length() / 2, 1e-3)
      const dist = radius / Math.sin((camera.fov * Math.PI) / 360)
      camera.near = dist / 200
      camera.far = dist * 50
      camera.updateProjectionMatrix()
      camera.position.copy(center).add(new Vector3(1, 0.65, 1).normalize().multiplyScalar(dist * 1.05))
      controls.target.copy(center)
      controls.maxDistance = dist * 10
      home = { position: camera.position.clone(), target: center.clone() }
      controls.update()
      invalidate()
    }

    // For measurements (window.__driveViewer.orbit): turn the camera for `ms` and return the realtime fps.
    const orbit = (ms: number) =>
      new Promise<number>((done) => {
        const f0 = run.frames ?? 0
        const t0 = performance.now()
        controls.autoRotate = true
        controls.autoRotateSpeed = 30
        const spin = () => {
          if (performance.now() - t0 < ms && !abort.signal.aborted) {
            invalidate()
            requestAnimationFrame(spin)
            return
          }
          controls.autoRotate = false
          done(Math.round((((run.frames ?? 0) - f0) / ((performance.now() - t0) / 1000)) * 10) / 10)
        }
        spin()
      })
    const page = window as unknown as { __driveViewer?: { runs: ViewerRun[]; orbit?: typeof orbit } }
    ;(page.__driveViewer ??= { runs: [] }).orbit = orbit

    api.current = {
      reset: () => {
        if (!home) return
        camera.position.copy(home.position)
        controls.target.copy(home.target)
        controls.update()
        invalidate()
      },
      render: (on) => void setRender(on),
      hide: (ids) => {
        if (!adapter) return
        const a = adapter
        const set = (id: string, visible: boolean) => {
          try {
            a.setNodeVisible(id, visible)
          } catch {
            // A node this stream doesn't have (adapter.node_unknown): nothing to change.
          }
        }
        for (const id of applied) if (!ids.has(id)) set(id, true)
        for (const id of ids) if (!applied.has(id)) set(id, false)
        applied = new Set(ids)
        invalidate()
        // Render traces a snapshot: take a new one without them.
        if (tracing) void setRender(false).then(() => setRender(true))
      },
      wireframe: (on) => {
        root?.traverse((o) => {
          if (o instanceof Mesh) for (const m of materials(o)) if ('wireframe' in m) (m as Material & { wireframe: boolean }).wireframe = on
        })
        invalidate()
      },
    }

    const draco = new DRACOLoader().setDecoderPath(DRACO_PATH)
    const loader = new GLTFLoader().setDRACOLoader(draco).setMeshoptDecoder(MeshoptDecoder)

    /** The glTF: the file itself, or the worker's copy. */
    const openGltf = async (url: string) => {
      setPhase({ at: 'loading', loaded: 0, total: 0 })
      const buf = await fetchWithProgress(url, abort.signal, (loaded, total) => setPhase({ at: 'loading', loaded, total }))
      await showGltf(buf)
    }
    /** `native`: rosetta's in-page conversion, whose over-budget result is a native failure (the worker copy may fit). */
    const showGltf = async (buf: ArrayBuffer, native = false) => {
      const gltf = await new Promise<GLTF>((ok, fail) => loader.parse(buf, '', ok, fail))
      if (abort.signal.aborted) return dispose(gltf.scene)
      const stats = count(gltf.scene)
      if (stats.triangles > maxTriangles) {
        dispose(gltf.scene)
        if (native) throw { stage: 'budget', code: 'viewer.triangles', message: `It has ${formatCount(stats.triangles)} triangles; this device shows up to ${formatCount(maxTriangles)}.` } satisfies NativeFailure
        run.path = 'failed'
        run.failure = { stage: 'budget', code: 'viewer.triangles', message: `${stats.triangles} triangles` }
        setPhase({ at: 'failed', message: `It has ${formatCount(stats.triangles)} triangles; this device shows up to ${formatCount(maxTriangles)}. Download it to open in a 3D app.` })
        return
      }
      root = gltf.scene
      scene.add(root)
      if (gltf.animations.length) {
        mixer = new AnimationMixer(root)
        mixer.clipAction(gltf.animations[0]!).play()
      }
      frameModel(root)
      setPhase({ at: 'ready', ...stats })
      setSettled(true)
      const seen = new Set<string>()
      gltf.scene.traverse((o) => {
        if (o instanceof Mesh) for (const m of materials(o)) if (m.name) seen.add(m.name)
      })
      run.materials = [...seen].slice(0, MATERIALS_LISTED).map((name) => ({ name }))
      run.completeMs = Math.round(performance.now() - started)
      run.triangles = stats.triangles
    }

    /** USD and Revit, natively: rosetta in a Web Worker, streamed into three. Throws a NativeFailure. */
    const openNative = async (native: NativeSource) => {
      const unsupported = nativeSupport()
      if (unsupported) throw unsupported
      setPhase({ at: 'loading', loaded: 0, total: model.bytes, label: 'Starting the 3D reader…' })
      const [hostModule, url, sourcePath, given] = await Promise.all([
        loadRosettaHost().catch((e) => Promise.reject(nativeFailure('load', e))),
        native.url(abort.signal),
        native.sourcePath(abort.signal).catch(() => null),
        native.files ? native.files(abort.signal).catch((): SceneFiles | null => null) : null,
      ])
      // Opened on its own (no place in a namespace): relative references have nowhere to resolve.
      const files: SceneFiles | null = given && (sourcePath ? given : {})
      // Over the whole-file budget: rosetta reads the root and what it refers to in ranges (its working set), never
      // fetching the root whole. Everything else is fetched whole, as before.
      const ranged = native.ranged && rangedRoot(model.name, model.bytes, budget) ? await native.ranged(abort.signal).catch(() => null) : null
      if (rangedRoot(model.name, model.bytes, budget) && !ranged) {
        throw { stage: 'budget', code: 'viewer.source_bytes', message: `It’s ${formatMB(model.bytes)}; this device opens models up to ${formatMB(budget.maxBytes)}.` } satisfies NativeFailure
      }
      // Held only until rosetta has it: its worker gets a copy (the open), or the buffer itself (the conversion).
      let bytes: ArrayBuffer | null = ranged ? null : await fetchWithProgress(url, abort.signal, (loaded, total) => setPhase({ at: 'loading', loaded, total: total || model.bytes }), native.headers)
      run.source = ranged ? { mode: 'ranged', bytes: 0 } : { mode: 'whole', bytes: bytes!.byteLength, rootBytes: bytes!.byteLength }
      // A refusal while pulling chunks (after the open let go of the bytes) converts the file fetched again.
      const refetch = () => fetchWithProgress(url, abort.signal, () => {}, native.headers)
      const resolved: ResolveLog[] = []
      run.resolved = resolved
      // One fetcher for the open: rosetta and the MDL compiler share its cache, and it reads layers ahead.
      // Read-ahead stays within the bytes this device opens at all.
      const fetcher = files ? sceneFetcher(files, abort.signal, { maxBytes: budget.maxBytes }) : null
      if (fetcher) run.prefetch = fetcher.stats
      const resolve = files ? sceneResolver(files, abort.signal, (e) => resolved.push(e), fetcher!) : async () => null
      // USD: the stage's own dome, asked of its root layer alongside the stream (the room until then), if it's small
      // enough to open twice.
      if (USD_FILE.test(model.name)) {
        const gate = rootLightsGate(bytes?.byteLength ?? model.bytes, budget.maxLightQueryBytes)
        if (gate.query && bytes) void lightStage(new Uint8Array(bytes), sourcePath ?? model.name, fetcher && ((p) => fetcher.resolve(p)))
        else if (!gate.query) run.lighting = { source: 'room', reason: gate.reason }
      }
      // Bytes the ranged reader has read so far (rosetta's working-set counters).
      let rangedRead = 0
      let rosetta: RosettaScene
      try {
        rosetta = await hostModule.openScene(ranged ? ranged.rootUrl : new Uint8Array(bytes!), {
          name: model.name,
          ...(sourcePath ? { sourcePath } : {}),
          ...(ranged ? { sourceResolver: ranged.sourceResolver, budgetModel: 'workingSet' as const } : {}),
          ...compositionOptions(composition),
          resolve,
          resolveConcurrency: SCENE_FETCHES,
          allowPartial: true,
          detail: NATIVE_DETAIL,
          limits: nativeLimits(budget),
          signal: abort.signal,
          onProgress: (p: SceneProgress) => {
            run.peakWasmBytes = Math.max(run.peakWasmBytes ?? 0, p.wasmMemoryBytes ?? 0)
            ;(run.phases ??= {})[p.phase] ??= Math.round(performance.now() - started)
            rangedRead = Math.max(rangedRead, p.readUsage?.sourceBytesRead ?? 0)
            if (p.phase === 'dependency') setPhase({ at: 'loading', loaded: 0, total: 0, label: `Reading ${p.path ? lastSegment(p.path) : 'a referenced file'}…` })
            else if (p.phase === 'opening') setPhase({ at: 'loading', loaded: 0, total: 0, label: 'Reading the model…' })
          },
        })
      } catch (e) {
        if (abort.signal.aborted) throw e
        const failure = nativeFailure('open', e)
        // A format the stream refuses: rosetta converts it in the page instead (whole files only).
        if (streamUnsupported(failure) && bytes) return openConverted(bytes)
        throw failure
      } finally {
        // Composed (or not): read-ahead stops and what rosetta never took is dropped.
        fetcher?.finish()
      }
      bytes = null
      setMissing(unresolved(resolved))
      run.openMs = Math.round(performance.now() - started)
      run.nativeMode = 'stream'
      const a = new SceneAdapter({
        // An unbound USD surface looks like Hydra's fallback (UsdPreviewSurface: metallic 0, roughness 0.5),
        // not glTF's metal default (Kitchen_set's displayOpacity bottles read as opaque metal); Revit keeps glTF's.
        unboundMaterial: unboundMaterialFor(model.name),
        // A material live MDL replaces (it has an MDL record) skips rosetta's textures: MDL fetches its own. Unless
        // they're in a format MDL can't decode: then rosetta's textured material stays (lib/mdlLive.ts).
        textureFilter: (m) => !m.mdlRecord || mdlUndecodable(m.mdlRecord as MdlShaderRecord).length > 0,
        onRenderable: (group) => {
          if (!root) {
            root = group
            setPhase({ at: 'ready', ...count(group), streaming: true })
          }
          // Refit at most once per frame (the tick does it): a stream calls back per batch, thousands of times.
          refit = group
          invalidate()
        },
        onDiagnostic: (d) => addRunDiagnostic(run, { from: 'adapter', code: d.code, severity: d.severity, message: d.message }),
      })
      adapter = a
      run.diagnostics = []
      run.diagnosticCounts = {}
      scene.add(a.group)
      try {
        // Back as soon as the stream ends (geometry and materials in place): rosetta's textures start then and keep
        // loading (a.texturesReady) while live MDL starts.
        await a.consume(rosetta, { signal: abort.signal, textures: 'background' })
      } catch (e) {
        if (abort.signal.aborted) throw e
        const failure = nativeFailure('stream', e)
        // Refused as it started pulling, before anything was drawn: the in-page conversion, as at open.
        if (convertAfterRefusal(failure, root !== null) && !ranged) {
          a.dispose()
          adapter = null
          return openConverted(await refetch())
        }
        throw failure
      }
      // The stream's own notes (each with the prim or layer it's about), and how much of the scene it drew.
      for (const d of (a.summary?.diagnostics as { code: string; severity?: string; message?: string; path?: string }[] | undefined) ?? []) {
        addRunDiagnostic(run, { from: 'stream', code: d.code, severity: d.severity, message: d.message, path: d.path })
      }
      run.firstView = firstViewOf(a.summary)
      setPrims(primTree([...a.nodes.values()].map((g) => g.userData as { id: string; path?: string; name?: string; parent?: string | null; visible?: boolean; authoredVisible?: boolean; purpose?: string })))
      setHidden(new Set())
      applied = new Set()
      // Bytes read: the ranged reader's own count, plus whatever came through resolve (both modes).
      const resolvedBytes = resolved.reduce((n, r) => n + (r.outcome === 'file' ? (r.bytes ?? 0) : 0), 0)
      if (ranged) {
        const usage = await Promise.resolve(rosetta.memoryUsage()).catch(() => null)
        run.source = { mode: 'ranged', bytes: Math.max(rangedRead, usage?.readUsage?.sourceBytesRead ?? 0) + resolvedBytes }
      } else if (run.source) run.source.bytes = (run.source.rootBytes ?? 0) + resolvedBytes
      // Layers missing or unreadable to the end draw without them (rosetta's coverage.missing): the bar lists them
      // beside what the page couldn't fetch.
      const without = notLoaded(resolved, missingLayers(a.summary))
      setMissing(without)
      const rootLayer = { path: sourcePath ?? model.name, bytes: model.bytes }
      setLayers(layerEntries(resolved, without, rootLayer))
      // The stage's composition controls (USD only), and its sublayers with them: also those rosetta read itself, in
      // ranges, which the page never fetched.
      void Promise.resolve(rosetta.controls?.())
        .then((c) => {
          if (abort.signal.aborted || !c) return
          setControls(c)
          setLayers(layerEntries(resolved, without, rootLayer, c))
        })
        .catch(() => {})
      const stats = count(a.group)
      if (stats.meshes === 0) throw { stage: 'empty', code: 'scene.empty', message: 'The in-browser reader found nothing to draw in it.' } satisfies NativeFailure
      if (stats.triangles > maxTriangles) {
        throw { stage: 'budget', code: 'viewer.triangles', message: `It has ${formatCount(stats.triangles)} triangles; this device shows up to ${formatCount(maxTriangles)}.` } satisfies NativeFailure
      }
      root = a.group
      if (kept) {
        // Near/far and Reset view from the new stage's bounds; the camera stays where the person left it.
        frameModel(a.group)
        camera.position.copy(kept.position)
        controls.target.copy(kept.target)
        controls.update()
      } else if (!touched) frameModel(a.group)
      setPhase({ at: 'ready', ...stats })
      run.completeMs = Math.round(performance.now() - started)
      run.triangles = stats.triangles
      run.summary = a.summary?.counts as Record<string, number> | undefined
      // A Revit project's coverage (the stream's summary, as the conversion's report): the bar says when elements are left out.
      const streamed = coverageOf(a.summary as Parameters<typeof coverageOf>[0])
      if (streamed.coverage) run.coverage = streamed.coverage
      setPartial(streamed.notice)
      run.materials = [...a.materialSources.values()].slice(0, MATERIALS_LISTED).map((m) => {
        const src = m as { name?: string; id?: string; 'material.source'?: string; mdlRecord?: { sourceAsset: string; subIdentifier: string } }
        return { name: src.name ?? src.id ?? '', source: src['material.source'], mdl: src.mdlRecord ? `${src.mdlRecord.sourceAsset} · ${src.mdlRecord.subIdentifier}` : undefined }
      })

      // Live MDL, after the first picture: rosetta's approximate materials stay until each MDL one is ready.
      const live = liveMdl({
        root: a.group,
        renderer,
        sourcePath,
        // Not logged with the scene's files: search roots miss by design (lib/mdl.ts mdlSearchPaths).
        driveBytes: files ? sceneResolver(files, abort.signal, undefined, fetcher!) : async () => null,
        signal: abort.signal,
        onChange: invalidate,
        texturesReady: a.texturesReady,
      })
      stopMdl = live.dispose
      const mdlStarted = performance.now() - started
      // Render waits for MDL to settle, but not forever: a hung texture or compile mustn't keep it off.
      let mdlLate = false
      const settleCap = setTimeout(() => {
        mdlLate = true
        setSettled(true)
      }, RENDER_SETTLE_MS)
      abort.signal.addEventListener('abort', () => clearTimeout(settleCap), { once: true })
      const mdlSettled = () => {
        clearTimeout(settleCap)
        setSettled(true)
        onRun?.({ ...run })
        // Render started on the approximate materials: snapshot again with the MDL ones.
        if (mdlLate && tracing) void setRender(false).then(() => setRender(true))
      }
      const mdlDone = live.done
        .then((report: LiveMdlReport) => {
          if (abort.signal.aborted) return
          run.mdl = { ...report, startMs: Math.round(mdlStarted) }
          if (report.materials) setMdl({ done: report.compiled, total: report.materials, settled: true })
        })
        .catch((e) => {
          if (abort.signal.aborted) return
          run.mdl = { materials: 0, compiled: 0, failed: 0, codes: { [`mdl.host:${e instanceof Error ? e.message.slice(0, 60) : 'error'}`]: 1 }, loads: {} }
        })
      // rosetta's textures, still loading after the stream: Render waits for them as for MDL (failures are diagnostics).
      const textured = Promise.resolve(a.texturesReady).then(
        () => {
          run.texturesMs = Math.round(performance.now() - started)
          invalidate()
        },
        () => {},
      )
      void Promise.all([mdlDone, textured]).then(() => {
        if (!abort.signal.aborted) mdlSettled()
      })
    }

    /** rosetta's GLB conversion in its own Web Worker, then glTF. Throws a NativeFailure. */
    const openConverted = async (bytes: ArrayBuffer): Promise<void> => {
      setPhase({ at: 'loading', loaded: 0, total: 0, label: 'Reading the model…' })
      run.nativeMode = 'convert'
      const { RosettaWorker } = await loadRosettaWorkerClient().catch((e) => Promise.reject(nativeFailure('load', e)))
      const worker = await RosettaWorker.create().catch((e) => Promise.reject(nativeFailure('load', e)))
      // Closed while the worker started: the abort already fired, so stop it here rather than convert for nothing.
      if (abort.signal.aborted) {
        worker.terminate()
        throw new DOMException('Aborted', 'AbortError')
      }
      const stop = () => worker.terminate()
      abort.signal.addEventListener('abort', stop, { once: true })
      let out: Awaited<ReturnType<typeof worker.derive>>[number] | undefined
      try {
        ;[out] = await worker.derive(
          // Transferred, not copied.
          new Uint8Array(bytes),
          { open: { name: model.name, limits: nativeLimits(budget) }, tasks: [{ op: 'convert', request: IN_PAGE_CONVERT }] },
          { transfer: true },
        )
      } catch (e) {
        if (abort.signal.aborted) throw e
        throw nativeFailure('convert', e)
      } finally {
        stop()
        abort.signal.removeEventListener('abort', stop)
      }
      if (!out?.ok) throw nativeFailure('convert', out ? { code: out.error.code, error: out.error } : new Error('no output'))
      run.openMs = Math.round(performance.now() - started)
      const converted = coverageOf(out.report as Parameters<typeof coverageOf>[0])
      if (converted.coverage) run.coverage = converted.coverage
      setPartial(converted.notice)
      const glb = out.bytes
      await showGltf(glb.buffer.slice(glb.byteOffset, glb.byteOffset + glb.byteLength) as ArrayBuffer, true)
    }

    /**
     * A USD stage's DomeLight in place of the room, for realtime and Render, once its image is in. Render, if on,
     * starts over in the new light. Anything short of a usable dome keeps the room (run.lighting says why).
     */
    const lightStage = async (bytes: Uint8Array, layer: string, fetch: ((path: string) => Promise<Uint8Array | null>) | null) => {
      const t0 = performance.now()
      try {
        const out = await rootLights(bytes, model.name, abort.signal)
        const found = readDome(out.prims, out.upAxis)
        if (!found.dome) {
          run.lighting = { source: 'room', reason: found.reason }
          return
        }
        const { dome } = found
        const path = dome.texture ? requestPath(layer, dome.texture) : null
        const image = path && fetch ? await fetch(path) : null
        if (dome.texture && !image) {
          run.lighting = { source: 'room', path: dome.path, reason: `texture_unreadable: ${dome.texture}` }
          return
        }
        const texture = await domeTexture(image, dome.texture)
        if (abort.signal.aborted) return texture.dispose()
        const wasTracing = tracing
        if (wasTracing) await setRender(false)
        scene.environment?.dispose()
        scene.environment = texture
        scene.environmentIntensity = dome.intensity
        scene.environmentRotation.setFromQuaternion(new Quaternion(...dome.quaternion))
        // As Kit shows it: the dome where the camera sees it, black where it doesn't (visibleInPrimaryRay false).
        if (dome.visible) {
          scene.background = texture
          scene.backgroundIntensity = dome.intensity
          scene.backgroundRotation.copy(scene.environmentRotation)
        } else scene.background = domeBackground = new Color(0, 0, 0)
        // As Kit shows it: its default camera exposure through its own ACES approximation.
        useKitToneMapping(renderer)
        domeLit = true
        run.lighting = { source: 'dome', path: dome.path, intensity: dome.intensity, ignored: dome.ignored, ms: Math.round(performance.now() - t0) }
        invalidate()
        if (wasTracing) void setRender(true)
      } catch (e) {
        if (abort.signal.aborted) return
        run.lighting = { source: 'room', reason: `query_failed: ${e instanceof Error ? e.message.slice(0, 120) : 'error'}` }
      }
    }

    const dropNative = () => {
      if (adapter) {
        if (root === adapter.group) root = null
        adapter.dispose()
        adapter = null
      }
      painted = false
    }

    void (async () => {
      try {
        try {
          await fillDeviceLimits(deviceLimits)
          await renderer.init()
        } catch {
          if (!abort.signal.aborted) setPhase({ at: 'failed', message: 'This browser can’t show 3D (WebGPU and WebGL are off or unavailable).' })
          return
        }
        if (abort.signal.aborted) return
        run.backend = (renderer.backend as { isWebGPUBackend?: boolean }).isWebGPUBackend ? 'webgpu' : 'webgl2'
        setWebgpu(run.backend === 'webgpu')
        scene.environment = pmrem.fromScene(room, 0.04).texture
        ready = true
        invalidate()
        if (model.native) {
          try {
            await openNative(model.native)
            return
          } catch (e) {
            if (abort.signal.aborted) return
            const failure: NativeFailure = isNativeFailure(e) ? e : nativeFailure('open', e)
            dropNative()
            run.failure = failure
            const glb = model.resolve ? await model.resolve(abort.signal).catch(() => null) : null
            if (!glb) {
              run.path = 'failed'
              setPhase({ at: 'failed', message: `${failure.message} Download it to open in a 3D app. (${failure.code})` })
              return
            }
            run.path = 'fallback'
            setPartial(null)
            setMissing([])
            setFallback(failure)
            await openGltf(glb)
            return
          }
        }
        const url = model.resolve ? await model.resolve(abort.signal) : null
        if (!url) throw new Error('Couldn’t download the model (no copy).')
        await openGltf(url)
      } catch (e) {
        if (abort.signal.aborted) return
        run.path = 'failed'
        setPhase({ at: 'failed', message: loadError(e) })
      } finally {
        if (!abort.signal.aborted) {
          recordViewerRun(run)
          onRun?.({ ...run })
        }
      }
    })()

    return () => {
      // A recompose remounts the stage: the camera as the person left it carries over.
      if (root) view.current = { position: camera.position.clone(), target: controls.target.clone() }
      abort.abort()
      cancelAnimationFrame(frame)
      ro.disconnect()
      timer.dispose()
      controls.dispose()
      traceGen++
      const activeTracer = tracer
      tracer = null
      stopMdl?.()
      if (adapter) adapter.dispose()
      else if (root) dispose(root)
      scene.environment?.dispose()
      pmrem.dispose()
      room.traverse((o) => o instanceof Mesh && (o.geometry.dispose(), materials(o).forEach((m) => m.dispose())))
      draco.dispose()
      renderer.domElement.remove()
      // A path tracer mid-sample still has GPU readbacks in flight: let them drain before the device goes.
      if (activeTracer) {
        void activeTracer
          .pause()
          .catch(() => null)
          .finally(() => {
            activeTracer.dispose()
            renderer.dispose()
          })
      } else renderer.dispose()
      api.current = null
    }
    // One stage per model; the parent remounts for another file.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  return (
    <div className="viewer">
      <div ref={host} className="viewer-canvas" aria-label={`3D view of ${model.name}`} role="img" />
      {phase.at === 'loading' && (
        <div className="viewer-progress" role="status">
          <Spinner size={18} />
          <span>{phase.loaded > 0 ? `Loading ${formatMB(phase.loaded)}${phase.total ? ` of ${formatMB(phase.total)}` : ''}` : (phase.label ?? 'Loading 3D model…')}</span>
          {phase.total > 0 && <progress max={phase.total} value={phase.loaded} />}
        </div>
      )}
      {phase.at === 'ready' && panel && prims && (
        <ScenePanel
          tree={prims}
          hidden={hidden}
          controls={controls}
          composition={composition}
          onCompose={(c) => {
            setPanel(true)
            onCompose(c)
          }}
          busy={false}
          tab={tab}
          onTab={setTab}
          onToggle={(id) => setHidden((h) => (h.has(id) ? new Set([...h].filter((x) => x !== id)) : new Set([...h, id])))}
          onShowAll={() => setHidden(new Set())}
          layers={layers}
          onClose={() => setPanel(false)}
        />
      )}
      {phase.at === 'ready' && (
        <div className="viewer-bar">
          <span className="viewer-stats">
            {phase.streaming ? 'Loading… ' : ''}
            {formatCount(phase.triangles)} triangles · {phase.meshes} {phase.meshes === 1 ? 'mesh' : 'meshes'}
            {mdl && ` · ${mdl.done} of ${mdl.total} MDL materials`}
            {partial && <span title="The in-browser reader couldn’t read every element of this project, or it was over the element budget."> · {partial}</span>}
            {missing.length > 0 && (
              <span className="viewer-missing" title={missing.map((m) => `${m.path}: ${m.reason}`).join('\n')}>
                {' '}
                · {missing.length} referenced {missing.length === 1 ? 'file' : 'files'} not loaded
                {missing.length === 1 || missing.every((m) => m.reason === missing[0]!.reason) ? ` (${missing[0]!.reason})` : ''}
              </span>
            )}
          </span>
          {fallback ? (
            <span className="viewer-fallback" title={`${fallback.message} (${fallback.stage}: ${fallback.code})`}>
              <Icon name="info" size={13} />
              <span>Showing the converted copy: {fallback.message}</span>
            </span>
          ) : trace ? null : (
            <span className="viewer-hint">Drag to turn · right-drag to pan · scroll to zoom</span>
          )}
          {trace && (
            <span className="viewer-render" role="status" title="Path traced. Glass looks worse here than in the realtime view for now.">
              {trace.at === 'starting'
                ? 'Preparing render…'
                : trace.at === 'moving'
                  ? 'Render paused while you move'
                  : trace.at === 'failed'
                    ? (trace.reason ?? 'Render isn’t available for this model')
                    : `Render · ${trace.spp} of ${TARGET_SPP} samples`}
            </span>
          )}
          {webgpu && (
            <IconButton
              icon="sun"
              label={settled ? 'Render (path traced)' : 'Render (path traced): available once the model and its materials have loaded'}
              pressed={!!trace}
              disabled={!settled && !trace}
              onClick={() => api.current?.render(!trace)}
            />
          )}
          {prims && <IconButton icon="list" label="Scene: prims and layers" pressed={panel} onClick={() => setPanel(!panel)} />}
          <IconButton icon="cube" label="Wireframe" pressed={wire} disabled={!!trace} onClick={() => (setWire(!wire), api.current?.wireframe(!wire))} />
          <IconButton icon="refresh" label="Reset view" onClick={() => api.current?.reset()} />
        </div>
      )}
    </div>
  )
}

function isNativeFailure(e: unknown): e is NativeFailure {
  return !!e && typeof e === 'object' && 'stage' in e && 'code' in e && 'message' in e
}

function lastSegment(path: string): string {
  return path.split(/[/\\]/).filter(Boolean).pop() ?? path
}

async function fetchWithProgress(url: string, signal: AbortSignal, progress: (loaded: number, total: number) => void, headers?: Record<string, string>): Promise<ArrayBuffer> {
  // Same-origin only: a file streamed through the API gets the session cookie; signed URLs need none.
  const r = await fetch(url, { signal, credentials: 'same-origin', headers })
  if (!r.ok) throw new Error(`Couldn’t download the model (${r.status}).`)
  const total = Number(r.headers.get('content-length')) || 0
  if (!r.body) return r.arrayBuffer()
  const reader = r.body.getReader()
  const parts: Uint8Array[] = []
  let loaded = 0
  let last = 0
  for (;;) {
    const { done, value } = await reader.read()
    if (done) break
    parts.push(value)
    loaded += value.byteLength
    const now = performance.now()
    if (now - last > 100) {
      last = now
      progress(loaded, total)
    }
  }
  const out = new Uint8Array(loaded)
  let at = 0
  for (const p of parts) {
    out.set(p, at)
    at += p.byteLength
  }
  return out.buffer
}

function loadError(e: unknown): string {
  const msg = e instanceof Error ? e.message : String(e)
  if (/Failed to load buffer|Failed to load texture|fetch/i.test(msg) && !/download the model/.test(msg)) {
    return 'This glTF refers to files next to it (.bin, textures). Only self-contained .glb and .gltf files open here.'
  }
  if (/Unsupported asset|glTF versions/i.test(msg)) return 'This isn’t a glTF 2.0 model.'
  return msg.startsWith('Couldn’t') ? msg : 'Couldn’t open this model. It may be damaged or use something the viewer doesn’t support.'
}

function materials(m: Mesh): Material[] {
  return Array.isArray(m.material) ? m.material : [m.material]
}

function count(root: Object3D): { triangles: number; meshes: number } {
  let triangles = 0
  let meshes = 0
  root.traverse((o) => {
    if (!(o instanceof Mesh)) return
    meshes++
    // rosetta's static batches: each placement draws its geometry's range of the shared buffer.
    if (o instanceof BatchedMesh) {
      triangles += batchedTriangles(o)
      return
    }
    const g = o.geometry as BufferGeometry
    const n = g.index ? g.index.count : (g.attributes.position?.count ?? 0)
    const instances = (o as Mesh & { count?: number; isInstancedMesh?: boolean }).isInstancedMesh ? ((o as unknown as { count: number }).count ?? 1) : 1
    triangles += Math.floor(n / 3) * instances
  })
  return { triangles, meshes }
}

function dispose(root: Object3D) {
  const textures = new Set<Texture>()
  root.traverse((o) => {
    if (!(o instanceof Mesh)) return
    o.geometry.dispose()
    for (const m of materials(o)) {
      for (const v of Object.values(m)) if (v && typeof v === 'object' && (v as Texture).isTexture) textures.add(v as Texture)
      m.dispose()
    }
  })
  textures.forEach((t) => t.dispose())
}
