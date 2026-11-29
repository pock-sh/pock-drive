// The 3D viewer's "Render" mode: mdl-web's path tracer (three-gpu-pathtracer on
// WebGPU) converging while the camera is still, stopping at a sample target,
// and handing the renderer back to realtime while the person moves. Browser
// only; loaded when someone turns it on.

import { createPathTracer, type PathTracerHandle, type SampleCounts } from '@mdl-web/three/pathtrace'
import {
  Color,
  CubeCamera,
  CubeRenderTarget,
  DataTexture,
  EquirectangularReflectionMapping,
  HalfFloatType,
  MeshBasicNodeMaterial,
  QuadMesh,
  RenderTarget,
  RGBAFormat,
  Scene,
  type Camera,
  type WebGPURenderer,
} from 'three/webgpu'
import { Fn, cubeTexture, uv, vec3 } from 'three/tsl'
import { TARGET_SPP } from './viewer'


export interface Tracer {
  /** The person moved the camera: stop sampling and give the renderer back. */
  pause(): Promise<void>
  /** The camera is still again: start over from it and converge to TARGET_SPP (null if paused before it started). */
  converge(camera: Camera, onProgress: (spp: number) => void): Promise<number | null>
  /** Why parts of the scene look different (or are missing) here, by code. */
  diagnostics: Record<string, number>
  /** Each of the tracer's diagnostics as it gave it (code, message, mesh path), for debugging a scene that traces wrong. */
  messages: { code: string; message: string; path?: string }[]
  setupMs: number
  /** mdl-web's accounting for the trace (meshes traced, bakes, atlas and storage-buffer sizes). */
  stats: unknown
  dispose(): void
}

/**
 * Trace the realtime scene itself: mdl-web traces BatchedMesh (with its
 * instance colours) and InstancedMesh natively and keeps references to them,
 * so the model stays where it is. While Render is on, the scene takes the
 * tracer's background (a colour, or a camera-visible dome as it is) and an
 * equirect copy of its room environment, or keeps the stage's dome (the
 * realtime view draws with them during a drag too); dispose() restores both.
 */
/** Tracer diagnostics kept per run, verbatim (a scene can produce one per mesh). */
const TRACER_MESSAGES = 500

export async function startTracer(renderer: WebGPURenderer, scene: Scene, room: Scene | null, background: Color | null, camera: Camera, maxAtlasBytes: number, kit = false): Promise<Tracer> {
  const started = performance.now()
  const owned: { dispose(): void }[] = []
  const previous = { background: scene.background, environment: scene.environment }
  const restore = () => {
    scene.background = previous.background
    scene.environment = previous.environment
  }
  // The realtime view's environment (RoomEnvironment), as the equirect map the tracer samples. A stage's dome
  // (room null) is one already: the tracer takes it as it is, with its intensity and rotation.
  if (room) {
    const env = await equirectEnvironment(renderer, room)
    owned.push(env)
    scene.environment = env
  }
  // A colour (the page's, or black behind a dome the camera doesn't see) is what glass shows too, as in the realtime
  // view; null: the scene's own background (a camera-visible dome), traced as the environment.
  if (background) scene.background = background

  let handle: PathTracerHandle
  try {
    handle = await createPathTracer(renderer, scene, camera, {
      maxBounces: 8,
      transmissiveBackground: background ? 'transparent' : 'environment',
      maxAtlasBytes,
      // A dome stage as Kit shows it: Kit's own ACES approximation at the renderer's (Kit camera) exposure.
      ...(kit ? { toneMapping: 'kit-aces' as const } : {}),
    })
  } catch (e) {
    restore()
    owned.forEach((o) => o.dispose())
    throw e
  }
  const diagnostics: Record<string, number> = {}
  for (const d of handle.diagnostics) diagnostics[d.code] = (diagnostics[d.code] ?? 0) + 1
  const messages = handle.diagnostics.slice(0, TRACER_MESSAGES).map((d) => ({ code: d.code, message: d.message, ...(d.path ? { path: d.path } : {}) }))
  let running: Promise<SampleCounts> | null = null
  // Every pause and every converge takes a turn; a converge whose turn was taken while it waited never starts.
  let turn = 0
  const drain = async () => {
    await handle.pause()
    await running?.catch(() => null)
    running = null
  }
  return {
    diagnostics,
    messages,
    setupMs: Math.round(performance.now() - started),
    stats: handle.stats,
    async pause() {
      turn++
      await drain()
    },
    async converge(cam, onProgress) {
      const mine = ++turn
      await drain()
      // Paused (or converging again) meanwhile: the renderer belongs to whoever took the turn.
      if (mine !== turn) return null
      handle.updateCamera(cam)
      handle.resume()
      running = handle.renderSamples(TARGET_SPP, { onProgress: (c) => onProgress(c.min) })
      const counts = await running
      running = null
      return counts.min
    },
    dispose() {
      handle.dispose()
      restore()
      owned.forEach((o) => o.dispose())
    },
  }
}

/**
 * Render a scene (RoomEnvironment) into a cube, then unwrap it to an equirect
 * map on the GPU and read it back: three-gpu-pathtracer's own cube converter
 * reads pixels synchronously, which only WebGL can.
 */
async function equirectEnvironment(renderer: WebGPURenderer, room: Scene, width = 512): Promise<DataTexture> {
  const height = width / 2
  const cube = new CubeRenderTarget(256, { type: HalfFloatType })
  new CubeCamera(0.1, 100, cube).update(renderer as never, room)
  const target = new RenderTarget(width, height, { type: HalfFloatType })
  const material = new MeshBasicNodeMaterial()
  // three's equirectUV, inverted: u = atan(z, x) / 2π + ½, v = asin(y) / π + ½.
  material.colorNode = Fn(() => {
    const phi = uv().x.sub(0.5).mul(Math.PI * 2)
    const lat = uv().y.sub(0.5).mul(Math.PI)
    return cubeTexture(cube.texture, vec3(lat.cos().mul(phi.cos()), lat.sin(), lat.cos().mul(phi.sin())))
  })()
  const quad = new QuadMesh(material)
  const previous = renderer.getRenderTarget()
  renderer.setRenderTarget(target)
  quad.render(renderer)
  renderer.setRenderTarget(previous)
  const pixels = (await renderer.readRenderTargetPixelsAsync(target, 0, 0, width, height)) as Uint16Array
  material.dispose()
  target.dispose()
  cube.dispose()
  const env = new DataTexture(new Uint16Array(pixels), width, height, RGBAFormat, HalfFloatType)
  env.mapping = EquirectangularReflectionMapping
  env.needsUpdate = true
  return env
}
